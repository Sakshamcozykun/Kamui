package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/library"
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

func setupMusicTest(t *testing.T) string {
	t.Helper()
	configDir, _ := setConfigTestDirs(t)
	oldLookPath, oldSearch, oldRadio, oldPlayQueue, oldOpenStore := musicLookPath, musicSearchTracks, musicGetRadioTracks, musicPlayQueue, musicOpenStore
	oldViz, oldResume, oldJSON := musicVizFlag, musicResumeFlag, musicJSONFlag
	t.Cleanup(func() {
		musicLookPath, musicSearchTracks, musicGetRadioTracks, musicPlayQueue, musicOpenStore = oldLookPath, oldSearch, oldRadio, oldPlayQueue, oldOpenStore
		musicVizFlag, musicResumeFlag, musicJSONFlag = oldViz, oldResume, oldJSON
		resetMusicFlagsForTest()
	})
	musicVizFlag = false
	resetMusicFlagsForTest()
	musicLookPath = func(name string) (string, error) { return "/fake/bin/" + name, nil }
	return configDir
}

func resetMusicFlagsForTest() {
	musicResumeFlag, musicJSONFlag = false, false
	for _, name := range []string{"resume", "json"} {
		if f := musicCmd.Flags().Lookup(name); f != nil {
			_ = f.Value.Set("false")
			f.Changed = false
		}
	}
}

func runMusicArgs(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	resetMusicFlagsForTest()
	return captureOutput(t, func() error { return execute(args) })
}

func withMusicStdin(t *testing.T, input string, fn func() error) error {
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

func TestMusicRadioPersistsQueueAndResumesAtPosition(t *testing.T) {
	setupMusicTest(t)
	musicSearchTracks = func(_ context.Context, _, _ string) ([]musicTrack, error) {
		return []musicTrack{{ID: "seed1", Title: "Seed", Artist: "Band", Duration: 200}}, nil
	}
	musicGetRadioTracks = func(_ context.Context, _ string, _ musicTrack) ([]musicTrack, error) {
		return []musicTrack{
			{ID: "seed1", Title: "Seed", URL: "https://www.youtube.com/watch?v=seed1", Artist: "Band"},
			{ID: "next2", Title: "Two", URL: "https://www.youtube.com/watch?v=next2", Artist: "Band"},
			{ID: "next3", Title: "Three", URL: "https://www.youtube.com/watch?v=next3", Artist: "Band"},
		}, nil
	}

	var starts []int
	run := 0
	musicPlayQueue = func(_ context.Context, _, _ string, tracks []musicTrack, startPos int, _ string, _ *player.Console, _ bool, _ *coverState, onPos func(int), onComplete func()) error {
		starts = append(starts, startPos)
		switch run {
		case 0:
			onPos(1)
		case 1:
			onPos(2)
		case 2:
			onComplete()
		}
		run++
		return nil
	}

	if _, _, err := captureOutput(t, func() error {
		resetMusicFlagsForTest()
		return withMusicStdin(t, "1\nr\n", func() error { return execute([]string{"music", "seed"}) })
	}); err != nil {
		t.Fatalf("start radio: %v", err)
	}

	store, _ := library.New()
	if q, ok, err := store.MusicQueue(); err != nil || !ok || q.Position != 1 || len(q.Tracks) != 3 {
		t.Fatalf("after quit 1: (%+v, %v, %v)", q, ok, err)
	}
	if _, stderr, err := runMusicArgs(t, "music", "--resume"); err != nil || !strings.Contains(stderr, "Resuming radio at track 2/3") {
		t.Fatalf("resume 1: err=%v stderr=%q", err, stderr)
	}
	if q, ok, err := store.MusicQueue(); err != nil || !ok || q.Position != 2 {
		t.Fatalf("after quit 2: (%+v, %v, %v)", q, ok, err)
	}
	if _, _, err := runMusicArgs(t, "music", "--resume"); err != nil {
		t.Fatalf("resume 2: %v", err)
	}
	if q, ok, err := store.MusicQueue(); err != nil || !ok || q.Position != 0 {
		t.Fatalf("after complete: (%+v, %v, %v)", q, ok, err)
	}
	if !reflect.DeepEqual(starts, []int{0, 1, 2}) {
		t.Fatalf("starts = %v, want [0 1 2]", starts)
	}
}

func TestMusicResumeJSON(t *testing.T) {
	setupMusicTest(t)

	// Empty queue prints empty tracks array and keeps stderr clean.
	stdout, stderr, err := runMusicArgs(t, "music", "--resume", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("empty --resume --json = (%q, %q, %v)", stdout, stderr, err)
	}
	var emptyDoc struct {
		Position int   `json:"position"`
		Tracks   []any `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(stdout), &emptyDoc); err != nil || emptyDoc.Position != 0 || emptyDoc.Tracks == nil || len(emptyDoc.Tracks) != 0 {
		t.Fatalf("empty JSON = %q, err=%v", stdout, err)
	}

	store, _ := library.New()
	if err := store.SaveMusicQueue(library.MusicQueue{
		Tracks:   []library.MusicTrack{{ID: "q1", Title: "Alpha", Artist: "Band", Duration: 185}},
		Position: 0,
		Updated:  time.Date(2027, 1, 2, 12, 30, 45, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err = runMusicArgs(t, "music", "--resume", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("populated --resume --json = (%q, %q, %v)", stdout, stderr, err)
	}
	var got struct {
		Position int                  `json:"position"`
		Tracks   []library.MusicTrack `json:"tracks"`
		Updated  string               `json:"updated"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if got.Position != 0 || got.Updated != "2027-01-02T12:30:45Z" || len(got.Tracks) != 1 || got.Tracks[0].ID != "q1" {
		t.Fatalf("got = %+v", got)
	}
}

func TestMusicResumeErrors(t *testing.T) {
	configDir := setupMusicTest(t)

	for _, args := range [][]string{
		{"music"},
		{"music", "--resume"},
		{"music", "--resume", "pink", "floyd"},
		{"music", "--json"},
	} {
		if _, _, err := runMusicArgs(t, args...); err == nil {
			t.Errorf("expected error for %v", args)
		}
	}

	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	libPath := filepath.Join(configDir, "library.json")
	if err := os.WriteFile(libPath, []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"music", "--resume"}, {"music", "--resume", "--json"}} {
		if stdout, _, err := runMusicArgs(t, args...); err == nil || stdout != "" {
			t.Errorf("%v on corrupt file = (%q, %v)", args, stdout, err)
		}
	}
	if raw, _ := os.ReadFile(libPath); string(raw) != "{corrupt" {
		t.Fatalf("corrupt library.json modified: %q", string(raw))
	}
}

const (
	fakeMusicToolEnv    = "KAMUI_TEST_MUSIC_TOOL"
	fakeMusicArgsLogEnv = "KAMUI_TEST_MUSIC_ARGS_LOG"
)

func init() {
	switch os.Getenv(fakeMusicToolEnv) {
	case "mpv":
		if p := os.Getenv(fakeMusicArgsLogEnv); p != "" {
			if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); err == nil {
				_, _ = fmt.Fprintln(f, strings.Join(os.Args[1:], "|"))
				_ = f.Close()
			}
		}
		os.Exit(0)
	case "yt-dlp":
		isMPV, isStream := false, false
		for _, a := range os.Args[1:] {
			if a == "--no-video" {
				isMPV = true
			}
			if a == "-o" {
				isStream = true
			}
		}
		if isMPV {
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}
		if p := os.Getenv(fakeMusicArgsLogEnv); p != "" {
			if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); err == nil {
				_, _ = fmt.Fprintln(f, strings.Join(os.Args[1:], "|"))
				_ = f.Close()
			}
		}
		if isStream {
			fmt.Print("fake-audio")
		}
		os.Exit(0)
	}
}

func TestPlayRadioQueueStartPosAndPipedFallback(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tracks := []musicTrack{
		{ID: "t0", Title: "Track 0", URL: "https://www.youtube.com/watch?v=t0", Artist: "A"},
		{ID: "t1", Title: "Track 1", URL: "https://www.youtube.com/watch?v=t1", Artist: "B"},
		{ID: "t2", Title: "Track 2", URL: "https://www.youtube.com/watch?v=t2", Artist: "C"},
	}

	logPath := filepath.Join(t.TempDir(), "mpv.log")
	t.Setenv(fakeMusicToolEnv, "mpv")
	t.Setenv(fakeMusicArgsLogEnv, logPath)
	completed := false
	if err := playRadioQueue(context.Background(), self, filepath.Join(t.TempDir(), "no-yt-dlp"), tracks, 1, "B - Track 1", nil, false, nil, nil, func() { completed = true }); err != nil {
		t.Fatalf("playRadioQueue: %v", err)
	}
	if !completed {
		t.Error("expected onComplete after direct playback")
	}
	if logged, _ := os.ReadFile(logPath); !strings.Contains(string(logged), "--playlist-start=1") {
		t.Errorf("expected --playlist-start=1 in %q", string(logged))
	}

	pipedLog := filepath.Join(t.TempDir(), "piped.log")
	t.Setenv(fakeMusicToolEnv, "yt-dlp")
	t.Setenv(fakeMusicArgsLogEnv, pipedLog)
	var positions []int
	outcome, err := playRadioPipedFrom(context.Background(), self, self, tracks, 1, nil, false, nil, func(pos int) { positions = append(positions, pos) })
	if err != nil || outcome != player.AudioEnded || !reflect.DeepEqual(positions, []int{1, 2}) {
		t.Fatalf("playRadioPipedFrom = (%v, %v, %v), want (AudioEnded, nil, [1 2])", outcome, err, positions)
	}
	if logged, _ := os.ReadFile(pipedLog); strings.Contains(string(logged), "watch?v=t0") || !strings.Contains(string(logged), "watch?v=t1") {
		t.Errorf("unexpected piped log:\n%s", string(logged))
	}
}
