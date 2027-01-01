package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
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
	searchCmd.Flags().IntVar(&searchMax, "max", 0, "maximum number of sources to search (0 = all)")
	searchCmd.Flags().BoolVar(&searchDebug, "debug", false, "show what each site did")
	searchCmd.Flags().BoolVar(&searchJSON, "json", false, "print raw JSON instead of a table")
}

type cachedSearchRequest struct {
	Command     string
	Query       string
	Section     string
	Max         int
	MovieFilter bool
	MovieYear   int
	Refresh     bool
	Config      search.Config
	Context     context.Context
	Budget      time.Duration
	RetryBudget time.Duration
	ShouldStop  func(results []search.Result) bool
	OnLoading   func()
	OnChecking  func(sources []fmhy.Source)
	OnSearch    func(sources, alive []fmhy.Source)
}

// selectVideoSources filters video sources by section and orders them starred
// first, applying max when positive (0 = all). Shared by select, play, and
// search.
func selectVideoSources(all []fmhy.Source, section string, max int) []fmhy.Source {
	return search.SelectSources(filter(all, section, false), max)
}

func cachedVideoSearch(req cachedSearchRequest) ([]search.Result, []search.Attempt, error) {
	cache := newSearchCache()
	dir := cacheDir()
	scope := search.CacheScope{
		Command:     req.Command,
		Section:     req.Section,
		Max:         req.Max,
		Limit:       req.Config.Limit,
		NoDedupe:    req.Config.NoDedupe,
		MovieFilter: req.MovieFilter,
		MovieYear:   req.MovieYear,
		Catalogue:   catalogueFingerprint(dir),
	}
	if req.Refresh {
		_ = cache.Delete(scope, req.Query)
	} else if cached, age, ok := cache.Load(scope, req.Query); ok {
		fmt.Fprintf(os.Stderr, "using cached results from %s\n", search.FormatAge(age))
		return cached, nil, nil
	}

	results, attempts, err := videoWaveSearch(req)
	if err != nil {
		return nil, nil, err
	}

	if len(results) > 0 {
		scope.Catalogue = catalogueFingerprint(dir)
		if err := cache.Save(scope, req.Query, results); err != nil {
			fmt.Fprintf(os.Stderr, "kamui: could not cache search results: %v\n", err)
		}
	}
	return results, attempts, nil
}

func videoWaveSearch(req cachedSearchRequest) ([]search.Result, []search.Attempt, error) {
	if req.OnLoading != nil {
		req.OnLoading()
	}
	all, err := loadVideoSources()
	if err != nil {
		return nil, nil, err
	}
	sources := selectVideoSources(all, req.Section, req.Max)
	if len(sources) == 0 {
		return nil, nil, fmt.Errorf("no sources matched")
	}

	if req.OnChecking != nil {
		req.OnChecking(sources)
	}

	parentCtx := req.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	fastBudget := req.Budget
	if fastBudget <= 0 {
		fastBudget = 45 * time.Second
	}
	searchCtx, cancel := context.WithTimeout(parentCtx, fastBudget)
	defer cancel()

	needRefresh := req.Refresh
	totalAlive := 0
	cfg := req.Config
	if cfg.Transport == nil && searchTransport != nil {
		cfg.Transport = searchTransport
	}
	cfg.ShouldStop = req.ShouldStop
	cfg.PrepareWave = func(waveCtx context.Context, wave []fmhy.Source) ([]fmhy.Source, error) {
		refreshWave := needRefresh
		needRefresh = false
		alive, err := probeAliveWave(waveCtx, wave, refreshWave)
		if err != nil {
			return nil, err
		}
		totalAlive += len(alive)
		if len(alive) > 0 && req.OnSearch != nil {
			req.OnSearch(wave, alive)
		}
		return alive, nil
	}

	results, attempts := search.RunWaves(searchCtx, sources, req.Query, cfg)
	if len(results) == 0 && totalAlive == 0 && searchCtx.Err() == nil && parentCtx.Err() == nil {
		return nil, nil, fmt.Errorf("no live sources found; run 'kamui probe --refresh' first")
	}

	// Fast searches often miss slow sites. If there are no matches and the
	// search budget allows it, retry the selected waves with a longer
	// per-request timeout, including sites the quick probe classified as dead.
	if len(results) == 0 && parentCtx.Err() == nil && !(req.Budget > 0 && searchCtx.Err() != nil) {
		fmt.Fprintln(os.Stderr, "no matches yet; retrying sources with a 15s timeout...")
		retryBudget := req.RetryBudget
		if retryBudget <= 0 {
			retryBudget = 2 * time.Minute
		}
		retryCfg := req.Config
		if retryCfg.Transport == nil && searchTransport != nil {
			retryCfg.Transport = searchTransport
		}
		retryCfg.Timeout = 15 * time.Second
		retryCfg.ShouldStop = req.ShouldStop
		retryCtx, cancelRetry := context.WithTimeout(parentCtx, retryBudget)
		results, attempts = search.RunWaves(retryCtx, sources, req.Query, retryCfg)
		cancelRetry()
	}
	return results, attempts, nil
}

func runSearch(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return fmt.Errorf("usage: kamui search [flags] <title>")
	}

	cfg := search.DefaultConfig()
	cfg.Workers = searchWorkers
	cfg.Timeout = searchTimeout
	cfg.Limit = searchLimit
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d sites checked\n", done, total)
		}
	}

	results, attempts, err := cachedVideoSearch(cachedSearchRequest{
		Command: "search",
		Query:   query,
		Section: searchSection,
		Max:     searchMax,
		Refresh: searchRefresh,
		Config:  cfg,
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
	if err != nil {
		return err
	}

	if searchDebug {
		for _, a := range attempts {
			fmt.Fprintf(os.Stderr, "  %-28s code=%-4s anchors=%-4s matched=%-3s via=%-10s %s\n",
				a.Host, itoa(a.Code), itoa(a.Anchors), itoa(a.Matched), a.Via, a.Err)
		}
	}

	if searchJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if len(results) == 0 {
		return fmt.Errorf("no results for %q", query)
	}

	printSearch(results)
	return nil
}

func aliveSources(sources []fmhy.Source, refresh bool) ([]fmhy.Source, error) {
	out, err := probeAliveWave(context.Background(), sources, refresh)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no live sources found; run 'kamui probe --refresh' first")
	}
	return out, nil
}

func probeAliveWave(ctx context.Context, sources []fmhy.Source, refresh bool) ([]fmhy.Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := ""
	if dir := cacheDir(); dir != "" {
		path = filepath.Join(dir, "probe.json")
	}

	results, ok := probe.Load(path, probeTTL)
	if !ok || refresh {
		// No usable cache — probe this batch fresh.
		cfg := probe.DefaultConfig()
		results = probe.Run(ctx, sources, cfg)
		if ctx.Err() == nil {
			if err := probe.Save(path, results); err != nil {
				fmt.Fprintf(os.Stderr, "kamui: could not cache probe results: %v\n", err)
			}
			_ = newSearchCache().Invalidate()
		}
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
			newResults := probe.Run(ctx, missing, cfg)
			if ctx.Err() == nil {
				results = append(results, newResults...)
				if err := probe.Save(path, results); err != nil {
					fmt.Fprintf(os.Stderr, "kamui: could not cache probe results: %v\n", err)
				}
			} else {
				for _, r := range newResults {
					if r.Status == probe.Alive || r.Status == probe.Blocked || r.Code > 0 {
						results = append(results, r)
					}
				}
			}
		}
	}

	live := make(map[string]bool, len(results))
	for _, r := range results {
		if r.Status == probe.Alive {
			live[r.Source.Host()] = true
		}
	}

	out := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		if live[s.Host()] {
			out = append(out, s)
		}
	}
	return out, nil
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
