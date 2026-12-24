package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cozykun/goimg"
	"github.com/sakshamcozykun/kamui/internal/manga"
	"github.com/sakshamcozykun/kamui/internal/picker"
)

// mangaTerminal is the small slice of picker.UI the reader needs. Tests can
// substitute a scripted implementation.
type mangaTerminal interface {
	RawMode() (func(), error)
	NextKey() (picker.Key, error)
	TerminalSize() (int, int)
}

type mangaSession struct {
	term       mangaTerminal
	out        *os.File
	provider   manga.Provider
	chapters   []manga.Chapter
	chapterIx  int
	pages      []manga.Page
	pageIx     int
	store      *pageCache
	title      string
	render     func(path string) error
	noPrefetch bool
}

func newMangaSession(term mangaTerminal, out *os.File, provider manga.Provider, title string, chapters []manga.Chapter, store *pageCache) *mangaSession {
	return &mangaSession{
		term:     term,
		out:      out,
		provider: provider,
		chapters: chapters,
		title:    title,
		store:    store,
	}
}

func (s *mangaSession) chapter() manga.Chapter {
	if s.chapterIx < 0 || s.chapterIx >= len(s.chapters) {
		return manga.Chapter{}
	}
	return s.chapters[s.chapterIx]
}

// setChapter loads a chapter's page list before changing the current
// position, so a failed request leaves the reader where it was.
func (s *mangaSession) setChapter(ctx context.Context, index int) error {
	if index < 0 || index >= len(s.chapters) {
		return fmt.Errorf("chapter index %d is out of range", index)
	}
	s.drawStatus(fmt.Sprintf("loading %s...", s.chapters[index].Label()))
	pages, err := s.provider.Pages(ctx, s.chapters[index].ID)
	if err != nil {
		return err
	}
	if len(pages) == 0 {
		return fmt.Errorf("%s has no readable pages", s.chapters[index].Label())
	}
	s.chapterIx = index
	s.pages = pages
	s.pageIx = 0
	return nil
}

func (s *mangaSession) drawStatus(text string) {
	cols, _ := s.term.TerminalSize()
	if cols < 20 {
		cols = 80
	}
	fmt.Fprintf(s.out, "\x1b[2J\x1b[H%s\n", clipText(text, cols-1))
}

func (s *mangaSession) imageRenderer() func(path string) error {
	if s.render != nil {
		return s.render
	}
	return func(path string) error {
		cols, rows := s.term.TerminalSize()
		player := goimg.New(mangaImageConfig(cols, rows, s.out))
		return player.ViewImage(path)
	}
}

// mangaImageConfig fits a page inside the terminal, reserving rows for the
// header and the key hints. Half-block bounds are in cells (width) and pixel
// rows (height); graphics protocols use pixels.
func mangaImageConfig(cols, rows int, out *os.File) goimg.Config {
	if cols < 20 {
		cols = 80
	}
	if rows < 8 {
		rows = 24
	}
	proto := posterProtocol()
	cfg := goimg.Config{
		Output:   out,
		Protocol: proto,
	}
	if proto == goimg.ProtocolHalfblock {
		cfg.MaxWidth = cols - 2
		cfg.MaxHeight = (rows - 5) * 2
	} else {
		cfg.MaxWidth = (cols - 2) * 10
		cfg.MaxHeight = (rows - 5) * 20
	}
	if cfg.MaxWidth < 10 {
		cfg.MaxWidth = 10
	}
	if cfg.MaxHeight < 4 {
		cfg.MaxHeight = 4
	}
	return cfg
}

// drawPage fetches (or reuses) the current page image, clears the screen,
// prints the header, draws the image, then writes the key hints underneath.
func (s *mangaSession) drawPage(ctx context.Context, status string) {
	cols, rows := s.term.TerminalSize()
	if cols < 20 {
		cols = 20
	}
	if rows < 8 {
		rows = 8
	}
	ch := s.chapter()
	page := s.pages[s.pageIx]
	key := s.store.key(s.provider.Name(), ch.ID, s.pageIx)
	path, err := s.store.get(ctx, key, page)

	fmt.Fprint(s.out, "\x1b[2J\x1b[H")
	header := fmt.Sprintf("%s | Page %d/%d", clipText(s.title, maxInt(10, cols-28)), s.pageIx+1, len(s.pages))
	if len(s.chapters) > 1 {
		header = fmt.Sprintf("%s | Ch %d/%d | Page %d/%d", clipText(s.title, maxInt(10, cols-44)), s.chapterIx+1, len(s.chapters), s.pageIx+1, len(s.pages))
	}
	fmt.Fprintf(s.out, "%s\n", clipText(header, cols-1))

	if err != nil {
		status = "could not load page: " + shortErr(err)
	} else if renderErr := s.imageRenderer()(path); renderErr != nil {
		status = "could not draw page: " + shortErr(renderErr)
	}

	footer := "←/→ page  n/p chapter  q quit"
	if status != "" {
		footer += "  |  " + status
	}
	fmt.Fprintf(s.out, "\n%s\n", clipText(footer, cols-1))

	// Warm the next and previous pages after the current one is on screen.
	if err == nil && !s.noPrefetch {
		if s.pageIx+1 < len(s.pages) {
			s.prefetch(ch.ID, s.pageIx+1)
		}
		if s.pageIx > 0 {
			s.prefetch(ch.ID, s.pageIx-1)
		}
	}
}

func (s *mangaSession) prefetch(chapterID string, pageIx int) {
	if pageIx < 0 || pageIx >= len(s.pages) {
		return
	}
	page := s.pages[pageIx]
	key := s.store.key(s.provider.Name(), chapterID, pageIx)
	go func() {
		pctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = s.store.get(pctx, key, page)
	}()
}

// Run starts the interactive reader loop. It returns nil when the reader
// quits normally.
func (s *mangaSession) Run(ctx context.Context) error {
	if len(s.pages) == 0 {
		return fmt.Errorf("no pages loaded")
	}
	restore, err := s.term.RawMode()
	if err != nil {
		return fmt.Errorf("cannot start terminal reader: %w", err)
	}
	defer restore()

	fmt.Fprint(s.out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(s.out, "\x1b[?25h\x1b[?1049l")

	status := ""
	s.drawPage(ctx, status)
	for {
		key, err := s.term.NextKey()
		if err != nil {
			return nil
		}
		switch key.Kind {
		case picker.KeyEsc, picker.KeyInterrupt, picker.KeyEOF:
			return nil
		case picker.KeyRight, picker.KeyEnter:
			status = s.nextPage(ctx)
		case picker.KeyLeft, picker.KeyBack:
			status = s.prevPage()
		case picker.KeyDown:
			status = s.nextChapter(ctx)
		case picker.KeyUp:
			status = s.prevChapter(ctx)
		case picker.KeyChar:
			switch key.Rune {
			case 'q', 'Q':
				return nil
			case ' ', 'l', 'd', 'j':
				status = s.nextPage(ctx)
			case 'h', 'a', 'k':
				status = s.prevPage()
			case 'n', ']':
				status = s.nextChapter(ctx)
			case 'p', '[':
				status = s.prevChapter(ctx)
			case 'g':
				s.pageIx = 0
				status = ""
			case 'G':
				s.pageIx = len(s.pages) - 1
				status = ""
			default:
				continue
			}
		default:
			continue
		}
		s.drawPage(ctx, status)
	}
}

func (s *mangaSession) nextPage(ctx context.Context) string {
	if s.pageIx+1 < len(s.pages) {
		s.pageIx++
		return ""
	}
	if s.chapterIx+1 < len(s.chapters) {
		if err := s.setChapter(ctx, s.chapterIx+1); err != nil {
			return "could not open next chapter: " + shortErr(err)
		}
		return ""
	}
	return "already at the last page"
}

func (s *mangaSession) prevPage() string {
	if s.pageIx > 0 {
		s.pageIx--
		return ""
	}
	return "already at the first page"
}

func (s *mangaSession) nextChapter(ctx context.Context) string {
	if s.chapterIx+1 >= len(s.chapters) {
		return "already at the last chapter"
	}
	if err := s.setChapter(ctx, s.chapterIx+1); err != nil {
		return "could not open next chapter: " + shortErr(err)
	}
	return ""
}

func (s *mangaSession) prevChapter(ctx context.Context) string {
	if s.chapterIx == 0 {
		return "already at the first chapter"
	}
	if err := s.setChapter(ctx, s.chapterIx-1); err != nil {
		return "could not open previous chapter: " + shortErr(err)
	}
	return ""
}

// pageCache downloads page images into a per-chapter folder and avoids
// duplicate requests when the reader renders and prefetches the same page.
type pageCache struct {
	dir    string
	client *http.Client
	mu     sync.Mutex
	calls  map[string]*pageCall
}

type pageCall struct {
	done chan struct{}
	path string
	err  error
}

func newPageCache(dir string) *pageCache {
	return &pageCache{
		dir:    dir,
		client: &http.Client{Timeout: 45 * time.Second},
		calls:  make(map[string]*pageCall),
	}
}

func (c *pageCache) key(provider, chapterID string, page int) string {
	sum := sha256.Sum256([]byte(provider + "|" + chapterID + "|" + fmt.Sprintf("%d", page)))
	return hex.EncodeToString(sum[:8])
}

func (c *pageCache) get(ctx context.Context, key string, page manga.Page) (string, error) {
	dest := filepath.Join(c.dir, key+".img")
	if info, err := os.Stat(dest); err == nil && info.Size() > 0 {
		return dest, nil
	}
	c.mu.Lock()
	if call, ok := c.calls[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &pageCall{done: make(chan struct{})}
	c.calls[key] = call
	c.mu.Unlock()

	path, err := c.download(ctx, dest, page)
	call.path, call.err = path, err
	close(call.done)
	if err != nil {
		c.mu.Lock()
		delete(c.calls, key)
		c.mu.Unlock()
	}
	return path, err
}

func (c *pageCache) download(ctx context.Context, dest string, page manga.Page) (string, error) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", manga.BrowserUserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	if page.Referer != "" {
		req.Header.Set("Referer", page.Referer)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("image server returned HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(c.dir, ".page-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	head := make([]byte, 512)
	n, readErr := io.ReadFull(resp.Body, head)
	if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) && !errors.Is(readErr, io.EOF) {
		tmp.Close()
		return "", readErr
	}
	head = head[:n]
	if !looksLikeImage(head, resp.Header.Get("Content-Type")) {
		tmp.Close()
		return "", fmt.Errorf("image server returned non-image data")
	}
	if _, err := tmp.Write(head); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := io.Copy(tmp, io.LimitReader(resp.Body, 64<<20)); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		// Another goroutine or a previous run may have won the race. On
		// Windows Rename fails when dest exists, so accept a valid file.
		if info, statErr := os.Stat(dest); statErr == nil && info.Size() > 0 {
			return dest, nil
		}
		return "", err
	}
	cleanup = false
	return dest, nil
}

func looksLikeImage(head []byte, contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if strings.HasPrefix(ct, "image/") {
		return true
	}
	if len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF {
		return true
	}
	if len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n" {
		return true
	}
	if len(head) >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a") {
		return true
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return true
	}
	// Some CDNs label images as application/octet-stream; accept that only
	// when the bytes already carry a known image signature above.
	return false
}

func mangaCacheDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "kamui", "manga")
}

func clipText(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	rs := []rune(s)
	if len(rs) <= width {
		return s
	}
	if width == 1 {
		return string(rs[:1])
	}
	return string(rs[:width-1]) + "…"
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
