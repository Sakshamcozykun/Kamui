package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWatchlistHistoryAndFavoritesCoexist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AppData", filepath.Join(home, "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	if wl, hist, err := Counts(); err != nil || wl != 0 || hist != 0 {
		t.Fatalf("Counts() = (%d, %d, %v)", wl, hist, err)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "kamui")); !os.IsNotExist(err) {
		t.Fatalf("Counts created directory: %v", err)
	}

	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add("watchlist", "Dune"); err != nil {
		t.Fatal(err)
	}
	if err := s.Add("history", "Heat"); err != nil {
		t.Fatal(err)
	}
	if added, err := s.AddMusicFavorite(MusicTrack{ID: "fav1", Title: "Fav", Artist: "Band"}); err != nil || !added {
		t.Fatalf("AddMusicFavorite = (%v, %v)", added, err)
	}
	// Updating watchlist must preserve music.favorites.
	if err := s.Add("watchlist", "Arrival"); err != nil {
		t.Fatal(err)
	}

	favs, err := s.MusicFavorites()
	if err != nil || len(favs) != 1 || favs[0].ID != "fav1" {
		t.Fatalf("MusicFavorites = (%+v, %v)", favs, err)
	}
	if wl, hist, err := Counts(); err != nil || wl != 2 || hist != 1 {
		t.Fatalf("Counts() = (%d, %d, %v), want (2, 1, nil)", wl, hist, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(cfgDir, "kamui", "library.json")); err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("library.json stat = (%v, %v), want mode 0600", info, err)
		}
	}
}

func TestMusicFavoritesRoundTripDedupeAndHandEdited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "library.json")
	s := Open(path)

	if favs, err := s.MusicFavorites(); err != nil || favs == nil || len(favs) != 0 {
		t.Fatalf("empty MusicFavorites = (%v, %v)", favs, err)
	}

	if added, err := s.AddMusicFavorite(MusicTrack{ID: "song1", Title: "Time", Artist: "Pink Floyd"}); err != nil || !added {
		t.Fatalf("first add = (%v, %v)", added, err)
	}
	if added, err := s.AddMusicFavorite(MusicTrack{Title: "Time", URL: "https://youtu.be/song1?t=15"}); err != nil || added {
		t.Fatalf("duplicate via youtu.be = (%v, %v), want (false, nil)", added, err)
	}
	// Same title with a different video ID is kept.
	if added, err := s.AddMusicFavorite(MusicTrack{ID: "song2", Title: "Time", Artist: "Pink Floyd"}); err != nil || !added {
		t.Fatalf("different video ID = (%v, %v), want (true, nil)", added, err)
	}
	if added, err := s.AddMusicFavorite(MusicTrack{Title: "Cloud", URL: "https://soundcloud.com/a/b"}); err != nil || !added {
		t.Fatalf("non-YouTube add = (%v, %v)", added, err)
	}
	if _, err := s.AddMusicFavorite(MusicTrack{}); err == nil {
		t.Fatal("expected error for empty track")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"music.favorites"`) {
		t.Fatalf("expected music.favorites key in:\n%s", raw)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}

	favs, err := Open(path).MusicFavorites()
	if err != nil || len(favs) != 3 || favs[0].URL != "https://www.youtube.com/watch?v=song1" {
		t.Fatalf("reopened favs = (%+v, %v)", favs, err)
	}

	// Hand-edited JSON entries derive YouTube IDs and ignore empty {} objects.
	manual := `{"music.favorites":[{},{"title":"Manual","url":"https://www.youtube.com/shorts/short99"}]}`
	if err := os.WriteFile(path, []byte(manual), 0600); err != nil {
		t.Fatal(err)
	}
	favs, err = Open(path).MusicFavorites()
	if err != nil || len(favs) != 1 || favs[0].ID != "short99" {
		t.Fatalf("hand-edited favs = (%+v, %v)", favs, err)
	}
}

func TestMusicFavoritesCorruptFiles(t *testing.T) {
	for _, body := range []string{"{not json", "", "[]", "null"} {
		path := filepath.Join(t.TempDir(), "library.json")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		s := Open(path)
		if _, err := s.MusicFavorites(); err == nil {
			t.Errorf("MusicFavorites(%q) succeeded", body)
		}
		if _, err := s.AddMusicFavorite(MusicTrack{ID: "x", Title: "X"}); err == nil {
			t.Errorf("AddMusicFavorite(%q) overwrote corrupt file", body)
		}
		if after, _ := os.ReadFile(path); string(after) != body {
			t.Fatalf("corrupt file modified: %q", string(after))
		}
	}

	path := filepath.Join(t.TempDir(), "library.json")
	if err := os.WriteFile(path, []byte(`{"watchlist":[{"title":"Dune"}],"music.favorites":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Open(path)
	if _, err := s.MusicFavorites(); err == nil {
		t.Error("expected error for non-array music.favorites")
	}
	if wl, err := s.List("watchlist"); err != nil || len(wl) != 1 {
		t.Fatalf("watchlist = (%+v, %v)", wl, err)
	}
}
