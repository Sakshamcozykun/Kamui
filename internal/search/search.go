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

// Config controls the run.
type Config struct {
	Workers    int
	Timeout    time.Duration
	MaxBytes   int64
	PerSite    int
	Limit      int
	NoDedupe   bool // skip host dedupe (caller will dedupe after its own filtering)
	OnProgress func(done, total int)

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

	tokens := strings.Fields(strings.ToLower(query))
	results := make([]Result, 0, len(sources)*cfg.PerSite)
	attempts := make([]Attempt, len(sources))

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = cfg.Workers
	client := &http.Client{Transport: transport}

	sem := make(chan struct{}, cfg.Workers)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex // guards the shared results slice
		done int
	)

	for i, source := range sources {
		wg.Add(1)
		sem <- struct{}{}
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

	slices.SortStableFunc(results, func(a, b Result) int {
		if c := int(b.Score*1000) - int(a.Score*1000); c != 0 {
			return c
		}
		return a.Order - b.Order
	})

	// Dedupe by host domain for cross-provider diversity.
	if !cfg.NoDedupe {
		results = dedupeByHost(results)
	}

	if cfg.Limit > 0 && len(results) > cfg.Limit {
		results = results[:cfg.Limit]
	}
	return results, attempts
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
	for _, candidate := range candidateURLsWithPaths(base, query, paths) {
		found, code, anchors, err := fetchAndMatch(ctx, client, candidate, base, tokens, source, cfg)
		attempt.URL, attempt.Code, attempt.Anchors, attempt.Matched = candidate, code, anchors, len(found)
		attempt.Err = err
		if len(found) > 0 {
			attempt.Via = "http"
			return found, attempt
		}
	}

	// The static search paths did not work. Many SPAs expose a different
	// search form, a JSON payload, or a site-family API that is much faster
	// than rendering the page in a browser.
	found, via, code, links, err := fallbackSearch(ctx, client, base, tokens, query, source, cfg)
	if len(found) > 0 {
		attempt.Matched, attempt.Via, attempt.Code, attempt.Anchors, attempt.Err = len(found), via, code, links, ""
		return found, attempt
	}
	if attempt.Err == "" && err != "" {
		attempt.Err = err
	}
	return nil, attempt
}

// fallbackSearch runs after the generic search paths have all failed. It
// tries the site's own search form/schema template, embedded JSON data and
// finally the fast P-Stream APIs. Everything here uses plain HTTP; no browser
// is launched.
func fallbackSearch(ctx context.Context, client *http.Client, base string, tokens []string, query string, source fmhy.Source, cfg Config) ([]Result, string, int, int, string) {
	var (
		lastCode int
		lastErr  string
	)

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
			page, code, err := getBody(ctx, client, route, base, cfg)
			if err != nil {
				lastCode, lastErr = code, err.Error()
				continue
			}
			lastCode = code
			if out, links := matchHTML(string(page), root, tokens, source, cfg); len(out) > 0 {
				return out, "discovered", code, links, ""
			}
		}
	}

	if out, ok, code, links := pstreamSearch(ctx, client, base, tokens, query, source, cfg); ok {
		if len(out) > 0 {
			return out, "pstream", code, links, ""
		}
		lastCode = code
	}

	return nil, "", lastCode, 0, lastErr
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
	for start := 0; start+len(tokens) <= len(variants); start++ {
		matched := true
		for i, token := range tokens {
			if !matchesToken(variants[start+i], token, loose) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// exactPhrase reports whether the visible text is just the searched title.
// Short queries such as "dune" match many different books; an exact match is
// a much stronger signal and should rank first.
func exactPhrase(title string, tokens []string, loose bool) bool {
	words := strings.Fields(title)
	// Result titles usually append the release year ("Spider-Man 2 2004" or
	// "Spider-Man 2 (2004)"). It is metadata, not part of the title, so
	// ignore a trailing release year when deciding if this is an exact match.
	// Years that are part of a title ("Blade Runner 2049") are far in the
	// future and stay, keeping sequels from looking like exact matches.
	for len(words) > len(tokens) && isReleaseYear(words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	if len(words) != len(tokens) {
		return false
	}
	for i, word := range words {
		if !matchesToken(wordVariants(word), tokens[i], loose) {
			return false
		}
	}
	return true
}

func isReleaseYear(word string) bool {
	digits := strings.TrimFunc(word, func(r rune) bool { return !unicode.IsDigit(r) })
	if len(digits) != 4 || !allDigits([]rune(digits)) {
		return false
	}
	year := int(digits[0]-'0')*1000 + int(digits[1]-'0')*100 + int(digits[2]-'0')*10 + int(digits[3]-'0')
	return year >= 1900 && year <= 2035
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
	lowerHref := strings.ToLower(href)

	// The visible text must actually match. A URL full of the right words is
	// not enough: search pages often put those words in tracking links with
	// useless text like "Most relevant" or "Click here".
	words := wordVariants(lowerTitle)
	titleHits := 0
	for _, token := range tokens {
		if matchesToken(words, token, loose) {
			titleHits++
		}
	}
	ratio := float64(titleHits) / float64(len(tokens))
	phrase := containsPhrase(lowerTitle, tokens, loose)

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
	if exactPhrase(lowerTitle, tokens, loose) {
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
