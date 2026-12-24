package manga

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// MangaDex's API asks non-browser clients to identify themselves instead of
// sending a browser User-Agent, which triggers its bot challenge redirect.
const mangaDexUserAgent = "Kamui/0.3 (https://github.com/Sakshamcozykun/Kamui)"

// MangaDex reads the public MangaDex JSON API. It supports multiple
// languages through the lang argument and returns chapters in reading order.
type MangaDex struct {
	baseURL string
	client  *http.Client
}

// NewMangaDex returns a MangaDex provider with sensible defaults.
func NewMangaDex() *MangaDex {
	return &MangaDex{
		baseURL: "https://api.mangadex.org",
		client:  newHTTPClient(),
	}
}

func (m *MangaDex) Name() string  { return "mangadex" }
func (m *MangaDex) Label() string { return "MangaDex" }

type mdMangaList struct {
	Data  []mdManga `json:"data"`
	Total int       `json:"total"`
}

type mdManga struct {
	ID         string `json:"id"`
	Attributes struct {
		Title       map[string]string   `json:"title"`
		AltTitles   []map[string]string `json:"altTitles"`
		Description map[string]string   `json:"description"`
		Year        int                 `json:"year"`
		Status      string              `json:"status"`
	} `json:"attributes"`
	Relationships []struct {
		Type       string `json:"type"`
		Attributes struct {
			FileName string `json:"fileName"`
		} `json:"attributes"`
	} `json:"relationships"`
}

func (m *MangaDex) Search(ctx context.Context, query string, limit int) ([]Manga, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	params := url.Values{}
	params.Set("title", query)
	params.Set("limit", strconv.Itoa(limit))
	params.Set("includes[]", "cover_art")
	params.Set("order[relevance]", "desc")
	endpoint := m.baseURL + "/manga?" + params.Encode()

	var payload mdMangaList
	if err := m.getJSON(ctx, endpoint, &payload); err != nil {
		return nil, err
	}
	out := make([]Manga, 0, len(payload.Data))
	for _, item := range payload.Data {
		title := chooseMapValue(item.Attributes.Title, "en")
		if title == "" {
			for _, alt := range item.Attributes.AltTitles {
				if v := chooseMapValue(alt, "en"); v != "" {
					title = v
					break
				}
			}
		}
		if title == "" {
			for _, alt := range item.Attributes.AltTitles {
				if v := firstMapValue(alt); v != "" {
					title = v
					break
				}
			}
		}
		if title == "" {
			continue
		}
		cover := ""
		for _, rel := range item.Relationships {
			if rel.Type == "cover_art" && rel.Attributes.FileName != "" {
				cover = "https://uploads.mangadex.org/covers/" + item.ID + "/" + rel.Attributes.FileName + ".256.jpg"
				break
			}
		}
		out = append(out, Manga{
			Source:      "mangadex",
			SourceLabel: "MangaDex",
			ID:          item.ID,
			Title:       title,
			Description: chooseMapValue(item.Attributes.Description, "en"),
			Cover:       cover,
			URL:         "https://mangadex.org/title/" + item.ID,
			Year:        item.Attributes.Year,
			Status:      item.Attributes.Status,
		})
	}
	return out, nil
}

type mdFeed struct {
	Data  []mdChapter `json:"data"`
	Total int         `json:"total"`
}

type mdChapter struct {
	ID         string `json:"id"`
	Attributes struct {
		Volume         string  `json:"volume"`
		Chapter        string  `json:"chapter"`
		Title          string  `json:"title"`
		TranslatedLang string  `json:"translatedLanguage"`
		Pages          int     `json:"pages"`
		ExternalURL    *string `json:"externalUrl"`
		IsUnavailable  bool    `json:"isUnavailable"`
	} `json:"attributes"`
}

func (m *MangaDex) Chapters(ctx context.Context, mangaID, lang string) ([]Chapter, error) {
	lang = strings.TrimSpace(lang)
	chapters, err := m.fetchFeed(ctx, mangaID, lang)
	if err != nil {
		return nil, err
	}
	if len(chapters) == 0 && lang != "" && lang != "all" {
		// Not every title has the requested language. Fall back to every
		// available translation so the title is still readable.
		chapters, err = m.fetchFeed(ctx, mangaID, "")
		if err != nil {
			return nil, err
		}
	}
	return chapters, nil
}

func (m *MangaDex) fetchFeed(ctx context.Context, mangaID, lang string) ([]Chapter, error) {
	seen := make(map[string]bool)
	out := make([]Chapter, 0)
	const pageSize = 500
	for offset := 0; offset < 5000; offset += pageSize {
		params := url.Values{}
		params.Set("limit", strconv.Itoa(pageSize))
		params.Set("offset", strconv.Itoa(offset))
		params.Set("includeExternalUrl", "0")
		params.Set("includeEmptyPages", "0")
		params.Set("order[volume]", "asc")
		params.Set("order[chapter]", "asc")
		if lang != "" && lang != "all" {
			params.Add("translatedLanguage[]", lang)
		}
		endpoint := m.baseURL + "/manga/" + url.PathEscape(mangaID) + "/feed?" + params.Encode()
		var payload mdFeed
		if err := m.getJSON(ctx, endpoint, &payload); err != nil {
			return nil, err
		}
		for _, item := range payload.Data {
			if item.ID == "" || seen[item.ID] {
				continue
			}
			if item.Attributes.ExternalURL != nil && strings.TrimSpace(*item.Attributes.ExternalURL) != "" {
				continue
			}
			if item.Attributes.IsUnavailable {
				continue
			}
			if payload.Total > 0 && item.Attributes.Pages == 0 {
				// Feeds with includeEmptyPages=0 should omit these, but guard
				// against odd upstream data so the reader gets real pages.
				continue
			}
			seen[item.ID] = true
			num := 0.0
			if item.Attributes.Chapter != "" {
				num, _ = strconv.ParseFloat(strings.TrimSpace(item.Attributes.Chapter), 64)
			}
			title := "Chapter"
			if item.Attributes.Chapter != "" {
				title = "Chapter " + strings.TrimSpace(item.Attributes.Chapter)
			} else if strings.TrimSpace(item.Attributes.Title) != "" {
				title = strings.TrimSpace(item.Attributes.Title)
			} else {
				title = "Oneshot"
			}
			if item.Attributes.Volume != "" {
				title = "Vol. " + item.Attributes.Volume + " " + title
			}
			if extra := strings.TrimSpace(item.Attributes.Title); extra != "" && item.Attributes.Chapter != "" {
				title += ": " + extra
			}
			out = append(out, Chapter{
				ID:     item.ID,
				Number: num,
				Volume: strings.TrimSpace(item.Attributes.Volume),
				Title:  title,
				Lang:   item.Attributes.TranslatedLang,
				Pages:  item.Attributes.Pages,
			})
		}
		if len(payload.Data) == 0 || offset+len(payload.Data) >= payload.Total {
			break
		}
	}
	sortChapters(out)
	return out, nil
}

type mdAtHome struct {
	BaseURL string `json:"baseUrl"`
	Chapter struct {
		Hash      string   `json:"hash"`
		Data      []string `json:"data"`
		DataSaver []string `json:"dataSaver"`
	} `json:"chapter"`
}

func (m *MangaDex) Pages(ctx context.Context, chapterID string) ([]Page, error) {
	endpoint := m.baseURL + "/at-home/server/" + url.PathEscape(chapterID)
	var payload mdAtHome
	if err := m.getJSON(ctx, endpoint, &payload); err != nil {
		return nil, err
	}
	if payload.BaseURL == "" || payload.Chapter.Hash == "" {
		return nil, fmt.Errorf("mangadex returned no page server for chapter %s", chapterID)
	}
	files := payload.Chapter.Data
	mode := "data"
	if len(files) == 0 {
		files = payload.Chapter.DataSaver
		mode = "data-saver"
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("mangadex chapter %s has no pages", chapterID)
	}
	out := make([]Page, 0, len(files))
	for i, file := range files {
		out = append(out, Page{
			Index:   i,
			URL:     payload.BaseURL + "/" + mode + "/" + payload.Chapter.Hash + "/" + file,
			Referer: "https://mangadex.org/",
		})
	}
	return out, nil
}

func (m *MangaDex) getJSON(ctx context.Context, endpoint string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", mangaDexUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mangadex returned HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode mangadex response: %w", err)
	}
	return nil
}

func chooseMapValue(values map[string]string, lang string) string {
	if v := strings.TrimSpace(values[lang]); v != "" {
		return v
	}
	return ""
}

func firstMapValue(values map[string]string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
