package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/probe"
	"github.com/sakshamcozykun/kamui/internal/search"
)

func setupSearchTest(t *testing.T, handler http.HandlerFunc) (cacheRoot string, now *time.Time, server *httptest.Server) {
	t.Helper()
	_, cacheRoot = setConfigTestDirs(t)

	current := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	now = &current

	oldNow := searchNow
	oldLoader := loadVideoSources
	oldSection, oldRefresh := searchSection, searchRefresh
	oldWorkers, oldTimeout := searchWorkers, searchTimeout
	oldLimit, oldMax := searchLimit, searchMax
	oldDebug, oldJSON := searchDebug, searchJSON
	t.Cleanup(func() {
		searchNow = oldNow
		loadVideoSources = oldLoader
		searchSection, searchRefresh = oldSection, oldRefresh
		searchWorkers, searchTimeout = oldWorkers, oldTimeout
		searchLimit, searchMax = oldLimit, oldMax
		searchDebug, searchJSON = oldDebug, oldJSON
	})

	searchNow = func() time.Time { return *now }
	searchSection, searchRefresh = "", false
	searchWorkers, searchTimeout = 4, 2*time.Second
	searchLimit, searchMax = 25, 0
	searchDebug, searchJSON = false, false

	server = httptest.NewServer(handler)
	t.Cleanup(server.Close)
	loadVideoSources = func() ([]fmhy.Source, error) {
		return []fmhy.Source{{Name: "FakeSite", URL: server.URL + "/", Starred: true, Path: []string{"Streaming"}}}, nil
	}
	return cacheRoot, now, server
}

func TestSearchCachesNormalizedQueriesAndExpiresAfterTTL(t *testing.T) {
	var searchHits atomic.Int32
	_, now, _ := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			fmt.Fprint(w, `<html><body><a href="/movie/dune-2">Dune: Part Two (2024)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	// First search hits the live site and populates the cache.
	stdout1, _, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune:", "Part", "Two"})
	})
	if err != nil {
		t.Fatalf("first search: %v", err)
	}
	if !strings.Contains(stdout1, "Dune: Part Two (2024)") {
		t.Fatalf("unexpected first search output: %q", stdout1)
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("searchHits after first run = %d, want 1", got)
	}

	// Repeat lookup 3 minutes later with a punctuation/case variant uses the cache.
	*now = now.Add(3 * time.Minute)
	start := time.Now()
	stdout2, stderr2, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"dune part 2!"})
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("cached search: %v", err)
	}
	if elapsed >= time.Second {
		t.Fatalf("cached search took %v, want < 1s", elapsed)
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("cached search hit network (%d total hits, want 1)", got)
	}
	if stdout2 != stdout1 {
		t.Fatalf("cached stdout mismatch:\ngot:  %q\nwant: %q", stdout2, stdout1)
	}
	if !strings.Contains(stderr2, "using cached results from 3 minutes ago") {
		t.Fatalf("stderr = %q, want %q", stderr2, "using cached results from 3 minutes ago")
	}

	// --json on a cached query still prints valid JSON on stdout.
	searchJSON = true
	stdoutJSON, stderrJSON, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune Part Two"})
	})
	if err != nil {
		t.Fatalf("cached json search: %v", err)
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("json cached search hit network (%d total hits, want 1)", got)
	}
	if !strings.Contains(stdoutJSON, `"Title": "Dune: Part Two (2024)"`) {
		t.Fatalf("unexpected JSON stdout: %q", stdoutJSON)
	}
	if !strings.Contains(stderrJSON, "using cached results from 3 minutes ago") {
		t.Fatalf("stderr missing cache message: %q", stderrJSON)
	}
	searchJSON = false

	// Advance past the 10-minute TTL; the next lookup searches live again.
	*now = now.Add(8 * time.Minute)
	_, stderr3, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune: Part Two"})
	})
	if err != nil {
		t.Fatalf("expired search: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("searchHits after TTL = %d, want 2", got)
	}
	if strings.Contains(stderr3, "using cached results") {
		t.Fatalf("expired search reported cache hit: %q", stderr3)
	}
}

func TestSearchRefreshBypassesAndRewritesCache(t *testing.T) {
	var searchHits atomic.Int32
	var version atomic.Int32
	version.Store(1)

	_, now, _ := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			if version.Load() == 1 {
				fmt.Fprint(w, `<html><body><a href="/movie/dune-v1">Dune (2021)</a></body></html>`)
			} else {
				fmt.Fprint(w, `<html><body><a href="/movie/dune-v2">Dune (2021)</a></body></html>`)
			}
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	stdout1, _, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune"})
	})
	if err != nil || !strings.Contains(stdout1, "/movie/dune-v1") {
		t.Fatalf("initial search failed: err=%v out=%q", err, stdout1)
	}

	version.Store(2)
	*now = now.Add(2 * time.Minute)
	searchRefresh = true
	stdout2, stderr2, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune"})
	})
	if err != nil {
		t.Fatalf("refresh search: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("searchHits after --refresh = %d, want 2", got)
	}
	if !strings.Contains(stdout2, "/movie/dune-v2") {
		t.Fatalf("refresh did not return new result: %q", stdout2)
	}
	if strings.Contains(stderr2, "using cached results") {
		t.Fatalf("--refresh should bypass cache, got stderr: %q", stderr2)
	}

	// Subsequent lookup uses the rewritten cache entry.
	searchRefresh = false
	*now = now.Add(time.Minute)
	stdout3, stderr3, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"dune!"})
	})
	if err != nil {
		t.Fatalf("post-refresh cached search: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("post-refresh lookup should hit cache, searchHits = %d", got)
	}
	if !strings.Contains(stdout3, "/movie/dune-v2") {
		t.Fatalf("post-refresh cache did not hold rewritten result: %q", stdout3)
	}
	if !strings.Contains(stderr3, "using cached results from 1 minute ago") {
		t.Fatalf("stderr = %q, want 1 minute ago message", stderr3)
	}
}

func TestSearchInvalidatedByCatalogueRefresh(t *testing.T) {
	var searchHits atomic.Int32
	cacheRoot, now, server := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			fmt.Fprint(w, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	videoPath := filepath.Join(cacheRoot, "fmhy", fmhy.DocVideo)
	if err := os.MkdirAll(filepath.Dir(videoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(videoPath, []byte("- [FakeSite]("+server.URL+"/)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune"})
	}); err != nil {
		t.Fatalf("initial search: %v", err)
	}
	if got := searchHits.Load(); got != 1 {
		t.Fatalf("searchHits = %d, want 1", got)
	}

	// Updating the cached wiki file invalidates cached searches.
	*now = now.Add(time.Minute)
	if err := os.WriteFile(videoPath, []byte("- [FakeSite]("+server.URL+"/)\n- [Other](https://other.example/)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Second)
	if err := os.Chtimes(videoPath, future, future); err != nil {
		t.Fatal(err)
	}

	if _, _, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune"})
	}); err != nil {
		t.Fatalf("search after wiki refresh: %v", err)
	}
	if got := searchHits.Load(); got != 2 {
		t.Fatalf("searchHits after wiki catalogue update = %d, want 2", got)
	}

	// Refreshing the probe snapshot also invalidates cached searches.
	*now = now.Add(time.Minute)
	sources, _ := loadVideoSources()
	if _, _, err := probeSources(sources, true, 2, 2*time.Second); err != nil {
		t.Fatalf("probeSources: %v", err)
	}
	if _, _, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune"})
	}); err != nil {
		t.Fatalf("search after probe refresh: %v", err)
	}
	if got := searchHits.Load(); got != 3 {
		t.Fatalf("searchHits after probe refresh = %d, want 3", got)
	}
}

func TestSearchDoesNotCacheEmptyResults(t *testing.T) {
	var searchHits atomic.Int32
	_, _, _ = setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			searchHits.Add(1)
			fmt.Fprint(w, `<html><body>no matches</body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	for i := 0; i < 2; i++ {
		_, _, err := captureOutput(t, func() error {
			return runSearch(nil, []string{"Nonexistent Title"})
		})
		if err == nil {
			t.Fatal("expected error when no results match")
		}
	}
	if got := searchHits.Load(); got < 2 {
		t.Fatalf("empty results should not be cached; searchHits = %d", got)
	}
}

func TestSearchZeroResultReportOnlyOnEmptyAndAccurateCounts(t *testing.T) {
	// Populate fixture sites:
	// - site0 returns 200 with 2 unmatched links
	// - site1 returns 403 (probed blocked, searched on retry with 0 parsed)
	site0 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body><a href="/a">Other Movie A</a><a href="/b">Other Movie B</a></body></html>`)
			return
		}
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<html><body>ok</body></html>`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(site0.Close)

	site1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	t.Cleanup(site1.Close)

	_, now, _ := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	})

	loadVideoSources = func() ([]fmhy.Source, error) {
		site1URL := strings.Replace(site1.URL, "127.0.0.1", "localhost", 1) + "/"
		return []fmhy.Source{
			{Name: "LiveZeroA", URL: site0.URL + "/", Path: []string{"Streaming"}, Order: 1},
			{Name: "DeadSite", URL: site1URL, Path: []string{"Streaming"}, Order: 2},
			{Name: "WrongSection", URL: site0.URL + "/", Path: []string{"Sports"}, Order: 3},
		}, nil
	}

	searchSection = "Streaming"
	stdout, stderr, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune: Part Two"})
	})
	if err == nil {
		t.Fatal("expected error for zero results")
	}
	if stdout != "" {
		t.Fatalf("stdout must stay empty on zero results, got %q", stdout)
	}
	for _, want := range []string{
		`no results matched "Dune: Part Two"`,
		"3 sources -> 2 selected -> 1 alive -> 2 searched",
		"2 results parsed, 0 matched",
		`try: kamui search --workers 4 --timeout 2s "Dune: Part Two"`,
		`or:  kamui search --section Streaming --workers 4 --timeout 2s --debug "Dune: Part Two"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q\ngot:\n%s", want, stderr)
		}
	}

	// Non-empty search must NOT print the zero-result block.
	matchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			fmt.Fprint(w, `<html><body><a href="/movie/dune-2">Dune: Part Two (2024)</a></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body>ok</body></html>`)
	}))
	t.Cleanup(matchServer.Close)
	loadVideoSources = func() ([]fmhy.Source, error) {
		return []fmhy.Source{
			{Name: "MatchSite", URL: matchServer.URL + "/", Path: []string{"Streaming"}, Order: 1},
		}, nil
	}
	searchRefresh = true
	stdoutOK, stderrOK, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune: Part Two"})
	})
	if err != nil {
		t.Fatalf("matching search failed: %v", err)
	}
	if !strings.Contains(stdoutOK, "Dune: Part Two (2024)") {
		t.Fatalf("expected match on stdout, got %q", stdoutOK)
	}
	if strings.Contains(stderrOK, "no results matched") || strings.Contains(stderrOK, "results parsed") {
		t.Fatalf("diagnostic block printed when results existed:\n%s", stderrOK)
	}

	// With --debug on a non-empty search, the shared stage counters print cleanly to stderr.
	searchDebug = true
	searchRefresh = true
	_, stderrDebug, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune: Part Two"})
	})
	if err != nil {
		t.Fatalf("debug search failed: %v", err)
	}
	if !strings.Contains(stderrDebug, "1 sources -> 1 selected -> 1 alive -> 1 searched") ||
		!strings.Contains(stderrDebug, "1 results parsed, 1 matched") {
		t.Fatalf("debug output missing stage summary:\n%s", stderrDebug)
	}

	// Within the 10-minute TTL, a repeat lookup with --debug hits cache and must NOT
	// print zero-filled live counters ("0 sources -> 0 selected ... 0 results parsed").
	searchRefresh = false
	*now = now.Add(2 * time.Minute)
	stdoutCached, stderrCached, err := captureOutput(t, func() error {
		return runSearch(nil, []string{"Dune: Part Two"})
	})
	if err != nil {
		t.Fatalf("cached debug search failed: %v", err)
	}
	if !strings.Contains(stdoutCached, "Dune: Part Two (2024)") {
		t.Fatalf("expected cached stdout match, got %q", stdoutCached)
	}
	if strings.Contains(stderrCached, "0 sources -> 0 selected") || strings.Contains(stderrCached, "0 results parsed") {
		t.Fatalf("cache hit with --debug printed misleading zero stage counters:\n%s", stderrCached)
	}
	if !strings.Contains(stderrCached, "using cached results from 2 minutes ago") ||
		!strings.Contains(stderrCached, "cached hit: 1 matched") {
		t.Fatalf("cached debug output missing expected cache note:\n%s", stderrCached)
	}
}

func TestFormatZeroResultReportReflectsFlagsAndAllDeadCase(t *testing.T) {
	// Section filtered to 0 sources drops --section and offers kamui sources.
	out := formatZeroResultReport(zeroResultOptions{
		Command: "search",
		Query:   "Dune",
		Section: "MissingSection",
		Max:     25,
	}, search.Stats{Sources: 100, Selected: 0})
	if !strings.Contains(out, `try: kamui search --max 0 "Dune"`) || !strings.Contains(out, "or:  kamui sources") {
		t.Errorf("unexpected empty-section report:\n%s", out)
	}

	// All selected sources probed dead points to probe --refresh and keeps --section/--debug flags.
	out = formatZeroResultReport(zeroResultOptions{
		Command: "search",
		Query:   "Dune",
		Section: "Streaming",
		Max:     10,
		Timeout: 4 * time.Second,
		Workers: 8,
	}, search.Stats{Sources: 50, Selected: 10, Alive: 0})
	if !strings.Contains(out, "50 sources -> 10 selected -> 0 alive -> 0 searched") ||
		!strings.Contains(out, "try: kamui probe --refresh --section Streaming") ||
		!strings.Contains(out, `or:  kamui search --section Streaming --max 10 --workers 8 --timeout 4s --debug "Dune"`) {
		t.Errorf("unexpected all-dead report:\n%s", out)
	}

	// Play preserves --subtitle and removes --max cap when truncated.
	out = formatZeroResultReport(zeroResultOptions{
		Command:  "play",
		Query:    "Dune",
		Max:      15,
		Subtitle: "Dune.srt",
	}, search.Stats{Sources: 200, Selected: 15, Alive: 12, Searched: 12})
	if !strings.Contains(out, `try: kamui play --max 0 --subtitle Dune.srt "Dune"`) ||
		!strings.Contains(out, `or:  kamui play --max 15 --subtitle Dune.srt --debug "Dune"`) {
		t.Errorf("unexpected play flag report:\n%s", out)
	}

	// When --debug is already active, do not emit a redundant "or: ... --debug" line.
	out = formatZeroResultReport(zeroResultOptions{
		Command: "select",
		Query:   "Dune: Part Two",
		Max:     50,
		Debug:   true,
	}, search.Stats{Sources: 841, Selected: 50, Alive: 30, Searched: 25})
	if strings.Contains(out, "\n  or:") {
		t.Errorf("report should omit redundant or-debug hint when Debug=true:\n%s", out)
	}
}

func TestSelectVideoSourcesMaxAndStarredOrder(t *testing.T) {
	all := make([]fmhy.Source, 220)
	for i := range all {
		all[i] = fmhy.Source{
			Name:    fmt.Sprintf("Site-%03d", i),
			URL:     fmt.Sprintf("https://site-%03d.example/", i),
			Starred: i == 190 || i == 195,
			Path:    []string{"Streaming"},
			Order:   i,
		}
	}

	gotAll := selectVideoSources(all, "", 0)
	if len(gotAll) != 220 {
		t.Fatalf("selectVideoSources(max=0) len = %d, want 220", len(gotAll))
	}
	if gotAll[0].Name != "Site-190" || gotAll[1].Name != "Site-195" {
		t.Fatalf("starred sources were not ordered first: %+v", gotAll[:2])
	}

	gotCap := selectVideoSources(all, "", 50)
	if len(gotCap) != 50 {
		t.Fatalf("selectVideoSources(max=50) len = %d, want 50", len(gotCap))
	}
	if gotCap[0].Name != "Site-190" || gotCap[1].Name != "Site-195" {
		t.Fatalf("capped selection should keep starred sources first: %+v", gotCap[:2])
	}
}

func TestSearchWavesCoverageEarlyStopMaxAndBoundedSlowNetwork(t *testing.T) {
	t.Run("searches beyond 150 sources and stops early on limit", func(t *testing.T) {
		var lateHits, wave3Hits atomic.Int32
		lateServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/search" {
				lateHits.Add(1)
				fmt.Fprint(w, `<html><body><a href="/movie/dune">Dune (2021)</a></body></html>`)
				return
			}
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		}))
		t.Cleanup(lateServer.Close)

		wave3Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/search" {
				wave3Hits.Add(1)
			}
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		}))
		t.Cleanup(wave3Server.Close)

		_, _, missServer := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		})

		loadVideoSources = func() ([]fmhy.Source, error) {
			sources := make([]fmhy.Source, 250)
			for i := range sources {
				u := missServer.URL + "/"
				if i == 185 {
					u = lateServer.URL + "/"
				} else if i >= 200 {
					u = wave3Server.URL + "/"
				}
				sources[i] = fmhy.Source{Name: fmt.Sprintf("Site-%03d", i), URL: u, Order: i}
			}
			return sources, nil
		}

		// With --max 0 (all) and limit 1, wave 2 searches index 185 (>150),
		// finds 1 match, and stops before wave 3 (indexes 200..249).
		searchLimit = 1
		searchMax = 0
		stdout, _, err := captureOutput(t, func() error {
			return runSearch(nil, []string{"Dune"})
		})
		if err != nil {
			t.Fatalf("runSearch(max=0) failed: %v", err)
		}
		if !strings.Contains(stdout, "Site-185") {
			t.Fatalf("expected result from Site-185 (>150), got %q", stdout)
		}
		if lateHits.Load() != 1 {
			t.Fatalf("lateHits = %d, want 1", lateHits.Load())
		}
		if wave3Hits.Load() != 0 {
			t.Fatalf("wave3Hits = %d, want 0 (wave should stop early)", wave3Hits.Load())
		}

		// With --max 150, index 185 is excluded.
		searchRefresh = true
		searchMax = 150
		if _, _, err := captureOutput(t, func() error {
			return runSearch(nil, []string{"Dune"})
		}); err == nil {
			t.Fatal("expected no results when --max 150 excludes index 185")
		}
	})

	t.Run("refresh preserves wave 1 probe entries when wave 2 probes missing hosts", func(t *testing.T) {
		var host1Probes, host2Probes atomic.Int32
		s1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "" {
				host1Probes.Add(1)
			}
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		}))
		t.Cleanup(s1.Close)
		s2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "" {
				host2Probes.Add(1)
			}
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		}))
		t.Cleanup(s2.Close)

		cacheRoot, _, _ := setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `<html><body>ok</body></html>`)
		})

		s2URL := strings.Replace(s2.URL, "127.0.0.1", "localhost", 1) + "/"
		sources := make([]fmhy.Source, 120)
		for i := range sources {
			u := s1.URL + "/"
			if i >= 100 {
				u = s2URL
			}
			sources[i] = fmhy.Source{Name: fmt.Sprintf("Site-%03d", i), URL: u, Order: i}
		}

		loadVideoSources = func() ([]fmhy.Source, error) {
			return sources, nil
		}

		cfg := search.DefaultConfig()
		cfg.Timeout = time.Second
		_, err := videoWaveSearch(cachedSearchRequest{
			Query:   "Nonexistent",
			Refresh: true,
			Config:  cfg,
			Budget:  5 * time.Second,
		})
		if err != nil {
			t.Fatalf("videoWaveSearch: %v", err)
		}
		if host1Probes.Load() == 0 || host2Probes.Load() == 0 {
			t.Fatalf("expected both waves probed; host1=%d host2=%d", host1Probes.Load(), host2Probes.Load())
		}

		snap, err := probe.ReadSnapshot(filepath.Join(cacheRoot, "probe.json"))
		if err != nil {
			t.Fatalf("ReadSnapshot: %v", err)
		}
		seenHosts := make(map[string]bool, len(snap.Results))
		for _, r := range snap.Results {
			seenHosts[r.Source.Host()] = true
		}
		if !seenHosts["127.0.0.1"] || !seenHosts["localhost"] {
			t.Fatalf("probe.json missing wave hosts after refresh: %v", seenHosts)
		}
	})

	t.Run("worst-case runtime stays bounded on slow network", func(t *testing.T) {
		_, _, _ = setupSearchTest(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				fmt.Fprint(w, `<html><body>slow</body></html>`)
			}
		})
		slowURL := ""
		if origSources, err := loadVideoSources(); err == nil && len(origSources) > 0 {
			slowURL = origSources[0].URL
		}
		loadVideoSources = func() ([]fmhy.Source, error) {
			sources := make([]fmhy.Source, 200)
			for i := range sources {
				sources[i] = fmhy.Source{Name: fmt.Sprintf("Slow-%03d", i), URL: slowURL, Order: i}
			}
			return sources, nil
		}

		cfg := search.DefaultConfig()
		cfg.Workers = 8
		cfg.Timeout = 5 * time.Second

		start := time.Now()
		_, _ = cachedVideoSearch(cachedSearchRequest{
			Command: "search",
			Query:   "Dune",
			Config:  cfg,
			Budget:  200 * time.Millisecond,
		})
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Fatalf("cachedVideoSearch took %v on slow network, want < 1s", elapsed)
		}
	})
}
