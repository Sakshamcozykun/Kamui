package library

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const keyMusicFavorites = "music.favorites"

type Entry struct {
	Title string    `json:"title"`
	Added time.Time `json:"added"`
}

// MusicTrack is a playable track persisted in the library store.
type MusicTrack struct {
	ID       string  `json:"id,omitempty"`
	Title    string  `json:"title"`
	URL      string  `json:"url"`
	Artist   string  `json:"artist,omitempty"`
	Channel  string  `json:"channel,omitempty"`
	Duration float64 `json:"duration,omitempty"`
}

// MusicFavorite is a saved favourite music track with the time it was added.
type MusicFavorite struct {
	MusicTrack
	Added time.Time `json:"added,omitempty"`
}

type Store struct{ path string }

func userStore() (*Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &Store{path: filepath.Join(dir, "kamui", "library.json")}, nil
}

func New() (*Store, error) {
	s, err := userStore()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return nil, err
	}
	return s, nil
}

// Open returns a store backed by path without creating directories immediately.
func Open(path string) *Store { return &Store{path: path} }

// Counts reads the library once without creating a directory or exposing titles.
func Counts() (watchlist, history int, err error) {
	s, err := userStore()
	if err != nil {
		return 0, 0, err
	}
	raw, err := s.loadRaw()
	if err != nil {
		return 0, 0, err
	}
	wl, err := decodeEntryList(raw, "watchlist")
	if err != nil {
		return 0, 0, err
	}
	hist, err := decodeEntryList(raw, "history")
	if err != nil {
		return 0, 0, err
	}
	return len(wl), len(hist), nil
}

func isNullJSON(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

func (s *Store) loadRaw() (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return nil, fmt.Errorf("decode library: expected JSON object")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	return raw, nil
}

func (s *Store) saveRaw(raw map[string]json.RawMessage) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".library-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, 0600)
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func decodeEntryList(raw map[string]json.RawMessage, list string) ([]Entry, error) {
	b, ok := raw[list]
	if !ok || isNullJSON(b) {
		return nil, nil
	}
	var entries []Entry
	return entries, json.Unmarshal(b, &entries)
}

func (s *Store) Add(list, title string) error {
	raw, err := s.loadRaw()
	if err != nil {
		return err
	}
	existing, err := decodeEntryList(raw, list)
	if err != nil {
		return err
	}
	title = strings.TrimSpace(title)
	entries := existing[:0]
	for _, e := range existing {
		if strings.EqualFold(e.Title, title) {
			if list == "watchlist" {
				return nil
			}
			continue
		}
		entries = append(entries, e)
	}
	entries = append(entries, Entry{Title: title, Added: time.Now().UTC()})
	if raw[list], err = json.Marshal(entries); err != nil {
		return err
	}
	return s.saveRaw(raw)
}

func (s *Store) Remove(list, title string) error {
	raw, err := s.loadRaw()
	if err != nil {
		return err
	}
	existing, err := decodeEntryList(raw, list)
	if err != nil {
		return err
	}
	out := make([]Entry, 0, len(existing))
	for _, e := range existing {
		if !strings.EqualFold(e.Title, title) {
			out = append(out, e)
		}
	}
	if raw[list], err = json.Marshal(out); err != nil {
		return err
	}
	return s.saveRaw(raw)
}

func (s *Store) List(list string) ([]Entry, error) {
	raw, err := s.loadRaw()
	if err != nil {
		return nil, err
	}
	return decodeEntryList(raw, list)
}

// MusicFavorites returns all saved favourite music tracks.
func (s *Store) MusicFavorites() ([]MusicFavorite, error) {
	raw, err := s.loadRaw()
	if err != nil {
		return nil, err
	}
	return decodeMusicFavorites(raw)
}

func decodeMusicFavorites(raw map[string]json.RawMessage) ([]MusicFavorite, error) {
	b, ok := raw[keyMusicFavorites]
	if !ok || isNullJSON(b) {
		return []MusicFavorite{}, nil
	}
	var loaded []MusicFavorite
	if err := json.Unmarshal(b, &loaded); err != nil {
		return nil, err
	}
	out := make([]MusicFavorite, 0, len(loaded))
	for _, f := range loaded {
		f.MusicTrack = normalizeTrack(f.MusicTrack)
		if f.ID == "" && f.URL == "" && f.Title == "" {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// AddMusicFavorite appends track to music.favorites unless an identical track
// is already saved, reporting whether a new entry was added.
func (s *Store) AddMusicFavorite(track MusicTrack) (bool, error) {
	track = normalizeTrack(track)
	if track.ID == "" && track.URL == "" && track.Title == "" {
		return false, fmt.Errorf("cannot add an empty track to favorites")
	}
	raw, err := s.loadRaw()
	if err != nil {
		return false, err
	}
	favs, err := decodeMusicFavorites(raw)
	if err != nil {
		return false, err
	}
	for _, existing := range favs {
		if sameTrack(existing.MusicTrack, track) {
			return false, nil
		}
	}
	favs = append(favs, MusicFavorite{
		MusicTrack: track,
		Added:      time.Now().UTC().Truncate(time.Second),
	})
	if raw[keyMusicFavorites], err = json.Marshal(favs); err != nil {
		return false, err
	}
	return true, s.saveRaw(raw)
}

func normalizeTrack(t MusicTrack) MusicTrack {
	t.ID = strings.TrimSpace(t.ID)
	t.Title = strings.TrimSpace(t.Title)
	t.URL = strings.TrimSpace(t.URL)
	t.Artist = strings.TrimSpace(t.Artist)
	t.Channel = strings.TrimSpace(t.Channel)
	if math.IsNaN(t.Duration) || math.IsInf(t.Duration, 0) || t.Duration < 0 {
		t.Duration = 0
	}
	if t.ID == "" && t.URL != "" {
		t.ID = YoutubeIDFromURL(t.URL)
	}
	if t.URL == "" && t.ID != "" {
		t.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(t.ID)
	}
	return t
}

func sameTrack(a, b MusicTrack) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	if a.URL != "" && b.URL != "" {
		return a.URL == b.URL
	}
	return a.ID == "" && a.URL == "" && b.ID == "" && b.URL == "" && a.Title != "" && strings.EqualFold(a.Title, b.Title)
}

// YoutubeIDFromURL extracts the YouTube video ID from common watch, share,
// Shorts, embed, or music.youtube.com URLs. It returns "" for other URLs.
func YoutubeIDFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch host {
	case "youtu.be":
		seg, _, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
		return validVideoID(seg)
	case "youtube.com", "m.youtube.com", "music.youtube.com":
		if v := strings.TrimSpace(u.Query().Get("v")); v != "" {
			return validVideoID(v)
		}
		path := strings.Trim(u.Path, "/")
		for _, prefix := range []string{"shorts/", "embed/", "live/"} {
			if rest, ok := strings.CutPrefix(path, prefix); ok {
				seg, _, _ := strings.Cut(rest, "/")
				return validVideoID(seg)
			}
		}
	}
	return ""
}

func validVideoID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n/?&#") {
		return ""
	}
	return id
}
