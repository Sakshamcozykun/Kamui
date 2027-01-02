package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/player"
)

func TestTrackLabel(t *testing.T) {
	tests := []struct {
		name  string
		track musicTrack
		want  string
	}{
		{"artist and title", musicTrack{Title: "Time", Artist: "Pink Floyd"}, "Pink Floyd - Time"},
		{"title names the artist", musicTrack{Title: "PINK FLOYD - Time (Live)", Artist: "Pink Floyd"}, "PINK FLOYD - Time (Live)"},
		{"uploaded by somebody else", musicTrack{Title: "Pink Floyd - Time", Artist: "Music Archive"}, "Pink Floyd - Time"},
		{"uploader as artist", musicTrack{Title: "Time", Uploader: "Pink Floyd - Topic"}, "Pink Floyd - Time"},
		{"channel as artist", musicTrack{Title: "Time", Channel: "Pink Floyd"}, "Pink Floyd - Time"},
		{"title only", musicTrack{Title: " Time "}, "Time"},
		{"nothing known", musicTrack{ID: "abc"}, "Kamui Radio"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trackLabel(tc.track); got != tc.want {
				t.Fatalf("trackLabel = %q, want %q", got, tc.want)
			}
		})
	}
}

func loadMusicSearch(t *testing.T) []musicTrack {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "music_search.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracks, err := parseMusicSearch(data)
	if err != nil {
		t.Fatal(err)
	}
	return tracks
}

func TestParseMusicSearch(t *testing.T) {
	tracks := loadMusicSearch(t)
	want := []struct {
		duration, views float64
		thumbnails      int
		artist          string
	}{
		{213, 1500000, 2, "Example Band"},
		{3725, 98765, 1, "Mix Channel"},
		{0, 0, 0, "Example Band - Topic"},
		{0, 0, 0, ""},
		{0, 0, 0, "Demo Tapes"},
	}
	if len(tracks) != len(want) {
		t.Fatalf("got %d tracks, want %d", len(tracks), len(want))
	}
	for i, w := range want {
		got := tracks[i]
		if got.Duration != w.duration || got.ViewCount != w.views || len(got.Thumbnails) != w.thumbnails || got.Artist != w.artist {
			t.Errorf("track %d = %+v, want %+v", i+1, got, w)
		}
	}
	thumb := musicThumbnail{URL: "https://i.ytimg.com/vi/trackAAAAA1/hq720.jpg", Width: 720, Height: 404}
	if got := tracks[0].Thumbnails[1]; got != thumb {
		t.Errorf("thumbnail = %+v, want %+v", got, thumb)
	}
}

func TestPrintTrackTable(t *testing.T) {
	var out bytes.Buffer
	printTrackTable(&out, loadMusicSearch(t))

	const want = "" +
		"#  DURATION  TITLE                     CHANNEL\n" +
		"1  3:33      Night Drive               Example Band\n" +
		"2  1:02:05   Night Drive (1 Hour Mix)  Mix Channel\n" +
		"3  —         Night Drive (Live)        Example Band\n" +
		"4  —         Night Drive (Cover)       —\n" +
		"5  —         Night Drive (Demo)        Demo Tapes\n"
	if got := out.String(); got != want {
		t.Errorf("table =\n%s\nwant\n%s", got, want)
	}
}

func TestTrackDuration(t *testing.T) {
	for seconds, want := range map[float64]string{
		-1:     "—",
		0:      "—",
		0.5:    "—",
		1:      "0:01",
		213:    "3:33",
		3599.9: "59:59",
		3600:   "1:00:00",
	} {
		if got := trackDuration(seconds); got != want {
			t.Errorf("trackDuration(%v) = %q, want %q", seconds, got, want)
		}
	}
}

func setupMusicFavTest(t *testing.T) string {
	t.Helper()
	configDir, _ := setConfigTestDirs(t)
	oldLook, oldSearch, oldResolve, oldSingle, oldPlaylist, oldStore := musicLookPath, musicSearchTracks, musicResolveTrack, musicPlaySingle, musicPlayPlaylist, musicOpenStore
	oldViz, oldJSON, oldAll := musicVizFlag, musicFavJSONFlag, musicFavAllFlag
	t.Cleanup(func() {
		musicLookPath, musicSearchTracks, musicResolveTrack, musicPlaySingle, musicPlayPlaylist, musicOpenStore = oldLook, oldSearch, oldResolve, oldSingle, oldPlaylist, oldStore
		musicVizFlag, musicFavJSONFlag, musicFavAllFlag = oldViz, oldJSON, oldAll
		resetFavFlags()
	})
	musicVizFlag = false
	resetFavFlags()
	musicLookPath = func(name string) (string, error) { return "/fake/bin/" + name, nil }
	return configDir
}

func resetFavFlags() {
	musicFavJSONFlag, musicFavAllFlag = false, false
	if f := musicFavoritesListCmd.Flags().Lookup("json"); f != nil {
		_ = f.Value.Set("false")
		f.Changed = false
	}
	if f := musicFavoritesPlayCmd.Flags().Lookup("all"); f != nil {
		_ = f.Value.Set("false")
		f.Changed = false
	}
}

func runFavCmd(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	resetFavFlags()
	return captureOutput(t, func() error { return execute(args) })
}

func withFavStdin(t *testing.T, input string, fn func() error) error {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(input); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old; _ = f.Close() }()
	return fn()
}

func TestMusicFavoritesAddListPlay(t *testing.T) {
	configDir := setupMusicFavTest(t)

	// Empty list --json prints [] with clean stderr; empty play fails.
	if stdout, stderr, err := runFavCmd(t, "music", "favorites", "list", "--json"); err != nil || stdout != "[]\n" || stderr != "" {
		t.Fatalf("empty list --json = (%q, %q, %v)", stdout, stderr, err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play"); err == nil {
		t.Fatal("expected error playing empty favorites")
	}

	// Add via search (with UK alias) + duplicate check.
	musicSearchTracks = func(_ context.Context, _, _ string) ([]musicTrack, error) {
		return []musicTrack{
			{ID: "fav1", Title: "Time", Artist: "Pink Floyd", Duration: 413},
			{ID: "fav2", Title: "Time (Live)", Artist: "Pink Floyd", Duration: 450},
		}, nil
	}
	_, stderr, err := captureOutput(t, func() error {
		resetFavFlags()
		return withFavStdin(t, "1\n2\n", func() error { return execute([]string{"music", "favourites", "add", "time"}) })
	})
	if err != nil || !strings.Contains(stderr, "Added to favorites: Pink Floyd - Time") {
		t.Fatalf("add search = (%q, %v)", stderr, err)
	}
	// Second add of index 1 reports duplicate without adding again.
	_, stderr, err = captureOutput(t, func() error {
		resetFavFlags()
		return withFavStdin(t, "1\n", func() error { return execute([]string{"music", "favorites", "add", "time"}) })
	})
	if err != nil || !strings.Contains(stderr, "Already in favorites") {
		t.Fatalf("duplicate add = (%q, %v)", stderr, err)
	}

	// Add via URL (YouTube and non-YouTube).
	musicResolveTrack = func(_ context.Context, _, rawURL string) (musicTrack, error) {
		if strings.Contains(rawURL, "soundcloud.com") {
			return musicTrack{Title: "Cloud Song", URL: rawURL, Artist: "Indie", Duration: 150}, nil
		}
		return musicTrack{ID: "url999", Title: "Echoes", URL: rawURL, Artist: "Pink Floyd", Duration: 1410}, nil
	}
	if _, stderr, err := runFavCmd(t, "music", "favorites", "add", "https://youtu.be/url999"); err != nil || !strings.Contains(stderr, "Added to favorites: Pink Floyd - Echoes") {
		t.Fatalf("add URL = (%q, %v)", stderr, err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "add", "https://soundcloud.com/indie/cloud"); err != nil {
		t.Fatalf("add non-YouTube URL: %v", err)
	}
	// Add Time (Live) so fav3 has ID "fav2" to verify index "2" doesn't substring-match URL IDs.
	_, _, _ = captureOutput(t, func() error {
		resetFavFlags()
		return withFavStdin(t, "2\n", func() error { return execute([]string{"music", "favorites", "add", "time"}) })
	})

	// List --json and plain list.
	stdout, stderr, err := runFavCmd(t, "music", "favorites", "list", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("list --json = (%q, %q, %v)", stdout, stderr, err)
	}
	var favJSON []struct {
		ID, Title, URL, Added string
	}
	if err := json.Unmarshal([]byte(stdout), &favJSON); err != nil || len(favJSON) != 4 {
		t.Fatalf("list --json decode = (%+v, %v)\n%s", favJSON, err, stdout)
	}
	if _, err := time.Parse(time.RFC3339, favJSON[0].Added); err != nil || strings.Contains(favJSON[0].Added, ".") {
		t.Errorf("Added timestamp %q must be RFC3339 without subseconds", favJSON[0].Added)
	}
	if plain, _, err := runFavCmd(t, "music", "favorites", "list"); err != nil || !strings.Contains(plain, "Echoes") {
		t.Fatalf("plain list = (%q, %v)", plain, err)
	}

	// Play tests: exact title, ambiguous error, index, interactive 'a', --all.
	var singles []string
	musicPlaySingle = func(_ context.Context, _, _, playURL, title, _ string, _ *player.Console, _ bool, _ *coverState) error {
		singles = append(singles, title+"|"+playURL)
		return nil
	}
	var queued [][]string
	musicPlayPlaylist = func(_ context.Context, _, _ string, tracks []musicTrack, _ string, _ *player.Console, _ bool, _ *coverState) error {
		var ids []string
		for _, tr := range tracks {
			ids = append(ids, tr.ID)
		}
		queued = append(queued, ids)
		return nil
	}

	if _, _, err := runFavCmd(t, "music", "favorites", "play", "Time"); err != nil {
		t.Fatalf("play exact: %v", err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "tim"); err == nil {
		t.Fatal("expected ambiguous error for 'tim'")
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "2"); err != nil {
		t.Fatalf("play index 2: %v", err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "Cloud Song"); err != nil {
		t.Fatalf("play SoundCloud: %v", err)
	}
	if _, _, err := captureOutput(t, func() error {
		resetFavFlags()
		return withFavStdin(t, "a\n", func() error { return execute([]string{"music", "favorites", "play"}) })
	}); err != nil {
		t.Fatalf("interactive play all: %v", err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "--all"); err != nil {
		t.Fatalf("play --all: %v", err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "--all", "echoes"); err == nil {
		t.Fatal("expected error combining --all with query")
	}

	wantSingles := []string{
		"Pink Floyd - Time|https://www.youtube.com/watch?v=fav1",
		"Pink Floyd - Echoes|https://www.youtube.com/watch?v=url999",
		"Indie - Cloud Song|https://soundcloud.com/indie/cloud",
	}
	if !reflect.DeepEqual(singles, wantSingles) {
		t.Errorf("singles = %v, want %v", singles, wantSingles)
	}
	wantIDs := []string{"fav1", "url999", "", "fav2"}
	if len(queued) != 2 || !reflect.DeepEqual(queued[0], wantIDs) || !reflect.DeepEqual(queued[1], wantIDs) {
		t.Errorf("queued = %v, want 2x %v", queued, wantIDs)
	}

	// Unplayable hand-edited entry & corrupt library.json fail safely without modifying file.
	libPath := filepath.Join(configDir, "library.json")
	_ = os.WriteFile(libPath, []byte(`{"music.favorites":[{"title":"No URL"}]}`), 0600)
	if _, _, err := runFavCmd(t, "music", "favorites", "play", "1"); err == nil {
		t.Fatal("expected error for favorite without URL/ID")
	}
	_ = os.WriteFile(libPath, []byte("{corrupt"), 0600)
	if stdout, _, err := runFavCmd(t, "music", "favorites", "list", "--json"); err == nil || stdout != "" {
		t.Errorf("corrupt list --json = (%q, %v)", stdout, err)
	}
	if _, _, err := runFavCmd(t, "music", "favorites", "add", "time"); err == nil {
		t.Error("corrupt add succeeded")
	}
	if raw, _ := os.ReadFile(libPath); string(raw) != "{corrupt" {
		t.Fatalf("corrupt file modified: %q", string(raw))
	}
}

func TestParseTrackMetadataPrefersWebpageURL(t *testing.T) {
	payload := `{"id":"vid1","title":"Money","webpage_url":"https://www.youtube.com/watch?v=vid1","url":"https://rr1.googlevideo.com/exp","uploader":"Pink Floyd - Topic","duration":382}`
	track, err := parseTrackMetadata([]byte(payload), "https://youtu.be/vid1")
	if err != nil || track.ID != "vid1" || track.URL != "https://www.youtube.com/watch?v=vid1" || track.Artist != "Pink Floyd - Topic" {
		t.Fatalf("track = (%+v, %v)", track, err)
	}
}
