// Package anime provides structured anime search, episode selection, and
// stream resolution for Kamui's "kamui anime" command.
//
// It reads Miruro's (https://miruro.cx) public pages and resolves an episode
// to an HLS stream that mpv can open directly, together with the request
// headers and English subtitle file that stream needs. When this fails, the
// caller falls back to the regular FMHY anime source search.
package anime

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Errors returned by the client. Callers usually fall back to browser links
// when any of these reach them, except ErrNoSource and ErrNotFound, which
// mean the site itself answered but had nothing to play.
var (
	ErrNotFound = errors.New("anime not found")
	ErrNoSource = errors.New("no source for this language")
)

// Language is an audio choice for a show.
type Language string

const (
	// Sub is Japanese audio with English subtitles.
	Sub Language = "sub"
	// Dub is English audio.
	Dub Language = "dub"
)

// Valid reports whether l is a supported language.
func (l Language) Valid() bool { return l == Sub || l == Dub }

// Label returns the long human-readable name used in prompts.
func (l Language) Label() string {
	switch l {
	case Dub:
		return "English Dub"
	case Sub:
		return "Japanese audio, English subs"
	default:
		return string(l)
	}
}

// ParseLanguage parses "sub" or "dub", ignoring case and surrounding spaces.
func ParseLanguage(s string) (Language, bool) {
	l := Language(strings.ToLower(strings.TrimSpace(s)))
	return l, l.Valid()
}

// Title holds the title variants the site returns.
type Title struct {
	English       string
	Romaji        string
	Native        string
	UserPreferred string
}

// Display returns the title to show to the user, preferring English.
func (t Title) Display() string {
	for _, s := range []string{t.English, t.UserPreferred, t.Romaji, t.Native} {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return "?"
}

// Variants returns every non-empty title variant.
func (t Title) Variants() []string {
	out := make([]string, 0, 4)
	for _, s := range []string{t.English, t.UserPreferred, t.Romaji, t.Native} {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// SearchResult is one show returned by the site's search page.
type SearchResult struct {
	AnimeID      string
	AniListID    int
	MALID        int
	TMDBID       int
	Title        Title
	Format       string
	Status       string
	SeasonYear   int
	Episodes     int
	Subbed       int
	Dubbed       int
	AverageScore float64
}

// Label returns a one-line picker label for a search hit.
func (r SearchResult) Label() string {
	extra := make([]string, 0, 3)
	if r.Format != "" {
		extra = append(extra, r.Format)
	}
	if r.SeasonYear > 0 {
		extra = append(extra, strconv.Itoa(r.SeasonYear))
	}
	if r.Dubbed > 0 {
		extra = append(extra, fmt.Sprintf("dub %d", r.Dubbed))
	}
	label := r.Title.Display()
	if len(extra) > 0 {
		label += "  (" + strings.Join(extra, ", ") + ")"
	}
	return label
}

// Show is a title on the site's watch page.
type Show struct {
	AnimeID       string // Miruro show id, also the key for watch history
	Slug          string // same as AnimeID; kept for the history key
	AniListID     int
	MALID         int
	TMDBID        int
	Title         Title
	Format        string
	Status        string
	Description   string
	SeasonYear    int
	EpisodesTotal int
	Subbed        int // number of episodes with English subtitles
	Dubbed        int // number of episodes with English audio
	AverageScore  float64
	Genres        []string
}

// Episode is one entry in a show's episode list.
type Episode struct {
	Number *float64
	Title  string
	Filler bool
	Subbed bool
	Dubbed bool
}

// Num returns the episode number.
func (e Episode) Num() float64 {
	if e.Number != nil {
		return *e.Number
	}
	return 0
}

// NumLabel formats the episode number without a trailing ".0".
func (e Episode) NumLabel() string {
	return formatNumber(e.Num())
}

func formatNumber(n float64) string {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return "0"
	}
	if n == math.Trunc(n) {
		return strconv.FormatInt(int64(n), 10)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// IsFiller reports whether the episode is filler.
func (e Episode) IsFiller() bool { return e.Filler }

// Has reports whether the episode appears to be available in lang.
func (e Episode) Has(lang Language) bool {
	switch lang {
	case Sub:
		return e.Subbed
	case Dub:
		return e.Dubbed
	default:
		return false
	}
}

// Label returns the one-line picker label for an episode.
func (e Episode) Label() string {
	label := fmt.Sprintf("%5s  %s", e.NumLabel(), strings.TrimSpace(e.Title))
	if e.IsFiller() {
		label += "  [filler]"
	}
	return strings.TrimRight(label, " ")
}

// Available returns the playable episodes in lang, in episode order.
func Available(eps []Episode, lang Language) []Episode {
	out := make([]Episode, 0, len(eps))
	for _, ep := range eps {
		if ep.Has(lang) {
			out = append(out, ep)
		}
	}
	return out
}

// Stream is a resolved episode that mpv can open. Referer and Origin are the
// request headers the stream host expects. SubFile is a temporary local
// subtitle file; the caller should remove it when playback wraps up.
type Stream struct {
	URL      string
	Provider string
	Referer  string
	Origin   string
	SubFile  string
}

// EpisodeTitle formats the mpv window title for an episode, for example
// "ONE PIECE - 1151 - Her and Her Father's Dream!".
func EpisodeTitle(show string, ep Episode) string {
	title := strings.TrimSpace(show) + " - " + ep.NumLabel()
	if t := strings.TrimSpace(ep.Title); t != "" {
		title += " - " + t
	}
	return title
}
