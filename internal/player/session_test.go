package player

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/anime"
)

func testClip(t *testing.T, ffmpeg, dir, name string, seconds float64) string {
	t.Helper()
	path := filepath.Join(dir, name)
	dur := fmt.Sprintf("%.2f", seconds)
	cmd := exec.Command(ffmpeg,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration="+dur+":size=160x90:rate=12",
		"-f", "lavfi", "-i", "sine=frequency=440:duration="+dur,
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", path,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make test clip: %v\n%s", err, out)
	}
	return path
}

func integrationPlayer(t *testing.T) (mpv, ffmpeg string) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping mpv integration test in -short mode")
	}
	var err error
	mpv, err = LookPathTool("mpv")
	if err != nil {
		t.Skip("mpv not installed")
	}
	ffmpeg, err = exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed (needed to make test clips)")
	}
	return mpv, ffmpeg
}

func TestMpvScriptsLoadCleanly(t *testing.T) {
	mpv, ffmpeg := integrationPlayer(t)
	clip := testClip(t, ffmpeg, t.TempDir(), "one.mp4", 1.5)
	cache := t.TempDir()
	sub := EnsureScript(cache, "pick-subs.lua", SubPickerScript)
	skip := EnsureScript(cache, "skip-chapters.lua", ChapterSkipperScript)
	if sub == "" || skip == "" {
		t.Fatal("could not write helper scripts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mpv,
		"--no-config", "--vo=null", "--ao=null", "--frames=3",
		"--msg-level=all=warn",
		"--script="+sub, "--script="+skip, clip,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mpv failed: %v\n%s", err, out)
	}
	text := strings.ToLower(string(out))
	if strings.Contains(text, "lua") || strings.Contains(text, "script") || strings.Contains(text, "error") {
		t.Fatalf("mpv reported a problem loading the scripts:\n%s", out)
	}
}

func TestBingeFailsBeforeStartingMpvWhenResolveFails(t *testing.T) {
	boom := errors.New("episode 12 not available")
	res := Binge(context.Background(), BingeOptions{
		MpvPath: "this-mpv-does-not-exist",
		Start:   0,
		Last:    0,
		Resolve: func(context.Context, int, func(string, float64)) (StreamInfo, error) {
			return StreamInfo{}, boom
		},
	})
	if res.Status != StatusFailed || !errors.Is(res.Err, boom) {
		t.Fatalf("result = %+v", res)
	}
}

func TestBingeFailsOnEmptyURL(t *testing.T) {
	res := Binge(context.Background(), BingeOptions{
		MpvPath: "this-mpv-does-not-exist",
		Resolve: func(context.Context, int, func(string, float64)) (StreamInfo, error) {
			return StreamInfo{Title: "nothing"}, nil
		},
	})
	if res.Status != StatusFailed || res.Err == nil || !strings.Contains(res.Err.Error(), "no URL") {
		t.Fatalf("result = %+v", res)
	}
}

func TestBingeFailsWhenContextCancelledWhileResolving(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := Binge(ctx, BingeOptions{
		MpvPath: "this-mpv-does-not-exist",
		Resolve: func(context.Context, int, func(string, float64)) (StreamInfo, error) {
			return StreamInfo{}, context.Canceled
		},
	})
	if res.Status != StatusQuit {
		t.Fatalf("result = %+v, want quit", res)
	}
}

func TestBingeWithMpvAutoAdvance(t *testing.T) {
	mpv, ffmpeg := integrationPlayer(t)
	dir := t.TempDir()
	clips := []string{
		testClip(t, ffmpeg, dir, "one.mp4", 2.2),
		testClip(t, ffmpeg, dir, "two.mp4", 2.2),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var mu sync.Mutex
	var resolved []int
	var started []StreamInfo
	var says []string
	opts := BingeOptions{
		MpvPath:      mpv,
		Lang:         anime.Sub,
		Start:        0,
		Last:         1,
		CacheDir:     t.TempDir(),
		PollInterval: 40 * time.Millisecond,
		ExtraArgs:    []string{"--no-config", "--vo=null", "--ao=null", "--really-quiet"},
		Resolve: func(_ context.Context, idx int, _ func(string, float64)) (StreamInfo, error) {
			mu.Lock()
			resolved = append(resolved, idx)
			mu.Unlock()
			return StreamInfo{
				URL:      clips[idx],
				Title:    fmt.Sprintf("Clip %d", idx+1),
				Provider: "sun",
			}, nil
		},
		Label:   func(i int) string { return fmt.Sprintf("episode %d", i+1) },
		OnStart: func(s StreamInfo) { started = append(started, s) },
		OnSay:   func(m string) { mu.Lock(); says = append(says, m); mu.Unlock() },
	}
	res := Binge(ctx, opts)
	if res.Status != StatusDone || res.Err != nil {
		t.Fatalf("auto-advance session = %+v (ctx err %v)", res, ctx.Err())
	}
	if res.Index != 1 {
		t.Fatalf("ended at index %d, want 1 (auto-advanced); resolved=%v says=%v", res.Index, resolved, says)
	}
	if !res.Watched {
		t.Errorf("last episode should count as watched; pos=%v", res.Position)
	}
	if len(resolved) != 2 || resolved[0] != 0 || resolved[1] != 1 {
		t.Errorf("resolved = %v, want [0 1]", resolved)
	}
	if len(started) != 1 || started[0].Title != "Clip 1" || started[0].Provider != "sun" {
		t.Errorf("started = %+v", started)
	}
	if !res.HasVolume {
		t.Error("volume was not observed")
	}
}

func TestBingeWithMpvTweaksAndVolume(t *testing.T) {
	mpv, ffmpeg := integrationPlayer(t)
	clip := testClip(t, ffmpeg, t.TempDir(), "one.mp4", 2.2)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	polls := 0
	opts := BingeOptions{
		MpvPath:      mpv,
		Lang:         anime.Sub,
		Start:        0,
		Last:         0,
		CacheDir:     t.TempDir(),
		PollInterval: 40 * time.Millisecond,
		ExtraArgs:    []string{"--no-config", "--vo=null", "--ao=null", "--really-quiet"},
		Resolve: func(context.Context, int, func(string, float64)) (StreamInfo, error) {
			return StreamInfo{URL: clip, Title: "Clip One"}, nil
		},
		afterPoll: func(ipc *mpvIPC) {
			polls++
			if polls != 1 {
				return
			}
			// Change settings the way the viewer would with mpv's keys.
			if _, err := ipc.command([]any{"set_property", "audio-delay", 0.25}); err != nil {
				t.Errorf("set audio-delay: %v", err)
			}
			if _, err := ipc.command([]any{"set_property", "sub-scale", 1.5}); err != nil {
				t.Errorf("set sub-scale: %v", err)
			}
			if _, err := ipc.command([]any{"set_property", "volume", 70}); err != nil {
				t.Errorf("set volume: %v", err)
			}
		},
	}
	res := Binge(ctx, opts)
	if res.Status != StatusDone || res.Index != 0 || !res.Watched {
		t.Fatalf("session = %+v", res)
	}
	if res.Changed["audio-delay"] != 0.25 || res.Changed["sub-scale"] != 1.5 {
		t.Errorf("changed tweaks = %v", res.Changed)
	}
	if !res.HasVolume || res.Volume != 70 {
		t.Errorf("volume = %v (has=%v), want 70", res.Volume, res.HasVolume)
	}
	if res.Position != nil {
		t.Errorf("finished session should not report a resume position: %v", *res.Position)
	}
}

func TestBingeWithMpvQuitMidEpisode(t *testing.T) {
	mpv, ffmpeg := integrationPlayer(t)
	clip := testClip(t, ffmpeg, t.TempDir(), "long.mp4", 4.0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel once playback has had time to start and advance a little.
	time.AfterFunc(1300*time.Millisecond, cancel)

	opts := BingeOptions{
		MpvPath:      mpv,
		Lang:         anime.Sub,
		Start:        0,
		Last:         0,
		DoneWithin:   0.05, // tiny clips would otherwise always count as watched
		CacheDir:     t.TempDir(),
		PollInterval: 40 * time.Millisecond,
		ExtraArgs:    []string{"--no-config", "--vo=null", "--ao=null", "--really-quiet"},
		Resolve: func(context.Context, int, func(string, float64)) (StreamInfo, error) {
			return StreamInfo{URL: clip, Title: "Long Clip"}, nil
		},
	}
	res := Binge(ctx, opts)
	if res.Status != StatusQuit {
		t.Fatalf("status = %s, want quit; result %+v", res.Status, res)
	}
	if res.Watched {
		t.Errorf("mid-episode quit should not count as watched")
	}
	if res.Position == nil {
		t.Fatalf("mid-episode quit should report a position; result %+v", res)
	}
	if *res.Position <= 0.05 || *res.Position >= 3.8 {
		t.Errorf("position = %v, want a small positive offset before the end", *res.Position)
	}
}

// TestBingeWithMpvHeadersAndSubtitle checks that episodes reach mpv with the
// host's Referer and Origin headers and their local subtitle files, that both
// the first file and the auto-advanced episode pass those options correctly
// (command line and IPC loadfile), that mpv selects the external subtitle, and
// that every temporary subtitle file is removed when the session ends.
func TestBingeWithMpvHeadersAndSubtitle(t *testing.T) {
	mpv, ffmpeg := integrationPlayer(t)
	dir := t.TempDir()
	clip := testClip(t, ffmpeg, dir, "clip.mp4", 1.6)
	clipData, err := os.ReadFile(clip)
	if err != nil {
		t.Fatal(err)
	}

	const (
		wantReferer = "https://megaplay.buzz/"
		wantOrigin  = "https://origin.example"
	)
	type hit struct {
		uri, referer, origin string
	}
	var mu sync.Mutex
	var seen []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, hit{r.URL.RequestURI(), r.Header.Get("Referer"), r.Header.Get("Origin")})
		mu.Unlock()
		if r.Header.Get("Referer") != wantReferer || r.Header.Get("Origin") != wantOrigin {
			http.Error(w, "missing stream headers", http.StatusForbidden)
			return
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(clipData))
	}))
	defer srv.Close()

	subPaths := []string{
		filepath.Join(t.TempDir(), "ep1.eng.vtt"),
		filepath.Join(t.TempDir(), "ep2.eng.vtt"),
	}
	for i, p := range subPaths {
		body := fmt.Sprintf("WEBVTT\n\n00:00:00.000 --> 00:00:01.500\nHello Kamui %d\n", i+1)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	subtitleSelected := false
	opts := BingeOptions{
		MpvPath:      mpv,
		Lang:         anime.Sub,
		Start:        0,
		Last:         1,
		CacheDir:     t.TempDir(),
		PollInterval: 40 * time.Millisecond,
		ExtraArgs:    []string{"--no-config", "--vo=null", "--ao=null", "--really-quiet"},
		Resolve: func(_ context.Context, idx int, _ func(string, float64)) (StreamInfo, error) {
			return StreamInfo{
				URL:     fmt.Sprintf("%s/clip.mp4?ep=%d", srv.URL, idx+1),
				Title:   fmt.Sprintf("Header Clip %d", idx+1),
				Referer: wantReferer,
				Origin:  wantOrigin,
				SubFile: subPaths[idx],
			}, nil
		},
		afterPoll: func(ipc *mpvIPC) {
			v, err := ipc.get("track-list")
			if err != nil {
				return
			}
			list, _ := v.([]any)
			for _, raw := range list {
				track, _ := raw.(map[string]any)
				if track["type"] == "sub" && track["external"] == true && track["selected"] == true {
					subtitleSelected = true
				}
			}
		},
	}
	res := Binge(ctx, opts)
	if res.Status != StatusDone || res.Err != nil || !res.Watched || res.Index != 1 {
		t.Fatalf("session = %+v (ctx err %v)", res, ctx.Err())
	}

	mu.Lock()
	hits := append([]hit(nil), seen...)
	mu.Unlock()
	played := map[int]bool{}
	for i, h := range hits {
		if h.referer != wantReferer || h.origin != wantOrigin {
			t.Errorf("request %d (%s) headers = referer %q origin %q, want %q %q", i, h.uri, h.referer, h.origin, wantReferer, wantOrigin)
		}
		for ep := 1; ep <= 2; ep++ {
			if strings.Contains(h.uri, fmt.Sprintf("ep=%d", ep)) {
				played[ep] = true
			}
		}
	}
	for ep := 1; ep <= 2; ep++ {
		if !played[ep] {
			t.Errorf("mpv did not request episode %d (requests: %+v)", ep, hits)
		}
	}
	if !subtitleSelected {
		t.Error("external subtitle was not selected by mpv")
	}
	for _, p := range subPaths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("subtitle file %s still exists after the session: %v", p, err)
		}
	}
}
