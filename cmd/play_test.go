package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/imdb"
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

	// 160 sources get truncated to 150 by maxBrowserSearchSources; all 150 stay
	// alive and parsed 2 links each = 300 results parsed, 0 matched filter.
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
		"160 sources -> 150 selected -> 150 alive -> 150 searched",
		"300 results parsed, 0 matched the title/year filter",
		`try: kamui search --max 0 "Dune: Part Two"`,
		`or:  kamui --debug "Dune: Part Two"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q\ngot:\n%s", want, stderr)
		}
	}

	// Custom --max 10 flag must be reflected in the suggested --debug command.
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
		!strings.Contains(stderrCapped, `or:  kamui --max 10 --debug "Dune: Part Two"`) {
		t.Errorf("capped zero-result report inaccurate:\n%s", stderrCapped)
	}
}
