package manga

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSelectProviders(t *testing.T) {
	all := DefaultProviders()
	got, err := SelectProviders(all, "")
	if err != nil || len(got) != len(all) {
		t.Fatalf("empty spec = %v, %v; want all providers", got, err)
	}
	got, err = SelectProviders(all, "MangaPill, kt")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name() != "mangapill" || got[1].Name() != "katana" {
		t.Fatalf("selected = %v", got)
	}
	if _, err := SelectProviders(all, "nope"); err == nil {
		t.Fatal("unknown provider should fail")
	}
}

type fakeProvider struct {
	name     string
	label    string
	results  []Manga
	err      error
	chapters []Chapter
	pages    []Page
	delay    time.Duration
}

func (f *fakeProvider) Name() string  { return f.name }
func (f *fakeProvider) Label() string { return f.label }
func (f *fakeProvider) Search(ctx context.Context, query string, limit int) ([]Manga, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.results, f.err
}
func (f *fakeProvider) Chapters(ctx context.Context, mangaID, lang string) ([]Chapter, error) {
	return f.chapters, f.err
}
func (f *fakeProvider) Pages(ctx context.Context, chapterID string) ([]Page, error) {
	return f.pages, f.err
}

func TestSearchRanksExactTitleFirstAndKeepsPartialResults(t *testing.T) {
	providers := []Provider{
		&fakeProvider{name: "one", label: "One", results: []Manga{
			{ID: "g", Title: "Berserk of Gluttony"},
			{ID: "b", Title: "Berserk"},
			{ID: "b", Title: "Berserk"}, // duplicate within a provider
		}},
		&fakeProvider{name: "two", label: "Two", err: errors.New("HTTP 503")},
		&fakeProvider{name: "three", label: "Three", results: []Manga{
			{ID: "d", Title: "Berserk Deluxe"},
		}},
	}
	results, attempts := Search(context.Background(), providers, "berserk", Options{Limit: 5, Timeout: time.Second})
	if len(results) != 3 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := []string{"Berserk", "Berserk of Gluttony", "Berserk Deluxe"}
	for i, title := range want {
		if results[i].Title != title {
			t.Errorf("result %d = %q, want %q", i, results[i].Title, title)
		}
	}
	if results[0].Source != "one" || results[0].SourceLabel != "One" {
		t.Errorf("provider fields not filled in: %+v", results[0])
	}
	if len(attempts) != 3 || attempts[1].Error == "" || attempts[2].Results != 1 {
		t.Fatalf("unexpected attempts: %+v", attempts)
	}

	limited, _ := Search(context.Background(), providers, "berserk", Options{Limit: 2, Timeout: time.Second})
	if len(limited) != 2 {
		t.Fatalf("limit not applied: %d results", len(limited))
	}
}

func TestSearchTimeoutDoesNotBlockOtherProviders(t *testing.T) {
	providers := []Provider{
		&fakeProvider{name: "slow", label: "Slow", delay: 200 * time.Millisecond, results: []Manga{{ID: "s", Title: "Berserk"}}},
		&fakeProvider{name: "fast", label: "Fast", results: []Manga{{ID: "f", Title: "Berserk"}}},
	}
	results, attempts := Search(context.Background(), providers, "berserk", Options{Limit: 5, Timeout: 20 * time.Millisecond})
	if len(results) != 1 || results[0].Source != "fast" {
		t.Fatalf("results = %+v, want fast provider only", results)
	}
	if attempts[0].Error != "timed out" {
		t.Fatalf("slow attempt error = %q, want timed out", attempts[0].Error)
	}
}

func TestParseJSStringArray(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{`['a','b']`, []string{"a", "b"}},
		{`["one", "two",]`, []string{"one", "two"}},
		{`['https:\/\/img.example\/0.jpg', 'it\'s.jpg']`, []string{"https://img.example/0.jpg", "it's.jpg"}},
		{`[123, 'ok', null]`, []string{"ok"}},
	}
	for _, tc := range cases {
		start := strings.Index(tc.in, "[")
		if start < 0 {
			continue
		}
		got := parseJSStringArray(tc.in, start)
		if len(got) != len(tc.want) {
			t.Errorf("%q = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%q item %d = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

func TestMangaPillProvider(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/quick-search":
			if r.URL.Query().Get("q") != "berserk" {
				t.Errorf("search query = %q", r.URL.RawQuery)
			}
			fmt.Fprint(w, `<a class="grid" href="/manga/1/berserk">
				<div class="flex"><img class="lazy object-cover" src="`+srv.URL+`/cover.jpg">
				<div class="ml-3"><div class="font-black">Berserk</div><div>1989</div></div></div></a>
				<a class="grid" href="/manga/2/other"><div class="font-black">Other</div></a>`)
		case "/manga/1/berserk":
			fmt.Fprint(w, `<h1>Berserk</h1><div id="chapters" class="p-3">
				<a href="/chapters/1-2/berserk-chapter-2" title="Group 2 Chapter 2">Group 2 Chapter 2</a>
				<a href="/chapters/1-1/berserk-chapter-1" title="Group 2 Chapter 1">Group 2 Chapter 1</a>
			</div>`)
		case "/chapters/1-1/berserk-chapter-1":
			fmt.Fprint(w, `<img src="/logo.png"><img class="js-page" data-src="https://img.example/1.jpg" alt="Page 1">
				<img class="js-page" src="/img/2.jpg" alt="Page 2">`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &MangaPill{baseURL: srv.URL, client: srv.Client()}
	results, err := p.Search(context.Background(), "berserk", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("search results = %d: %+v", len(results), results)
	}
	if results[0].Title != "Berserk" || results[0].Year != 1989 || results[0].URL != srv.URL+"/manga/1/berserk" || results[0].Cover != srv.URL+"/cover.jpg" {
		t.Fatalf("unexpected first result: %+v", results[0])
	}

	chapters, err := p.Chapters(context.Background(), results[0].ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].Number != 1 || chapters[1].Number != 2 {
		t.Fatalf("chapters not sorted ascending: %+v", chapters)
	}
	if chapters[0].ID != "/chapters/1-1/berserk-chapter-1" || chapters[0].Title != "Group 2 Chapter 1" {
		t.Errorf("unexpected first chapter: %+v", chapters[0])
	}

	pages, err := p.Pages(context.Background(), chapters[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].URL != "https://img.example/1.jpg" || pages[1].URL != srv.URL+"/img/2.jpg" {
		t.Fatalf("unexpected pages: %+v", pages)
	}
	if pages[0].Referer != srv.URL+"/" {
		t.Errorf("referer = %q", pages[0].Referer)
	}
}

func TestMangaKatanaProvider(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			if r.Method != http.MethodPost {
				t.Errorf("search method = %s, want POST", r.Method)
			}
			_ = r.ParseForm()
			if r.Form.Get("s") != "berserk" || r.Form.Get("search_by") != "m_name" {
				t.Errorf("form = %v", r.Form)
			}
			fmt.Fprintf(w, `<div class="item"><div class="d-cell media">
				<a href="%s/manga/berserk.1087" class="title"><img src="%s/imgs/cover.jpg" alt="[Cover]"></a></div>
				<div class="d-cell text"><a href="%s/manga/berserk.1087" class="title">Berserk</a>
				<div class="chapter"><a href="%s/manga/berserk.1087/c385">Chapter 385</a></div></div></div>`, srv.URL, srv.URL, srv.URL, srv.URL)
		case "/manga/berserk.1087":
			fmt.Fprintf(w, `<div class="chapters"><table><tbody>
				<tr><td><div class="chapter"><a href="%s/manga/berserk.1087/c386">Chapter 386: End</a></div></td></tr>
				<tr><td><div class="chapter"><a href="%s/manga/berserk.1087/c1">Chapter 1: Start</a></div></td></tr>
				</tbody></table></div>`, srv.URL, srv.URL)
		case "/manga/berserk.1087/c1":
			fmt.Fprint(w, `<script>var a=1; var thzq=['https://img.example/0.jpg','https:\/\/img.example\/1.jpg'];</script>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &MangaKatana{baseURL: srv.URL, client: srv.Client()}
	results, err := p.Search(context.Background(), "berserk", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Title != "Berserk" || results[0].ID != "berserk.1087" || results[0].Cover != srv.URL+"/imgs/cover.jpg" {
		t.Fatalf("unexpected search results: %+v", results)
	}

	chapters, err := p.Chapters(context.Background(), results[0].ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].Number != 1 || chapters[1].Number != 386 {
		t.Fatalf("chapters not sorted: %+v", chapters)
	}
	if chapters[0].ID != "/manga/berserk.1087/c1" || chapters[1].Title != "Chapter 386: End" {
		t.Errorf("unexpected chapters: %+v", chapters)
	}

	pages, err := p.Pages(context.Background(), chapters[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].URL != "https://img.example/0.jpg" || pages[1].URL != "https://img.example/1.jpg" {
		t.Fatalf("unexpected pages: %+v", pages)
	}
	if pages[0].Referer != srv.URL+"/" {
		t.Errorf("referer = %q", pages[0].Referer)
	}
}

func TestMangaDexProvider(t *testing.T) {
	var feedRequests int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manga":
			if r.URL.Query().Get("title") != "berserk" || r.URL.Query().Get("order[relevance]") != "desc" {
				t.Errorf("search params = %q", r.URL.RawQuery)
			}
			if r.URL.Query().Get("includes[]") != "cover_art" {
				t.Errorf("missing cover include: %q", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": 1,
				"data": []map[string]any{{
					"id": "md-id",
					"attributes": map[string]any{
						"title":       map[string]string{"ja": "ベルセルク"},
						"altTitles":   []map[string]string{{"en": "Berserk"}},
						"description": map[string]string{"en": "Dark fantasy."},
						"year":        1989,
						"status":      "ongoing",
					},
					"relationships": []map[string]any{{
						"type":       "cover_art",
						"attributes": map[string]string{"fileName": "cover.png"},
					}},
				}},
			})
		case "/manga/md-id/feed":
			feedRequests++
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("translatedLanguage[]") == "fr" {
				fmt.Fprint(w, `{"total":0,"data":[]}`)
				return
			}
			if lang := r.URL.Query().Get("translatedLanguage[]"); lang != "" && lang != "en" {
				t.Errorf("feed lang params = %q", r.URL.RawQuery)
			}
			if r.URL.Query().Get("includeExternalUrl") != "0" || r.URL.Query().Get("offset") != "0" {
				t.Errorf("feed params = %q", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"total":2,"data":[
				{"id":"c2","attributes":{"volume":"1","chapter":"2","title":"The End","translatedLanguage":"en","pages":20,"externalUrl":null,"isUnavailable":false}},
				{"id":"c1","attributes":{"volume":"1","chapter":"1","title":null,"translatedLanguage":"en","pages":18,"externalUrl":null,"isUnavailable":false}}
			]}`)
		case "/at-home/server/c1":
			fmt.Fprint(w, `{"baseUrl":"https://uploads.example","chapter":{"hash":"abc","data":["1.png","2.png"],"dataSaver":["s1.jpg"]}}`)
		case "/at-home/server/c2":
			fmt.Fprint(w, `{"baseUrl":"https://uploads.example","chapter":{"hash":"def","data":[],"dataSaver":["s1.jpg"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &MangaDex{baseURL: srv.URL, client: srv.Client()}
	results, err := p.Search(context.Background(), "berserk", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Title != "Berserk" || results[0].Year != 1989 || results[0].Description != "Dark fantasy." {
		t.Fatalf("unexpected search result: %+v", results)
	}
	wantCover := "https://uploads.mangadex.org/covers/md-id/cover.png.256.jpg"
	if results[0].Cover != wantCover {
		t.Errorf("cover = %q, want %q", results[0].Cover, wantCover)
	}

	chapters, err := p.Chapters(context.Background(), "md-id", "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].ID != "c1" || chapters[1].ID != "c2" {
		t.Fatalf("chapters not in reading order: %+v", chapters)
	}
	if chapters[0].Title != "Vol. 1 Chapter 1" || chapters[1].Title != "Vol. 1 Chapter 2: The End" {
		t.Errorf("unexpected chapter titles: %+v", chapters)
	}
	if feedRequests != 1 {
		t.Errorf("feed requests = %d, want 1", feedRequests)
	}

	// Missing translation falls back to all languages.
	chapters, err = p.Chapters(context.Background(), "md-id", "fr")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].Lang != "en" {
		t.Fatalf("fallback chapters = %+v", chapters)
	}
	if feedRequests != 3 {
		t.Errorf("feed requests = %d, want 3 (en, fr then all languages)", feedRequests)
	}

	pages, err := p.Pages(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].URL != "https://uploads.example/data/abc/1.png" || pages[0].Referer != "https://mangadex.org/" {
		t.Fatalf("unexpected pages: %+v", pages)
	}
	saver, err := p.Pages(context.Background(), "c2")
	if err != nil {
		t.Fatal(err)
	}
	if len(saver) != 1 || saver[0].URL != "https://uploads.example/data-saver/def/s1.jpg" {
		t.Fatalf("data-saver pages = %+v", saver)
	}
}

func TestMangaDexPagination(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("offset") == "0" {
			fmt.Fprint(w, `{"total":2,"data":[{"id":"a","attributes":{"chapter":"1","pages":10}}]}`)
			return
		}
		if r.URL.Path == "/manga/id/feed" {
			fmt.Fprint(w, `{"total":2,"data":[{"id":"b","attributes":{"chapter":"2","pages":12}}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	p := &MangaDex{baseURL: srv.URL, client: srv.Client()}
	chapters, err := p.Chapters(context.Background(), "id", "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || requests != 2 {
		t.Fatalf("chapters = %+v, requests = %d; want 2 chapters over 2 requests", chapters, requests)
	}
}

func TestProviderErrorsAreReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer srv.Close()
	p := &MangaPill{baseURL: srv.URL, client: srv.Client()}
	if _, err := p.Search(context.Background(), "x", 5); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("search error = %v, want HTTP 502", err)
	}
	if _, err := p.Pages(context.Background(), "/chapters/1"); err == nil {
		t.Fatal("pages error expected")
	}
}

var _ = url.Values{}
var _ = errors.New
