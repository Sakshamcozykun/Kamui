package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/imdb"
	"github.com/sakshamcozykun/kamui/internal/probe"
	"github.com/sakshamcozykun/kamui/internal/search"
)

func TestFilterByMovie(t *testing.T) {
	results := func(titles ...string) []search.Result {
		out := make([]search.Result, 0, len(titles))
		for i, title := range titles {
			out = append(out, search.Result{
				Site:  "Test",
				Title: title,
				URL:   fmt.Sprintf("https://movies.example/title/%d", i),
			})
		}
		return out
	}
	titles := func(rs []search.Result) []string {
		out := make([]string, 0, len(rs))
		for _, r := range rs {
			out = append(out, r.Title)
		}
		return out
	}
	equal := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	tests := []struct {
		name         string
		movie        imdb.Movie
		input        []string
		want         []string
		wantTolerant bool
	}{
		{
			name:  "original excludes sequels",
			movie: imdb.Movie{Title: "Dune", Year: 2021},
			input: []string{
				"Dune (2021)",
				"Dune 7.8 • 2021 • Movie",
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024)",
				"Dune (1984)",
				"Dune: Part Two",
			},
			want: []string{"Dune (2021)", "Dune 7.8 • 2021 • Movie"},
		},
		{
			name:  "sequel accepts normalized variants",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024) - watch online",
				"Dune: Part Two 2024 1080p",
				"Dune (2021)",
				"Dune: Part Three (2026)",
			},
			want: []string{
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024) - watch online",
				"Dune: Part Two 2024 1080p",
			},
		},
		{
			name:  "articles do not block a match",
			movie: imdb.Movie{Title: "The Batman", Year: 2022},
			input: []string{"Batman (2022)", "The Batman (2022)", "Batman (1989)"},
			want:  []string{"Batman (2022)", "The Batman (2022)"},
		},
		{
			name:  "diacritics do not block a match",
			movie: imdb.Movie{Title: "Amélie", Year: 2001},
			input: []string{"Amelie (2001)", "Amélie (2001)", "Amelie (2002)"},
			want:  []string{"Amelie (2001)", "Amélie (2001)"},
		},
		{
			name:  "ampersand matches and",
			movie: imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input: []string{"Fast and Furious (2009)", "Fast & Furious (2009)", "Fast Five (2011)"},
			want:  []string{"Fast and Furious (2009)", "Fast & Furious (2009)"},
		},
		{
			name:  "strict pass wins when it has results",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{"Dune: Part Two (2024)", "Dune: Part Two (2023)"},
			want:  []string{"Dune: Part Two (2024)"},
		},
		{
			name:         "tolerant pass accepts year-1 with strong title",
			movie:        imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input:        []string{"Dune: Part Two (2023)"},
			want:         []string{"Dune: Part Two (2023)"},
			wantTolerant: true,
		},
		{
			name:         "tolerant pass accepts year+1 with strong title",
			movie:        imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input:        []string{"Dune Part 2 (2025)"},
			want:         []string{"Dune Part 2 (2025)"},
			wantTolerant: true,
		},
		{
			name:  "year off by more than one is rejected",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{"Dune: Part Two (2021)"},
		},
		{
			name:  "year tolerance needs a strong title match",
			movie: imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input: []string{"Fast Furious (2008)"},
		},
		{
			name:         "tolerant pass accepts loose title with exact year",
			movie:        imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input:        []string{"Fast Furious (2009)"},
			want:         []string{"Fast Furious (2009)"},
			wantTolerant: true,
		},
		{
			name:  "rating fractions are not sequel numbers",
			movie: imdb.Movie{Title: "Dune", Year: 2021},
			input: []string{
				"Dune 7.8 (2021)",
				"Dune 8.5 (2021)",
				"Dune 2 (2024)",
			},
			want: []string{"Dune 7.8 (2021)", "Dune 8.5 (2021)"},
		},
		{
			name:  "sequel numbers must match even in tolerant pass",
			movie: imdb.Movie{Title: "Toy Story 4", Year: 2019},
			input: []string{
				"Toy Story 4 (2019)",
				"Toy Story 4 (2019) 4/5",
				"Toy Story 3 (2019)",
				"Toy Story 3 — 4/5",
				"Toy Story 3 — 4/5 (2019)",
			},
			want: []string{"Toy Story 4 (2019)", "Toy Story 4 (2019) 4/5"},
		},
		{
			name:  "article-only title keeps its year",
			movie: imdb.Movie{Title: "A", Year: 1998},
			input: []string{"A (1998)", "A (2000)"},
			want:  []string{"A (1998)"},
		},
		{
			name:  "year-like title number is not the release year",
			movie: imdb.Movie{Title: "1917", Year: 2019},
			input: []string{"1917 (2019)", "1917 (2018)"},
			want:  []string{"1917 (2019)"},
		},
		{
			name:  "release year comes after a title number",
			movie: imdb.Movie{Title: "Blade Runner 2049", Year: 2017},
			input: []string{"Blade Runner 2049 (2017)", "Blade Runner 2049 (2049)"},
			want:  []string{"Blade Runner 2049 (2017)"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, tolerant := filterByMovie(results(tc.input...), tc.movie)
			if !equal(titles(got), tc.want) {
				t.Fatalf("filterByMovie() = %v, want %v", titles(got), tc.want)
			}
			if tolerant != tc.wantTolerant {
				t.Fatalf("tolerant = %v, want %v", tolerant, tc.wantTolerant)
			}
		})
	}
}

func TestFilterByMovieSkipsNonMediaHosts(t *testing.T) {
	input := []search.Result{
		{Site: "GitHub", Title: "Dune (2021)", URL: "https://github.com/example/dune"},
		{Site: "Movies", Title: "Dune (2021)", URL: "https://movies.example/dune"},
	}
	got, tolerant := filterByMovie(input, imdb.Movie{Title: "Dune", Year: 2021})
	if len(got) != 1 || got[0].Site != "Movies" {
		t.Fatalf("filterByMovie() = %+v", got)
	}
	if tolerant {
		t.Fatal("tolerant = true, want false")
	}
}

func setupPlayCacheTest(t *testing.T, handler http.HandlerFunc) *time.Time {
	t.Helper()
	_, _ = setConfigTestDirs(t)

	current := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now := &current

	oldNow := searchNow
	oldLoader := loadVideoSources
	oldMax, oldRefresh, oldDebug := playMax, playRefresh, playDebug
	t.Cleanup(func() {
		searchNow = oldNow
		loadVideoSources = oldLoader
		playMax, playRefresh, playDebug = oldMax, oldRefresh, oldDebug
	})

	searchNow = func() time.Time { return *now }
	playMax, playRefresh, playDebug = 0, false, false

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	loadVideoSources = func() ([]fmhy.Source, error) {
		return []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/", Starred: true}}, nil
	}
	return now
}

func TestSelectBrowserLinksCachesNormalizedTitleAndRespectsRefresh(t *testing.T) {
	var searchHits atomic.Int32
	now := setupPlayCacheTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			fmt.Fprint(w, `<html><body><a href="/movie/toy-story-4">Toy Story 4 (2019)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	movie := &imdb.Movie{Title: "Toy Story 4", Year: 2019}
	stdout1, _, err := captureOutput(t, func() error {
		return selectBrowserLinks("Toy Story 4", movie)
	})
	if err != nil {
		t.Fatalf("initial selectBrowserLinks: %v", err)
	}
	if !strings.Contains(stdout1, "Toy Story 4 (2019)") {
		t.Fatalf("unexpected stdout: %q", stdout1)
	}

	*now = now.Add(3 * time.Minute)
	start := time.Now()
	stdout2, stderr2, err := captureOutput(t, func() error {
		return selectBrowserLinks("toy-story 4!", movie)
	})
	if err != nil {
		t.Fatalf("cached selectBrowserLinks: %v", err)
	}
	if time.Since(start) >= time.Second {
		t.Fatal("cached selectBrowserLinks took >= 1s")
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("cached selectBrowserLinks hit network (%d hits, want 1)", got)
	}
	if stdout2 != stdout1 {
		t.Fatalf("stdout mismatch:\ngot:  %q\nwant: %q", stdout2, stdout1)
	}
	if !strings.Contains(stderr2, "using cached results from 3 minutes ago") {
		t.Fatalf("stderr = %q, want cache age notice", stderr2)
	}

	// --refresh forces a new search even within TTL.
	playRefresh = true
	_, _, err = captureOutput(t, func() error {
		return selectBrowserLinks("Toy Story 4", movie)
	})
	if err != nil {
		t.Fatalf("refresh selectBrowserLinks: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("searchHits after --refresh = %d, want 2", got)
	}

	// Entry expires after TTL (10 minutes).
	playRefresh = false
	*now = now.Add(10 * time.Minute)
	_, _, err = captureOutput(t, func() error {
		return selectBrowserLinks("Toy Story 4", movie)
	})
	if err != nil {
		t.Fatalf("expired selectBrowserLinks: %v", err)
	}
	if got := searchHits.Load(); got != 3 {
		t.Fatalf("searchHits after TTL = %d, want 3", got)
	}
}

func TestFallbackPlaySearchCachesAndRefreshes(t *testing.T) {
	var searchHits atomic.Int32
	now := setupPlayCacheTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			fmt.Fprint(w, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	var res1 []search.Result
	_, _, err := captureOutput(t, func() error {
		var e error
		res1, e = fallbackPlaySearch("Dune")
		return e
	})
	if err != nil || len(res1) != 1 {
		t.Fatalf("initial fallbackPlaySearch: err=%v res=%+v", err, res1)
	}

	*now = now.Add(3 * time.Minute)
	var res2 []search.Result
	_, stderr2, err := captureOutput(t, func() error {
		var e error
		res2, e = fallbackPlaySearch("dune!")
		return e
	})
	if err != nil || len(res2) != 1 || res2[0].URL != res1[0].URL {
		t.Fatalf("cached fallbackPlaySearch: err=%v res=%+v", err, res2)
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("cached fallbackPlaySearch hit network (%d hits, want 1)", got)
	}
	if !strings.Contains(stderr2, "using cached results from 3 minutes ago") {
		t.Fatalf("stderr = %q, want cache age notice", stderr2)
	}

	playRefresh = true
	_, _, err = captureOutput(t, func() error {
		_, e := fallbackPlaySearch("Dune")
		return e
	})
	if err != nil {
		t.Fatalf("refresh fallbackPlaySearch: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("searchHits after --refresh = %d, want 2", got)
	}
}

func TestSelectBrowserLinksZeroResultReport(t *testing.T) {
	// Fixture site returns 200 on "/" and 2 unmatched links on "/search".
	missServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body><a href="/a">Unrelated A (2024)</a><a href="/b">Unrelated B (2024)</a></body></html>`)
			return
		}
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<html><body>ok</body></html>`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(missServer.Close)

	_ = setupPlayCacheTest(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	// With --max 0 (all), all 160 sources are selected across waves and parse
	// 2 links each = 320 results parsed, 0 matched the title/year filter.
	loadVideoSources = func() ([]fmhy.Source, error) {
		sources := make([]fmhy.Source, 160)
		for i := range sources {
			sources[i] = fmhy.Source{Name: fmt.Sprintf("Site-%03d", i), URL: missServer.URL + "/", Order: i}
		}
		return sources, nil
	}

	movie := &imdb.Movie{Title: "Dune: Part Two", Year: 2024}
	playMax = 0
	stdout, stderr, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune: Part Two", movie)
	})
	if err == nil {
		t.Fatal("expected error on zero browser links")
	}
	if stdout != "" {
		t.Fatalf("stdout must stay empty on zero results, got %q", stdout)
	}
	for _, want := range []string{
		`no browser links matched "Dune: Part Two" (2024)`,
		"160 sources -> 160 selected -> 160 alive -> 160 searched",
		"320 results parsed, 0 matched the title/year filter",
		`try: kamui search --refresh "Dune: Part Two"`,
		`or:  kamui --debug "Dune: Part Two"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q\ngot:\n%s", want, stderr)
		}
	}

	// Custom --max 10 flag must be reflected in both the cap and suggested commands.
	playMax = 10
	stdoutCapped, stderrCapped, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune: Part Two", movie)
	})
	if err == nil {
		t.Fatal("expected error on zero browser links with --max 10")
	}
	if stdoutCapped != "" {
		t.Fatalf("stdout must stay empty on zero results with --max 10, got %q", stdoutCapped)
	}
	if !strings.Contains(stderrCapped, "160 sources -> 10 selected -> 10 alive -> 10 searched") ||
		!strings.Contains(stderrCapped, "20 results parsed, 0 matched the title/year filter") ||
		!strings.Contains(stderrCapped, `try: kamui search --max 0 "Dune: Part Two"`) ||
		!strings.Contains(stderrCapped, `or:  kamui --max 10 --debug "Dune: Part Two"`) {
		t.Errorf("capped zero-result report inaccurate:\n%s", stderrCapped)
	}
}

func TestPlayAndSelectDebugCacheHitDoesNotPrintZeroStageCounters(t *testing.T) {
	hitServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body><a href="/movie/dune-2021">Dune (2021)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	}))
	t.Cleanup(hitServer.Close)

	now := setupPlayCacheTest(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})
	loadVideoSources = func() ([]fmhy.Source, error) {
		return []fmhy.Source{{Name: "HitSite", URL: hitServer.URL + "/", Starred: true}}, nil
	}

	movie := &imdb.Movie{Title: "Dune", Year: 2021}
	playDebug = true

	// Warm select cache, then hit it with --debug on.
	if _, _, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", movie)
	}); err != nil {
		t.Fatalf("warm selectBrowserLinks: %v", err)
	}
	*now = now.Add(2 * time.Minute)
	_, stderrSelectCached, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", movie)
	})
	if err != nil {
		t.Fatalf("cached selectBrowserLinks: %v", err)
	}
	if strings.Contains(stderrSelectCached, "0 sources -> 0 selected") || strings.Contains(stderrSelectCached, "0 results parsed") {
		t.Fatalf("select cache hit with --debug printed bogus zero counters:\n%s", stderrSelectCached)
	}
	if !strings.Contains(stderrSelectCached, "cached hit: 1 matched the title/year filter") {
		t.Fatalf("select cache hit missing cached debug summary:\n%s", stderrSelectCached)
	}

	// Warm play fallback cache, then hit it with --debug on.
	if _, err := fallbackPlaySearch("Dune"); err != nil {
		t.Fatalf("warm fallbackPlaySearch: %v", err)
	}
	*now = now.Add(2 * time.Minute)
	_, stderrPlayCached, err := captureOutput(t, func() error {
		_, e := fallbackPlaySearch("Dune")
		return e
	})
	if err != nil {
		t.Fatalf("cached fallbackPlaySearch: %v", err)
	}
	if strings.Contains(stderrPlayCached, "0 sources -> 0 selected") || strings.Contains(stderrPlayCached, "0 results parsed") {
		t.Fatalf("play cache hit with --debug printed bogus zero counters:\n%s", stderrPlayCached)
	}
	if !strings.Contains(stderrPlayCached, "cached hit: 1 matched") {
		t.Fatalf("play cache hit missing cached debug summary:\n%s", stderrPlayCached)
	}
}

func TestSelectAndPlaySearchBeyondFirst150Sources(t *testing.T) {
	hitServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body><a href="/movie/dune-2021">Dune (2021)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	}))
	t.Cleanup(hitServer.Close)

	_ = setupPlayCacheTest(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	missServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	}))
	t.Cleanup(missServer.Close)

	loadVideoSources = func() ([]fmhy.Source, error) {
		sources := make([]fmhy.Source, 200)
		for i := range sources {
			u := missServer.URL + "/"
			if i == 185 {
				u = hitServer.URL + "/"
			}
			sources[i] = fmhy.Source{Name: fmt.Sprintf("Site-%03d", i), URL: u, Order: i}
		}
		return sources, nil
	}

	movie := &imdb.Movie{Title: "Dune", Year: 2021}
	stdout, _, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", movie)
	})
	if err != nil {
		t.Fatalf("selectBrowserLinks(>150): %v", err)
	}
	if !strings.Contains(stdout, "Site-185") {
		t.Fatalf("selectBrowserLinks did not reach source 185: %q", stdout)
	}

	results, err := fallbackPlaySearch("Dune")
	if err != nil || len(results) == 0 || results[0].Site != "Site-185" {
		t.Fatalf("fallbackPlaySearch(>150) = %+v, err=%v; want Site-185", results, err)
	}

	// --max 150 limits total sources searched, so index 185 is excluded.
	playMax = 150
	playRefresh = true
	if _, _, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", movie)
	}); err == nil {
		t.Fatal("expected no results when --max 150 excludes index 185")
	}
	cappedResults, err := fallbackPlaySearch("Dune")
	if err != nil {
		t.Fatalf("fallbackPlaySearch(max=150): %v", err)
	}
	if len(cappedResults) != 0 {
		t.Fatalf("expected 0 results with --max 150 excluding index 185, got %+v", cappedResults)
	}

	if selectCmd.Flags().Lookup("max") == nil {
		t.Fatal("selectCmd missing --max flag")
	}
}

type playRoundTripFunc func(*http.Request) (*http.Response, error)

func (f playRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSelectBrowserLinksSeparatesCacheByMovieYearAndFilter(t *testing.T) {
	_, cacheRoot := setConfigTestDirs(t)

	current := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now := &current

	oldNow := searchNow
	oldLoader := loadVideoSources
	oldTransport := searchTransport
	oldMax, oldRefresh, oldDebug := playMax, playRefresh, playDebug
	t.Cleanup(func() {
		searchNow = oldNow
		loadVideoSources = oldLoader
		searchTransport = oldTransport
		playMax, playRefresh, playDebug = oldMax, oldRefresh, oldDebug
	})

	searchNow = func() time.Time { return *now }
	playMax, playRefresh, playDebug = 0, false, false

	// Build 160 distinct sources: wave 1 has 5 starred sources returning Dune (1984),
	// and wave 2 (index 155) has a match for Dune (2021).
	sources := make([]fmhy.Source, 160)
	probeResults := make([]probe.Result, len(sources))
	for i := range sources {
		sources[i] = fmhy.Source{
			Name:    fmt.Sprintf("Site-%03d", i),
			URL:     fmt.Sprintf("https://site-%03d.example/", i),
			Starred: i < 5,
			Order:   i,
		}
		probeResults[i] = probe.Result{Source: sources[i], Status: probe.Alive}
	}
	if err := probe.Save(filepath.Join(cacheRoot, "probe.json"), probeResults); err != nil {
		t.Fatal(err)
	}
	loadVideoSources = func() ([]fmhy.Source, error) {
		return sources, nil
	}

	var wave1SearchHits, wave2SearchHits atomic.Int32
	searchTransport = playRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var idx int
		if _, err := fmt.Sscanf(req.URL.Host, "site-%03d.example", &idx); err == nil && req.URL.Path == "/search" {
			if idx < 5 {
				wave1SearchHits.Add(1)
				rec := httptest.NewRecorder()
				rec.WriteHeader(200)
				_, _ = rec.WriteString(`<html><body><a href="/movie/dune-1984">Dune (1984)</a></body></html>`)
				return rec.Result(), nil
			}
			wave2SearchHits.Add(1)
			if idx == 155 {
				rec := httptest.NewRecorder()
				rec.WriteHeader(200)
				_, _ = rec.WriteString(`<html><body><a href="/movie/dune-2021">Dune (2021)</a></body></html>`)
				return rec.Result(), nil
			}
		}
		rec := httptest.NewRecorder()
		rec.WriteHeader(404)
		return rec.Result(), nil
	})

	// 1. Choose Dune (1984): wave 1 stops early with 5 distinct 1984 matches (0 hits on wave 2).
	stdout1984, _, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", &imdb.Movie{Title: "Dune", Year: 1984})
	})
	if err != nil {
		t.Fatalf("selectBrowserLinks(1984): %v", err)
	}
	if !strings.Contains(stdout1984, "Dune (1984)") {
		t.Fatalf("expected Dune (1984) output, got %q", stdout1984)
	}
	if wave2SearchHits.Load() != 0 {
		t.Fatalf("expected 0 wave 2 hits on 1984 early stop, got %d", wave2SearchHits.Load())
	}

	// 2. Within the 10-minute TTL, choose Dune (2021): must miss the 1984 cache,
	// continue into wave 2, and find Site-155's Dune (2021).
	*now = now.Add(2 * time.Minute)
	stdout2021, stderr2021, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", &imdb.Movie{Title: "Dune", Year: 2021})
	})
	if err != nil {
		t.Fatalf("selectBrowserLinks(2021): %v", err)
	}
	if strings.Contains(stderr2021, "using cached results") {
		t.Fatalf("2021 lookup reused 1984 cache: %q", stderr2021)
	}
	if wave2SearchHits.Load() == 0 {
		t.Fatal("expected 2021 lookup to search wave 2")
	}
	if !strings.Contains(stdout2021, "Dune (2021)") {
		t.Fatalf("expected Dune (2021) output, got %q", stdout2021)
	}

	// 3. Repeat Dune (1984) within TTL hits its own cache without extra network requests.
	hits1Before := wave1SearchHits.Load()
	hits2Before := wave2SearchHits.Load()
	*now = now.Add(time.Minute)
	stdoutRepeat, stderrRepeat, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", &imdb.Movie{Title: "Dune", Year: 1984})
	})
	if err != nil {
		t.Fatalf("repeat selectBrowserLinks(1984): %v", err)
	}
	if stdoutRepeat != stdout1984 {
		t.Fatalf("cached 1984 mismatch:\ngot:  %q\nwant: %q", stdoutRepeat, stdout1984)
	}
	if !strings.Contains(stderrRepeat, "using cached results from 3 minutes ago") {
		t.Fatalf("expected 3m cache hit notice, got %q", stderrRepeat)
	}
	if wave1SearchHits.Load() != hits1Before || wave2SearchHits.Load() != hits2Before {
		t.Fatal("cached 1984 repeat should not hit network")
	}

	// 4. Unfiltered lookup (selectedMovie == nil) must not collide with year-filtered entries.
	*now = now.Add(time.Minute)
	_, stderrUnfiltered, err := captureOutput(t, func() error {
		return selectBrowserLinks("Dune", nil)
	})
	if err != nil {
		t.Fatalf("selectBrowserLinks(nil): %v", err)
	}
	if strings.Contains(stderrUnfiltered, "using cached results") {
		t.Fatalf("unfiltered lookup reused filtered cache: %q", stderrUnfiltered)
	}
}
