package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/manga"
	"github.com/sakshamcozykun/kamui/internal/picker"
)

func TestFindChapter(t *testing.T) {
	chapters := []manga.Chapter{
		{ID: "a", Number: 0.5, Title: "Prologue"},
		{ID: "b", Number: 1, Title: "Chapter 1"},
		{ID: "c", Number: 2.5, Title: "Special"},
		{ID: "d", Number: 10, Title: "Chapter 10"},
	}
	cases := []struct {
		spec string
		want int
	}{
		{"1", 1},
		{"01", 1},
		{"2.5", 2},
		{"10", 3},
		{"first", 0},
		{"last", 3},
		{"Special", 2}, // title fallback for non-numeric spec
	}
	for _, tc := range cases {
		got, err := findChapter(chapters, tc.spec)
		if err != nil || got != tc.want {
			t.Errorf("findChapter(%q) = %d, %v; want %d", tc.spec, got, err, tc.want)
		}
	}
	for _, spec := range []string{"", "99", "nope"} {
		if _, err := findChapter(chapters, spec); err == nil {
			t.Errorf("findChapter(%q) should fail", spec)
		}
	}
}

type testMangaProvider struct {
	name   string
	pages  map[string][]manga.Page
	fail   map[string]error
	mu     sync.Mutex
	calls  []string
	search []manga.Manga
}

func (p *testMangaProvider) Name() string  { return p.name }
func (p *testMangaProvider) Label() string { return strings.ToUpper(p.name) }
func (p *testMangaProvider) Search(ctx context.Context, query string, limit int) ([]manga.Manga, error) {
	return p.search, nil
}
func (p *testMangaProvider) Chapters(ctx context.Context, mangaID, lang string) ([]manga.Chapter, error) {
	return nil, nil
}
func (p *testMangaProvider) Pages(ctx context.Context, chapterID string) ([]manga.Page, error) {
	p.mu.Lock()
	p.calls = append(p.calls, chapterID)
	p.mu.Unlock()
	if err := p.fail[chapterID]; err != nil {
		return nil, err
	}
	return p.pages[chapterID], nil
}

type testTerminal struct {
	keys      []picker.Key
	raw       bool
	restored  bool
	size      [2]int
	rawErr    error
	nextError error
}

func (t *testTerminal) RawMode() (func(), error) {
	if t.rawErr != nil {
		return nil, t.rawErr
	}
	t.raw = true
	return func() { t.restored = true }, nil
}
func (t *testTerminal) NextKey() (picker.Key, error) {
	if len(t.keys) == 0 {
		return picker.Key{Kind: picker.KeyEOF}, io.EOF
	}
	k := t.keys[0]
	t.keys = t.keys[1:]
	return k, nil
}
func (t *testTerminal) TerminalSize() (int, int) {
	if t.size[0] == 0 {
		return 80, 24
	}
	return t.size[0], t.size[1]
}

func charKey(r rune) picker.Key { return picker.Key{Kind: picker.KeyChar, Rune: r} }

func TestMangaSessionNavigation(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake-image-for-test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	provider := &testMangaProvider{
		name: "fake",
		pages: map[string][]manga.Page{
			"c1": {
				{Index: 0, URL: srv.URL + "/img/1.png"},
				{Index: 1, URL: srv.URL + "/img/2.png"},
			},
			"c2": {
				{Index: 0, URL: srv.URL + "/img/3.png"},
			},
		},
	}
	chapters := []manga.Chapter{
		{ID: "c1", Number: 1, Title: "Chapter 1"},
		{ID: "c2", Number: 2, Title: "Chapter 2"},
	}
	term := &testTerminal{keys: []picker.Key{
		{Kind: picker.KeyRight}, // page 2 of chapter 1
		{Kind: picker.KeyRight}, // advances into chapter 2
		{Kind: picker.KeyLeft},  // already at first page
		charKey('p'),            // previous chapter
		charKey('n'),            // next chapter
		charKey('n'),            // already at last chapter
		charKey('q'),
	}}
	out, err := os.CreateTemp(t.TempDir(), "reader-out-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	store := newPageCache(t.TempDir())
	session := newMangaSession(term, out, provider, "Berserk", chapters, store)
	session.noPrefetch = true
	renders := 0
	session.render = func(path string) error {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			return fmt.Errorf("rendered missing page %q", path)
		}
		renders++
		return nil
	}
	ctx := context.Background()
	if err := session.setChapter(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := session.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if !term.raw || !term.restored {
		t.Errorf("raw mode was not entered and restored")
	}
	if session.chapterIx != 1 || session.pageIx != 0 {
		t.Errorf("ended at chapter %d page %d, want chapter 1 page 0", session.chapterIx, session.pageIx)
	}
	wantCalls := []string{"c1", "c2", "c1", "c2"}
	if strings.Join(provider.calls, ",") != strings.Join(wantCalls, ",") {
		t.Errorf("chapter page calls = %v, want %v", provider.calls, wantCalls)
	}
	if renders != 7 {
		t.Errorf("rendered %d pages, want 7", renders)
	}
	body, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{"Berserk | Ch 1/2 | Page 1/2", "already at the first page", "already at the last chapter", "q quit"} {
		if !strings.Contains(text, want) {
			t.Errorf("reader output missing %q", want)
		}
	}
}

func TestMangaSessionFailedChapterKeepsPosition(t *testing.T) {
	provider := &testMangaProvider{
		name:  "fake",
		fail:  map[string]error{"c2": errors.New("offline")},
		pages: map[string][]manga.Page{"c1": {{Index: 0, URL: "https://img.example/1.png"}}},
	}
	term := &testTerminal{keys: []picker.Key{charKey('q')}}
	out, err := os.CreateTemp(t.TempDir(), "reader-out-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	session := newMangaSession(term, out, provider, "Test", []manga.Chapter{
		{ID: "c1", Number: 1, Title: "Chapter 1"},
		{ID: "c2", Number: 2, Title: "Chapter 2"},
	}, newPageCache(t.TempDir()))
	session.noPrefetch = true
	session.render = func(string) error { return nil }
	ctx := context.Background()
	if err := session.setChapter(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := session.setChapter(ctx, 1); err == nil {
		t.Fatal("expected chapter load error")
	}
	if session.chapterIx != 0 || session.pageIx != 0 || len(session.pages) != 1 || session.pages[0].URL != "https://img.example/1.png" {
		t.Fatalf("position changed after failed chapter load: %+v", session)
	}
}

func TestMangaSessionRequiresRawMode(t *testing.T) {
	provider := &testMangaProvider{name: "fake", pages: map[string][]manga.Page{"c1": {{URL: "https://img.example/1.png"}}}}
	term := &testTerminal{rawErr: errors.New("not a terminal")}
	out, err := os.CreateTemp(t.TempDir(), "reader-out-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	session := newMangaSession(term, out, provider, "Test", []manga.Chapter{{ID: "c1", Title: "Chapter 1"}}, newPageCache(t.TempDir()))
	session.noPrefetch = true
	session.pages = provider.pages["c1"]
	if err := session.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "terminal reader") {
		t.Fatalf("Run error = %v, want terminal reader error", err)
	}
}

func TestPageCacheDownloadsOnceAndValidatesImages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake-image")
	var mu sync.Mutex
	counts := map[string]int{}
	referers := map[string]string{}
	users := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.URL.Path]++
		referers[r.URL.Path] = r.Header.Get("Referer")
		users[r.URL.Path] = r.Header.Get("User-Agent")
		mu.Unlock()
		switch r.URL.Path {
		case "/ok.png":
			// Deliberately use octet-stream so the magic-byte check is covered.
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(png)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>blocked</html>"))
		case "/missing.png":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := newPageCache(dir)
	cache.client = srv.Client()
	page := manga.Page{URL: srv.URL + "/ok.png", Referer: "https://ref.example/"}
	ctx := context.Background()
	path1, err := cache.get(ctx, "k1", page)
	if err != nil {
		t.Fatal(err)
	}
	path2, err := cache.get(ctx, "k1", page)
	if err != nil || path2 != path1 {
		t.Fatalf("second get = %q, %v; want cached %q", path2, err, path1)
	}
	if filepath.Dir(path1) != dir {
		t.Errorf("cached file %q is outside cache dir %q", path1, dir)
	}
	if got, _ := os.ReadFile(path1); string(got) != string(png) {
		t.Errorf("cached bytes = %q", got)
	}
	if counts["/ok.png"] != 1 {
		t.Errorf("ok.png requested %d times, want 1", counts["/ok.png"])
	}
	if referers["/ok.png"] != "https://ref.example/" || !strings.Contains(users["/ok.png"], "Mozilla/5.0") {
		t.Errorf("headers not sent: referer=%q ua=%q", referers["/ok.png"], users["/ok.png"])
	}

	if _, err := cache.get(ctx, "k2", manga.Page{URL: srv.URL + "/html"}); err == nil || !strings.Contains(err.Error(), "non-image") {
		t.Errorf("html page error = %v, want non-image error", err)
	}
	if _, err := cache.get(ctx, "k3", manga.Page{URL: srv.URL + "/missing.png"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing page error = %v, want HTTP 404", err)
	}
	// Failed downloads are not cached: a retry reaches the server again.
	_, _ = cache.get(ctx, "k3", manga.Page{URL: srv.URL + "/missing.png"})
	if counts["/missing.png"] != 2 {
		t.Errorf("failed page requests = %d, want 2 retries", counts["/missing.png"])
	}
}

func TestLooksLikeImage(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0123")
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0}
	gif := []byte("GIF89a")
	webp := []byte("RIFFxxxxWEBP")
	cases := []struct {
		name string
		head []byte
		ct   string
		want bool
	}{
		{"content-type image", []byte("hello"), "image/webp; charset=binary", true},
		{"content-type uppercase", []byte("hello"), "IMAGE/JPEG", true},
		{"png magic octet-stream", png, "application/octet-stream", true},
		{"jpeg magic", jpg, "", true},
		{"gif magic", gif, "", true},
		{"webp magic", webp, "", true},
		{"html", []byte("<html>"), "text/html", false},
		{"plain octet-stream", []byte("not an image"), "application/octet-stream", false},
	}
	for _, tc := range cases {
		if got := looksLikeImage(tc.head, tc.ct); got != tc.want {
			t.Errorf("%s: looksLikeImage = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMangaImageConfigFitsTerminal(t *testing.T) {
	t.Setenv("GOIMG_PROTOCOL", "halfblock")
	cfg := mangaImageConfig(100, 30, os.Stdout)
	if cfg.Protocol != "halfblock" || cfg.MaxWidth != 98 || cfg.MaxHeight != 50 {
		t.Fatalf("halfblock config = %+v", cfg)
	}
	t.Setenv("GOIMG_PROTOCOL", "kitty")
	cfg = mangaImageConfig(100, 30, os.Stdout)
	if cfg.Protocol != "kitty" || cfg.MaxWidth != 980 || cfg.MaxHeight != 500 {
		t.Fatalf("kitty config = %+v", cfg)
	}
	cfg = mangaImageConfig(5, 2, os.Stdout)
	if cfg.MaxWidth < 10 || cfg.MaxHeight < 4 {
		t.Fatalf("small terminal config too small: %+v", cfg)
	}
}
