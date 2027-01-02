package search

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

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

func TestRunFindsNormalizedTitleVariants(t *testing.T) {
	page := `<html><body>
		<!-- upstream: github.com/sakshamcozykun/kamui -->
		<a href="/movie/dune-part-2">Dune Part 2 (2024)</a>
		<a href="/movie/dune-2">Dune 2 (2024)</a>
		<a href="/movie/dune-part-three">Dune: Part Three (2026)</a>
	</body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1
	cfg.NoDedupe = true

	results, _ := Run(context.Background(), sources, "Dune: Part Two", cfg)
	want := map[string]bool{
		"Dune Part 2 (2024)": true,
		"Dune 2 (2024)":      true,
	}
	if len(results) != len(want) {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	for _, r := range results {
		if !want[r.Title] {
			t.Errorf("unexpected result title %q", r.Title)
		}
	}
}

func TestRunRejectsRatingDigitsAsSequelMatch(t *testing.T) {
	page := `<html><body>
		<a href="/movie/dune-part-three-1">Dune: Part Three (2026) 2/5</a>
		<a href="/movie/dune-part-three-2">Dune: Part Three (2026) 2/5</a>
		<a href="/movie/dune-part-three-3">Dune: Part Three (2026) 2/5</a>
		<a href="/movie/dune-part-two">Dune: Part Two (2024)</a>
	</body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1
	cfg.NoDedupe = true

	results, _ := Run(context.Background(), sources, "Dune: Part Two", cfg)
	if len(results) != 1 || results[0].Title != "Dune: Part Two (2024)" {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
}

func TestRunKeepsJoinedCompoundQueryWords(t *testing.T) {
	page := `<html><body>
		<a href="/movie/spiderman-2">Spiderman 2 (2004)</a>
		<a href="/movie/spider-man-2">Spider-Man 2 (2004)</a>
		<a href="/movie/dune">Dune (2021)</a>
	</body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1
	cfg.NoDedupe = true

	results, _ := Run(context.Background(), sources, "Spider-Man 2", cfg)
	want := map[string]bool{
		"Spiderman 2 (2004)":  true,
		"Spider-Man 2 (2004)": true,
	}
	if len(results) != len(want) {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	for _, r := range results {
		if !want[r.Title] {
			t.Errorf("unexpected result title %q", r.Title)
		}
	}
}

func TestRunRejectsCompoundRatingDigit(t *testing.T) {
	page := `<html><body>
		<a href="/movie/spider-man-3">Spider-Man 3 2/5</a>
		<a href="/movie/spider-man-2">Spider-Man 2 (2004)</a>
	</body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1
	cfg.NoDedupe = true

	results, _ := Run(context.Background(), sources, "Spider-Man-2", cfg)
	if len(results) != 1 || results[0].Title != "Spider-Man 2 (2004)" {
		t.Fatalf("got %d results: %+v", len(results), results)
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

func TestRunPStreamMatchesOriginalTitleSpelling(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":693134,"mediaType":"movie","title":"Dune: Part Two","releaseDate":"2024-02-27"}]}`)
			return
		}
		fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "PStreamAPI", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "Dune: Part Two", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	if results[0].Title != "Dune: Part Two (2024)" {
		t.Errorf("title = %q", results[0].Title)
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

func TestScoreMatchIgnoresRatingDigitsForStrictMatches(t *testing.T) {
	tokens := []string{"dune", "2"}
	if _, ok := scoreMatch("Dune: Part Three (2026) 2/5", "/movie/dune-part-three", tokens, false, false); ok {
		t.Error("rating digit should not match a sequel number")
	}
	if _, ok := scoreMatch("Dune: Part Two (2024)", "/movie/dune-part-two", tokens, false, false); !ok {
		t.Error("original title spelling should match normalized tokens")
	}
	if _, ok := scoreMatch("Dune 2 (2024)", "/movie/dune-2", tokens, false, false); !ok {
		t.Error("numeric sequel title should match")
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

func TestNormalizeTitle(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Dune: Part Two", "dune 2"},
		{"Dune Part 2", "dune 2"},
		{"Dune 2", "dune 2"},
		{"Dune: Part Three", "dune 3"},
		{"The Godfather Part II", "the godfather 2"},
		{"Rocky II", "rocky 2"},
		{"Rocky IV", "rocky 4"},
		{"Rocky: Part V", "rocky 5"},
		{"Star Wars: Episode IV - A New Hope", "star wars episode 4 a new hope"},
		{"Fast & Furious", "fast and furious"},
		{"SakshamCozyKun & Friends", "sakshamcozykun and friends"},
		{"Fast and Furious", "fast and furious"},
		{"Fast & Furious Presents: Hobbs & Shaw", "fast and furious presents hobbs and shaw"},
		{"Amélie", "amelie"},
		{"Léon: The Professional", "leon the professional"},
		{"Café Society", "cafe society"},
		{"Æon Flux", "aeon flux"},
		{"The Batman", "the batman"},
		{"Spider-Man: No Way Home", "spider man no way home"},
		{"Mission: Impossible – Dead Reckoning Part One", "mission impossible dead reckoning 1"},
		{"The Lord of the Rings: The Two Towers", "the lord of the rings the two towers"},
		{"Pirates of the Caribbean: At World's End", "pirates of the caribbean at world s end"},
		{"Schindler's List", "schindler s list"},
		{"WALL·E", "wall e"},
		{"2001: A Space Odyssey", "2001 a space odyssey"},
		{"Kill Bill: Vol. 1", "kill bill vol 1"},
		{"Se7en", "se7en"},
		{"Toy Story 3", "toy story 3"},
		{"  Dune   Part   Two  ", "dune 2"},
		{"Mix Civil Vivid", "mix civil vivid"},
		{"Dune 7.8 (2021)", "dune 2021"},
		{"Dune 7.8 • 2021 • Movie", "dune 2021 movie"},
		{"Toy Story 3 — 4/5", "toy story 3"},
		{"Toy Story 4 (2019) 4/5", "toy story 4 2019"},
		{"Movie 85% (2020)", "movie 2020"},
		{"9/11 (2002)", "9 11 2002"},
		{"Dune: Part Three (2026) 2/5", "dune 3 2026"},
		{"2.0", "2 0"},
		{"2.0 (2018) 7.8", "2 0 2018"},
		{"4/5", "4 5"},
	}
	for _, tc := range tests {
		if got := NormalizeTitle(tc.in); got != tc.want {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTitleMatches(t *testing.T) {
	tests := []struct {
		query, title string
		loose        bool
		wantMatch    bool
		wantStrong   bool
	}{
		{"Dune: Part Two", "Dune Part 2 (2024)", false, true, true},
		{"Dune: Part Two", "Dune 2 (2024)", false, true, true},
		{"Dune: Part Two", "Dune: Part Two (2024)", false, true, true},
		{"Dune: Part Two", "Dune: Part Two 2024 1080p", false, true, true},
		{"Dune: Part Two", "Dune (2021)", false, false, false},
		{"Dune: Part Two", "Dune: Part Three (2026)", false, false, false},
		{"Dune: Part Two", "Dune: Part Three (2026)", true, false, false},
		{"Dune: Part Two", "Dune (2021)", true, false, false},
		{"Dune", "Dune (2021)", false, true, true},
		{"Dune", "Dune 7.8 • 2021 • Movie", false, true, true},
		{"The Batman", "Batman (2022)", false, true, true},
		{"Batman", "The Batman (2022)", false, true, true},
		{"The Dark Knight", "Dark Knight (2008)", false, true, true},
		{"Amélie", "Amelie (2001)", false, true, true},
		{"Café Society", "Cafe Society (2016)", false, true, true},
		{"Fast & Furious", "Fast and Furious (2009)", false, true, true},
		{"Fast & Furious", "Fast Furious (2009)", false, false, false},
		{"Fast & Furious", "Fast Furious (2009)", true, true, false},
		{"Rocky II", "Rocky 2 (1979)", false, true, true},
		{"Star Wars: Episode IV - A New Hope", "Star Wars Episode 4 A New Hope (1977)", false, true, true},
		{"The Lord of the Rings: The Two Towers", "Lord of the Rings Two Towers (2002)", false, true, true},
		{"Mission: Impossible – Dead Reckoning Part One", "Mission Impossible Dead Reckoning 1 (2023)", false, true, true},
		{"Spider-Man: No Way Home", "Spider Man No Way Home (2021)", false, true, true},
		{"Spider-Man 2", "Spiderman 2 (2004)", false, true, true},
		{"Spider-Man 2", "Spider Man 2 (2004)", false, true, true},
		{"Spider-Man 2", "Iron Man 2 (2010)", false, false, false},
		{"Spider-Man 2", "Iron Man 2 (2010)", true, false, false},
		{"2.0", "2", false, false, false},
		{"2.0", "2", true, false, false},
		{"Dune 7.8", "Dune (2021)", false, true, true},
		{"WALL·E", "Wall-E (2008)", false, true, true},
		{"Harry Potter and the Sorcerer's Stone", "Harry Potter & the Sorcerer's Stone (2001)", false, true, true},
		{"Dune: Part Two", "Dune", true, false, false},
		{"Toy Story 4", "Toy Story 3", true, false, false},
		{"Toy Story 4", "Toy Story 3 (2019)", true, false, false},
		{"Toy Story 4", "Toy Story 3 — 4/5", false, false, false},
		{"Toy Story 4", "Toy Story 3 — 4/5", true, false, false},
		{"Toy Story 4", "Toy Story 4 (2019) 4/5", false, true, true},
		{"A", "A (1998)", false, true, true},
		{"2.0", "2.0", false, true, true},
		{"2.0", "2.0 (2018) 7.8", false, true, true},
	}
	for _, tc := range tests {
		match, strong := TitleMatches(tc.query, tc.title, tc.loose)
		if match != tc.wantMatch || strong != tc.wantStrong {
			t.Errorf("TitleMatches(%q, %q, loose=%v) = (%v, %v), want (%v, %v)",
				tc.query, tc.title, tc.loose, match, strong, tc.wantMatch, tc.wantStrong)
		}
	}
}

func TestSummarizeAttemptsPreservesParsedAnchorsAcrossFallbackPaths(t *testing.T) {
	// Site 1 returns 200 with 3 unmatched links on /search and 404 on remaining
	// paths; its homepage has nav links that should not inflate parsed search results.
	site1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body>
				<a href="/m/1">Alpha (2024)</a>
				<a href="/m/2">Beta (2024)</a>
				<a href="/m/3">Gamma (2024)</a>
			</body></html>`)
			return
		}
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<html><body><a href="/nav">Home</a><a href="/about">About</a></body></html>`)
			return
		}
		http.NotFound(w, r)
	}))
	defer site1.Close()

	// Site 2 returns HTTP 403 on all paths (counted as searched with 0 parsed).
	site2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer site2.Close()

	// Site 3 has an invalid URL (not searched).
	sources := []fmhy.Source{
		{Name: "ParsedZeroMatch", URL: site1.URL + "/", Order: 1},
		{Name: "BlockedSite", URL: site2.URL + "/", Order: 2},
		{Name: "BadURL", URL: "://bad", Order: 3},
	}

	cfg := DefaultConfig()
	cfg.Workers = 2
	results, attempts := Run(context.Background(), sources, "Dune: Part Two", cfg)
	if len(results) != 0 {
		t.Fatalf("expected 0 results, got %+v", results)
	}
	if len(attempts) != 3 {
		t.Fatalf("got %d attempts, want 3", len(attempts))
	}
	if attempts[0].Code != 200 || attempts[0].Anchors != 3 {
		t.Fatalf("site1 attempt = %+v, want Code=200 Anchors=3", attempts[0])
	}
	if attempts[1].Code != 403 || attempts[1].Anchors != 0 {
		t.Fatalf("site2 attempt = %+v, want Code=403 Anchors=0", attempts[1])
	}

	stats := SummarizeAttempts(attempts)
	if stats.Searched != 2 || stats.Parsed != 3 || stats.Matched != 0 {
		t.Fatalf("SummarizeAttempts = %+v, want Searched=2 Parsed=3 Matched=0", stats)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeTestSources(n int, starredIdx ...int) []fmhy.Source {
	starred := make(map[int]bool, len(starredIdx))
	for _, idx := range starredIdx {
		starred[idx] = true
	}
	sources := make([]fmhy.Source, n)
	for i := 0; i < n; i++ {
		sources[i] = fmhy.Source{
			Name:    fmt.Sprintf("Site-%03d", i),
			URL:     fmt.Sprintf("https://site-%03d.example/", i),
			Starred: starred[i],
			Order:   i,
		}
	}
	return sources
}

func newHTTPResponse(status int, body string) *http.Response {
	recorder := httptest.NewRecorder()
	recorder.WriteHeader(status)
	_, _ = recorder.WriteString(body)
	return recorder.Result()
}

func TestSelectSourcesAndBuildWaves(t *testing.T) {
	sources := makeTestSources(250, 180, 5, 220)

	all := SelectSources(sources, 0)
	if len(all) != 250 {
		t.Fatalf("SelectSources(all, 0) = %d, want 250", len(all))
	}
	if all[0].Name != "Site-005" || all[1].Name != "Site-180" || all[2].Name != "Site-220" {
		t.Fatalf("starred order = [%s %s %s], want relative starred order", all[0].Name, all[1].Name, all[2].Name)
	}
	if all[3].Starred {
		t.Fatalf("expected unstarred source at index 3, got %+v", all[3])
	}

	capped := SelectSources(sources, 10)
	if len(capped) != 10 {
		t.Fatalf("SelectSources(all, 10) = %d, want 10", len(capped))
	}
	if !capped[0].Starred || !capped[1].Starred || !capped[2].Starred {
		t.Fatalf("capped selection did not prioritize starred sources: %+v", capped[:3])
	}

	waves := BuildWaves(all, 100)
	if len(waves) != 4 {
		t.Fatalf("BuildWaves = %d waves, want 4 (3 starred + 100 + 100 + 47)", len(waves))
	}
	wantSizes := []int{3, 100, 100, 47}
	for i, want := range wantSizes {
		if len(waves[i]) != want {
			t.Errorf("wave[%d] len = %d, want %d", i, len(waves[i]), want)
		}
	}
}

func TestRunWavesSearchesBeyondFirst150Sources(t *testing.T) {
	sources := makeTestSources(200)
	var queried atomic.Int32

	cfg := DefaultConfig()
	cfg.Workers = 8
	cfg.Timeout = time.Second
	cfg.Limit = 5
	cfg.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "site-185.example" && req.URL.Path == "/search" {
			queried.Add(1)
			return newHTTPResponse(200, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`), nil
		}
		return newHTTPResponse(404, ""), nil
	})

	results, _ := RunWaves(context.Background(), sources, "Dune", cfg)
	if len(results) != 1 || results[0].Site != "Site-185" {
		t.Fatalf("RunWaves results = %+v, want match from Site-185 (>150)", results)
	}
	if queried.Load() != 1 {
		t.Fatalf("Site-185 queried %d times, want 1", queried.Load())
	}
}

func TestRunWavesStopsEarlyOnceLimitReached(t *testing.T) {
	// Put 10 starred sources at indexes beyond 150, plus 200 unstarred sources.
	sources := makeTestSources(210, 160, 161, 162, 163, 164, 165, 166, 167, 168, 169)
	var unstarredHits atomic.Int32

	cfg := DefaultConfig()
	cfg.Workers = 8
	cfg.Timeout = time.Second
	cfg.Limit = 5
	cfg.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var idx int
		if _, err := fmt.Sscanf(req.URL.Host, "site-%03d.example", &idx); err == nil {
			if idx >= 160 && idx <= 169 {
				if req.URL.Path == "/search" {
					return newHTTPResponse(200, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`), nil
				}
				return newHTTPResponse(404, ""), nil
			}
			unstarredHits.Add(1)
		}
		return newHTTPResponse(404, ""), nil
	})

	results, _ := RunWaves(context.Background(), sources, "Dune", cfg)
	if len(results) != 5 {
		t.Fatalf("got %d results, want 5", len(results))
	}
	if unstarredHits.Load() != 0 {
		t.Fatalf("unstarred waves were hit %d times after starred wave already met limit", unstarredHits.Load())
	}
}

func TestRunWavesRespectsDeadlineOnSlowNetwork(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
			fmt.Fprint(w, `<html><body>too late</body></html>`)
		}
	}))
	defer slow.Close()

	sources := make([]fmhy.Source, 200)
	for i := range sources {
		sources[i] = fmhy.Source{Name: fmt.Sprintf("Slow-%d", i), URL: slow.URL + "/", Order: i}
	}

	cfg := DefaultConfig()
	cfg.Workers = 8
	cfg.Timeout = 5 * time.Second
	cfg.Limit = 5

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _ = RunWaves(ctx, sources, "Dune", cfg)
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("RunWaves took %v on slow network, want < 1s", elapsed)
	}
}

func TestRunWavesRespectsShouldStopCallback(t *testing.T) {
	// Simulate 200 sources where wave 1 (starred 0..4) finds 5 matching hosts
	// and ShouldStop stops before wave 2 runs.
	sources := makeTestSources(200, 0, 1, 2, 3, 4)
	var wave2Hits atomic.Int32

	cfg := DefaultConfig()
	cfg.Workers = 8
	cfg.Timeout = time.Second
	cfg.NoDedupe = true
	cfg.ShouldStop = func(results []Result) bool {
		return len(DedupeByHost(results)) >= 5
	}
	cfg.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var idx int
		if _, err := fmt.Sscanf(req.URL.Host, "site-%03d.example", &idx); err == nil {
			if idx < 5 && req.URL.Path == "/search" {
				return newHTTPResponse(200, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`), nil
			}
			if idx >= 5 {
				wave2Hits.Add(1)
			}
		}
		return newHTTPResponse(404, ""), nil
	})

	results, _ := RunWaves(context.Background(), sources, "Dune", cfg)
	if len(DedupeByHost(results)) != 5 {
		t.Fatalf("got %d distinct hosts, want 5", len(DedupeByHost(results)))
	}
	if wave2Hits.Load() != 0 {
		t.Fatalf("wave 2 was hit %d times after ShouldStop returned true", wave2Hits.Load())
	}
}
