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
	out := pstreamResults(entries, source, tokens, cfg, func(entry mediaEntry) string {
		return pstreamMediaURL(base, entry.MediaType, entry.ID, entry.Title, true)
	})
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
	out := pstreamResults(entries, source, tokens, cfg, func(entry mediaEntry) string {
		return pstreamMediaURL(base, entry.MediaType, entry.ID, entry.Title, normalRouter)
	})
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

func pstreamResults(entries []mediaEntry, source fmhy.Source, tokens []string, cfg Config, link func(mediaEntry) string) []Result {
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
		href := link(entry)
		if seen[href] {
			continue
		}
		score, ok := scoreMatch(title, href, tokens, source.Starred, cfg.Loose)
		if !ok {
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
