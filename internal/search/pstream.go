package search

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

// tmdbSearchBases are tried in order. The api.tmdb.org host is the same
// service as api.themoviedb.org but is reachable from networks that block the
// canonical host.
var tmdbSearchBases = []string{"https://api.tmdb.org/3", "https://api.themoviedb.org/3"}

var (
	tmdbKeyRe         = regexp.MustCompile(`(?i)VITE_TMDB_READ_API_KEY\s*:\s*["']([0-9a-f]{32})["']`)
	normalRouterOffRe = regexp.MustCompile(`(?i)VITE_NORMAL_ROUTER\s*:\s*false`)
	nonSlugRe         = regexp.MustCompile(`[^a-z0-9]+`)
	fourDigitYearRe   = regexp.MustCompile(`^\d{4}`)
)

// mediaEntry is the common shape returned by P-Stream's own /api/search
// endpoint and by TMDB's multi-search endpoint.
type mediaEntry struct {
	ID        int
	MediaType string // movie or tv
	Title     string
	Year      string
}

// mediaJSON accepts both TMDB's snake_case fields and the camelCase fields
// used by P-Stream's own backend, so one struct covers both adapters.
type mediaJSON struct {
	ID                int    `json:"id"`
	MediaType         string `json:"media_type"`
	MediaTypeCamel    string `json:"mediaType"`
	Title             string `json:"title"`
	Name              string `json:"name"`
	ReleaseDate       string `json:"release_date"`
	ReleaseDateCamel  string `json:"releaseDate"`
	FirstAirDate      string `json:"first_air_date"`
	FirstAirDateCamel string `json:"firstAirDate"`
}

type mediaSearchResponse struct {
	Results []mediaJSON `json:"results"`
}

func (m mediaJSON) entry() mediaEntry {
	kind := strings.ToLower(m.MediaType)
	if kind == "" {
		kind = strings.ToLower(m.MediaTypeCamel)
	}
	if kind == "show" || kind == "series" {
		kind = "tv"
	}
	if kind != "movie" && kind != "tv" {
		return mediaEntry{}
	}

	title := m.Title
	if title == "" {
		title = m.Name
	}
	year := dateYear(m.ReleaseDate)
	if year == "" {
		year = dateYear(m.ReleaseDateCamel)
	}
	if year == "" {
		year = dateYear(m.FirstAirDate)
	}
	if year == "" {
		year = dateYear(m.FirstAirDateCamel)
	}
	return mediaEntry{ID: m.ID, MediaType: kind, Title: title, Year: year}
}

func dateYear(date string) string {
	if len(date) < 4 {
		return ""
	}
	return fourDigitYearRe.FindString(date)
}

// pstreamSearch tries the two fast P-Stream families before giving up:
//
//   - a Next.js P-Stream site exposes /api/search?q= as JSON
//   - the Vite P-Stream frontend ships a public TMDB read key in /config.js
//
// Both return TMDB IDs, which is enough to build the /media/tmdb-movie-<id>
// page link without rendering the site in a browser.
func pstreamSearch(ctx context.Context, client *http.Client, base string, tokens []string, query string, source fmhy.Source, cfg Config) ([]Result, bool, int, int) {
	if out, ok, code, links := pstreamAPISearch(ctx, client, base, tokens, query, source, cfg); ok {
		return out, true, code, links
	}
	return pstreamConfigSearch(ctx, client, base, tokens, query, source, cfg)
}

// pstreamAPISearch treats a site exposing /api/search?q= as a P-Stream
// lookalike. That endpoint is served by real P-Stream frontends but also by
// unrelated Next.js clones that route movie pages differently, so every
// synthesized link is verified and allowed to fall back to /movie/<id> or
// /tv/<id> before it is reported.
func pstreamAPISearch(ctx context.Context, client *http.Client, base string, tokens []string, query string, source fmhy.Source, cfg Config) ([]Result, bool, int, int) {
	target := base + "/api/search?q=" + url.QueryEscape(query)
	body, code, err := getBody(ctx, client, target, base, cfg)
	if err != nil {
		return nil, false, code, 0
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return nil, false, code, 0
	}

	var response mediaSearchResponse
	if err := json.Unmarshal(body, &response); err != nil || response.Results == nil {
		return nil, false, code, 0
	}
	entries := make([]mediaEntry, 0, len(response.Results))
	for _, item := range response.Results {
		if entry := item.entry(); entry.ID != 0 && entry.Title != "" {
			entries = append(entries, entry)
		}
	}
	out := pstreamResults(ctx, client, base, entries, source, tokens, cfg, func(entry mediaEntry) []string {
		return pstreamAPICandidates(base, entry)
	}, true)
	return out, true, code, len(response.Results)
}

func pstreamConfigSearch(ctx context.Context, client *http.Client, base string, tokens []string, query string, source fmhy.Source, cfg Config) ([]Result, bool, int, int) {
	body, code, err := getBody(ctx, client, base+"/config.js", base, cfg)
	if err != nil {
		return nil, false, code, 0
	}
	config := string(body)
	if !strings.Contains(config, "__CONFIG__") && !strings.Contains(config, "VITE_TMDB_READ_API_KEY") {
		return nil, false, code, 0
	}

	var key string
	if m := tmdbKeyRe.FindStringSubmatch(config); len(m) > 1 {
		key = m[1]
	}
	if key == "" {
		return nil, false, code, 0
	}

	entries, code, err := tmdbSearch(ctx, client, key, query, cfg)
	if err != nil {
		return nil, true, code, 0
	}
	normalRouter := !normalRouterOffRe.MatchString(config)
	out := pstreamResults(ctx, client, base, entries, source, tokens, cfg, func(entry mediaEntry) []string {
		return []string{pstreamMediaURL(base, entry.MediaType, entry.ID, entry.Title, normalRouter)}
	}, false)
	return out, true, code, len(entries)
}

func tmdbSearch(ctx context.Context, client *http.Client, key, query string, cfg Config) ([]mediaEntry, int, error) {
	var lastCode int
	var lastErr error
	for _, apiBase := range tmdbSearchBases {
		target := apiBase + "/search/multi?api_key=" + url.QueryEscape(key) +
			"&query=" + url.QueryEscape(query) + "&include_adult=false&language=en-US&page=1"
		body, code, err := getBody(ctx, client, target, "", cfg)
		lastCode = code
		if err != nil {
			lastErr = err
			continue
		}
		var response mediaSearchResponse
		if err := json.Unmarshal(body, &response); err != nil {
			lastErr = err
			continue
		}
		entries := make([]mediaEntry, 0, len(response.Results))
		for _, item := range response.Results {
			if entry := item.entry(); entry.ID != 0 && entry.Title != "" {
				entries = append(entries, entry)
			}
		}
		return entries, code, nil
	}
	return nil, lastCode, lastErr
}

// pstreamResults scores entries and turns matching ones into results.
// candidates returns the page URLs to try for an entry, most preferred first.
// When verify is true every candidate is fetched and the first 2xx response
// wins; an entry whose candidates are all unreachable is dropped instead of
// being reported as a broken link. Config-driven P-Stream sites already know
// their exact route, so they pass verify=false.
func pstreamResults(ctx context.Context, client *http.Client, base string, entries []mediaEntry, source fmhy.Source, tokens []string, cfg Config, candidates func(mediaEntry) []string, verify bool) []Result {
	out := make([]Result, 0, cfg.PerSite)
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.ID == 0 || entry.Title == "" {
			continue
		}
		title := entry.Title
		if entry.Year != "" {
			title += " (" + entry.Year + ")"
		}
		urls := candidates(entry)
		if len(urls) == 0 {
			continue
		}
		href := urls[0]
		score, ok := scoreMatch(title, href, tokens, source.Starred, cfg.Loose)
		if !ok {
			continue
		}
		if verify {
			resolved, reachable := firstReachable(ctx, client, base, urls, cfg)
			if !reachable {
				continue
			}
			href = resolved
			if href != urls[0] {
				// Score the URL that is actually reported: the guessed route may
				// have earned a slug bonus the fallback route does not contain.
				if fallbackScore, ok := scoreMatch(title, href, tokens, source.Starred, cfg.Loose); ok {
					score = fallbackScore
				}
			}
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		out = append(out, Result{
			Site: source.Name, Title: title, URL: href,
			Score: score, Order: source.Order,
		})
		if len(out) >= cfg.PerSite {
			break
		}
	}
	return out
}

// firstReachable returns the first candidate URL that answers with a 2xx
// response. getBody reports non-2xx statuses as errors, so err == nil is the
// reachability check.
func firstReachable(ctx context.Context, client *http.Client, base string, candidates []string, cfg Config) (string, bool) {
	for _, target := range candidates {
		if _, _, err := getBody(ctx, client, target, base, cfg); err == nil {
			return target, true
		}
	}
	return "", false
}

// pstreamAPICandidates prefers the canonical P-Stream /media/tmdb-... route and
// falls back to the plain /movie/<id> or /tv/<id> route used by Next.js
// lookalikes that serve a P-Stream-shaped /api/search payload.
func pstreamAPICandidates(base string, entry mediaEntry) []string {
	primary := pstreamMediaURL(base, entry.MediaType, entry.ID, entry.Title, true)
	direct := pstreamDirectURL(base, entry)
	if direct == "" || direct == primary {
		return []string{primary}
	}
	return []string{primary, direct}
}

func pstreamDirectURL(base string, entry mediaEntry) string {
	var route string
	switch entry.MediaType {
	case "movie":
		route = "movie"
	case "tv":
		route = "tv"
	default:
		return ""
	}
	return base + "/" + route + "/" + strconv.Itoa(entry.ID)
}

// pstreamMediaURL builds the canonical P-Stream media page. The frontend
// accepts /media/tmdb-movie-558-spider-man-2 (and the tv equivalent) on both
// the Next.js and Vite builds.
func pstreamMediaURL(base, mediaType string, id int, title string, normalRouter bool) string {
	path := "/media/tmdb-" + mediaType + "-" + strconv.Itoa(id)
	if slug := slugify(title); slug != "" {
		path += "-" + slug
	}
	if !normalRouter {
		path = "/#" + path
	}
	return base + path
}

func slugify(title string) string {
	return strings.Trim(nonSlugRe.ReplaceAllString(strings.ToLower(title), "-"), "-")
}
