package library

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestWatchlistHistoryAndQueueCoexist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AppData", filepath.Join(home, "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	// Counts must not create directories when library.json does not exist.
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
	for _, fn := range []func() error{
		func() error { return s.Add("watchlist", "Dune") },
		func() error { return s.Add("history", "Heat") },
		func() error {
			return s.SaveMusicQueue(MusicQueue{
				Tracks: []MusicTrack{{ID: "t1", Title: "One"}, {ID: "t2", Title: "Two"}}, Position: 1,
			})
		},
		func() error { return s.Add("watchlist", "Arrival") },
		func() error { return s.Remove("watchlist", "dune") },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}

	q, ok, err := s.MusicQueue()
	if err != nil || !ok || q.Position != 1 || len(q.Tracks) != 2 {
		t.Fatalf("MusicQueue = (%+v, %v, %v)", q, ok, err)
	}
	if wl, hist, err := Counts(); err != nil || wl != 1 || hist != 1 {
		t.Fatalf("Counts() = (%d, %d, %v), want (1, 1, nil)", wl, hist, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(cfgDir, "kamui", "library.json")); err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("library.json stat = (%v, %v), want mode 0600", info, err)
		}
	}
}

func TestMusicQueueRoundTripAndEdgeCases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "library.json")
	s := Open(path)

	if q, ok, err := s.MusicQueue(); err != nil || ok || len(q.Tracks) != 0 {
		t.Fatalf("missing file = (%+v, %v, %v)", q, ok, err)
	}

	updated := time.Date(2027, 1, 2, 10, 20, 30, 500_000_000, time.UTC)
	if err := s.SaveMusicQueue(MusicQueue{
		Tracks: []MusicTrack{
			{ID: "aaa111", Title: "One", Artist: "A", Duration: 180},
			{Title: "Unplayable"},
			{ID: "bbb222", Title: "Two", URL: "https://www.youtube.com/watch?v=bbb222"},
		},
		Position: 2,
		Updated:  updated,
	}); err != nil {
		t.Fatal(err)
	}

	got, ok, err := Open(path).MusicQueue()
	if err != nil || !ok || got.Position != 1 || len(got.Tracks) != 2 {
		t.Fatalf("reopened = (%+v, %v, %v)", got, ok, err)
	}
	if got.Tracks[0].URL != "https://www.youtube.com/watch?v=aaa111" || !got.Updated.Equal(updated.Truncate(time.Second)) {
		t.Errorf("normalized = %+v", got)
	}

	for _, pos := range []int{-1, 99} {
		if err := s.SetMusicQueuePosition(pos); err != nil {
			t.Fatal(err)
		}
		if got, _, err := Open(path).MusicQueue(); err != nil || got.Position != 0 {
			t.Fatalf("SetMusicQueuePosition(%d) -> (%d, %v)", pos, got.Position, err)
		}
	}

	if err := s.SaveMusicQueue(MusicQueue{}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Open(path).MusicQueue(); err != nil || ok {
		t.Fatalf("cleared queue still present: ok=%v err=%v", ok, err)
	}
}

func TestMusicQueueCorruptFiles(t *testing.T) {
	for _, body := range []string{"{not json", "", "[]", "null"} {
		path := filepath.Join(t.TempDir(), "library.json")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		s := Open(path)
		if _, _, err := s.MusicQueue(); err == nil {
			t.Errorf("MusicQueue(%q) succeeded", body)
		}
		if err := s.SaveMusicQueue(MusicQueue{Tracks: []MusicTrack{{ID: "x", Title: "X"}}}); err == nil {
			t.Errorf("SaveMusicQueue(%q) overwrote corrupt file", body)
		}
		if err := s.SetMusicQueuePosition(0); err == nil {
			t.Errorf("SetMusicQueuePosition(%q) succeeded", body)
		}
		if after, _ := os.ReadFile(path); string(after) != body {
			t.Fatalf("corrupt file modified: %q", string(after))
		}
	}

	path := filepath.Join(t.TempDir(), "library.json")
	if err := os.WriteFile(path, []byte(`{"watchlist":[{"title":"Dune"}],"music.queue":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Open(path)
	if _, _, err := s.MusicQueue(); err == nil {
		t.Error("expected error for non-object music.queue")
	}
	if wl, err := s.List("watchlist"); err != nil || len(wl) != 1 {
		t.Fatalf("watchlist = (%+v, %v)", wl, err)
	}
}
