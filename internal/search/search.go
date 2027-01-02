// Package search fans a title out across a set of listed sources concurrently.
//
// It deliberately uses generic search patterns rather than site-specific
// scrapers. That means it works on many plain, server-rendered sites with
// zero configuration, and quietly returns nothing on JavaScript-only ones.
package search

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

// dedupeByHost keeps the highest-scored result per host domain.
// This ensures cross-provider diversity — e.g. "Dune from Site A",
// "Dune from Site B" — instead of three results from the same site.
func dedupeByHost(results []Result) []Result {
	seen := make(map[string]bool)
	out := make([]Result, 0, len(results))
	for _, r := range results {
		u, err := url.Parse(r.URL)
		if err != nil {
			continue
		}
		host := u.Hostname()
		if seen[host] {
			continue // already have a result from this provider
		}
		seen[host] = true
		out = append(out, r)
	}
	return out
}

// Result is one candidate page found on a source site.
type Result struct {
	Site  string
	Title string
	URL   string
	Score float64
	Order int
}

// Attempt records what happened on one site, for --debug.
type Attempt struct {
	Host    string
	URL     string
	Code    int
	Anchors int
	Matched int
	Via     string
	Err     string
}

// Stats records per-stage counts for one search run so --debug output and
// zero-result diagnostics share the same counters.
type Stats struct {
	Sources  int
	Selected int
	Alive    int
	Searched int
	Parsed   int
	Matched  int
	Filtered int
}

// Report bundles matched results with per-site attempts, stage counters, and
// whether the results came from cache.
type Report struct {
	Results  []Result
	Attempts []Attempt
	Stats    Stats
	Cached   bool
}

// SummarizeAttempts computes Searched, Parsed, and Matched counts from
// per-site attempt records.
func SummarizeAttempts(attempts []Attempt) Stats {
	var stats Stats
	for _, a := range attempts {
		if a.Code > 0 || a.Via != "" || (a.Err == "" && a.Host != "") {
			stats.Searched++
		}
		stats.Parsed += a.Anchors
		stats.Matched += a.Matched
	}
	return stats
}

// Config controls the run.
type Config struct {
	Workers    int
	Timeout    time.Duration
	MaxBytes   int64
	PerSite    int
	Limit      int
	NoDedupe   bool // skip host dedupe (caller will dedupe after its own filtering)
	OnProgress func(done, total int)

	// WaveSize controls the batch size used by RunWaves (0 defaults to DefaultWaveSize).
	WaveSize int
	// PrepareWave optionally filters or probes one wave's sources before searching.
	// Returning a non-nil error stops remaining waves.
	PrepareWave func(ctx context.Context, sources []fmhy.Source) ([]fmhy.Source, error)
	// ShouldStop optionally overrides the early-stop check run after each wave
	// against the ranked, merged results so far.
	ShouldStop func(results []Result) bool
	// OnWave optionally reports each wave as it starts (1-indexed wave number,
	// total planned waves, and the sources in that wave).
	OnWave func(wave, totalWaves int, sources []fmhy.Source)
	// Transport overrides the HTTP round-tripper used by Run / RunWaves.
	Transport http.RoundTripper

	// Paths overrides the search URL shapes. Ebook/PDF sites commonly use
	// /search?query=, /search?s= or /index.php?req= instead of the generic
	// /search?q=.
	Paths []string
	// UserAgent overrides the default (bot-suffixed) user agent. Some ebook
	// catalogues block any client that identifies as a bot.
	UserAgent string
	// Loose tolerates punctuation variants such as "F*ck" and requires only
	// a strong phrase match for long titles. Used for book/PDF searches,
	// where strict whole-title matching hides most download pages.
	Loose bool
}

// DedupeByHost keeps the highest-scored result per host domain.
// Exported so callers can dedupe after their own filtering.
func DedupeByHost(results []Result) []Result {
	return dedupeByHost(results)
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Workers:  12,
		Timeout:  8 * time.Second,
		MaxBytes: 512 << 10,
		PerSite:  3,
		Limit:    25,
	}
}

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 kamui/0.2"

var (
	// A very small HTML parser: anchor tags with a quoted href. It covers
	// server-rendered result lists and nothing else. See the package comment.
	anchorRe = regexp.MustCompile(`(?is)<a\s+(?:[^>"']|"[^"]*"|'[^']*')*?href=['"]([^'"]+)['"](?:[^>"']|"[^"]*"|'[^']*')*>(.*?)</a>`)
	// Tags may contain '>' inside quoted attributes (common in utility-class
	// frameworks like Tailwind, e.g. class="[&>svg]:size-3"). Consume quoted
	// spans so those tags are stripped completely instead of leaking CSS text
	// into result titles.
	tagRe   = regexp.MustCompile(`(?s)<(?:[^>"']|"[^"]*"|'[^']*')+>`)
	spaceRe = regexp.MustCompile(`\s+`)

	// Site ratings are metadata, not title text. Removing them keeps rating
	// digits such as "4/5" or "7.8" from looking like sequel numbers. The
	// fraction form stays at 10 or below so a title like "9/11" is kept.
	ratingRe = regexp.MustCompile(`\b(?:10|[0-9])(?:[.,][0-9]{1,2})?\s*/\s*(?:10|[0-9])\b|\b(?:10|[0-9])\.[0-9]{1,2}\b|\b[0-9]{1,3}\s*%`)
)

// searchPaths are the common query shapes used by small streaming sites. The
// first one that yields a match wins, so the most common shape comes first.
// %[1]s is the URL-encoded query, %[2]s is the hyphenated slug. Explicit
// indexes let every template take the same two arguments.
var searchPaths = []string{
	"/search?q=%[1]s",
	"/?s=%[1]s",
	"/search/%[2]s",
	"/search?keyword=%[1]s",
	"/search?query=%[1]s",
	"/?q=%[1]s",
	"/search/movie/%[3]s",
}

// DefaultWaveSize is the default batch size for searching sources in waves.
const DefaultWaveSize = 100

// SelectSources orders sources with starred entries first while preserving
// relative order within each group, then caps to max when max > 0 (0 = all).
func SelectSources(sources []fmhy.Source, max int) []fmhy.Source {
	ordered := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		if s.Starred {
			ordered = append(ordered, s)
		}
	}
	for _, s := range sources {
		if !s.Starred {
			ordered = append(ordered, s)
		}
	}
	if max > 0 && len(ordered) > max {
		return ordered[:max]
	}
	return ordered
}

// BuildWaves groups sources into search waves: starred sources first, then
// unstarred sources, each split into batches of at most waveSize (defaulting
// to DefaultWaveSize when waveSize <= 0). Empty batches are omitted.
func BuildWaves(sources []fmhy.Source, waveSize int) [][]fmhy.Source {
	if len(sources) == 0 {
		return nil
	}
	if waveSize <= 0 {
		waveSize = DefaultWaveSize
	}
	var starred, rest []fmhy.Source
	for _, s := range sources {
		if s.Starred {
			starred = append(starred, s)
		} else {
			rest = append(rest, s)
		}
	}
	waves := make([][]fmhy.Source, 0, (len(starred)+waveSize-1)/waveSize+(len(rest)+waveSize-1)/waveSize)
	waves = appendBatches(waves, starred, waveSize)
	waves = appendBatches(waves, rest, waveSize)
	return waves
}

func appendBatches(dst [][]fmhy.Source, group []fmhy.Source, batchSize int) [][]fmhy.Source {
	for start := 0; start < len(group); start += batchSize {
		end := min(start+batchSize, len(group))
		dst = append(dst, group[start:end])
	}
	return dst
}

// RunWaves searches sources in waves (starred sources first, then the rest in
// batches of WaveSize), stopping early once enough matches exist or ctx ends.
func RunWaves(ctx context.Context, sources []fmhy.Source, query string, cfg Config) ([]Result, []Attempt) {
	waves := BuildWaves(sources, cfg.WaveSize)
	if len(waves) == 0 {
		return nil, nil
	}

	allRaw := make([]Result, 0)
	allAttempts := make([]Attempt, 0, len(sources))

	for i, wave := range waves {
		if ctx.Err() != nil {
			break
		}
		if cfg.OnWave != nil {
			cfg.OnWave(i+1, len(waves), wave)
		}
		active := wave
		if cfg.PrepareWave != nil {
			var err error
			active, err = cfg.PrepareWave(ctx, wave)
			if err != nil {
				break
			}
		}
		if len(active) == 0 {
			continue
		}

		waveCfg := cfg
		waveCfg.Limit = 0 // apply limit after merging and sorting across waves
		waveCfg.PrepareWave = nil
		waveCfg.ShouldStop = nil
		waveCfg.OnWave = nil

		waveResults, waveAttempts := Run(ctx, active, query, waveCfg)
		allAttempts = append(allAttempts, waveAttempts...)
		if len(waveResults) > 0 {
			allRaw = append(allRaw, waveResults...)
		}

		ranked := rankResults(allRaw, cfg.NoDedupe, 0)
		if shouldStopWaves(ranked, cfg) {
			if cfg.Limit > 0 && len(ranked) > cfg.Limit {
				ranked = ranked[:cfg.Limit]
			}
			return ranked, allAttempts
		}
	}

	return rankResults(allRaw, cfg.NoDedupe, cfg.Limit), allAttempts
}

func shouldStopWaves(ranked []Result, cfg Config) bool {
	if cfg.ShouldStop != nil {
		return cfg.ShouldStop(ranked)
	}
	return cfg.Limit > 0 && len(ranked) >= cfg.Limit
}

// Run searches every source concurrently. It returns matched results and one
// attempt record per source, in the same order.
func Run(ctx context.Context, sources []fmhy.Source, query string, cfg Config) ([]Result, []Attempt) {
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultConfig().Timeout
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultConfig().MaxBytes
	}
	if cfg.PerSite < 1 {
		cfg.PerSite = DefaultConfig().PerSite
	}

	// For strict title searches, match normalized tokens so discovery keeps
	// variants like "Dune 2" for "Dune: Part Two". Loose (book/PDF) searches
	// keep the raw words so censored tokens such as "f*ck" still match.
	tokens := strings.Fields(strings.ToLower(query))
	if !cfg.Loose {
		tokens = titleTokens(query)
	}
	results := make([]Result, 0, len(sources)*cfg.PerSite)
	attempts := make([]Attempt, len(sources))

	transport := cfg.Transport
	if transport == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxIdleConnsPerHost = cfg.Workers
		transport = tr
	}
	client := &http.Client{Transport: transport}

	sem := make(chan struct{}, cfg.Workers)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex // guards the shared results slice
		done int
	)

	for i, source := range sources {
		if ctx.Err() != nil {
			attempts[i] = Attempt{Host: source.Host(), Err: ctx.Err().Error()}
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			attempts[i] = Attempt{Host: source.Host(), Err: ctx.Err().Error()}
			continue
		}

		wg.Add(1)
		go func(i int, source fmhy.Source) {
			defer wg.Done()
			defer func() { <-sem }()

			found, attempt := searchOne(ctx, client, source, tokens, query, cfg)
			attempts[i] = attempt
			if len(found) > 0 {
				mu.Lock()
				results = append(results, found...)
				mu.Unlock()
			}
			if cfg.OnProgress != nil {
				mu.Lock()
				done++
				completed := done
				mu.Unlock()
				cfg.OnProgress(completed, len(sources))
			}
		}(i, source)
	}
	wg.Wait()

	return rankResults(results, cfg.NoDedupe, cfg.Limit), attempts
}

func rankResults(results []Result, noDedupe bool, limit int) []Result {
	ranked := slices.Clone(results)
	slices.SortStableFunc(ranked, func(a, b Result) int {
		if c := int(b.Score*1000) - int(a.Score*1000); c != 0 {
			return c
		}
		return a.Order - b.Order
	})

	// Dedupe by host domain for cross-provider diversity.
	if !noDedupe {
		ranked = dedupeByHost(ranked)
	}

	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return ranked
}

func searchOne(ctx context.Context, client *http.Client, source fmhy.Source, tokens []string, query string, cfg Config) ([]Result, Attempt) {
	attempt := Attempt{Host: source.Host()}
	base := baseURL(source.URL)
	if base == "" {
		attempt.Err = "bad source URL"
		return nil, attempt
	}

	paths := cfg.Paths
	if len(paths) == 0 {
		paths = searchPaths
	}
	var best Attempt
	for _, candidate := range candidateURLsWithPaths(base, query, paths) {
		if ctx.Err() != nil {
			if attempt.Err == "" {
				attempt.Err = ctx.Err().Error()
			}
			return nil, attempt
		}
		found, code, anchors, err := fetchAndMatch(ctx, client, candidate, base, tokens, source, cfg)
		attempt.URL, attempt.Code, attempt.Anchors, attempt.Matched = candidate, code, anchors, len(found)
		attempt.Err = err
		if len(found) > 0 {
			attempt.Via = "http"
			return found, attempt
		}
		best = preferAttempt(best, attempt)
	}

	if ctx.Err() != nil {
		return nil, attempt
	}

	// The static search paths did not work. Many SPAs expose a different
	// search form, a JSON payload, or a site-family API that is much faster
	// than rendering the page in a browser.
	found, via, code, links, err := fallbackSearch(ctx, client, base, tokens, query, source, cfg)
	if len(found) > 0 {
		attempt.Matched, attempt.Via, attempt.Code, attempt.Anchors, attempt.Err = len(found), via, code, links, ""
		return found, attempt
	}
	if links > best.Anchors {
		best.Anchors = links
	}
	if best.Code == 0 && code > 0 {
		best.Code = code
	}
	if best.Err == "" && err != "" && best.Code == 0 {
		best.Err = err
	}
	if best.Host != "" {
		return nil, best
	}
	if attempt.Err == "" && err != "" {
		attempt.Err = err
	}
	return nil, attempt
}

// preferAttempt keeps the most informative non-matching attempt so later 404 or
// timeout paths do not overwrite an earlier 200 search page and its anchors.
func preferAttempt(best, cur Attempt) Attempt {
	if best.Host == "" {
		return cur
	}
	if cur.Anchors != best.Anchors {
		if cur.Anchors > best.Anchors {
			return cur
		}
		return best
	}
	curOK := cur.Code >= 200 && cur.Code < 300
	bestOK := best.Code >= 200 && best.Code < 300
	if curOK != bestOK {
		if curOK {
			return cur
		}
		return best
	}
	if best.Code == 0 && cur.Code > 0 {
		return cur
	}
	return best
}

// fallbackSearch runs after the generic search paths have all failed. It
// tries the site's own search form/schema template, embedded JSON data and
// finally the fast P-Stream APIs. Everything here uses plain HTTP; no browser
// is launched.
func fallbackSearch(ctx context.Context, client *http.Client, base string, tokens []string, query string, source fmhy.Source, cfg Config) ([]Result, string, int, int, string) {
	var (
		lastCode  int
		lastErr   string
		bestLinks int
	)

	if ctx.Err() != nil {
		return nil, "", lastCode, 0, ctx.Err().Error()
	}

	body, code, err := getBody(ctx, client, base+"/", base, cfg)
	lastCode = code
	if err != nil {
		lastErr = err.Error()
	} else {
		root, _ := url.Parse(base)
		if out, links := matchHTML(string(body), root, tokens, source, cfg); len(out) > 0 {
			return out, "embedded", code, links, ""
		}
		for _, route := range discoverSearchURLs(string(body), base, query) {
			if ctx.Err() != nil {
				return nil, "", lastCode, 0, ctx.Err().Error()
			}
			page, code, err := getBody(ctx, client, route, base, cfg)
			if err != nil {
				lastCode, lastErr = code, err.Error()
				continue
			}
			lastCode = code
			out, links := matchHTML(string(page), root, tokens, source, cfg)
			if links > bestLinks {
				bestLinks = links
			}
			if len(out) > 0 {
				return out, "discovered", code, links, ""
			}
		}
	}

	if ctx.Err() != nil {
		return nil, "", lastCode, 0, ctx.Err().Error()
	}

	if out, ok, code, links := pstreamSearch(ctx, client, base, tokens, query, source, cfg); ok {
		if links > bestLinks {
			bestLinks = links
		}
		if len(out) > 0 {
			return out, "pstream", code, links, ""
		}
		lastCode = code
	}

	return nil, "", lastCode, bestLinks, lastErr
}

func fetchAndMatch(ctx context.Context, client *http.Client, target, base string, tokens []string, source fmhy.Source, cfg Config) ([]Result, int, int, string) {
	body, code, err := getBody(ctx, client, target, base, cfg)
	if err != nil {
		return nil, code, 0, err.Error()
	}
	root, _ := url.Parse(base)
	out, links := matchHTML(string(body), root, tokens, source, cfg)
	return out, code, links, ""
}

// getBody fetches one URL with the configured timeout, user agent and body
// limit. It returns the HTTP status code even when the request fails so
// --debug can show what happened.
func getBody(ctx context.Context, client *http.Client, target, base string, cfg Config) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, err
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = userAgent
	}
	req.Header.Set("User-Agent", ua)
	if base != "" {
		req.Header.Set("Referer", base+"/")
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cfg.MaxBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// matchHTML extracts candidate links from a page (plain anchors and embedded
// JSON data) and keeps those whose title matches the query.
func matchHTML(body string, root *url.URL, tokens []string, source fmhy.Source, cfg Config) ([]Result, int) {
	seen := make(map[string]bool)
	out := make([]Result, 0, cfg.PerSite)
	links := 0

	try := func(title, href string) {
		if len(out) >= cfg.PerSite {
			return
		}
		title = cleanText(title)
		href = cleanText(href)
		if title == "" || href == "" || strings.HasPrefix(href, "#") {
			return
		}
		if strings.HasPrefix(href, "javascript:") || strings.HasPrefix(href, "mailto:") {
			return
		}

		absolute, err := resolve(root, href)
		if err != nil || absolute.Host != root.Host {
			return // skip off-site ads and trackers
		}
		if seen[absolute.String()] {
			return
		}

		score, ok := scoreMatch(title, absolute.String(), tokens, source.Starred, cfg.Loose)
		if !ok {
			return
		}
		seen[absolute.String()] = true
		out = append(out, Result{
			Site: source.Name, Title: title, URL: absolute.String(),
			Score: score, Order: source.Order,
		})
	}

	for _, m := range anchorRe.FindAllStringSubmatch(body, -1) {
		links++
		try(m[2], m[1])
	}

	for _, link := range jsonLinks(body) {
		links++
		try(link.Title, link.Href)
	}

	return out, links
}

// wordVariants returns the useful spellings of every word in s. Keeping the
// original word plus a punctuation-stripped variant lets "F*ck" match
// "fuck", while splitting "Spider-Man" into "spider" and "man" keeps normal
// hyphenated titles working. Whole-word matching still prevents "berserk"
// from matching "Berserker".
func wordVariants(s string) map[string]bool {
	out := make(map[string]bool)
	for _, word := range strings.Fields(s) {
		word = strings.TrimFunc(strings.ToLower(word), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		if word == "" {
			continue
		}
		out[word] = true
		for _, part := range strings.FieldsFunc(word, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			out[part] = true
		}
		cleaned := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, word)
		if cleaned != "" {
			out[cleaned] = true
		}
	}
	return out
}

// wildcardMatch lets a censored word such as "f*ck" match "fuck": a single
// punctuation rune stands in for one letter. It never treats a real letter
// as a wildcard.
func wildcardMatch(pattern, word string) bool {
	p, w := []rune(strings.ToLower(pattern)), []rune(strings.ToLower(word))
	if len(p) != len(w) {
		return false
	}
	wildcard := false
	for i := range p {
		if !unicode.IsLetter(p[i]) && !unicode.IsDigit(p[i]) {
			if !unicode.IsLetter(w[i]) && !unicode.IsDigit(w[i]) {
				return false
			}
			wildcard = true
			continue
		}
		if p[i] != w[i] {
			return false
		}
	}
	return wildcard
}

func matchesToken(words map[string]bool, token string, loose bool) bool {
	for variant := range wordVariants(token) {
		if words[variant] {
			return true
		}
		for word := range words {
			// One-letter spelling drift is common in transliterated titles
			// (lafzo/lafzon, kahani/kahaani). Try it for strict matches too.
			if fuzzyWordMatch(word, variant) {
				return true
			}
			if loose && (wildcardMatch(word, variant) || wildcardMatch(variant, word)) {
				return true
			}
		}
	}
	return false
}

// compoundParts splits a compound query token such as "spider-man" into its
// parts. It returns nil for a single-word token.
func compoundParts(token string) []string {
	if !strings.Contains(token, "-") {
		return nil
	}
	parts := strings.Split(token, "-")
	if len(parts) < 2 {
		return nil
	}
	for _, part := range parts {
		if part == "" {
			return nil
		}
	}
	return parts
}

// matchesQueryToken reports whether one query token matches the title words.
// A compound token ("spider-man") matches when its joined spelling appears or
// when every part appears, so "Spider-Man 2" does not match "Iron Man 2".
// Numeric tokens and numeric parts match only rating-free words.
func matchesQueryToken(words, normWords map[string]bool, token string, loose bool) bool {
	if parts := compoundParts(token); parts != nil {
		// The joined spelling must match a whole word. Fuzzy matching would
		// let "spiderman2" match "spiderman" and hide a missing part.
		if words[strings.ReplaceAll(token, "-", "")] {
			return true
		}
		for _, part := range parts {
			// Articles inside a compound ("the-batman") are ignored, just like
			// standalone articles.
			if part == "the" || part == "a" || part == "an" {
				continue
			}
			candidates := words
			if allDigits([]rune(part)) {
				candidates = normWords
			}
			if !matchesToken(candidates, part, loose) {
				return false
			}
		}
		return true
	}
	if allDigits([]rune(token)) {
		return matchesToken(normWords, token, loose)
	}
	return matchesToken(words, token, loose)
}

// fuzzyWordMatch accepts a one-letter spelling difference, such as the
// missing "n" in "lafzo" for "lafzon". It deliberately requires a shared
// three-letter prefix and a minimum length so it does not turn whole-word
// matching into substring matching ("berserk" must not match "berserker").
func fuzzyWordMatch(a, b string) bool {
	if a == b {
		return true
	}
	ar, br := []rune(a), []rune(b)
	if len(ar) < 4 || len(br) < 4 {
		return false
	}
	if allDigits(ar) || allDigits(br) {
		return false // years and episode numbers must match exactly
	}
	if len(ar) > len(br)+1 || len(br) > len(ar)+1 {
		return false
	}

	prefix := 0
	for prefix < len(ar) && prefix < len(br) && ar[prefix] == br[prefix] {
		prefix++
	}
	if prefix < 3 {
		return false
	}
	return editDistanceAtMostOne(ar, br)
}

func allDigits(runes []rune) bool {
	if len(runes) == 0 {
		return false
	}
	for _, r := range runes {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// editDistanceAtMostOne reports whether a and b differ by exactly one
// insertion, deletion or substitution.
func editDistanceAtMostOne(a, b []rune) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}

	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		if i == len(a) {
			return false // identical, not a one-letter variant
		}
		return slices.Equal(a[i+1:], b[i+1:])
	}
	// b has one extra rune at i.
	return slices.Equal(a[i:], b[i+1:])
}

// containsPhrase reports whether the title contains the query words next to
// each other, ignoring punctuation and case. It is the strongest signal when
// a query is long: "The Not So Subtle Art ..." hits every individual word but
// is a different book.
func containsPhrase(title string, tokens []string, loose bool) bool {
	titleWords := strings.Fields(title)
	variants := make([]map[string]bool, len(titleWords))
	for i, word := range titleWords {
		variants[i] = wordVariants(word)
	}
	for start := 0; start < len(variants); start++ {
		pos := start
		matched := true
		for _, token := range tokens {
			next, ok := matchPhraseToken(variants, pos, token, loose)
			if !ok {
				matched = false
				break
			}
			pos = next
		}
		if matched {
			return true
		}
	}
	return false
}

// matchPhraseToken matches one query token starting at variants[pos] and
// returns the next position. A compound token ("spider-man") matches the
// joined spelling in one title word or all its parts in consecutive words.
func matchPhraseToken(variants []map[string]bool, pos int, token string, loose bool) (int, bool) {
	if pos >= len(variants) {
		return 0, false
	}
	if parts := compoundParts(token); parts != nil {
		joined := strings.ReplaceAll(token, "-", "")
		if matchesToken(variants[pos], joined, loose) {
			return pos + 1, true
		}
		// Walk the parts, skipping articles without consuming a title word.
		pos2 := pos
		for _, part := range parts {
			if part == "the" || part == "a" || part == "an" {
				continue
			}
			if pos2 >= len(variants) {
				return 0, false
			}
			if !matchesToken(variants[pos2], part, loose) {
				return 0, false
			}
			pos2++
		}
		if pos2 == pos {
			// All parts were articles: accept without consuming a word.
			return pos, true
		}
		return pos2, true
	}
	if matchesToken(variants[pos], token, loose) {
		return pos + 1, true
	}
	return 0, false
}

// exactPhrase reports whether the visible text is just the searched title.
// Short queries such as "dune" match many different books; an exact match is
// a much stronger signal and should rank first.
func exactPhrase(title string, tokens []string, loose bool) bool {
	words := strings.Fields(title)
	// Try the complete title first. A compound token such as "woman-1984"
	// consumes a year that is part of the title, so it must not be treated
	// as release-year metadata and removed.
	if exactPhraseWords(words, tokens, loose) {
		return true
	}
	// Result titles usually append the release year ("Spider-Man 2 2004" or
	// "Spider-Man 2 (2004)"). It is metadata, not part of the title, so
	// ignore a trailing release year when deciding if this is an exact match.
	// Years that are part of a title ("Blade Runner 2049") are far in the
	// future and stay, keeping sequels from looking like exact matches.
	for len(words) > len(tokens) && isReleaseYear(words[len(words)-1]) {
		words = words[:len(words)-1]
		if exactPhraseWords(words, tokens, loose) {
			return true
		}
	}
	return false
}

func exactPhraseWords(words []string, tokens []string, loose bool) bool {
	variants := make([]map[string]bool, len(words))
	for i, word := range words {
		variants[i] = wordVariants(word)
	}
	pos := 0
	for _, token := range tokens {
		next, ok := matchPhraseToken(variants, pos, token, loose)
		if !ok {
			return false
		}
		pos = next
	}
	return pos == len(variants)
}

func isReleaseYear(word string) bool {
	digits := strings.TrimFunc(word, func(r rune) bool { return !unicode.IsDigit(r) })
	if len(digits) != 4 || !allDigits([]rune(digits)) {
		return false
	}
	year := int(digits[0]-'0')*1000 + int(digits[1]-'0')*100 + int(digits[2]-'0')*10 + int(digits[3]-'0')
	return year >= 1900 && year <= 2035
}

// diacriticReplacements maps lowercase Latin letters with diacritics to their
// plain ASCII form. Combining marks (unicode.Mn) are dropped separately, so
// decomposed input such as "e\u0301" is handled too.
var diacriticReplacements = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'ç': "c", 'ć': "c", 'ĉ': "c", 'ċ': "c", 'č': "c",
	'ď': "d", 'đ': "d", 'ð': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ĕ': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'ğ': "g", 'ĝ': "g", 'ġ': "g", 'ģ': "g",
	'ĥ': "h", 'ħ': "h",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ĩ': "i", 'ī': "i", 'ĭ': "i", 'į': "i", 'ı': "i",
	'ĵ': "j", 'ķ': "k",
	'ĺ': "l", 'ļ': "l", 'ľ': "l", 'ł': "l",
	'ñ': "n", 'ń': "n", 'ņ': "n", 'ň': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o", 'ŏ': "o", 'ő': "o",
	'ŕ': "r", 'ŗ': "r", 'ř': "r",
	'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s",
	'ţ': "t", 'ť': "t", 'ŧ': "t",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ũ': "u", 'ū': "u", 'ŭ': "u", 'ů': "u", 'ű': "u", 'ų': "u",
	'ŵ': "w",
	'ý': "y", 'ÿ': "y", 'ŷ': "y",
	'ź': "z", 'ż': "z", 'ž': "z",
	'æ': "ae", 'œ': "oe", 'ß': "ss", 'þ': "th",
}

// romanNumerals covers the canonical forms up to 39, which is as high as film
// and game sequels go. Only real roman spellings are listed, so ordinary words
// built from i/v/x/l/c/d/m ("mix", "civil") are left alone.
var romanNumerals = map[string]int{
	"i": 1, "ii": 2, "iii": 3, "iv": 4, "v": 5, "vi": 6, "vii": 7, "viii": 8, "ix": 9,
	"x": 10, "xi": 11, "xii": 12, "xiii": 13, "xiv": 14, "xv": 15, "xvi": 16, "xvii": 17,
	"xviii": 18, "xix": 19, "xx": 20, "xxi": 21, "xxii": 22, "xxiii": 23, "xxiv": 24,
	"xxv": 25, "xxvi": 26, "xxvii": 27, "xxviii": 28, "xxix": 29, "xxx": 30, "xxxi": 31,
	"xxxii": 32, "xxxiii": 33, "xxxiv": 34, "xxxv": 35, "xxxvi": 36, "xxxvii": 37,
	"xxxviii": 38, "xxxix": 39,
}

var numberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
	"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
}

func isSequenceWord(word string) bool {
	switch word {
	case "part", "episode", "chapter", "volume", "vol", "book":
		return true
	}
	return false
}

// NormalizeTitle returns the canonical form used for tolerant title matching:
// lowercase, without diacritics, "&" spelled as "and", roman numerals and
// number words after "part" converted to digits, punctuation removed, "part N"
// narrowed to "N" ("Dune: Part Two" and "Dune 2" both become "dune 2"), and
// whitespace collapsed. Site ratings ("7.8", "4/5", "85%") are removed so their
// digits do not look like sequel numbers.
func NormalizeTitle(s string) string {
	s = stripRatings(s)
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.Is(unicode.Mn, r) {
			continue // combining diacritic
		}
		if rep, ok := diacriticReplacements[r]; ok {
			b.WriteString(rep)
			continue
		}
		switch {
		case r == '&':
			b.WriteString(" and ")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}

	raw := strings.Fields(b.String())
	tokens := make([]string, len(raw))
	for i, tok := range raw {
		tokens[i] = tok
		prev := ""
		if i > 0 {
			prev = raw[i-1]
		}
		if n, ok := romanNumerals[tok]; ok && (len(tok) >= 2 || isSequenceWord(prev)) {
			tokens[i] = strconv.Itoa(n)
			continue
		}
		if isSequenceWord(prev) {
			if n, ok := numberWords[tok]; ok {
				tokens[i] = strconv.Itoa(n)
			}
		}
	}

	// "Part 2" and "2" mean the same thing in a title, so drop "part" when a
	// number follows it. This makes "Dune: Part Two" match "Dune 2".
	out := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		if tok == "part" && i+1 < len(tokens) {
			if _, err := strconv.Atoi(tokens[i+1]); err == nil {
				continue
			}
		}
		out = append(out, tok)
	}
	return strings.Join(out, " ")
}

// NormalizeQuery returns the canonical cache key for a search query so
// punctuation, casing, diacritic, and sequel-numeral variants share an entry.
func NormalizeQuery(query string) string {
	if norm := NormalizeTitle(query); norm != "" {
		return norm
	}
	return strings.TrimSpace(strings.ToLower(query))
}

// stripRatings removes rating values that sit next to other title text. A
// rating-shaped value that is the whole title ("2.0", "4/5") or the leading
// part of a number-only title ("2.0 (2018)") is title text, not metadata, so
// it stays.
func stripRatings(s string) string {
	matches := ratingRe.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		leftHasContent := hasContent(s[:m[0]])
		rightHasLetters := false
		for _, r := range s[m[1]:] {
			if unicode.IsLetter(r) {
				rightHasLetters = true
				break
			}
		}
		if !leftHasContent && !rightHasLetters {
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteByte(' ')
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func hasContent(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// titleTokens returns the normalized words of a title without articles.
// A punctuation-joined compound such as "Spider-Man" stays one token, so its
// joined spelling ("Spiderman") and its separate words both still match.
func titleTokens(s string) []string {
	// Remove ratings from the whole query first, so a value such as "7.8"
	// in "Dune 7.8" is still seen next to title text and removed. A title
	// that is only a rating-shaped number ("2.0") still keeps its digits.
	s = stripRatings(s)
	words := strings.Fields(s)
	fields := make([]string, 0, len(words))
	for i, word := range words {
		parts := strings.Fields(NormalizeTitle(word))
		if len(parts) == 0 {
			continue
		}
		// Split a compound only when its last part is a sequence word and the
		// next field is a number that needs normalization. This keeps
		// "Dune:Part Two" becoming "dune 2" while "Green-Book" stays joined.
		splitSequence := false
		if len(parts) > 1 && isSequenceWord(parts[len(parts)-1]) && i+1 < len(words) {
			nextParts := strings.Fields(NormalizeTitle(words[i+1]))
			if len(nextParts) > 0 {
				next := nextParts[0]
				if _, ok := romanNumerals[next]; ok {
					splitSequence = true
				}
				if _, ok := numberWords[next]; ok {
					splitSequence = true
				}
				if allDigits([]rune(next)) {
					splitSequence = true
				}
			}
		}
		if len(parts) > 1 && !splitSequence {
			fields = append(fields, strings.Join(parts, "-"))
			continue
		}
		fields = append(fields, parts...)
	}

	tokens := make([]string, len(fields))
	for i, tok := range fields {
		prev := ""
		if i > 0 {
			prev = fields[i-1]
		}
		if !strings.Contains(tok, "-") {
			if n, ok := romanNumerals[tok]; ok && isSequenceWord(prev) {
				tokens[i] = strconv.Itoa(n)
				continue
			}
			if isSequenceWord(prev) {
				if n, ok := numberWords[tok]; ok {
					tokens[i] = strconv.Itoa(n)
					continue
				}
			}
		}
		tokens[i] = tok
	}

	out := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		// "Part 2" and "2" mean the same thing in a title, so drop "part" when
		// a number follows it.
		if tok == "part" && i+1 < len(tokens) {
			if _, err := strconv.Atoi(tokens[i+1]); err == nil {
				continue
			}
		}
		switch tok {
		case "the", "a", "an":
			continue
		}
		out = append(out, tok)
	}
	if len(out) == 0 {
		// A title that is only an article ("A") must keep its token.
		return tokens
	}
	return out
}

// TitleMatches reports whether title matches query after NormalizeTitle.
// Articles ("the", "a", "an") are ignored unless the whole title is an article.
// Tokens are compared with the same matcher used for site search. strong is true
// when every query token matched. Numeric tokens must always match exactly.
// In loose mode the wider matcher (wildcards, bigger spelling drift) is used
// and at least two thirds of the query tokens must match.
func TitleMatches(query, title string, loose bool) (matched, strong bool) {
	q := titleTokens(query)
	if len(q) == 0 {
		return false, false
	}
	t := strings.Fields(NormalizeTitle(title))
	if len(t) == 0 {
		return false, false
	}
	words := make(map[string]bool, len(t))
	for _, tok := range t {
		words[tok] = true
	}
	hits := 0
	for _, tok := range q {
		ok := matchesQueryToken(words, words, tok, loose)
		mandatory := allDigits([]rune(tok))
		if !mandatory {
			for _, part := range compoundParts(tok) {
				if allDigits([]rune(part)) {
					mandatory = true
					break
				}
			}
		}
		if !ok && mandatory {
			// Sequel numbers and title years must match exactly. Loose
			// matching may drop a word, but never a number.
			return false, false
		}
		if ok {
			hits++
		}
	}
	strong = hits == len(q)
	if !loose {
		return strong, strong
	}
	need := (len(q)*2 + 2) / 3
	return hits >= need, strong
}

func genericTitle(title string) bool {
	for _, prefix := range []string{"search results", "results for", "most relevant", "click here"} {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(title)), prefix) {
			return true
		}
	}
	return false
}

func scoreMatch(title, href string, tokens []string, starred bool, loose bool) (float64, bool) {
	if len(tokens) == 0 || genericTitle(title) {
		return 0, false
	}
	lowerTitle := strings.ToLower(title)
	normalizedTitle := NormalizeTitle(title)
	lowerHref := strings.ToLower(href)

	// The visible text must actually match. A URL full of the right words is
	// not enough: search pages often put those words in tracking links with
	// useless text like "Most relevant" or "Click here".
	rawWords := wordVariants(lowerTitle)
	normWords := wordVariants(normalizedTitle)
	words := make(map[string]bool, len(rawWords)+len(normWords))
	for word := range rawWords {
		words[word] = true
	}
	for word := range normWords {
		words[word] = true
	}
	titleHits := 0
	for _, token := range tokens {
		// Rating digits are removed from the normalized title. Numeric
		// tokens such as a sequel number or year, including numeric parts
		// of a compound token, match only real title words, not a rating
		// like "2/5".
		if matchesQueryToken(words, normWords, token, loose) {
			titleHits++
		}
	}
	ratio := float64(titleHits) / float64(len(tokens))
	phrase := containsPhrase(lowerTitle, tokens, loose) || containsPhrase(normalizedTitle, tokens, loose)

	if loose {
		// Long titles need a phrase match: hitting all the words of
		// "the subtle art..." is not enough to prove it is that book.
		if len(tokens) >= 5 {
			minHits := (len(tokens)*3 + 4) / 5 // 60%
			if !phrase || titleHits < minHits {
				return 0, false
			}
		} else if titleHits < (len(tokens)*2+2)/3 { // at least ~66%
			return 0, false
		}
	} else if titleHits != len(tokens) {
		// Every token must appear in the title for movies and shows. Partial
		// matches are how you end up playing Toy Story 3 when you asked for
		// Toy Story 4.
		return 0, false
	}

	score := ratio
	if phrase {
		score += 0.5
	}
	if exactPhrase(lowerTitle, tokens, loose) || exactPhrase(normalizedTitle, tokens, loose) {
		score += 1
	}
	if strings.Contains(lowerHref, strings.Join(tokens, "-")) {
		score += 0.5
	}
	if starred {
		score += 0.3
	}
	if score < 0.75 {
		return 0, false
	}
	return score, true
}

func cleanText(s string) string {
	s = tagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

func resolve(root *url.URL, href string) (*url.URL, error) {
	ref, err := url.Parse(href)
	if err != nil {
		return nil, err
	}
	return root.ResolveReference(ref), nil
}

func baseURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	// Host, not Hostname(): a local test server (and some real sites) use a
	// non-default port, and dropping it would send requests to port 80/443.
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

func candidateURLs(base, query string) []string {
	return candidateURLsWithPaths(base, query, searchPaths)
}

func candidateURLsWithPaths(base, query string, paths []string) []string {
	q := url.QueryEscape(query)
	slug := url.PathEscape(strings.Join(strings.Fields(strings.ToLower(query)), "-"))
	escaped := url.PathEscape(query)

	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, base+fmt.Sprintf(path, q, slug, escaped))
	}
	return out
}
