package manga

import (
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveProviders is opt-in because it reaches the real provider sites.
// Set KAMUI_LIVE_TEST=1 to run it. It searches for a known title, loads a
// chapter's page list and decodes the first image.
func TestLiveProviders(t *testing.T) {
	if os.Getenv("KAMUI_LIVE_TEST") == "" {
		t.Skip("set KAMUI_LIVE_TEST=1 to hit live providers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, p := range DefaultProviders() {
		p := p
		t.Run(p.Name(), func(t *testing.T) {
			results, err := p.Search(ctx, "berserk", 5)
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if len(results) == 0 {
				t.Fatal("search returned no results")
			}
			picked := results[0]
			for _, r := range results {
				if strings.EqualFold(strings.TrimSpace(r.Title), "Berserk") {
					picked = r
					break
				}
			}
			t.Logf("picked %q (%s)", picked.Title, picked.ID)
			chapters, err := p.Chapters(ctx, picked.ID, "en")
			if err != nil {
				t.Fatalf("chapters: %v", err)
			}
			if len(chapters) == 0 {
				t.Fatal("no chapters")
			}
			chapter := chapters[0]
			pages, err := p.Pages(ctx, chapter.ID)
			if err != nil {
				t.Fatalf("pages: %v", err)
			}
			if len(pages) == 0 {
				t.Fatal("no pages")
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, pages[0].URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("User-Agent", BrowserUserAgent)
			if pages[0].Referer != "" {
				req.Header.Set("Referer", pages[0].Referer)
			}
			resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
			if err != nil {
				t.Fatalf("image: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("image HTTP %d", resp.StatusCode)
			}
			img, _, err := image.Decode(io.LimitReader(resp.Body, 32<<20))
			if err != nil {
				t.Fatalf("decode image: %v", err)
			}
			if img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
				t.Fatal("empty image")
			}
			t.Logf("chapter %q: %d pages, first image %dx%d", chapter.Title, len(pages), img.Bounds().Dx(), img.Bounds().Dy())
			if errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal(ctx.Err())
			}
		})
	}
}
