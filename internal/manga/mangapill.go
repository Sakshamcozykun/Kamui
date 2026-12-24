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

// MangaPill reads the server-rendered MangaPill pages.
type MangaPill struct {
	baseURL string
	client  *http.Client
}

// NewMangaPill returns a MangaPill provider with sensible defaults.
func NewMangaPill() *MangaPill {
	return &MangaPill{
		baseURL: "https://mangapill.com",
		client:  newHTTPClient(),
	}
}

func (m *MangaPill) Name() string  { return "mangapill" }
func (m *MangaPill) Label() string { return "MangaPill" }

var (
	mpSearchAnchor = regexp.MustCompile(`(?s)<a\b([^>]*href="([^"]*/manga/[^"]+)"[^>]*)>(.*?)</a>`)
	mpTitleDiv     = regexp.MustCompile(`(?s)class="[^"]*\bfont-black\b[^"]*"[^>]*>(.*?)</div>`)
	mpChapterLink  = regexp.MustCompile(`(?s)<a\b([^>]*href="([^"]*/chapters/[^"]+)"[^>]*)>(.*?)</a>`)
	mpImgTag       = regexp.MustCompile(`(?s)<img\b[^>]*>`)
)

func (m *MangaPill) Search(ctx context.Context, query string, limit int) ([]Manga, error) {
	endpoint := m.baseURL + "/quick-search?" + url.Values{"q": {query}}.Encode()
	body, err := m.getHTML(ctx, endpoint, m.baseURL+"/")
	if err != nil {
		return nil, err
	}
	matches := mpSearchAnchor.FindAllStringSubmatch(body, -1)
	out := make([]Manga, 0, len(matches))
	seen := make(map[string]bool)
	for _, match := range matches {
		href := strings.TrimSpace(match[2])
		inner := match[3]
		if href == "" || seen[href] {
			continue
		}
		title := ""
		if tm := mpTitleDiv.FindStringSubmatch(inner); len(tm) == 2 {
			title = stripTags(tm[1])
		}
		if title == "" {
			title = stripTags(inner)
		}
		if title == "" {
			continue
		}
		cover := ""
		if im := mpImgTag.FindString(inner); im != "" {
			cover = attrValue(im, "data-src")
			if cover == "" {
				cover = attrValue(im, "src")
			}
			cover = resolveURL(m.baseURL+"/", cover)
		}
		seen[href] = true
		year := 0
		if ym := regexp.MustCompile(`\b(19|20)[0-9]{2}\b`).FindString(stripTags(inner)); ym != "" {
			fmt.Sscanf(ym, "%d", &year)
		}
		out = append(out, Manga{
			Source:      "mangapill",
			SourceLabel: "MangaPill",
			ID:          href,
			Title:       title,
			Cover:       cover,
			URL:         resolveURL(m.baseURL+"/", href),
			Year:        year,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *MangaPill) Chapters(ctx context.Context, mangaID, _ string) ([]Chapter, error) {
	pageURL := resolveURL(m.baseURL+"/", mangaID)
	body, err := m.getHTML(ctx, pageURL, m.baseURL+"/")
	if err != nil {
		return nil, err
	}
	// Chapter links live inside the #chapters block. Restrict parsing there
	// when present so recommendations or footer links are ignored.
	if idx := strings.Index(body, `id="chapters"`); idx >= 0 {
		body = body[idx:]
	}
	matches := mpChapterLink.FindAllStringSubmatch(body, -1)
	out := make([]Chapter, 0, len(matches))
	seen := make(map[string]bool)
	for i, match := range matches {
		href := strings.TrimSpace(match[2])
		if href == "" || seen[href] {
			continue
		}
		seen[href] = true
		label := stripTags(match[3])
		if label == "" {
			label = attrValue(match[1], "title")
		}
		number := parseChapterNumber(label)
		if number == 0 {
			number = parseChapterNumber(href)
		}
		if number == 0 {
			number = float64(i + 1)
		}
		title := label
		if title == "" {
			title = fmt.Sprintf("Chapter %s", formatNumber(number))
		}
		out = append(out, Chapter{
			ID:     href,
			Number: number,
			Title:  title,
			Lang:   "en",
		})
	}
	sortChapters(out)
	return out, nil
}

func (m *MangaPill) Pages(ctx context.Context, chapterID string) ([]Page, error) {
	pageURL := resolveURL(m.baseURL+"/", chapterID)
	body, err := m.getHTML(ctx, pageURL, m.baseURL+"/")
	if err != nil {
		return nil, err
	}
	tags := mpImgTag.FindAllString(body, -1)
	out := make([]Page, 0, len(tags))
	referer := m.baseURL + "/"
	for _, tag := range tags {
		class := attrValue(tag, "class")
		alt := attrValue(tag, "alt")
		isPage := strings.Contains(class, "js-page") || strings.Contains(strings.ToLower(alt), "page")
		if !isPage {
			continue
		}
		src := attrValue(tag, "data-src")
		if src == "" {
			src = attrValue(tag, "src")
		}
		if src == "" || strings.HasPrefix(strings.ToLower(src), "data:") {
			continue
		}
		out = append(out, Page{
			Index:   len(out),
			URL:     resolveURL(m.baseURL+"/", src),
			Referer: referer,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("mangapill returned no pages for %s", chapterID)
	}
	return out, nil
}

func (m *MangaPill) getHTML(ctx context.Context, endpoint, referer string) (string, error) {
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
		return "", fmt.Errorf("mangapill returned HTTP %d", resp.StatusCode)
	}
	return string(body), nil
}

func formatNumber(n float64) string {
	if n == float64(int64(n)) {
		return fmt.Sprintf("%d", int64(n))
	}
	return fmt.Sprintf("%g", n)
}
