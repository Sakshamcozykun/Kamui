package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/manga"
)

func testPNG() []byte {
	// A minimal valid PNG header is enough for the HTTP content check and
	// cache validation used here; the browser tests only inspect bytes/type.
	return append([]byte("\x89PNG\r\n\x1a\n"), []byte("kamui-test-image")...)
}

func TestMangaWebServerEndpointsAndCache(t *testing.T) {
	png := testPNG()
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer imgSrv.Close()

	provider := &testMangaProvider{
		name: "fake",
		pages: map[string][]manga.Page{
			"c1": {
				{Index: 0, URL: imgSrv.URL + "/1.png"},
				{Index: 1, URL: imgSrv.URL + "/2.png"},
			},
			"c2": {{Index: 0, URL: imgSrv.URL + "/3.png"}},
		},
		fail: map[string]error{"c3": errors.New("site down")},
	}
	chapters := []manga.Chapter{
		{ID: "c1", Number: 1, Title: "Chapter 1"},
		{ID: "c2", Number: 2, Title: "Chapter 2"},
		{ID: "c3", Number: 3, Title: "Chapter 3"},
	}
	app := newMangaWebServer(provider, "Berserk", chapters, 1, newPageCache(t.TempDir()))
	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	get := func(path string) (*http.Response, []byte) {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			body = append(body, buf[:n]...)
			if err != nil {
				break
			}
		}
		return resp, body
	}

	resp, body := get("/")
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	html := string(body)
	for _, want := range []string{"ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "/api/chapter/", "/close", "fit-width"} {
		if !strings.Contains(html, want) {
			t.Errorf("reader HTML missing %q", want)
		}
	}

	resp, body = get("/api/manga")
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/manga = %d", resp.StatusCode)
	}
	var info webManga
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if info.Title != "Berserk" || info.Start != 1 || len(info.Chapters) != 3 {
		t.Fatalf("manga info = %+v", info)
	}
	if info.Chapters[0].Label != "Chapter 1" || info.Chapters[1].Label != "Chapter 2" {
		t.Errorf("chapter labels = %+v", info.Chapters)
	}

	resp, body = get("/api/chapter/0/pages")
	if resp.StatusCode != 200 {
		t.Fatalf("chapter pages = %d %s", resp.StatusCode, body)
	}
	var pages webChapterPages
	if err := json.Unmarshal(body, &pages); err != nil {
		t.Fatal(err)
	}
	if pages.Chapter.Label != "Chapter 1" || len(pages.Pages) != 2 || pages.Pages[0] != "/img/0/0" || pages.Pages[1] != "/img/0/1" {
		t.Fatalf("chapter pages = %+v", pages)
	}
	// A second request uses the cached page list and does not call the provider again.
	if _, _ = get("/api/chapter/0/pages"); len(provider.calls) != 1 {
		t.Fatalf("provider page-list calls = %v, want one for c1", provider.calls)
	}

	resp, body = get("/img/0/0")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("GET image = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if string(body) != string(png) {
		t.Errorf("image bytes differ from source")
	}
	if resp.Header.Get("Cache-Control") == "" {
		t.Error("image response missing Cache-Control")
	}

	if resp, _ := get("/img/0/9"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("out of range image = %d, want 404", resp.StatusCode)
	}
	if resp, _ := get("/api/chapter/9/pages"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("out of range chapter = %d, want 404", resp.StatusCode)
	}
	if resp, _ := get("/img/9/0"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("out of range image chapter = %d, want 404", resp.StatusCode)
	}

	// Failed chapter loads are reported and not cached; a retry works once the
	// provider recovers.
	if resp, _ := get("/api/chapter/2/pages"); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("failed chapter = %d, want 502", resp.StatusCode)
	}
	delete(provider.fail, "c3")
	provider.pages["c3"] = []manga.Page{{Index: 0, URL: imgSrv.URL + "/4.png"}}
	if resp, body := get("/api/chapter/2/pages"); resp.StatusCode != 200 || !strings.Contains(string(body), "/img/2/0") {
		t.Errorf("retried chapter = %d %s, want 200 with page", resp.StatusCode, body)
	}

	// Closing via the endpoint signals the waiting command.
	resp, _ = http.Post(srv.URL+"/close", "application/json", strings.NewReader("{}"))
	resp.Body.Close()
	select {
	case <-app.closed:
	case <-time.After(time.Second):
		t.Fatal("POST /close did not close the server channel")
	}
}

func TestMangaWebServerWaitShutdown(t *testing.T) {
	provider := &testMangaProvider{name: "fake", pages: map[string][]manga.Page{}}
	chapters := []manga.Chapter{{ID: "c1", Title: "Chapter 1"}}
	app := newMangaWebServer(provider, "Test", chapters, 0, newPageCache(t.TempDir()))
	running, err := startMangaWebServer(app)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(running.URL, "http://127.0.0.1:") {
		t.Fatalf("reader URL = %q, want loopback address", running.URL)
	}
	resp, err := http.Post(running.URL+"close", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	done := make(chan error, 1)
	go func() { done <- running.wait(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("wait after /close = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reader did not shut down after /close")
	}

	app2 := newMangaWebServer(provider, "Test", chapters, 0, newPageCache(t.TempDir()))
	running2, err := startMangaWebServer(app2)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := running2.wait(ctx); err != nil {
		t.Fatalf("wait after context cancel = %v", err)
	}
}

// TestLiveMangaBrowserReader exercises the real browser-reader server against
// live providers: search, load chapters, fetch the chapter's page list, and
// decode the first page image through the local proxy. Opt in with
// KAMUI_LIVE_TEST=1.
func TestLiveMangaBrowserReader(t *testing.T) {
	if os.Getenv("KAMUI_LIVE_TEST") == "" {
		t.Skip("set KAMUI_LIVE_TEST=1 to hit live providers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	providers := manga.DefaultProviders()
	results, attempts := manga.Search(ctx, providers, "berserk", manga.Options{Limit: 5, Lang: "en", Timeout: 30 * time.Second})
	if len(results) == 0 {
		t.Fatalf("no search results: %+v", attempts)
	}
	var provider manga.Provider
	chosen := results[0]
	for _, p := range providers {
		if p.Name() == chosen.Source {
			provider = p
			break
		}
	}
	if provider == nil {
		t.Fatalf("missing provider %q", chosen.Source)
	}
	chapters, err := provider.Chapters(ctx, chosen.ID, "en")
	if err != nil || len(chapters) == 0 {
		t.Fatalf("chapters for %q: %v", chosen.Title, err)
	}
	app := newMangaWebServer(provider, chosen.Title, chapters, 0, newPageCache(t.TempDir()))
	running, err := startMangaWebServer(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		app.close()
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer waitCancel()
		_ = running.wait(waitCtx)
	}()
	t.Logf("reading %q from %s at %s", chosen.Title, chosen.SourceLabel, running.URL)

	getBody := func(path string) (int, string, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, running.URL+strings.TrimPrefix(path, "/"), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body := make([]byte, 0)
		buf := make([]byte, 64<<10)
		for {
			n, err := resp.Body.Read(buf)
			body = append(body, buf[:n]...)
			if err != nil {
				break
			}
		}
		return resp.StatusCode, resp.Header.Get("Content-Type"), body
	}

	code, ctype, body := getBody("/")
	if code != 200 || !strings.Contains(ctype, "text/html") || !strings.Contains(string(body), "ArrowRight") {
		t.Fatalf("reader page: HTTP %d %q", code, ctype)
	}
	code, _, body = getBody("/api/manga")
	if code != 200 {
		t.Fatalf("manga API: HTTP %d %s", code, body)
	}
	var info webManga
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if info.Title == "" || len(info.Chapters) == 0 {
		t.Fatalf("manga info = %+v", info)
	}
	code, _, body = getBody("/api/chapter/0/pages")
	if code != 200 {
		t.Fatalf("chapter pages: HTTP %d %s", code, body)
	}
	var pages webChapterPages
	if err := json.Unmarshal(body, &pages); err != nil {
		t.Fatal(err)
	}
	if len(pages.Pages) == 0 {
		t.Fatalf("chapter %q has no pages", info.Chapters[0].Label)
	}
	code, ctype, body = getBody(pages.Pages[0])
	if code != 200 || !strings.HasPrefix(ctype, "image/") {
		t.Fatalf("page image: HTTP %d %q", code, ctype)
	}
	img, format, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("decode page image: %v", err)
	}
	t.Logf("page 1: %s %dx%d, %d bytes", format, img.Bounds().Dx(), img.Bounds().Dy(), len(body))
}

func TestOpenBrowserURL(t *testing.T) {
	if err := openBrowserURL("   "); err == nil {
		t.Fatal("empty URL should fail")
	}
	oldStart, oldLook := browserStart, browserLookPath
	defer func() {
		browserStart = oldStart
		browserLookPath = oldLook
	}()
	t.Setenv("BROWSER", "")
	var gotName string
	var gotArgs []string
	browserLookPath = func(name string) (string, error) { return name, nil }
	browserStart = func(name string, args ...string) error {
		gotName = name
		gotArgs = args
		return nil
	}
	const target = "http://127.0.0.1:43210/"
	if err := openBrowserURL(target); err != nil {
		t.Fatal(err)
	}
	switch runtime.GOOS {
	case "windows":
		if gotName != "rundll32" || len(gotArgs) != 2 || gotArgs[1] != target {
			t.Errorf("Windows launcher = %q %v", gotName, gotArgs)
		}
	case "darwin":
		if gotName != "open" || len(gotArgs) != 1 || gotArgs[0] != target {
			t.Errorf("macOS launcher = %q %v", gotName, gotArgs)
		}
	default:
		if gotName != "xdg-open" || len(gotArgs) != 1 || gotArgs[0] != target {
			t.Errorf("Linux launcher = %q %v", gotName, gotArgs)
		}
	}

	// On Linux, when the first opener fails to start, the next candidate is tried.
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		calls := []string{}
		browserStart = func(name string, args ...string) error {
			calls = append(calls, name)
			if name == "xdg-open" {
				return errors.New("no display")
			}
			return nil
		}
		if err := openBrowserURL(target); err != nil {
			t.Fatal(err)
		}
		if len(calls) < 2 || calls[0] != "xdg-open" || calls[1] != "gio" {
			t.Errorf("fallback launchers = %v, want xdg-open then gio", calls)
		}
	}
}
