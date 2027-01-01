package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/imdb"
	"github.com/sakshamcozykun/kamui/internal/probe"
	"github.com/sakshamcozykun/kamui/internal/search"
)

var (
	searchSection string
	searchRefresh bool
	searchWorkers int
	searchTimeout time.Duration
	searchLimit   int
	searchMax     int
	searchDebug   bool
	searchJSON    bool
)

var searchCmd = &cobra.Command{
	Use:   "search [flags] <title>",
	Short: "Search reachable sources in parallel",
	RunE:  runSearch,
}

func init() {
	rootCmd.AddCommand(searchCmd)
	searchCmd.Flags().StringVar(&searchSection, "section", "", "only search sections containing this text")
	searchCmd.Flags().BoolVar(&searchRefresh, "refresh", false, "ignore cached search and probe results")
	searchCmd.Flags().IntVar(&searchWorkers, "workers", 32, "how many sites to search at once")
	searchCmd.Flags().DurationVar(&searchTimeout, "timeout", 8*time.Second, "per-request timeout")
	searchCmd.Flags().IntVar(&searchLimit, "limit", 25, "maximum results to show")
	searchCmd.Flags().IntVar(&searchMax, "max", 0, "only use the first N sources (0 = all)")
	searchCmd.Flags().BoolVar(&searchDebug, "debug", false, "show what each site did")
	searchCmd.Flags().BoolVar(&searchJSON, "json", false, "print raw JSON instead of a table")
}

type cachedSearchRequest struct {
	Command    string
	Query      string
	Section    string
	Max        int
	SourceCap  int
	Refresh    bool
	Config     search.Config
	OnLoading  func()
	OnChecking func(sources []fmhy.Source)
	OnSearch   func(sources, alive []fmhy.Source)
}

func cachedVideoSearch(req cachedSearchRequest) (search.Report, error) {
	cache := newSearchCache()
	dir := cacheDir()
	scope := search.CacheScope{
		Command:   req.Command,
		Section:   req.Section,
		Max:       req.Max,
		Limit:     req.Config.Limit,
		NoDedupe:  req.Config.NoDedupe,
		Catalogue: catalogueFingerprint(dir),
	}
	if req.Refresh {
		_ = cache.Delete(scope, req.Query)
	} else if cached, age, ok := cache.Load(scope, req.Query); ok {
		fmt.Fprintf(os.Stderr, "using cached results from %s\n", search.FormatAge(age))
		return search.Report{
			Results: cached,
			Stats:   search.Stats{Matched: len(cached), Filtered: len(cached)},
		}, nil
	}

	if req.OnLoading != nil {
		req.OnLoading()
	}
	all, err := loadVideoSources()
	if err != nil {
		return search.Report{}, err
	}
	sources := filter(all, req.Section, false)
	if req.Max > 0 && len(sources) > req.Max {
		sources = sources[:req.Max]
	}
	if req.SourceCap > 0 && len(sources) > req.SourceCap {
		sources = sources[:req.SourceCap]
	}

	stats := search.Stats{
		Sources:  len(all),
		Selected: len(sources),
	}
	if len(sources) == 0 {
		return search.Report{Stats: stats}, fmt.Errorf("no sources matched")
	}

	if req.OnChecking != nil {
		req.OnChecking(sources)
	}
	alive := probeAliveSources(sources, req.Refresh)
	stats.Alive = len(alive)
	if len(alive) == 0 {
		return search.Report{Stats: stats}, fmt.Errorf("no live sources found; run 'kamui probe --refresh' first")
	}
	if req.OnSearch != nil {
		req.OnSearch(sources, alive)
	}

	cfg := req.Config
	searchCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	results, attempts := search.Run(searchCtx, alive, req.Query, cfg)
	// Fast searches often miss slow sites. If there are no matches, retry the
	// full selected set with a longer per-request timeout, including sites the
	// quick availability probe classified as dead.
	if len(results) == 0 {
		fmt.Fprintln(os.Stderr, "no matches yet; retrying sources with a 15s timeout...")
		cfg.Timeout = 15 * time.Second
		retryCtx, cancelRetry := context.WithTimeout(context.Background(), 2*time.Minute)
		results, attempts = search.Run(retryCtx, sources, req.Query, cfg)
		cancelRetry()
	}

	attemptStats := search.SummarizeAttempts(attempts)
	stats.Searched = attemptStats.Searched
	stats.Parsed = attemptStats.Parsed
	stats.Matched = attemptStats.Matched
	stats.Filtered = len(results)

	if len(results) > 0 {
		scope.Catalogue = catalogueFingerprint(dir)
		if err := cache.Save(scope, req.Query, results); err != nil {
			fmt.Fprintf(os.Stderr, "kamui: could not cache search results: %v\n", err)
		}
	}
	return search.Report{Results: results, Attempts: attempts, Stats: stats}, nil
}

func runSearch(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return fmt.Errorf("usage: kamui search [flags] <title>")
	}

	// Search enough sources to find cross-provider diversity.
	const maxSearchSources = 200
	cfg := search.DefaultConfig()
	cfg.Workers = searchWorkers
	cfg.Timeout = searchTimeout
	cfg.Limit = searchLimit
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d sites checked\n", done, total)
		}
	}

	report, err := cachedVideoSearch(cachedSearchRequest{
		Command:   "search",
		Query:     query,
		Section:   searchSection,
		Max:       searchMax,
		SourceCap: maxSearchSources,
		Refresh:   searchRefresh,
		Config:    cfg,
		OnLoading: func() {
			fmt.Fprintf(os.Stderr, "loading source catalogue for %q...\n", query)
		},
		OnChecking: func(sources []fmhy.Source) {
			fmt.Fprintf(os.Stderr, "checking %d sources for availability...\n", len(sources))
		},
		OnSearch: func(_ []fmhy.Source, alive []fmhy.Source) {
			fmt.Fprintf(os.Stderr, "searching %d live sites...\n", len(alive))
			fmt.Fprintf(os.Stderr, "searching %d live sites for %q...\n", len(alive), query)
		},
	})

	opts := zeroResultOptions{
		Command: "search",
		Query:   query,
		Section: searchSection,
		Max:     searchMax,
		Workers: searchWorkers,
		Timeout: searchTimeout,
		Limit:   searchLimit,
		Refresh: searchRefresh,
		Debug:   searchDebug,
	}

	if err != nil {
		if report.Stats.Sources > 0 || report.Stats.Selected > 0 {
			printZeroResultReport(os.Stderr, opts, report.Stats)
		}
		return err
	}

	if searchDebug && len(report.Results) > 0 {
		printSearchDebug(os.Stderr, report.Stats, report.Attempts, false)
	} else if searchDebug {
		printSearchAttempts(os.Stderr, report.Attempts)
	}

	if searchJSON {
		if len(report.Results) == 0 {
			printZeroResultReport(os.Stderr, opts, report.Stats)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report.Results)
	}
	if len(report.Results) == 0 {
		printZeroResultReport(os.Stderr, opts, report.Stats)
		return fmt.Errorf("no results for %q", query)
	}

	printSearch(report.Results)
	return nil
}

func aliveSources(sources []fmhy.Source, refresh bool) ([]fmhy.Source, error) {
	out := probeAliveSources(sources, refresh)
	if len(out) == 0 {
		return nil, fmt.Errorf("no live sources found; run 'kamui probe --refresh' first")
	}
	return out, nil
}

func probeAliveSources(sources []fmhy.Source, refresh bool) []fmhy.Source {
	path := ""
	if dir := cacheDir(); dir != "" {
		path = filepath.Join(dir, "probe.json")
	}

	results, ok := probe.Load(path, probeTTL)
	if !ok || refresh {
		// No usable cache — probe all sources fresh.
		cfg := probe.DefaultConfig()
		results = probe.Run(context.Background(), sources, cfg)
		if err := probe.Save(path, results); err != nil {
			fmt.Fprintf(os.Stderr, "kamui: could not cache probe results: %v\n", err)
		}
		_ = newSearchCache().Invalidate()
	} else {
		// Cache exists but may not cover all sources. Probe any missing ones.
		cachedByHost := make(map[string]probe.Result, len(results))
		for _, r := range results {
			cachedByHost[r.Source.Host()] = r
		}

		var missing []fmhy.Source
		for _, s := range sources {
			if _, ok := cachedByHost[s.Host()]; !ok {
				missing = append(missing, s)
			}
		}
		if len(missing) > 0 {
			fmt.Fprintf(os.Stderr, "probing %d uncached sources...\n", len(missing))
			cfg := probe.DefaultConfig()
			cfg.Timeout = 12 * time.Second // some sites (movy.sx) are slow
			cfg.Workers = 16
			newResults := probe.Run(context.Background(), missing, cfg)
			results = append(results, newResults...)
			if err := probe.Save(path, results); err != nil {
				fmt.Fprintf(os.Stderr, "kamui: could not cache probe results: %v\n", err)
			}
		}
	}

	live := make(map[string]bool, len(results))
	for _, r := range results {
		if r.Status == probe.Alive {
			live[r.Source.Host()] = true
		}
	}

	out := make([]fmhy.Source, 0, len(live))
	for _, s := range sources {
		if live[s.Host()] {
			out = append(out, s)
		}
	}
	return out
}

type zeroResultOptions struct {
	Command    string
	Query      string
	Movie      *imdb.Movie
	Section    string
	Max        int
	Workers    int
	Timeout    time.Duration
	Limit      int
	Refresh    bool
	Debug      bool
	Subtitle   string
	PosterMode string
	Lang       string
	Quality    string
}

func formatStageCounters(stats search.Stats, hasFilter bool) string {
	line1 := fmt.Sprintf("  %d sources -> %d selected -> %d alive -> %d searched",
		stats.Sources, stats.Selected, stats.Alive, stats.Searched)
	if hasFilter {
		if stats.Matched > 0 && stats.Filtered == 0 {
			return fmt.Sprintf("%s\n  %d results parsed, %d matched title, 0 matched the title/year filter",
				line1, stats.Parsed, stats.Matched)
		}
		return fmt.Sprintf("%s\n  %d results parsed, %d matched the title/year filter",
			line1, stats.Parsed, stats.Filtered)
	}
	return fmt.Sprintf("%s\n  %d results parsed, %d matched",
		line1, stats.Parsed, stats.Matched)
}

func printSearchAttempts(w io.Writer, attempts []search.Attempt) {
	if w == nil {
		return
	}
	for _, a := range attempts {
		fmt.Fprintf(w, "  %-28s code=%-4s anchors=%-4s matched=%-3s via=%-10s %s\n",
			a.Host, itoa(a.Code), itoa(a.Anchors), itoa(a.Matched), a.Via, a.Err)
	}
}

func printSearchDebug(w io.Writer, stats search.Stats, attempts []search.Attempt, hasFilter bool) {
	if w == nil {
		return
	}
	printSearchAttempts(w, attempts)
	fmt.Fprintln(w, formatStageCounters(stats, hasFilter))
}

func printZeroResultReport(w io.Writer, opts zeroResultOptions, stats search.Stats) {
	if w == nil {
		return
	}
	fmt.Fprint(w, formatZeroResultReport(opts, stats))
}

func formatZeroResultReport(opts zeroResultOptions, stats search.Stats) string {
	var b strings.Builder
	b.WriteString(formatZeroResultHeader(opts))
	b.WriteByte('\n')
	b.WriteString(formatStageCounters(stats, opts.Movie != nil))
	b.WriteByte('\n')

	tryCmd, orCmd := suggestZeroResultCommands(opts, stats)
	if tryCmd != "" {
		fmt.Fprintf(&b, "  try: %s\n", tryCmd)
	}
	if orCmd != "" {
		fmt.Fprintf(&b, "  or:  %s\n", orCmd)
	}
	return b.String()
}

func formatZeroResultHeader(opts zeroResultOptions) string {
	switch opts.Command {
	case "select":
		if opts.Movie != nil && opts.Movie.Year > 0 {
			return fmt.Sprintf("no browser links matched %q (%d)", opts.Query, opts.Movie.Year)
		}
		return fmt.Sprintf("no browser links matched %q", opts.Query)
	case "play":
		return fmt.Sprintf("no playable links matched %q", opts.Query)
	default:
		return fmt.Sprintf("no results matched %q", opts.Query)
	}
}

func suggestZeroResultCommands(opts zeroResultOptions, stats search.Stats) (tryCmd, orCmd string) {
	debugCmd := ""
	if !opts.Debug && stats.Selected > 0 {
		if opts.Command == "pick" {
			debugCmd = buildSearchCommand("kamui search", opts, false, false, true, true)
		} else {
			debugCmd = buildCurrentDebugCommand(opts)
		}
	}

	switch {
	case stats.Selected == 0 && opts.Section != "":
		tryCmd = buildSearchCommand("kamui search", opts, opts.Max > 0, false, true, false)
		orCmd = "kamui sources"
		return tryCmd, orCmd
	case stats.Alive == 0 && !opts.Refresh:
		tryCmd = "kamui probe --refresh"
		if opts.Section != "" {
			tryCmd += " --section " + quoteCLIFlagValue(opts.Section)
		}
		return tryCmd, debugCmd
	case stats.Alive == 0 && opts.Refresh:
		return "kamui sources", debugCmd
	case stats.Selected < stats.Sources:
		if opts.Command == "play" && opts.Max > 0 {
			tryCmd = buildPlayCommand(opts, true, false)
		} else {
			tryCmd = buildSearchCommand("kamui search", opts, true, false, false, false)
		}
		return tryCmd, debugCmd
	case stats.Searched < stats.Alive && (opts.Timeout <= 0 || opts.Timeout < 15*time.Second):
		tryCmd = buildSearchCommand("kamui search", opts, false, true, false, false)
		return tryCmd, debugCmd
	case !opts.Refresh && stats.Alive < stats.Selected:
		tryCmd = "kamui probe --refresh"
		if opts.Section != "" {
			tryCmd += " --section " + quoteCLIFlagValue(opts.Section)
		}
		return tryCmd, debugCmd
	case !opts.Refresh:
		if opts.Command == "play" {
			tryCmd = buildPlayCommand(opts, false, true)
		} else {
			optsCopy := opts
			optsCopy.Refresh = true
			tryCmd = buildSearchCommand("kamui search", optsCopy, opts.Command != "search" && opts.Max > 0, false, false, false)
		}
		return tryCmd, debugCmd
	default:
		return "kamui select " + strconv.Quote(opts.Query), debugCmd
	}
}

func buildCurrentDebugCommand(opts zeroResultOptions) string {
	switch opts.Command {
	case "play":
		args := make([]string, 0, 5)
		if opts.Max > 0 {
			args = append(args, "--max", strconv.Itoa(opts.Max))
		}
		if opts.Subtitle != "" {
			args = append(args, "--subtitle", quoteCLIFlagValue(opts.Subtitle))
		}
		if opts.Refresh {
			args = append(args, "--refresh")
		}
		args = append(args, "--debug")
		return joinCLICommand("kamui play", args, opts.Query)
	case "search":
		return buildSearchCommand("kamui search", opts, false, false, false, true)
	default:
		args := make([]string, 0, 5)
		if opts.Max > 0 {
			args = append(args, "--max", strconv.Itoa(opts.Max))
		}
		if opts.Refresh {
			args = append(args, "--refresh")
		}
		if opts.PosterMode != "" {
			args = append(args, "--poster-mode", quoteCLIFlagValue(opts.PosterMode))
		}
		args = append(args, "--debug")
		return joinCLICommand("kamui", args, opts.Query)
	}
}

func buildPlayCommand(opts zeroResultOptions, forceMaxZero, forceRefresh bool) string {
	args := make([]string, 0, 5)
	if forceMaxZero {
		args = append(args, "--max", "0")
	} else if opts.Max > 0 {
		args = append(args, "--max", strconv.Itoa(opts.Max))
	}
	if opts.Subtitle != "" {
		args = append(args, "--subtitle", quoteCLIFlagValue(opts.Subtitle))
	}
	if forceRefresh || opts.Refresh {
		args = append(args, "--refresh")
	}
	if opts.Debug {
		args = append(args, "--debug")
	}
	return joinCLICommand("kamui play", args, opts.Query)
}

func buildSearchCommand(base string, opts zeroResultOptions, forceMaxZero, forceTimeout15, dropSection, forceDebug bool) string {
	args := make([]string, 0, 10)
	if !dropSection && opts.Section != "" {
		args = append(args, "--section", quoteCLIFlagValue(opts.Section))
	}
	if forceMaxZero {
		args = append(args, "--max", "0")
	} else if opts.Max > 0 {
		args = append(args, "--max", strconv.Itoa(opts.Max))
	}
	if opts.Command == "search" && opts.Workers > 0 && opts.Workers != 32 {
		args = append(args, "--workers", strconv.Itoa(opts.Workers))
	}
	if forceTimeout15 {
		args = append(args, "--timeout", "15s")
	} else if opts.Command == "search" && opts.Timeout > 0 && opts.Timeout != 8*time.Second {
		args = append(args, "--timeout", opts.Timeout.String())
	}
	if opts.Command == "search" && opts.Limit > 0 && opts.Limit != 25 {
		args = append(args, "--limit", strconv.Itoa(opts.Limit))
	}
	if opts.Refresh {
		args = append(args, "--refresh")
	}
	if forceDebug || opts.Debug {
		args = append(args, "--debug")
	}
	return joinCLICommand(base, args, opts.Query)
}

func joinCLICommand(base string, args []string, query string) string {
	parts := make([]string, 0, len(args)+2)
	parts = append(parts, base)
	parts = append(parts, args...)
	parts = append(parts, strconv.Quote(query))
	return strings.Join(parts, " ")
}

func quoteCLIFlagValue(val string) string {
	if strings.ContainsAny(val, " \t\"'\\") || val == "" {
		return strconv.Quote(val)
	}
	return val
}

func printSearch(results []search.Result) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "SCORE\tSITE\tTITLE\tURL\n")
	for _, r := range results {
		fmt.Fprintf(w, "%.2f\t%s\t%s\t%s\n", r.Score, r.Site, r.Title, r.URL)
	}
	_ = w.Flush()
}

func itoa(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("%d", n)
}
