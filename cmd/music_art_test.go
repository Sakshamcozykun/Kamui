package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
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

func encodeTestJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 220, G: uint8(x * 50), B: 40, A: 255})
		}
	}
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func resetMusicFlags(t *testing.T) {
	t.Helper()
	oldNoArt := musicNoArtFlag
	oldViz := musicVizFlag
	musicNoArtFlag = false
	t.Cleanup(func() {
		musicNoArtFlag = oldNoArt
		musicVizFlag = oldViz
	})
}

func TestParseMusicSearchDecodesThumbnailField(t *testing.T) {
	payload := `{
		"entries": [
			{
				"id": "trackWithThumb",
				"title": "Money",
				"artist": "Pink Floyd",
				"thumbnail": "https://cdn.example.com/main.webp",
				"thumbnails": [
					{"url": "https://cdn.example.com/small.jpg", "width": 120, "height": 90},
					{"url": "https://cdn.example.com/large.jpg", "width": 640, "height": 480}
				]
			}
		]
	}`
	tracks, err := parseMusicSearch([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 1 {
		t.Fatalf("got %d tracks, want 1", len(tracks))
	}
	if tracks[0].Thumbnail != "https://cdn.example.com/main.webp" {
		t.Fatalf("Thumbnail = %q, want main.webp", tracks[0].Thumbnail)
	}
	if len(tracks[0].Thumbnails) != 2 {
		t.Fatalf("got %d thumbnails, want 2", len(tracks[0].Thumbnails))
	}
}

func TestTrackCoverURLsPriorityAndSecurity(t *testing.T) {
	t.Run("prefers primary thumbnail then largest HTTPS thumbnails deduplicated", func(t *testing.T) {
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
		got := trackCoverURLs(track)
		want := []string{
			"https://cdn.example.com/primary.jpg",
			"https://cdn.example.com/large.jpg",
			"https://cdn.example.com/small.jpg",
		}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("preserves slice order when thumbnail dimensions are missing", func(t *testing.T) {
		track := musicTrack{
			Thumbnails: []musicThumbnail{
				{URL: "https://cdn.example.com/first.jpg"},
				{URL: "https://cdn.example.com/second.jpg"},
			},
		}
		got := trackCoverURLs(track)
		if len(got) != 2 || got[0] != "https://cdn.example.com/first.jpg" || got[1] != "https://cdn.example.com/second.jpg" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("synthesizes YouTube fallback only when metadata has no thumbnails", func(t *testing.T) {
		ytTrack := musicTrack{ID: "abc123", URL: "https://www.youtube.com/watch?v=abc123"}
		if got := trackCoverURLs(ytTrack); len(got) != 1 || got[0] != "https://i.ytimg.com/vi/abc123/mqdefault.jpg" {
			t.Fatalf("YouTube empty metadata got %v", got)
		}

		nonYT := musicTrack{ID: "999", URL: "https://soundcloud.com/artist/track"}
		if got := trackCoverURLs(nonYT); len(got) != 0 {
			t.Fatalf("non-YouTube track should not synthesize ytimg URL, got %v", got)
		}

		insecureExplicit := musicTrack{ID: "abc123", Thumbnail: "http://example.com/art.jpg"}
		if got := trackCoverURLs(insecureExplicit); len(got) != 0 {
			t.Fatalf("explicit insecure thumbnail should not fall back to ytimg, got %v", got)
		}
	})

	t.Run("sanitizes unsafe video IDs in thumbnail fallback and cache keys", func(t *testing.T) {
		for _, unsafe := range []string{"../evil", "a/b", "id?x=1", "..", "."} {
			if got := youtubeThumbnailURL(unsafe); got != "" {
				t.Errorf("youtubeThumbnailURL(%q) = %q, want empty", unsafe, got)
			}
		}
		for _, rawID := range []string{"../../etc/passwd", "CON", "aux", strings.Repeat("a", 80), "foo/bar"} {
			key := sanitizeArtCacheKey(rawID)
			if !strings.HasPrefix(key, "id-") || strings.ContainsAny(key, `./\:`) {
				t.Errorf("sanitizeArtCacheKey(%q) = %q, want safe hashed key", rawID, key)
			}
		}
		if got := sanitizeArtCacheKey("dQw4w9WgXcQ"); got != "dQw4w9WgXcQ" {
			t.Errorf("clean video ID changed: %q", got)
		}
		urlKey := trackArtCacheKey(musicTrack{Thumbnail: "https://cdn.example.com/art.png"}, []string{"https://cdn.example.com/art.png"})
		if !strings.HasPrefix(urlKey, "url-") {
			t.Errorf("trackArtCacheKey without ID = %q, want url- prefix", urlKey)
		}
	})
}

func TestRenderTrackArtFallbackCachingAndModes(t *testing.T) {
	pngBytes := encodeTestPNG(t)
	jpgBytes := encodeTestJPEG(t)

	var pngHits, jpgHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing.jpg":
			w.WriteHeader(http.StatusNotFound)
		case "/html.jpg":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		case "/redirect-http":
			http.Redirect(w, r, "http://example.com/insecure.jpg", http.StatusFound)
		case "/cover.png":
			pngHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/cover.jpg":
			jpgHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpgBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	t.Run("downloads fallback HTTPS thumbnail, caches by video ID, and avoids duplicate downloads", func(t *testing.T) {
		clearTerminalEnv(t)
		resetMusicFlags(t)
		pngHits.Store(0)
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

		stdout, stderr, err := captureOutput(t, func() error {
			return renderTrackArtWith(context.Background(), track, os.Stderr, false, cacheRoot, server.Client())
		})
		if err != nil {
			t.Fatal(err)
		}
		if stdout != "" {
			t.Errorf("stdout should stay empty, got %q", stdout)
		}
		if !strings.Contains(stderr, "\x1b[") || !strings.Contains(stderr, "▀") {
			t.Errorf("stderr should contain rendered half-block art, got %q", stderr)
		}
		if pngHits.Load() != 1 {
			t.Fatalf("expected 1 image download, got %d", pngHits.Load())
		}
		cachedPath := filepath.Join(cacheRoot, "pinkFloyd01.png")
		if _, err := os.Stat(cachedPath); err != nil {
			t.Fatalf("expected cached artwork at %s: %v", cachedPath, err)
		}

		// Second call with the same video ID must serve from disk without any
		// HTTP requests, even if the track points to another URL now.
		sameIDTrack := musicTrack{ID: "pinkFloyd01", Thumbnail: server.URL + "/missing.jpg"}
		_, stderr2, err := captureOutput(t, func() error {
			return renderTrackArtWith(context.Background(), sameIDTrack, os.Stderr, false, cacheRoot, server.Client())
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr2, "▀") {
			t.Errorf("cached render missing art output: %q", stderr2)
		}
		if pngHits.Load() != 1 {
			t.Fatalf("cached cover was downloaded twice: hits=%d", pngHits.Load())
		}
	})

	t.Run("repairs corrupt cached file by re-downloading", func(t *testing.T) {
		clearTerminalEnv(t)
		resetMusicFlags(t)
		jpgHits.Store(0)
		cacheRoot := t.TempDir()
		posterModeFlag = "blocks"

		corruptPath := filepath.Join(cacheRoot, "corrupt01.jpg")
		if err := os.WriteFile(corruptPath, []byte("not-a-valid-jpeg"), 0o600); err != nil {
			t.Fatal(err)
		}

		track := musicTrack{ID: "corrupt01", Thumbnail: server.URL + "/cover.jpg"}
		_, stderr, err := captureOutput(t, func() error {
			return renderTrackArtWith(context.Background(), track, os.Stderr, false, cacheRoot, server.Client())
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, "▀") {
			t.Errorf("expected repaired art output, got %q", stderr)
		}
		if jpgHits.Load() != 1 {
			t.Fatalf("expected 1 fresh download to repair cache, got %d", jpgHits.Load())
		}
	})

	t.Run("blocks non-HTTPS redirects", func(t *testing.T) {
		_, err := loadTrackArtWith(context.Background(), musicTrack{
			ID:        "redir01",
			Thumbnail: server.URL + "/redirect-http",
		}, t.TempDir(), server.Client())
		if err == nil || !strings.Contains(err.Error(), "non-HTTPS redirect") {
			t.Fatalf("expected non-HTTPS redirect rejection, got %v", err)
		}
	})

	t.Run("respects cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := loadTrackArtWith(ctx, musicTrack{
			ID:        "ctx01",
			Thumbnail: server.URL + "/cover.png",
		}, t.TempDir(), server.Client())
		if err == nil {
			t.Fatal("expected context error, got nil")
		}
	})

	t.Run("no-art, non-TTY auto, NO_COLOR, and poster-mode=none stay silent with zero downloads", func(t *testing.T) {
		cases := []struct {
			name  string
			noArt bool
			mode  string
			noCol bool
		}{
			{name: "no-art flag even with blocks mode", noArt: true, mode: "blocks"},
			{name: "non-TTY stderr in auto mode skips silently", noArt: false, mode: "auto"},
			{name: "poster-mode=none skips silently", noArt: false, mode: "none"},
			{name: "NO_COLOR skips even with blocks mode", noArt: false, mode: "blocks", noCol: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				clearTerminalEnv(t)
				resetMusicFlags(t)
				pngHits.Store(0)
				cacheRoot := t.TempDir()
				posterModeFlag = tc.mode
				if tc.noCol {
					t.Setenv("NO_COLOR", "1")
				}

				track := musicTrack{ID: "quiet01", Thumbnail: server.URL + "/cover.png"}
				stdout, stderr, err := captureOutput(t, func() error {
					return renderTrackArtWith(context.Background(), track, os.Stderr, tc.noArt, cacheRoot, server.Client())
				})
				if err != nil {
					t.Fatal(err)
				}
				if stdout != "" || stderr != "" {
					t.Errorf("expected completely clean streams, got stdout=%q stderr=%q", stdout, stderr)
				}
				if pngHits.Load() != 0 {
					t.Errorf("expected 0 downloads, got %d", pngHits.Load())
				}
			})
		}
	})
}

func TestVisualizerSharesDiskCacheNoArtAndPosterMode(t *testing.T) {
	pngBytes := encodeTestPNG(t)
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(server.Close)

	f, err := os.Create(filepath.Join(t.TempDir(), "viz-out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	clearTerminalEnv(t)
	resetMusicFlags(t)
	cacheRoot := t.TempDir()
	posterModeFlag = "blocks"
	track := musicTrack{ID: "sharedViz01", Thumbnail: server.URL + "/cover.png"}

	// First render before playback caches the artwork.
	if err := renderTrackArtWith(context.Background(), track, f, false, cacheRoot, server.Client()); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP fetch, got %d", hits.Load())
	}

	// Inline visualizer cover fetch hits the exact same cache directory and avoids re-downloading.
	res := fetchTrackCoverWith(track, server.URL+"/cover.png", f, cacheRoot, server.Client())
	if len(res.data) == 0 || res.lines == 0 {
		t.Fatalf("expected inline visualizer cover from cache, got %+v", res)
	}
	if hits.Load() != 1 {
		t.Fatalf("visualizer re-downloaded cached cover: hits=%d", hits.Load())
	}

	// --no-art disables inline cover rendering too.
	musicNoArtFlag = true
	if resOff := fetchTrackCoverWith(track, server.URL+"/cover.png", f, cacheRoot, server.Client()); len(resOff.data) != 0 {
		t.Fatalf("expected empty cover with --no-art, got %d bytes", len(resOff.data))
	}
	musicNoArtFlag = false

	// --poster-mode=none disables inline cover rendering too.
	posterModeFlag = "none"
	if resNone := fetchTrackCoverWith(track, server.URL+"/cover.png", f, cacheRoot, server.Client()); len(resNone.data) != 0 {
		t.Fatalf("expected empty cover with --poster-mode=none, got %d bytes", len(resNone.data))
	}
}

func writeMusicFakeTool(t *testing.T, dir, name, unixBody, windowsBody string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, name+".cmd")
		body := strings.ReplaceAll(strings.ReplaceAll(windowsBody, "\r\n", "\n"), "\n", "\r\n")
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+unixBody), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestMusicCommandArtFlagsCachingAndNonTTY(t *testing.T) {
	flag := musicCmd.Flags().Lookup("no-art")
	if flag == nil || flag.DefValue != "false" {
		t.Fatalf("expected --no-art flag defaulting to false, got %+v", flag)
	}

	pngBytes := encodeTestPNG(t)
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/floyd-cover.png":
			hits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/missing-thumb.jpg":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	oldClient := defaultMusicArtClient
	defaultMusicArtClient = server.Client()
	t.Cleanup(func() { defaultMusicArtClient = oldClient })

	origPath := os.Getenv("PATH")
	_, cacheRoot := setConfigTestDirs(t)
	toolDir := t.TempDir()
	searchJSON, err := json.Marshal(map[string]any{
		"entries": []map[string]any{
			{
				"id":        "pfTime01",
				"title":     "Time",
				"artist":    "Pink Floyd",
				"duration":  413,
				"thumbnail": server.URL + "/missing-thumb.jpg",
				"thumbnails": []map[string]any{
					{"url": server.URL + "/floyd-cover.png", "width": 500, "height": 500},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	streamJSON := `{"url":"https://127.0.0.1/audio.webm","title":"Pink Floyd - Time"}`
	searchFile := filepath.Join(toolDir, "search.json")
	streamFile := filepath.Join(toolDir, "stream.json")
	if err := os.WriteFile(searchFile, searchJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(streamFile, []byte(streamJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	writeMusicFakeTool(t, toolDir, "yt-dlp",
		fmt.Sprintf("for arg in \"$@\"; do\n  if [ \"$arg\" = \"-J\" ]; then\n    cat '%s'\n    exit 0\n  fi\ndone\ncat '%s'\n", streamFile, searchFile),
		fmt.Sprintf("@echo off\r\nfor %%%%a in (%%*) do if \"%%%%~a\"==\"-J\" (\r\n  type \"%s\"\r\n  exit /b 0\r\n)\r\ntype \"%s\"\r\n", streamFile, searchFile),
	)
	writeMusicFakeTool(t, toolDir, "mpv", "exit 0\n", "@echo off\r\nexit /b 0\r\n")
	if origPath != "" {
		t.Setenv("PATH", toolDir+string(os.PathListSeparator)+origPath)
	} else {
		t.Setenv("PATH", toolDir)
	}

	runMusic := func(inputText string, cliArgs ...string) (string, string, error) {
		inR, inW, pipeErr := os.Pipe()
		if pipeErr != nil {
			t.Fatal(pipeErr)
		}
		_, _ = inW.WriteString(inputText)
		_ = inW.Close()

		oldStdin := os.Stdin
		os.Stdin = inR
		defer func() {
			os.Stdin = oldStdin
			_ = inR.Close()
		}()

		rootCmd.SetArgs(nil)
		t.Cleanup(func() { rootCmd.SetArgs(nil) })

		return captureOutput(t, func() error {
			return execute(append([]string{"music"}, cliArgs...))
		})
	}

	t.Run("non-TTY stderr skips cover art silently and downloads nothing", func(t *testing.T) {
		clearTerminalEnv(t)
		resetMusicFlags(t)
		hits.Store(0)

		stdout, stderr, err := runMusic("1\np\n", "--viz=false", "pink floyd")
		if err != nil {
			t.Fatal(err)
		}
		if stdout != "" {
			t.Errorf("stdout should stay clean, got %q", stdout)
		}
		if strings.Contains(stderr, "\x1b[") || strings.Contains(stderr, "▀") || strings.Contains(stderr, "Poster skipped") {
			t.Errorf("non-TTY stderr should stay clean without art or skip notes, got %q", stderr)
		}
		if hits.Load() != 0 {
			t.Errorf("expected 0 art downloads for non-TTY stderr, got %d", hits.Load())
		}
	})

	t.Run("renders cover art with poster-mode=blocks and caches across runs", func(t *testing.T) {
		clearTerminalEnv(t)
		resetMusicFlags(t)
		hits.Store(0)

		stdout, stderr, err := runMusic("1\np\n", "--viz=false", "--poster-mode", "blocks", "pink floyd")
		if err != nil {
			t.Fatal(err)
		}
		if stdout != "" {
			t.Errorf("stdout should stay empty, got %q", stdout)
		}
		if !strings.Contains(stderr, "▀") {
			t.Errorf("expected rendered cover art in stderr, got %q", stderr)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 art download on first play, got %d", hits.Load())
		}
		if _, statErr := os.Stat(filepath.Join(cacheRoot, "music-art", "pfTime01.png")); statErr != nil {
			t.Fatalf("expected cached artwork file: %v", statErr)
		}

		// Replay the same track: must reuse cached file with 0 new downloads.
		_, stderr2, err := runMusic("1\np\n", "--viz=false", "--poster-mode=blocks", "pink floyd")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr2, "▀") {
			t.Errorf("expected cached cover art in stderr on second play, got %q", stderr2)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected cache hit with 1 total download, got %d", hits.Load())
		}

		// --no-art disables cover art even with --poster-mode=blocks.
		_, stderrNoArt, err := runMusic("1\np\n", "--viz=false", "--no-art", "--poster-mode=blocks", "pink floyd")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stderrNoArt, "▀") || strings.Contains(stderrNoArt, "\x1b[") {
			t.Errorf("expected no art output when --no-art is set, got %q", stderrNoArt)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 0 additional downloads under --no-art, got %d", hits.Load())
		}
	})
}
