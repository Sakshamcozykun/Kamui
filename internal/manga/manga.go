// Package manga finds manga and chapters through public reading providers,
// then returns ordered page image URLs for the terminal reader.
//
// The provider behaviour is adapted from Tanko's provider plugins
// (mangadex, mangapill and katana). Everything here is plain HTTP with a
// small amount of HTML and JSON parsing so it works without a browser.
package manga

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BrowserUserAgent is sent to provider sites and image hosts.
const BrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Manga is one search result from a provider.
type Manga struct {
	Source      string `json:"source"`
	SourceLabel string `json:"source_label"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Cover       string `json:"cover,omitempty"`
	URL         string `json:"url,omitempty"`
	Year        int    `json:"year,omitempty"`
	Status      string `json:"status,omitempty"`
}

// Chapter is one readable chapter in reading order.
type Chapter struct {
	ID     string  `json:"id"`
	Number float64 `json:"number"`
	Volume string  `json:"volume,omitempty"`
	Title  string  `json:"title"`
	Lang   string  `json:"lang,omitempty"`
	Pages  int     `json:"pages,omitempty"`
}

// Label returns the text shown in the chapter picker.
func (c Chapter) Label() string {
	title := strings.TrimSpace(c.Title)
	if title == "" {
		if c.Number > 0 {
			title = "Chapter " + strconv.FormatFloat(c.Number, 'f', -1, 64)
		} else {
			title = "Chapter"
		}
	}
	if c.Lang != "" && c.Lang != "en" {
		return title + " [" + c.Lang + "]"
	}
	return title
}

// Page is one image in a chapter.
type Page struct {
	Index   int    `json:"index"`
	URL     string `json:"url"`
	Referer string `json:"-"`
}

// Provider is a manga reading source.
type Provider interface {
	Name() string
	Label() string
	Search(ctx context.Context, query string, limit int) ([]Manga, error)
	Chapters(ctx context.Context, mangaID, lang string) ([]Chapter, error)
	Pages(ctx context.Context, chapterID string) ([]Page, error)
}

// Attempt records how one provider responded during a search.
type Attempt struct {
	Provider string        `json:"provider"`
	Results  int           `json:"results"`
	Error    string        `json:"error,omitempty"`
	Duration time.Duration `json:"duration"`
}

// Options controls a parallel search.
type Options struct {
	Limit   int
	Lang    string
	Timeout time.Duration
}

// DefaultProviders returns the built-in providers in preference order.
func DefaultProviders() []Provider {
	return []Provider{
		NewMangaDex(),
		NewMangaPill(),
		NewMangaKatana(),
	}
}

// SelectProviders filters providers by a comma or space separated list.
// Names accept common aliases; empty and "all" keep every provider.
func SelectProviders(all []Provider, spec string) ([]Provider, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" || spec == "all" {
		return append([]Provider(nil), all...), nil
	}
	wanted := make(map[string]bool)
	for _, part := range strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		switch part {
		case "all":
			return append([]Provider(nil), all...), nil
		case "md", "manga-dex", "mangadex":
			wanted["mangadex"] = true
		case "mp", "pill", "mangapill":
			wanted["mangapill"] = true
		case "kt", "katana", "mangakatana":
			wanted["katana"] = true
		default:
			return nil, fmt.Errorf("unknown provider %q (choose mangadex, mangapill, katana, or all)", part)
		}
	}
	out := make([]Provider, 0, len(all))
	for _, p := range all {
		if wanted[strings.ToLower(p.Name())] {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no providers selected")
	}
	return out, nil
}

// Search runs every provider concurrently and returns ranked results plus one
// attempt per provider. A failing provider never hides results from the rest.
func Search(ctx context.Context, providers []Provider, query string, opts Options) ([]Manga, []Attempt) {
	query = strings.TrimSpace(query)
	if opts.Limit <= 0 {
		opts.Limit = 15
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	if len(providers) == 0 || query == "" {
		return nil, nil
	}

	type providerResult struct {
		order   int
		results []Manga
		attempt Attempt
	}
	collected := make([]providerResult, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			start := time.Now()
			pctx, cancel := context.WithTimeout(ctx, opts.Timeout)
			defer cancel()
			found, err := p.Search(pctx, query, opts.Limit)
			attempt := Attempt{
				Provider: p.Label(),
				Results:  len(found),
				Duration: time.Since(start),
			}
			if err != nil {
				attempt.Error = err.Error()
				if errors.Is(err, context.DeadlineExceeded) {
					attempt.Error = "timed out"
				}
			}
			collected[i] = providerResult{order: i, results: found, attempt: attempt}
		}(i, p)
	}
	wg.Wait()

	type ranked struct {
		manga Manga
		score int
		order int
		index int
	}
	var all []ranked
	attempts := make([]Attempt, len(providers))
	for i, c := range collected {
		attempts[i] = c.attempt
		seen := make(map[string]bool, len(c.results))
		for j, m := range c.results {
			if m.Source == "" {
				m.Source = providers[i].Name()
			}
			if m.SourceLabel == "" {
				m.SourceLabel = providers[i].Label()
			}
			key := m.ID + "\x00" + strings.ToLower(strings.TrimSpace(m.Title))
			if m.ID != "" && seen[key] {
				continue
			}
			seen[key] = true
			all = append(all, ranked{manga: m, score: titleScore(m.Title, query), order: i, index: j})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score < all[j].score
		}
		if all[i].order != all[j].order {
			return all[i].order < all[j].order
		}
		return all[i].index < all[j].index
	})
	if len(all) > opts.Limit {
		all = all[:opts.Limit]
	}
	results := make([]Manga, len(all))
	for i, r := range all {
		results[i] = r.manga
	}
	return results, attempts
}

func titleScore(title, query string) int {
	t := normalizeTitle(title)
	q := normalizeTitle(query)
	if t == "" || q == "" {
		return 3
	}
	switch {
	case t == q:
		return 0
	case strings.HasPrefix(t, q):
		return 1
	case strings.Contains(t, q):
		return 2
	default:
		return 3
	}
}

func normalizeTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

func resolveURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
	}
	bu, err := url.Parse(base)
	if err != nil {
		return ref
	}
	ru, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return bu.ResolveReference(ru).String()
}

func stripTags(s string) string {
	s = tagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

var (
	tagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
	chapterRe = regexp.MustCompile(`(?i)chapter\s*([0-9]+(?:\.[0-9]+)?)`)
	volRe     = regexp.MustCompile(`(?i)vol(?:ume)?\.?\s*([0-9]+)`)
)

func attrValue(tag, name string) string {
	re := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(name) + `\s*=\s*["']([^"']*)["']`)
	m := re.FindStringSubmatch(tag)
	if len(m) < 2 {
		return ""
	}
	return html.UnescapeString(strings.TrimSpace(m[1]))
}

func parseChapterNumber(text string) float64 {
	if m := chapterRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			return n
		}
	}
	return 0
}

func parseVolume(text string) string {
	if m := volRe.FindStringSubmatch(text); len(m) == 2 {
		return m[1]
	}
	return ""
}

func sortChapters(chapters []Chapter) {
	sort.SliceStable(chapters, func(i, j int) bool {
		if chapters[i].Number != chapters[j].Number {
			return chapters[i].Number < chapters[j].Number
		}
		vi, vj := parseFloatOrZero(chapters[i].Volume), parseFloatOrZero(chapters[j].Volume)
		if vi == vj {
			return false
		}
		// A missing volume sorts after a numbered volume when chapter
		// numbers tie (for example duplicate releases of a special).
		if vi == 0 {
			return false
		}
		if vj == 0 {
			return true
		}
		return vi < vj
	})
}

func parseFloatOrZero(s string) float64 {
	n, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n
}
