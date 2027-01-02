package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func encodeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 60), G: uint8(y * 60), B: 200, A: 255})
		}
	}
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func resetMusicFlags(t *testing.T) {
	t.Helper()
	oldNoArt, oldViz := musicNoArtFlag, musicVizFlag
	musicNoArtFlag = false
	t.Cleanup(func() { musicNoArtFlag, musicVizFlag = oldNoArt, oldViz })
}

func TestParseMusicSearchDecodesThumbnailField(t *testing.T) {
	payload := `{"entries":[{"id":"track1","title":"Money","thumbnail":"https://cdn.example.com/main.webp","thumbnails":[{"url":"https://cdn.example.com/small.jpg","width":120,"height":90}]}]}`
	tracks, err := parseMusicSearch([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 1 || tracks[0].Thumbnail != "https://cdn.example.com/main.webp" || len(tracks[0].Thumbnails) != 1 {
		t.Fatalf("unexpected decoded tracks: %+v", tracks)
	}
}

func TestTrackCoverURLsAndCachePaths(t *testing.T) {
	track := musicTrack{
		ID:        "vid123",
		Thumbnail: "https://cdn.example.com/primary.jpg",
		Thumbnails: []musicThumbnail{
			{URL: "http://insecure.example.com/bad.jpg", Width: 1200, Height: 1200},
			{URL: "https://cdn.example.com/small.jpg", Width: 160, Height: 90},
			{URL: "https://cdn.example.com/primary.jpg", Width: 720, Height: 404},
			{URL: "https://cdn.example.com/large.jpg", Width: 720, Height: 404},
			{URL: "file:///etc/passwd"},
		},
	}
	want := "https://cdn.example.com/primary.jpg,https://cdn.example.com/large.jpg,https://cdn.example.com/small.jpg"
	if got := strings.Join(trackCoverURLs(track), ","); got != want {
		t.Fatalf("trackCoverURLs = %q, want %q", got, want)
	}

	undimmed := trackCoverURLs(musicTrack{Thumbnails: []musicThumbnail{
		{URL: "https://cdn.example.com/first.jpg"},
		{URL: "https://cdn.example.com/second.jpg"},
	}})
	if got := strings.Join(undimmed, ","); got != "https://cdn.example.com/first.jpg,https://cdn.example.com/second.jpg" {
		t.Fatalf("expected original order when dims absent, got %q", got)
	}

	if got := trackCoverURLs(musicTrack{ID: "abc123", URL: "https://www.youtube.com/watch?v=abc123"}); len(got) != 1 || got[0] != "https://i.ytimg.com/vi/abc123/mqdefault.jpg" {
		t.Fatalf("YouTube fallback got %v", got)
	}
	if got := trackCoverURLs(musicTrack{ID: "999", URL: "https://soundcloud.com/artist/track"}); len(got) != 0 {
		t.Fatalf("non-YouTube track should not synthesize ytimg URL, got %v", got)
	}
	if got := trackCoverURLs(musicTrack{ID: "abc123", Thumbnail: "http://example.com/art.jpg"}); len(got) != 0 {
		t.Fatalf("explicit non-HTTPS thumbnail should not fall back to ytimg, got %v", got)
	}

	for _, unsafe := range []string{"../evil", "a/b", "id?x=1", "..", "."} {
		if got := youtubeThumbnailURL(unsafe); got != "" {
			t.Errorf("youtubeThumbnailURL(%q) = %q, want empty", unsafe, got)
		}
	}
	for _, rawID := range []string{"../../etc/passwd", "CON", "aux", strings.Repeat("a", 80)} {
		if base := filepath.Base(musicArtCachePath("/tmp/cache", musicTrack{ID: rawID}, nil)); !strings.HasPrefix(base, "id-") {
			t.Errorf("musicArtCachePath(%q) = %q, want safe hashed key", rawID, base)
		}
	}
	if base := filepath.Base(musicArtCachePath("/tmp/cache", musicTrack{}, []string{"https://cdn.example.com/a.png"})); !strings.HasPrefix(base, "url-") {
		t.Errorf("expected url- prefix when ID missing, got %q", base)
	}
}

func TestRenderTrackArtFallbackCachingAndModes(t *testing.T) {
	pngBytes := encodeTestPNG(t)
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html.jpg":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		case "/redirect-http":
			http.Redirect(w, r, "http://example.com/insecure.jpg", http.StatusFound)
		case "/cover.png":
			hits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	clearTerminalEnv(t)
	resetMusicFlags(t)
	cacheRoot := t.TempDir()
	posterModeFlag = "blocks"
	track := musicTrack{
		ID:        "pinkFloyd01",
		Thumbnail: server.URL + "/missing.jpg",
		Thumbnails: []musicThumbnail{
			{URL: server.URL + "/html.jpg", Width: 1000, Height: 1000},
			{URL: server.URL + "/cover.png", Width: 640, Height: 480},
		},
	}

	var artPath string
	stdout, stderr, err := captureOutput(t, func() error {
		var rErr error
		artPath, rErr = renderTrackArtWith(context.Background(), track, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || stdout != "" || !strings.Contains(stderr, "\x1b[") || !strings.Contains(stderr, "▀") {
		t.Fatalf("initial render failed: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if hits.Load() != 1 || artPath != filepath.Join(cacheRoot, "pinkFloyd01.img") {
		t.Fatalf("hits=%d artPath=%q", hits.Load(), artPath)
	}

	// Second render with the same video ID must hit disk cache with zero HTTP fetches.
	_, stderr2, err := captureOutput(t, func() error {
		_, rErr := renderTrackArtWith(context.Background(), musicTrack{ID: "pinkFloyd01", Thumbnail: server.URL + "/missing.jpg"}, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || !strings.Contains(stderr2, "▀") || hits.Load() != 1 {
		t.Fatalf("cache hit failed: err=%v hits=%d stderr=%q", err, hits.Load(), stderr2)
	}

	// Corrupt cache entries are removed and repaired.
	if err := os.WriteFile(artPath, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr3, err := captureOutput(t, func() error {
		_, rErr := renderTrackArtWith(context.Background(), musicTrack{ID: "pinkFloyd01", Thumbnail: server.URL + "/cover.png"}, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || !strings.Contains(stderr3, "▀") || hits.Load() != 2 {
		t.Fatalf("corrupt repair failed: err=%v hits=%d stderr=%q", err, hits.Load(), stderr3)
	}

	if _, _, err := loadTrackArtWith(context.Background(), musicTrack{ID: "redir01", Thumbnail: server.URL + "/redirect-http"}, t.TempDir(), server.Client()); err == nil || !strings.Contains(err.Error(), "non-HTTPS redirect") {
		t.Fatalf("expected non-HTTPS redirect error, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := loadTrackArtWith(ctx, musicTrack{ID: "ctx01", Thumbnail: server.URL + "/cover.png"}, t.TempDir(), server.Client()); err == nil {
		t.Fatal("expected context error, got nil")
	}

	for _, tc := range []struct {
		name  string
		noArt bool
		mode  string
		noCol bool
	}{
		{"no-art", true, "blocks", false},
		{"non-TTY auto", false, "auto", false},
		{"poster-mode=none", false, "none", false},
		{"NO_COLOR", false, "blocks", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearTerminalEnv(t)
			resetMusicFlags(t)
			hits.Store(0)
			posterModeFlag = tc.mode
			if tc.noCol {
				t.Setenv("NO_COLOR", "1")
			}
			stdout, stderr, err := captureOutput(t, func() error {
				_, rErr := renderTrackArtWith(context.Background(), musicTrack{ID: "quiet01", Thumbnail: server.URL + "/cover.png"}, os.Stderr, tc.noArt, t.TempDir(), server.Client())
				return rErr
			})
			if err != nil || stdout != "" || stderr != "" || hits.Load() != 0 {
				t.Fatalf("expected silent no-op: err=%v stdout=%q stderr=%q hits=%d", err, stdout, stderr, hits.Load())
			}
		})
	}
}

func TestMusicCommandArtFlagsCachingAndNonTTY(t *testing.T) {
	if flag := musicCmd.Flags().Lookup("no-art"); flag == nil || flag.DefValue != "false" {
		t.Fatalf("expected --no-art defaulting to false, got %+v", flag)
	}
	pngBytes := encodeTestPNG(t)
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/floyd.png" {
			hits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	oldClient := defaultMusicArtClient
	defaultMusicArtClient = server.Client()
	t.Cleanup(func() { defaultMusicArtClient = oldClient })

	origPath := os.Getenv("PATH")
	_, cacheRoot := setConfigTestDirs(t)
	toolDir := t.TempDir()
	searchJSON, _ := json.Marshal(map[string]any{
		"entries": []map[string]any{{
			"id":         "pfTime01",
			"title":      "Time",
			"artist":     "Pink Floyd",
			"thumbnail":  server.URL + "/missing.jpg",
			"thumbnails": []map[string]any{{"url": server.URL + "/floyd.png", "width": 500, "height": 500}},
		}},
	})
	searchFile := filepath.Join(toolDir, "search.json")
	streamFile := filepath.Join(toolDir, "stream.json")
	_ = os.WriteFile(searchFile, searchJSON, 0o600)
	_ = os.WriteFile(streamFile, []byte(`{"url":"https://127.0.0.1/audio.webm","title":"Pink Floyd - Time"}`), 0o600)
	writeBin := func(name, unixBody, winBody string) {
		if runtime.GOOS == "windows" {
			_ = os.WriteFile(filepath.Join(toolDir, name+".cmd"), []byte(strings.ReplaceAll(winBody, "\n", "\r\n")), 0o755)
			return
		}
		_ = os.WriteFile(filepath.Join(toolDir, name), []byte("#!/bin/sh\n"+unixBody), 0o755)
	}
	writeBin("yt-dlp",
		fmt.Sprintf("for a in \"$@\"; do [ \"$a\" = \"-J\" ] && cat '%s' && exit 0; done\ncat '%s'\n", streamFile, searchFile),
		fmt.Sprintf("@echo off\nfor %%%%a in (%%*) do if \"%%%%~a\"==\"-J\" (type \"%s\" & exit /b 0)\ntype \"%s\"\n", streamFile, searchFile),
	)
	writeBin("mpv", "exit 0\n", "@echo off\nexit /b 0\n")
	if origPath != "" {
		t.Setenv("PATH", toolDir+string(os.PathListSeparator)+origPath)
	} else {
		t.Setenv("PATH", toolDir)
	}

	runMusic := func(cliArgs ...string) (string, string, error) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.WriteString("1\np\n")
		_ = w.Close()
		oldStdin := os.Stdin
		os.Stdin = r
		defer func() {
			os.Stdin = oldStdin
			_ = r.Close()
			rootCmd.SetArgs(nil)
		}()
		return captureOutput(t, func() error { return execute(append([]string{"music"}, cliArgs...)) })
	}

	clearTerminalEnv(t)
	resetMusicFlags(t)
	if stdout, stderr, err := runMusic("--viz=false", "pink floyd"); err != nil || stdout != "" || strings.Contains(stderr, "▀") || strings.Contains(stderr, "Poster skipped") || hits.Load() != 0 {
		t.Fatalf("non-TTY failed: err=%v stdout=%q stderr=%q hits=%d", err, stdout, stderr, hits.Load())
	}

	clearTerminalEnv(t)
	resetMusicFlags(t)
	if stdout, stderr, err := runMusic("--viz=false", "--poster-mode", "blocks", "pink floyd"); err != nil || stdout != "" || !strings.Contains(stderr, "▀") || hits.Load() != 1 {
		t.Fatalf("first play failed: err=%v stdout=%q stderr=%q hits=%d", err, stdout, stderr, hits.Load())
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "music-art", "pfTime01.img")); err != nil {
		t.Fatalf("expected cached file: %v", err)
	}
	if _, stderr2, err := runMusic("--viz=false", "--poster-mode=blocks", "pink floyd"); err != nil || !strings.Contains(stderr2, "▀") || hits.Load() != 1 {
		t.Fatalf("second play should reuse cache: err=%v hits=%d stderr=%q", err, hits.Load(), stderr2)
	}
	if _, stderr3, err := runMusic("--viz=false", "--no-art", "--poster-mode=blocks", "pink floyd"); err != nil || strings.Contains(stderr3, "▀") || hits.Load() != 1 {
		t.Fatalf("--no-art should stay clean: err=%v hits=%d stderr=%q", err, hits.Load(), stderr3)
	}
}
