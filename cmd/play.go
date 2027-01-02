package cmd

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/imdb"
	"github.com/sakshamcozykun/kamui/internal/library"
	movieresolver "github.com/sakshamcozykun/kamui/internal/movie"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/search"
)

// playCmd is the "play" subcommand.
var playSubtitle string

var playCmd = &cobra.Command{
	Use:   "play [title]",
	Short: "Search and play a title in mpv",
	Long: `kamui play looks up a movie on IMDb, resolves a stream natively and
plays it in mpv.

If the native resolver cannot prepare a stream, Kamui falls back to searching
live sources and trying yt-dlp extraction, then prints browser links.

Examples:
  kamui play "toy story 4"
  kamui play --pick "toy story 4"   # show list and choose
  kamui play --subtitle "Dune.srt" "Dune"
  kamui --max 10 play "dune part two"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return playQuery(strings.Join(args, " "), playSubtitle)
	},
}

func init() {
	rootCmd.AddCommand(playCmd)
	playCmd.Flags().IntVar(&playMax, "max", playMax, "maximum number of sources to search (0 = all)")
	playCmd.Flags().IntVar(&playWorkers, "workers", playWorkers, "how many sites to search at once")
	playCmd.Flags().DurationVar(&playTimeout, "timeout", playTimeout, "per-site timeout")
	playCmd.Flags().BoolVar(&playPick, "pick", playPick, "show a list and ask which one to play")
	playCmd.Flags().BoolVar(&playDebug, "debug", playDebug, "show what each site did")
	playCmd.Flags().BoolVar(&playRefresh, "refresh", playRefresh, "ignore cached search and probe results")
	playCmd.Flags().StringVar(&playSubtitle, "subtitle", "", "local subtitle file to load in mpv")
}

// playQuery is shared by "kamui play ..." and "kamui library play".
func playQuery(title, subtitle string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("usage: kamui [title]")
	}
	subtitle, err := player.ResolveSubtitle(subtitle)
	if err != nil {
		return err
	}
	recordHistory(title)

	// Step 1: resolve title to an IMDB ID via IMDB's public suggestion API.
	fmt.Fprintf(os.Stderr, "looking up %q...\n", title)
	imdbClient := imdb.NewClient()
	movies, err := imdbClient.Search(context.Background(), title)
	if err != nil {
		return fmt.Errorf("imdb lookup failed: %w", err)
	}
	if len(movies) == 0 {
		return fmt.Errorf("no movie found for %q", title)
	}

	movie := movies[0]
	if err := imdbClient.Details(context.Background(), &movie); err != nil {
		fmt.Fprintf(os.Stderr, "IMDb metadata unavailable: %v\n", err)
	}
	printMovieCard(movie)
	if len(movies) > 1 {
		movie, err = chooseMovie(movies)
		if err != nil {
			return err
		}
		if err := imdbClient.Details(context.Background(), &movie); err != nil {
			fmt.Fprintf(os.Stderr, "IMDb metadata unavailable: %v\n", err)
		}
		printMovieCard(movie)
	}

	imdbID := movie.ID

	// Step 2: resolve the movie to a stream and play it in mpv.
	fmt.Fprintf(os.Stderr, "resolving %s (%d) in mpv...\n", movie.Title, movie.Year)
	resolveCtx, cancelResolve := context.WithTimeout(context.Background(), 90*time.Second)
	playback, resolveErr := movieresolver.Resolve(resolveCtx, movieresolver.Target{
		IMDBID: imdbID,
		Title:  movie.Title,
		Year:   movie.Year,
	})
	cancelResolve()
	if resolveErr == nil {
		defer playback.Close()
		playTitle := movie.Title
		if movie.Year > 0 {
			playTitle = fmt.Sprintf("%s (%d)", movie.Title, movie.Year)
		}
		fmt.Fprintf(os.Stderr, "playing: %s\n", playTitle)
		if err := player.Play(context.Background(), playback.URL, playTitle, subtitle); err != nil {
			fmt.Fprintf(os.Stderr, "playback failed: %v\n", err)
		} else {
			return nil
		}
	} else {
		fmt.Fprintf(os.Stderr, "native movie resolver failed: %v\n", resolveErr)
	}

	// Step 3: fall back to generic site search and yt-dlp extraction.
	fmt.Fprintln(os.Stderr, "falling back to generic search...")
	searchTitle := title
	if strings.TrimSpace(movie.Title) != "" {
		searchTitle = movie.Title
	}
	searchResults, err := fallbackPlaySearch(searchTitle)
	if err != nil {
		return err
	}
	if len(searchResults) == 0 {
		return fmt.Errorf("no playable stream found")
	}

	for i := 0; i < len(searchResults); i++ {
		r := searchResults[i]
		fmt.Fprintf(os.Stderr, "trying: %s — %s\n", r.Site, r.Title)

		streamURL, err := player.Extract(context.Background(), r.URL, 30*time.Second)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  yt-dlp cannot extract (JavaScript site)\n")
			fmt.Fprintf(os.Stderr, "  Browser link: %s\n", r.URL)
			continue
		}

		fmt.Fprintf(os.Stderr, "playing: %s\n", r.Title)
		if err := player.Play(context.Background(), streamURL, r.Title, subtitle); err != nil {
			fmt.Fprintf(os.Stderr, "  playback failed: %v\n", err)
			fmt.Fprintf(os.Stderr, "Browser link: %s\n", r.URL)
			continue
		}
		fmt.Fprintf(os.Stderr, "playing: %s (%d)\n", movie.Title, movie.Year)
		return nil
	}

	fmt.Fprintln(os.Stderr, "\nNo direct stream could be extracted. All results are JavaScript-rendered sites.")
	fmt.Fprintln(os.Stderr, "Open one of these browser links instead:")
	for i, r := range searchResults {
		fmt.Fprintf(os.Stderr, "  %d. %s — %s\n     %s\n", i+1, r.Site, r.Title, r.URL)
	}
	return fmt.Errorf("no playable stream found")
}

// yearRe extracts a 4-digit year from a search result title.
var yearRe = regexp.MustCompile(`\b(19|20)\d{2}\b`)

// parenYearRe extracts a 4-digit year written inside parentheses, which is
// how result titles usually carry release-year metadata.
var parenYearRe = regexp.MustCompile(`\((19|20)\d{2}\)`)

// sequelRe matches sequel indicators in titles.
var sequelRe = regexp.MustCompile(`(?i)\b(part\s*[234]|part\s*(two|three|four|five)|[234]\s*:|\bII\b|\bIII\b|\bIV\b|sequel)\b`)

// filterByMovie filters search results to match a specific movie (title + year).
// It excludes sequels when the target is not itself a sequel, and filters by
// the selected year so "Dune (2021)" returns Dune Part 1, not Part 2/3.
//
// A strict pass runs first, using normalized title tokens and the exact year.
// If it finds nothing, a tolerant pass allows the loose token matcher and a
// year within one year when the title match is strong. The second return value
// reports whether the tolerant pass produced the results.
func filterByMovie(results []search.Result, movie imdb.Movie) ([]search.Result, bool) {
	strict := filterMoviePass(results, movie, false)
	// A year-less result can pass the strict pass on title alone. If no
	// strict result carries the target year, the tolerant pass must still
	// run, otherwise a single decoy blocks the year tolerance.
	if hasYearBearingResult(strict) {
		return strict, false
	}
	if out := filterMoviePass(results, movie, true); len(out) > 0 {
		return out, true
	}
	if len(strict) > 0 {
		return strict, false
	}
	return []search.Result{}, false
}

func hasYearBearingResult(results []search.Result) bool {
	for _, r := range results {
		if _, ok := releaseYear(r.Title); ok {
			return true
		}
	}
	return false
}

func filterMoviePass(results []search.Result, movie imdb.Movie, tolerant bool) []search.Result {
	out := make([]search.Result, 0, len(results))
	targetIsSequel := isSequelTitle(movie.Title)

	for _, r := range results {
		// Skip non-media domains (GitHub, Wikipedia, etc.) and person pages.
		if u, err := url.Parse(r.URL); err == nil && (isNonMediaHost(u.Hostname()) || isPersonPath(u.Path)) {
			continue
		}

		// Skip sequels when the target is the original film.
		if !targetIsSequel && (isSequelTitle(r.Title) || hasSequelAfterTitle(movie.Title, r.Title)) {
			continue
		}

		// Compare normalized title tokens instead of raw substrings, so
		// punctuation, diacritics, articles and "Part Two"/"2" variants do not
		// block a match.
		matched, strong := search.TitleMatches(movie.Title, r.Title, tolerant)
		if !matched {
			continue
		}

		// Years must match exactly in the strict pass. The tolerant pass also
		// accepts year-1 .. year+1, but only for a strong title match.
		if year, ok := releaseYear(r.Title); ok {
			if tolerant {
				if year != movie.Year && (absInt(year-movie.Year) > 1 || !strong) {
					continue
				}
			} else if year != movie.Year {
				continue
			}
		}

		out = append(out, r)
	}
	return out
}

// isPersonPath reports whether the URL path points at a person page, which is
// not a playable media result.
func isPersonPath(path string) bool {
	path = strings.ToLower(path)
	return path == "/person" || strings.HasPrefix(path, "/person/") || strings.Contains(path, "/person/")
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// releaseYear returns the release year of a result title. Titles such as
// "1917 (2019)" or "Blade Runner 2049 (2017)" carry a year-like number of
// their own, so a year written in parentheses is preferred. Only when no
// parenthesized year exists does it fall back to the last year in the title.
func releaseYear(title string) (int, bool) {
	if matches := parenYearRe.FindAllString(title, -1); len(matches) > 0 {
		last := matches[len(matches)-1]
		yearStr := yearRe.FindString(last)
		year, err := strconv.Atoi(yearStr)
		if err != nil {
			return 0, false
		}
		return year, true
	}
	matches := yearRe.FindAllString(title, -1)
	if len(matches) == 0 {
		return 0, false
	}
	year, err := strconv.Atoi(matches[len(matches)-1])
	if err != nil {
		return 0, false
	}
	return year, true
}

// isSequelTitle reports whether title looks like a sequel. It keeps the
// existing sequel markers and also spots a trailing sequel number such as
// "Dune 2 (2024)" after normalization.
func isSequelTitle(title string) bool {
	if sequelRe.MatchString(title) {
		return true
	}
	tokens := strings.Fields(search.NormalizeTitle(title))
	for len(tokens) > 0 && isReleaseYearToken(tokens[len(tokens)-1]) {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) < 2 {
		return false
	}
	last := tokens[len(tokens)-1]
	return len(last) == 1 && last[0] >= '2' && last[0] <= '9'
}

// hasSequelAfterTitle reports whether the normalized candidate continues the
// normalized target title with a sequel number, as in "Dune 2". A pair of
// single digits such as "7 8" from "Dune 7.8" is a rating, not a sequel.
func hasSequelAfterTitle(targetTitle, candidateTitle string) bool {
	target := contentTokens(targetTitle)
	candidate := contentTokens(candidateTitle)
	if len(target) == 0 || len(candidate) <= len(target) {
		return false
	}
	for i := range target {
		if candidate[i] != target[i] {
			return false
		}
	}
	next := candidate[len(target)]
	if len(next) != 1 || next[0] < '2' || next[0] > '9' {
		return false
	}
	if len(candidate) > len(target)+1 {
		after := candidate[len(target)+1]
		if len(after) == 1 && after[0] >= '0' && after[0] <= '9' {
			return false
		}
	}
	return true
}

func contentTokens(s string) []string {
	fields := strings.Fields(search.NormalizeTitle(s))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		switch field {
		case "the", "a", "an":
			continue
		}
		out = append(out, field)
	}
	return out
}

func isReleaseYearToken(tok string) bool {
	if len(tok) != 4 {
		return false
	}
	year, err := strconv.Atoi(tok)
	return err == nil && year >= 1900 && year <= 2035
}

func selectQuery(title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("usage: kamui <title>")
	}
	recordHistory(title)
	metaClient := imdb.NewClient()
	movies, metaErr := metaClient.Search(context.Background(), title)
	var selectedMovie *imdb.Movie
	if metaErr != nil {
		fmt.Fprintf(os.Stderr, "Movie metadata unavailable: %v\n", metaErr)
	} else if len(movies) > 0 {
		movie := movies[0]
		if len(movies) > 1 {
			movie, metaErr = chooseMovie(movies)
			if metaErr != nil {
				return metaErr
			}
		}
		if err := metaClient.Details(context.Background(), &movie); err != nil {
			fmt.Fprintf(os.Stderr, "IMDb rating lookup failed: %v\n", err)
		}
		printMovieCard(movie)
		selectedMovie = &movie
	}
	// Use IMDb's spelling of the title. It fixes omitted letters ("lafzo")
	// and hyphenation ("spiderman") before the title is sent to site search.
	searchTitle := title
	if selectedMovie != nil && strings.TrimSpace(selectedMovie.Title) != "" {
		searchTitle = selectedMovie.Title
	}
	return selectBrowserLinks(searchTitle, selectedMovie)
}

func fallbackPlaySearch(searchTitle string) ([]search.Result, error) {
	cfg := search.DefaultConfig()
	cfg.Workers = 32
	cfg.Timeout = 3 * time.Second
	cfg.Limit = 10
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d sites checked\n", done, total)
		}
	}

	report, err := cachedVideoSearch(cachedSearchRequest{
		Command: "play",
		Query:   searchTitle,
		Max:     playMax,
		Refresh: playRefresh,
		Config:  cfg,
		OnSearch: func(_ []fmhy.Source, alive []fmhy.Source) {
			fmt.Fprintf(os.Stderr, "searching %d live sites for %q...\n", len(alive), searchTitle)
		},
	})
	opts := zeroResultOptions{
		Command:  "play",
		Query:    searchTitle,
		Max:      playMax,
		Refresh:  playRefresh,
		Debug:    playDebug,
		Subtitle: playSubtitle,
	}
	if err != nil {
		if report.Stats.Sources > 0 || report.Stats.Selected > 0 {
			printZeroResultReport(os.Stderr, opts, report.Stats)
		}
		return nil, err
	}
	if playDebug && (len(report.Results) > 0 || report.Cached) {
		printSearchDebug(os.Stderr, report, false)
	} else if playDebug {
		printSearchAttempts(os.Stderr, report.Attempts)
	}
	if len(report.Results) == 0 {
		printZeroResultReport(os.Stderr, opts, report.Stats)
	}
	return report.Results, nil
}

func selectBrowserLinks(searchTitle string, selectedMovie *imdb.Movie) error {
	fmt.Fprintf(os.Stderr, "Searching browser links for %q...\n", searchTitle)
	const topResults = 5
	cfg := search.DefaultConfig()
	cfg.Workers = 24
	cfg.Timeout = 3 * time.Second
	cfg.Limit = 0       // filter by movie/year and host-dedupe after gathering across waves
	cfg.NoDedupe = true // dedupe AFTER filtering by movie/year
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d sites checked\n", done, total)
		}
	}

	var (
		movieFilter bool
		movieYear   int
	)
	if selectedMovie != nil {
		movieFilter = true
		movieYear = selectedMovie.Year
	}

	report, err := cachedVideoSearch(cachedSearchRequest{
		Command:     "select",
		Query:       searchTitle,
		Max:         playMax,
		MovieFilter: movieFilter,
		MovieYear:   movieYear,
		Refresh:     playRefresh,
		Config:      cfg,
		ShouldStop: func(merged []search.Result) bool {
			if selectedMovie != nil {
				strict := filterMoviePass(merged, *selectedMovie, false)
				return hasYearBearingResult(strict) && len(search.DedupeByHost(strict)) >= topResults
			}
			return len(search.DedupeByHost(merged)) >= topResults
		},
		OnLoading: func() {
			fmt.Fprintln(os.Stderr, "Loading source catalogue...")
		},
		OnSearch: func(sources, _ []fmhy.Source) {
			fmt.Fprintf(os.Stderr, "Searching %d sites for %q...\n", len(sources), searchTitle)
		},
	})
	opts := zeroResultOptions{
		Command:    "select",
		Query:      searchTitle,
		Movie:      selectedMovie,
		Max:        playMax,
		Refresh:    playRefresh,
		Debug:      playDebug,
		PosterMode: posterModeFlag,
	}
	if err != nil {
		if report.Stats.Sources > 0 || report.Stats.Selected > 0 {
			printZeroResultReport(os.Stderr, opts, report.Stats)
		}
		return err
	}
	if len(report.Results) == 0 {
		if playDebug {
			printSearchAttempts(os.Stderr, report.Attempts)
		}
		printZeroResultReport(os.Stderr, opts, report.Stats)
		return fmt.Errorf("no results for %q", searchTitle)
	}

	results := report.Results
	// Filter results to match the selected movie (year + title), then dedupe
	// by host. This order matters: a site may have both Dune 1 and Dune 2 pages,
	// and we want the Dune 1 page, not just the highest-scored one.
	if selectedMovie != nil {
		filtered, tolerant := filterByMovie(results, *selectedMovie)
		report.Stats.Filtered = len(filtered)
		if len(filtered) > 0 {
			if tolerant {
				fmt.Fprintf(os.Stderr, "No exact title and year match for %s (%d); using tolerant title/year matches.\n", selectedMovie.Title, selectedMovie.Year)
			}
			fmt.Fprintf(os.Stderr, "Filtered to %d results matching %s (%d)...\n", len(filtered), selectedMovie.Title, selectedMovie.Year)
			results = search.DedupeByHost(filtered)
		} else {
			fmt.Fprintf(os.Stderr, "No exact matches for %s (%d); showing all results.\n", selectedMovie.Title, selectedMovie.Year)
			results = search.DedupeByHost(results)
		}
	} else {
		results = search.DedupeByHost(results)
		report.Stats.Filtered = len(results)
	}
	if playDebug {
		printSearchDebug(os.Stderr, report, selectedMovie != nil)
	}

	// Show top 5 results from different providers.
	if len(results) > topResults {
		results = results[:topResults]
	}
	for i, r := range results {
		fmt.Fprintf(os.Stdout, "%d. %s — %s\n   %s\n", i+1, r.Site, r.Title, r.URL)
	}
	return nil
}

func recordHistory(title string) {
	if s, err := library.New(); err == nil {
		_ = s.Add("history", title)
	}
}

func chooseMovie(movies []imdb.Movie) (imdb.Movie, error) {
	fmt.Fprintf(os.Stderr, "Found %d matches; choose the movie (0 to cancel):\n", len(movies))
	for i, m := range movies {
		fmt.Fprintf(os.Stderr, "  %d. %s (%d) %s\n", i+1, m.Title, m.Year, m.ID)
	}
	fmt.Fprint(os.Stderr, "Choice: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return imdb.Movie{}, fmt.Errorf("read movie choice: %w", err)
	}
	choice, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || choice < 1 || choice > len(movies) {
		return imdb.Movie{}, fmt.Errorf("movie selection cancelled or invalid")
	}
	return movies[choice-1], nil
}
