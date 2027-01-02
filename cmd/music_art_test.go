package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cozykun/goimg"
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
	for _, rawID := range []string{"pinkFloyd01", "../../etc/passwd", "CON", "aux", strings.Repeat("a", 80)} {
		base := filepath.Base(musicArtCachePath("/tmp/cache", musicTrack{ID: rawID}, nil))
		if !strings.HasPrefix(base, "id-") || !strings.HasSuffix(base, ".img") || base != strings.ToLower(base) {
			t.Errorf("musicArtCachePath(%q) = %q, want lowercase hashed id-*.img", rawID, base)
		}
	}
	mixed := musicArtCachePath("/tmp/cache", musicTrack{ID: "AbCdEfGhIjK"}, nil)
	lower := musicArtCachePath("/tmp/cache", musicTrack{ID: "abcdefghijk"}, nil)
	if strings.EqualFold(mixed, lower) {
		t.Fatalf("case-distinct IDs must not collide on case-insensitive filesystems: %q vs %q", mixed, lower)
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
		case "/alt.png":
			hits.Add(1)
			var buf bytes.Buffer
			img := image.NewRGBA(image.Rect(0, 0, 2, 2))
			_ = png.Encode(&buf, img)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(buf.Bytes())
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
	wantCachePath := musicArtCachePath(cacheRoot, track, nil)

	var artPath string
	stdout, stderr, err := captureOutput(t, func() error {
		var rErr error
		artPath, rErr = renderTrackArtWith(context.Background(), track, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || stdout != "" || !strings.Contains(stderr, "\x1b[") || !strings.Contains(stderr, "▀") {
		t.Fatalf("initial render failed: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if hits.Load() != 1 || artPath != wantCachePath {
		t.Fatalf("hits=%d artPath=%q want=%q", hits.Load(), artPath, wantCachePath)
	}

	// Case-distinct video IDs must map to separate cache files and images.
	imgUpper, pathUpper, err := loadTrackArtWith(context.Background(), musicTrack{ID: "AbCdEfGhIjK", Thumbnail: server.URL + "/cover.png"}, cacheRoot, server.Client())
	if err != nil || imgUpper.Bounds().Dx() != 4 {
		t.Fatalf("upper ID load failed: err=%v img=%v", err, imgUpper)
	}
	imgLower, pathLower, err := loadTrackArtWith(context.Background(), musicTrack{ID: "abcdefghijk", Thumbnail: server.URL + "/alt.png"}, cacheRoot, server.Client())
	if err != nil || imgLower.Bounds().Dx() != 2 || strings.EqualFold(pathUpper, pathLower) || hits.Load() != 3 {
		t.Fatalf("lower ID load failed: err=%v img=%v paths=(%q,%q) hits=%d", err, imgLower, pathUpper, pathLower, hits.Load())
	}

	// Second render with the same video ID must hit disk cache with zero HTTP fetches.
	hitsBefore := hits.Load()
	_, stderr2, err := captureOutput(t, func() error {
		_, rErr := renderTrackArtWith(context.Background(), musicTrack{ID: "pinkFloyd01", Thumbnail: server.URL + "/missing.jpg"}, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || !strings.Contains(stderr2, "▀") || hits.Load() != hitsBefore {
		t.Fatalf("cache hit failed: err=%v hits=%d (was %d) stderr=%q", err, hits.Load(), hitsBefore, stderr2)
	}

	// Corrupt cache entries are removed and repaired.
	if err := os.WriteFile(artPath, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr3, err := captureOutput(t, func() error {
		_, rErr := renderTrackArtWith(context.Background(), musicTrack{ID: "pinkFloyd01", Thumbnail: server.URL + "/cover.png"}, os.Stderr, false, cacheRoot, server.Client())
		return rErr
	})
	if err != nil || !strings.Contains(stderr3, "▀") || hits.Load() != hitsBefore+1 {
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

	// When visualizer is active, prepareTrackArt caches art for vizRenderer
	// without rendering a duplicate cover to stderr before playback.
	clearTerminalEnv(t)
	resetMusicFlags(t)
	hits.Store(0)
	vizCache := t.TempDir()
	vizTrack := musicTrack{ID: "vizOnly01", Thumbnail: server.URL + "/cover.png"}
	var vizCoverPath string
	stdout, stderr, err = captureOutput(t, func() error {
		var pErr error
		vizCoverPath, pErr = prepareTrackArtWith(context.Background(), vizTrack, os.Stderr, false, true, vizCache, server.Client())
		return pErr
	})
	if err != nil || stdout != "" || stderr != "" || hits.Load() != 1 || vizCoverPath != musicArtCachePath(vizCache, vizTrack, nil) {
		t.Fatalf("visualize prepare failed: err=%v stdout=%q stderr=%q hits=%d path=%q", err, stdout, stderr, hits.Load(), vizCoverPath)
	}
	// Repeat prepare hits disk cache and still emits nothing to stderr.
	_, stderr2, err = captureOutput(t, func() error {
		p2, pErr := prepareTrackArtWith(context.Background(), vizTrack, os.Stderr, false, true, vizCache, server.Client())
		if p2 != vizCoverPath {
			return fmt.Errorf("got %q, want %q", p2, vizCoverPath)
		}
		return pErr
	})
	if err != nil || stderr2 != "" || hits.Load() != 1 {
		t.Fatalf("visualize cache hit failed: err=%v stderr=%q hits=%d", err, stderr2, hits.Load())
	}
	// With --poster-mode=none or --no-art, visualize mode fetches nothing.
	posterModeFlag = "none"
	if p, err := prepareTrackArtWith(context.Background(), musicTrack{ID: "vizNone01", Thumbnail: server.URL + "/cover.png"}, os.Stderr, false, true, vizCache, server.Client()); err != nil || p != "" || hits.Load() != 1 {
		t.Fatalf("poster-mode=none should skip download: err=%v path=%q hits=%d", err, p, hits.Load())
	}
	clearTerminalEnv(t)
	posterModeFlag = "blocks"
	cfg, _ := vizCoverConfig(os.Stdout)
	if cfg.Protocol != goimg.ProtocolHalfblock {
		t.Fatalf("vizCoverConfig protocol = %q, want halfblock", cfg.Protocol)
	}
	if got := posterConfig().Protocol; got != goimg.ProtocolAuto {
		t.Fatalf("posterConfig() leaked --poster-mode: got %q, want auto", got)
	}
	// Verify goimg renders the cached .img path passed to the visualizer.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var vizOut bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&vizOut, r); close(done) }()
	cfg.Output = w
	viewErr := goimg.New(cfg).ViewImage(vizCoverPath)
	_ = w.Close()
	<-done
	_ = r.Close()
	if (viewErr != nil && !isSyncError(viewErr)) || !strings.Contains(vizOut.String(), "▀") {
		t.Fatalf("goimg ViewImage(%q) failed: err=%v out=%q", vizCoverPath, viewErr, vizOut.String())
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
	_ = os.WriteFile(streamFile, []byte(fmt.Sprintf(`{"id":"pfTime01","url":"https://127.0.0.1/audio.webm","title":"Pink Floyd - Time","thumbnail":%q}`, server.URL+"/floyd.png")), 0o600)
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
	wantCached := musicArtCachePath(filepath.Join(cacheRoot, "music-art"), musicTrack{ID: "pfTime01"}, nil)
	if _, err := os.Stat(wantCached); err != nil {
		t.Fatalf("expected cached file %q: %v", wantCached, err)
	}
	if _, stderr2, err := runMusic("--viz=false", "--poster-mode=blocks", "pink floyd"); err != nil || !strings.Contains(stderr2, "▀") || hits.Load() != 1 {
		t.Fatalf("second play should reuse cache: err=%v hits=%d stderr=%q", err, hits.Load(), stderr2)
	}
	if _, stderr3, err := runMusic("--viz=false", "--no-art", "--poster-mode=blocks", "pink floyd"); err != nil || strings.Contains(stderr3, "▀") || hits.Load() != 1 {
		t.Fatalf("--no-art should stay clean: err=%v hits=%d stderr=%q", err, hits.Load(), stderr3)
	}
	clearTerminalEnv(t)
	resetMusicFlags(t)
	if _, stderr4, err := runMusic("--viz=false", "--poster-mode=blocks", "https://www.youtube.com/watch?v=pfTime01"); err != nil || !strings.Contains(stderr4, "▀") || hits.Load() != 1 {
		t.Fatalf("pasted URL should reuse cache and render once: err=%v hits=%d stderr=%q", err, hits.Load(), stderr4)
	}
}
