package manga

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// MangaKatana reads MangaKatana's search, chapter list and page tokens.
type MangaKatana struct {
	baseURL string
	client  *http.Client
}

// NewMangaKatana returns a MangaKatana provider with sensible defaults.
func NewMangaKatana() *MangaKatana {
	return &MangaKatana{
		baseURL: "https://mangakatana.com",
		client:  newHTTPClient(),
	}
}

func (m *MangaKatana) Name() string  { return "katana" }
func (m *MangaKatana) Label() string { return "MangaKatana" }

var (
	ktTitleAnchor = regexp.MustCompile(`(?s)<a\b([^>]*\bclass="[^"]*\btitle\b[^"]*"[^>]*)>(.*?)</a>`)
	ktChapterLink = regexp.MustCompile(`(?s)<a\b([^>]*href="([^"]*/manga/[^"]+/c[0-9]+[^"]*)"[^>]*)>(.*?)</a>`)
	ktImgTag      = regexp.MustCompile(`(?s)<img\b[^>]*>`)
	ktThzq        = regexp.MustCompile(`var\s+thzq\s*=\s*\[`)
)

func (m *MangaKatana) Search(ctx context.Context, query string, limit int) ([]Manga, error) {
	form := url.Values{"s": {query}, "search_by": {"m_name"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", BrowserUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("Origin", m.origin())
	req.Header.Set("Referer", m.baseURL+"/")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("mangakatana returned HTTP %d", resp.StatusCode)
	}

	type entry struct {
		title string
		cover string
		order int
	}
	found := make(map[string]*entry)
	var order []string
	for _, match := range ktTitleAnchor.FindAllStringSubmatch(string(bodyBytes), -1) {
		attrs, inner := match[1], match[2]
		href := attrValue(attrs, "href")
		if !strings.Contains(href, "/manga/") {
			continue
		}
		ref := resolveURL(m.baseURL+"/", href)
		u, err := url.Parse(ref)
		if err != nil {
			continue
		}
		id := strings.Trim(strings.TrimPrefix(u.Path, "/manga/"), "/")
		if id == "" {
			continue
		}
		e := found[id]
		if e == nil {
			e = &entry{order: len(order)}
			found[id] = e
			order = append(order, id)
		}
		if strings.Contains(strings.ToLower(inner), "<img") {
			if im := ktImgTag.FindString(inner); im != "" {
				e.cover = attrValue(im, "data-src")
				if e.cover == "" {
					e.cover = attrValue(im, "src")
				}
				e.cover = resolveURL(m.baseURL+"/", e.cover)
			}
			continue
		}
		if title := stripTags(inner); title != "" {
			e.title = title
		}
	}
	out := make([]Manga, 0, len(order))
	for _, id := range order {
		e := found[id]
		if e == nil || e.title == "" {
			continue
		}
		out = append(out, Manga{
			Source:      "katana",
			SourceLabel: "MangaKatana",
			ID:          id,
			Title:       e.title,
			Cover:       e.cover,
			URL:         m.baseURL + "/manga/" + id,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *MangaKatana) Chapters(ctx context.Context, mangaID, _ string) ([]Chapter, error) {
	mangaID = strings.Trim(strings.TrimSpace(mangaID), "/")
	mangaURL := m.baseURL + "/manga/" + mangaID
	body, err := m.getHTML(ctx, mangaURL, m.baseURL+"/")
	if err != nil {
		return nil, err
	}
	if idx := strings.Index(body, "class=\"chapters\""); idx >= 0 {
		body = body[idx:]
		if end := strings.Index(body, "</table>"); end >= 0 {
			body = body[:end]
		}
	}
	matches := ktChapterLink.FindAllStringSubmatch(body, -1)
	out := make([]Chapter, 0, len(matches))
	seen := make(map[string]bool)
	for i, match := range matches {
		href := attrValue(match[1], "href")
		ref := resolveURL(m.baseURL+"/", href)
		u, err := url.Parse(ref)
		if err != nil {
			continue
		}
		path := u.Path
		if !strings.HasPrefix(path, "/manga/") {
			path = "/manga/" + mangaID + "/" + strings.TrimPrefix(path, "/")
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		title := stripTags(match[3])
		number := parseChapterNumber(title)
		if number == 0 {
			if mm := regexp.MustCompile(`/c([0-9]+(?:\.[0-9]+)?)$`).FindStringSubmatch(path); len(mm) == 2 {
				number, _ = parseFloatErr(mm[1])
			}
		}
		if number == 0 {
			number = float64(i + 1)
		}
		if title == "" {
			title = fmt.Sprintf("Chapter %s", formatNumber(number))
		}
		out = append(out, Chapter{
			ID:     path,
			Number: number,
			Volume: parseVolume(title),
			Title:  title,
			Lang:   "en",
		})
	}
	sortChapters(out)
	return out, nil
}

func (m *MangaKatana) Pages(ctx context.Context, chapterID string) ([]Page, error) {
	chapterURL := resolveURL(m.baseURL+"/", chapterID)
	body, err := m.getHTML(ctx, chapterURL, m.baseURL+"/")
	if err != nil {
		return nil, err
	}
	loc := ktThzq.FindStringIndex(body)
	if loc == nil {
		return nil, fmt.Errorf("mangakatana page did not include the page list for %s", chapterID)
	}
	start := strings.Index(body[loc[0]:], "[")
	if start < 0 {
		return nil, fmt.Errorf("mangakatana page list is malformed")
	}
	urls := parseJSStringArray(body, loc[0]+start)
	if len(urls) == 0 {
		return nil, fmt.Errorf("mangakatana returned no pages for %s", chapterID)
	}
	out := make([]Page, 0, len(urls))
	for _, src := range urls {
		src = strings.TrimSpace(src)
		if src == "" || strings.HasPrefix(src, "data:") {
			continue
		}
		out = append(out, Page{
			Index:   len(out),
			URL:     resolveURL(m.baseURL+"/", src),
			Referer: m.baseURL + "/",
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("mangakatana returned no pages for %s", chapterID)
	}
	return out, nil
}

// parseJSStringArray reads a JavaScript array of quoted strings starting at
// the '[' at s[start]. It tolerates single or double quotes, escaped
// characters, whitespace and trailing commas.
func parseJSStringArray(s string, start int) []string {
	if start < 0 || start >= len(s) || s[start] != '[' {
		return nil
	}
	var out []string
	i := start + 1
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == ',') {
			i++
		}
		if i >= len(s) || s[i] == ']' {
			break
		}
		quote := s[i]
		if quote != '\'' && quote != '"' {
			// Skip an unexpected non-string token up to the next separator.
			for i < len(s) && s[i] != ',' && s[i] != ']' {
				i++
			}
			continue
		}
		i++
		var b strings.Builder
		for i < len(s) {
			c := s[i]
			if c == '\\' && i+1 < len(s) {
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			if c == quote {
				i++
				break
			}
			b.WriteByte(c)
			i++
		}
		out = append(out, b.String())
	}
	return out
}

func (m *MangaKatana) origin() string {
	u, err := url.Parse(m.baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return m.baseURL
	}
	return u.Scheme + "://" + u.Host
}

func (m *MangaKatana) getHTML(ctx context.Context, endpoint, referer string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", BrowserUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("mangakatana returned HTTP %d", resp.StatusCode)
	}
	return string(body), nil
}

func parseFloatErr(s string) (float64, error) {
	var n float64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%f", &n)
	return n, err
}
