package search

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

func TestCandidateURLsHaveNoFormattingArtifacts(t *testing.T) {
	got := candidateURLs("https://site.example", "toy story 4")
	want := []string{
		"https://site.example/search?q=toy+story+4",
		"https://site.example/?s=toy+story+4",
		"https://site.example/search/toy-story-4",
		"https://site.example/search?keyword=toy+story+4",
		"https://site.example/search?query=toy+story+4",
		"https://site.example/?q=toy+story+4",
		"https://site.example/search/movie/toy%20story%204",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRunFindsResultOnFakeSite(t *testing.T) {
	page := `<html><body>
		<a href="/home">Home</a>
		<a href="/movie/toy-story-4">Toy Story 4 (2019)</a>
		<a href="https://ads.example/buy">Buy now</a>
	</body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/", Starred: true}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "toy story 4", cfg)

	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	if results[0].Title != "Toy Story 4 (2019)" {
		t.Errorf("title = %q", results[0].Title)
	}
	if results[0].URL != server.URL+"/movie/toy-story-4" {
		t.Errorf("url = %q", results[0].URL)
	}
	if len(attempts) != 1 || attempts[0].Code != 200 || attempts[0].Matched != 1 {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestRunReadsEmbeddedJSON(t *testing.T) {
	page := `<html><head>
		<script id="__NEXT_DATA__" type="application/json">
		{"props":{"pageProps":{"results":[{"title":"Toy Story 4","url":"/movie/toy-story-4"}]}}}
		</script></head><body></body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "JsonSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "toy story 4", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	if results[0].URL != server.URL+"/movie/toy-story-4" {
		t.Errorf("url = %q", results[0].URL)
	}
	if len(attempts) != 1 || attempts[0].Via != "http" {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestRunDiscoversSearchForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<html><body><form action="/find" method="get">
				<input type="search" name="query">
			</form></body></html>`)
		case "/find":
			fmt.Fprint(w, `<html><body><a href="/movie/toy-story-4">Toy Story 4 (2019)</a></body></html>`)
		default:
			fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
		}
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FormSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "toy story 4", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	if results[0].URL != server.URL+"/movie/toy-story-4" {
		t.Errorf("url = %q", results[0].URL)
	}
	if len(attempts) != 1 || attempts[0].Via != "discovered" {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestRunUsesPStreamAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":558,"mediaType":"movie","title":"Spider-Man 2","releaseDate":"2004-06-30"}]}`)
			return
		}
		fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "PStreamAPI", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := server.URL + "/media/tmdb-movie-558-spider-man-2"
	if results[0].URL != want {
		t.Errorf("url = %q, want %q", results[0].URL, want)
	}
	if len(attempts) != 1 || attempts[0].Via != "pstream" {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestRunUsesPStreamConfigKey(t *testing.T) {
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/search/multi" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"id":558,"media_type":"movie","title":"Spider-Man 2","release_date":"2004-06-30"}]}`)
	}))
	defer tmdb.Close()

	oldBases := tmdbSearchBases
	tmdbSearchBases = []string{tmdb.URL + "/3"}
	defer func() { tmdbSearchBases = oldBases }()

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config.js" {
			fmt.Fprint(w, `window.__CONFIG__ = {
				VITE_TMDB_READ_API_KEY: "0123456789abcdef0123456789abcdef",
				VITE_NORMAL_ROUTER: true
			};`)
			return
		}
		fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
	}))
	defer site.Close()

	sources := []fmhy.Source{{Name: "PStreamConfig", URL: site.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := site.URL + "/media/tmdb-movie-558-spider-man-2"
	if results[0].URL != want {
		t.Errorf("url = %q, want %q", results[0].URL, want)
	}
	if len(attempts) != 1 || attempts[0].Via != "pstream" {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestScoreMatchRejectsUnrelated(t *testing.T) {
	tokens := []string{"toy", "story", "4"}
	if _, ok := scoreMatch("Home", "/home", tokens, false, false); ok {
		t.Error("unrelated anchor was accepted")
	}
	if _, ok := scoreMatch("Toy Story 3 (2010)", "/movie/toy-story-3", tokens, true, false); ok {
		t.Error("partial match (Toy Story 3) was accepted")
	}
	score, ok := scoreMatch("Toy Story 4", "/movie/toy-story-4", tokens, true, false)
	if !ok || score < 1.5 {
		t.Errorf("score = %.2f, ok = %v", score, ok)
	}
}

func TestScoreMatchUsesWholeWords(t *testing.T) {
	if _, ok := scoreMatch("Red Sonja – Berserker (2014)", "/other-comics/red-sonja-berserker-2014/", []string{"berserk"}, false, false); ok {
		t.Error("berserk should not match berserker")
	}
	if _, ok := scoreMatch("Berserk", "/manga/berserk", []string{"berserk"}, false, false); !ok {
		t.Error("exact title should match")
	}
}

func TestLooseScoreMatchFindsCensoredTitles(t *testing.T) {
	tokens := []string{"the", "subtle", "art", "of", "not", "giving", "a", "fuck"}
	title := "The Subtle Art of Not Giving a F*ck: A Counterintuitive Approach"
	if _, ok := scoreMatch(title, "/book/123", tokens, false, false); ok {
		t.Error("strict matching should reject a censored title")
	}
	if _, ok := scoreMatch(title, "/book/123", tokens, false, true); !ok {
		t.Error("loose matching should accept F*ck as fuck")
	}
	// Every word is present, but this is a different book.
	if _, ok := scoreMatch("The Not So Subtle Art of Not Giving a Fuck", "/book/456", tokens, false, true); ok {
		t.Error("loose matching accepted a different title")
	}
}

func TestScoreMatchHandlesHyphens(t *testing.T) {
	tokens := []string{"spider", "man"}
	if _, ok := scoreMatch("Spider-Man", "/comic/spider-man", tokens, false, false); !ok {
		t.Error("hyphenated title should match separated query words")
	}
}

func TestScoreMatchToleratesOneLetterTypos(t *testing.T) {
	// The film is "Do Lafzon Ki Kahani"; the query has a common typo.
	if _, ok := scoreMatch("Do Lafzon Ki Kahani 2016", "/movie/391766", []string{"do", "lafzo", "ki", "kahani"}, false, false); !ok {
		t.Error("one-letter typo in a transliterated title should match")
	}
	if _, ok := scoreMatch("Kahaani", "/movie/kahaani", []string{"kahani"}, false, false); !ok {
		t.Error("doubled vowel spelling should match")
	}

	// Years must not fuzzy-match each other, or the wrong sequel/year wins.
	if _, ok := scoreMatch("Dune 2017", "/movie/dune-2017", []string{"dune", "2016"}, false, false); ok {
		t.Error("a year must match exactly")
	}

	// Fuzzy matching is not substring matching.
	if _, ok := scoreMatch("Berserker", "/manga/berserker", []string{"berserk"}, false, false); ok {
		t.Error("berserk should not fuzzy-match berserker")
	}
}

func TestScoreMatchIgnoresTrailingReleaseYear(t *testing.T) {
	tokens := []string{"spider-man", "2"}
	exact, ok := scoreMatch("Spider-Man 2 (2004)", "/media/tmdb-movie-558-spider-man-2", tokens, false, false)
	if !ok {
		t.Fatal("exact title with a release year should match")
	}
	making, ok := scoreMatch("Spider-Man 2: Making the Amazing (2004)", "/media/tmdb-movie-470035-spider-man-2-making-the-amazing", tokens, false, false)
	if !ok {
		t.Fatal("related title should still match")
	}
	if exact <= making {
		t.Errorf("exact title score %.2f should beat related title score %.2f", exact, making)
	}
	if exactPhrase("Blade Runner 2049", []string{"blade", "runner"}, false) {
		t.Error("a number in a title must not be treated as a release year")
	}
}

func TestScoreMatchPrefersExactShortTitle(t *testing.T) {
	tokens := []string{"dune"}
	exact, _ := scoreMatch("Dune", "/books/dune", tokens, false, true)
	other, ok := scoreMatch("The Dune Country", "/books/the-dune-country", tokens, false, true)
	if !ok {
		t.Fatal("related title should still match")
	}
	if exact <= other {
		t.Errorf("exact score %.2f should beat related score %.2f", exact, other)
	}
}

func TestScoreMatchRejectsGenericLabels(t *testing.T) {
	if _, ok := scoreMatch("Search results for 'dune'", "/search/dune", []string{"dune"}, false, true); ok {
		t.Error("search-page label should not be a result")
	}
}

func TestCleanText(t *testing.T) {
	got := cleanText(`Toy <b>Story</b> 4 &amp; Beyond  \n`)
	if got != "Toy Story 4 & Beyond \\n" {
		t.Errorf("got %q", got)
	}
}

func TestCleanTextStripsTagsWithGtInAttributes(t *testing.T) {
	got := cleanText(`<span class="[&>svg]:size-3 group/badge">9.1 PG-13</span> Frieren`)
	if got != "9.1 PG-13 Frieren" {
		t.Errorf("got %q", got)
	}
}
