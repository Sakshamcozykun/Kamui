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

const keyMusicQueue = "music.queue"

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

// MusicQueue stores the last radio queue and the zero-based track position.
type MusicQueue struct {
	Tracks   []MusicTrack `json:"tracks"`
	Position int          `json:"position"`
	Updated  time.Time    `json:"updated,omitempty"`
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

// MusicQueue loads the saved radio queue and normalizes its tracks and position.
func (s *Store) MusicQueue() (MusicQueue, bool, error) {
	raw, err := s.loadRaw()
	if err != nil {
		return MusicQueue{}, false, err
	}
	return decodeMusicQueue(raw)
}

func decodeMusicQueue(raw map[string]json.RawMessage) (MusicQueue, bool, error) {
	qRaw, ok := raw[keyMusicQueue]
	if !ok || isNullJSON(qRaw) {
		return MusicQueue{}, false, nil
	}
	var q MusicQueue
	if err := json.Unmarshal(qRaw, &q); err != nil {
		return MusicQueue{}, false, err
	}
	q = normalizeQueue(q)
	return q, len(q.Tracks) > 0, nil
}

// SaveMusicQueue persists the radio queue and its zero-based position.
func (s *Store) SaveMusicQueue(q MusicQueue) error {
	raw, err := s.loadRaw()
	if err != nil {
		return err
	}
	q = normalizeQueue(q)
	if len(q.Tracks) == 0 {
		delete(raw, keyMusicQueue)
		return s.saveRaw(raw)
	}
	if q.Updated.IsZero() {
		q.Updated = time.Now().UTC()
	}
	q.Updated = q.Updated.UTC().Truncate(time.Second)
	if raw[keyMusicQueue], err = json.Marshal(q); err != nil {
		return err
	}
	return s.saveRaw(raw)
}

// SetMusicQueuePosition updates the zero-based position of the saved queue.
func (s *Store) SetMusicQueuePosition(pos int) error {
	raw, err := s.loadRaw()
	if err != nil {
		return err
	}
	q, ok, err := decodeMusicQueue(raw)
	if err != nil || !ok {
		return err
	}
	if pos < 0 || pos >= len(q.Tracks) {
		pos = 0
	}
	q.Position = pos
	q.Updated = time.Now().UTC().Truncate(time.Second)
	if raw[keyMusicQueue], err = json.Marshal(q); err != nil {
		return err
	}
	return s.saveRaw(raw)
}

func normalizeQueue(q MusicQueue) MusicQueue {
	out := make([]MusicTrack, 0, len(q.Tracks))
	targetPos, newPos := q.Position, -1
	for i, t := range q.Tracks {
		t.ID = strings.TrimSpace(t.ID)
		t.Title = strings.TrimSpace(t.Title)
		t.URL = strings.TrimSpace(t.URL)
		t.Artist = strings.TrimSpace(t.Artist)
		t.Channel = strings.TrimSpace(t.Channel)
		if math.IsNaN(t.Duration) || math.IsInf(t.Duration, 0) || t.Duration < 0 {
			t.Duration = 0
		}
		if t.URL == "" && t.ID != "" {
			t.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(t.ID)
		}
		if t.ID == "" && t.URL == "" {
			if i == targetPos {
				targetPos++
			}
			continue
		}
		out = append(out, t)
		if i == targetPos {
			newPos = len(out) - 1
		}
	}
	if len(out) == 0 {
		return MusicQueue{Tracks: []MusicTrack{}}
	}
	if newPos < 0 || newPos >= len(out) {
		newPos = 0
	}
	q.Tracks, q.Position = out, newPos
	return q
}
