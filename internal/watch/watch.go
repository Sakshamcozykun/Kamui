// Package watch stores Kamui's anime watch history, per-show player tweaks,
// and volume in one small JSON file under the user config directory.
//
// A show is keyed by its watch-page slug. Each record remembers the language,
// the last episode, and either the position left off (seconds) or that the
// episode was watched to the end (a nil position). "kamui anime" uses it to
// offer "continue watching?" and to pick up mid-episode.
package watch

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sakshamcozykun/kamui/internal/anime"
)

// FileEnv overrides the history file path when set. Mostly useful for tests
// and portable installs.
const FileEnv = "KAMUI_WATCH_FILE"

// TweakKeys are the mpv properties saved per show, so a dub that needs audio
// shifted or a release with huge subtitles keeps its settings.
var TweakKeys = []string{"audio-delay", "sub-scale", "sub-pos"}

// Show is where one title was left off.
type Show struct {
	Title        string         `json:"title"`
	Lang         anime.Language `json:"lang"`
	Episode      float64        `json:"episode"`
	EpisodeTitle string         `json:"episode_title,omitempty"`
	// Position is seconds into Episode. A nil value means the episode was
	// watched to the end (or within the finished window).
	Position *float64 `json:"position"`
	Time     int64    `json:"time"`
}

// History is the whole file.
type History struct {
	Shows  map[string]Show               `json:"shows"`
	Last   string                        `json:"last"`
	Tweaks map[string]map[string]float64 `json:"tweaks"`
	Volume *float64                      `json:"volume,omitempty"`
}

// Point is where playback should start for a show.
type Point struct {
	// Index is the position in the available-episode slice to open.
	Index int
	// Start is seconds into that episode; zero starts from the beginning.
	Start float64
	// CaughtUp is true when the saved episode was watched and there is no
	// newer one, so the picker should open rather than replay automatically.
	CaughtUp bool
}

// Path returns the watch history file location:
// <user config dir>/kamui/watch.json, or KAMUI_WATCH_FILE when set.
func Path() (string, error) {
	if p := strings.TrimSpace(os.Getenv(FileEnv)); p != "" {
		return p, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find user config directory: %w", err)
	}
	return filepath.Join(base, "kamui", "watch.json"), nil
}

// Load reads a history file. A missing or unreadable file yields an empty
// history: watch history is a convenience and must never stop playback.
func Load(path string) History {
	h := empty()
	if strings.TrimSpace(path) == "" {
		return h
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return h
	}
	var got History
	if err := json.Unmarshal(data, &got); err != nil {
		return h
	}
	if got.Shows != nil {
		h.Shows = got.Shows
	}
	if got.Tweaks != nil {
		h.Tweaks = got.Tweaks
	}
	h.Last = got.Last
	h.Volume = got.Volume
	return h
}

func empty() History {
	return History{
		Shows:  map[string]Show{},
		Tweaks: map[string]map[string]float64{},
	}
}

// Save writes the history atomically with owner-only permissions. A failed
// save is returned so callers can decide whether to mention it, but playback
// results are never held up by it.
func (h *History) Save(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("watch history path is empty")
	}
	if h.Shows == nil {
		h.Shows = map[string]Show{}
	}
	if h.Tweaks == nil {
		h.Tweaks = map[string]map[string]float64{}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create watch history folder: %w", err)
	}
	data, err := json.MarshalIndent(h, "", " ")
	if err != nil {
		return fmt.Errorf("encode watch history: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".watch-*.tmp")
	if err != nil {
		return fmt.Errorf("write watch history: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write watch history: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write watch history: %w", err)
	}
	// CreateTemp already uses 0600 on Unix; set it explicitly for clarity
	// and for platforms that map permissions differently.
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("save watch history: %w", err)
	}
	cleanup = false
	return nil
}

// TweakKey returns the history key for a show and language.
func TweakKey(slug string, lang anime.Language) string {
	return slug + "/" + string(lang)
}

// TweaksFor returns the saved tweaks for a show and language, keeping only
// known keys with finite numeric values.
func (h *History) TweaksFor(slug string, lang anime.Language) map[string]float64 {
	return cleanTweaks(h.Tweaks[TweakKey(slug, lang)])
}

func cleanTweaks(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(TweakKeys))
	for _, k := range TweakKeys {
		allowed[k] = true
	}
	out := make(map[string]float64, len(in))
	for k, v := range in {
		if !allowed[k] || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		out[k] = round3(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// MergeTweaks records tweaks the viewer changed during playback. Existing
// values for other keys are kept.
func (h *History) MergeTweaks(slug string, lang anime.Language, changed map[string]float64) {
	changed = cleanTweaks(changed)
	if slug == "" || len(changed) == 0 {
		return
	}
	if h.Tweaks == nil {
		h.Tweaks = map[string]map[string]float64{}
	}
	key := TweakKey(slug, lang)
	merged := cleanTweaks(h.Tweaks[key])
	if merged == nil {
		merged = map[string]float64{}
	}
	for k, v := range changed {
		merged[k] = v
	}
	h.Tweaks[key] = merged
}

// SetVolume remembers the mpv volume (0-100+).
func (h *History) SetVolume(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return
	}
	rounded := math.Round(v)
	h.Volume = &rounded
}

// Remember records where a show was left off. position is nil when the
// episode was watched to the end. It also makes slug the last watched show.
func (h *History) Remember(slug, title string, lang anime.Language, episode float64, episodeTitle string, position *float64, now time.Time) {
	if slug == "" || !lang.Valid() || math.IsNaN(episode) || math.IsInf(episode, 0) {
		return
	}
	if h.Shows == nil {
		h.Shows = map[string]Show{}
	}
	rec := Show{
		Title:        title,
		Lang:         lang,
		Episode:      episode,
		EpisodeTitle: episodeTitle,
		Time:         now.Unix(),
	}
	if position != nil && !math.IsNaN(*position) && !math.IsInf(*position, 0) && *position >= 0 {
		p := math.Round(*position*10) / 10
		rec.Position = &p
	}
	h.Shows[slug] = rec
	h.Last = slug
}

// LastShow returns the most recently watched show and its slug.
func (h *History) LastShow() (slug string, rec Show, ok bool) {
	slug = h.Last
	if slug == "" {
		return "", Show{}, false
	}
	rec, ok = h.Shows[slug]
	if !ok {
		return "", Show{}, false
	}
	return slug, rec, true
}

// Resume reports where to carry on with a show in lang, if the history has a
// matching record whose episode is still in avail. When the saved episode was
// watched, it advances to the next one; if that was already the newest
// episode, CaughtUp is true and Index points at the newest for the picker.
func (h *History) Resume(slug string, avail []anime.Episode, lang anime.Language) (Point, bool) {
	rec, ok := h.Shows[slug]
	if !ok || rec.Lang != lang || len(avail) == 0 {
		return Point{}, false
	}
	match := -1
	for i, ep := range avail {
		if math.Abs(ep.Num()-rec.Episode) < 1e-9 {
			match = i
			break
		}
	}
	if match < 0 {
		return Point{}, false
	}
	if rec.Position != nil {
		return Point{Index: match, Start: *rec.Position}, true
	}
	if match+1 < len(avail) {
		return Point{Index: match + 1}, true
	}
	return Point{Index: match, CaughtUp: true}, true
}

// Clock formats seconds as m:ss or h:mm:ss for prompts.
func Clock(sec float64) string {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		sec = 0
	}
	total := int(sec)
	h := total / 3600
	m := (total / 60) % 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
