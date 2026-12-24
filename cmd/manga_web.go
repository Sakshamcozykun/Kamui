package cmd

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sakshamcozykun/kamui/internal/manga"
)

//go:embed manga_reader.html
var mangaReaderHTML string

// mangaWebServer serves a small local reader for one manga. It proxies page
// images through the provider's cache so hotlink headers and CORS never get in
// the way, and works from any browser on Windows, Linux, and macOS.
type mangaWebServer struct {
	provider manga.Provider
	title    string
	chapters []manga.Chapter
	start    int
	store    *pageCache
	closed   chan struct{}
	once     sync.Once

	mu        sync.Mutex
	pageLists map[int][]manga.Page
	pageCalls map[int]*webPageCall
}

type webPageCall struct {
	done  chan struct{}
	pages []manga.Page
	err   error
}

type webChapter struct {
	Index  int     `json:"index"`
	Label  string  `json:"label"`
	Title  string  `json:"title"`
	Number float64 `json:"number"`
	Volume string  `json:"volume,omitempty"`
	Lang   string  `json:"lang,omitempty"`
}

type webManga struct {
	Title    string       `json:"title"`
	Start    int          `json:"start"`
	Chapters []webChapter `json:"chapters"`
}

type webChapterPages struct {
	Chapter webChapter `json:"chapter"`
	Pages   []string   `json:"pages"`
}

func newMangaWebServer(provider manga.Provider, title string, chapters []manga.Chapter, start int, store *pageCache) *mangaWebServer {
	if start < 0 || start >= len(chapters) {
		start = 0
	}
	if store == nil {
		store = newPageCache(mangaCacheDir())
	}
	return &mangaWebServer{
		provider:  provider,
		title:     title,
		chapters:  chapters,
		start:     start,
		store:     store,
		closed:    make(chan struct{}),
		pageLists: make(map[int][]manga.Page),
		pageCalls: make(map[int]*webPageCall),
	}
}

func (s *mangaWebServer) close() {
	s.once.Do(func() { close(s.closed) })
}

func (s *mangaWebServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /api/manga", s.handleManga)
	mux.HandleFunc("GET /api/chapter/{index}/pages", s.handleChapterPages)
	mux.HandleFunc("GET /img/{index}/{page}", s.handleImage)
	mux.HandleFunc("POST /close", s.handleClose)
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func (s *mangaWebServer) chapterInfo(index int) webChapter {
	c := s.chapters[index]
	return webChapter{
		Index:  index,
		Label:  c.Label(),
		Title:  c.Title,
		Number: c.Number,
		Volume: c.Volume,
		Lang:   c.Lang,
	}
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(body)
}

func (s *mangaWebServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, mangaReaderHTML)
}

func (s *mangaWebServer) handleManga(w http.ResponseWriter, r *http.Request) {
	chapters := make([]webChapter, len(s.chapters))
	for i := range s.chapters {
		chapters[i] = s.chapterInfo(i)
	}
	writeJSON(w, webManga{Title: s.title, Start: s.start, Chapters: chapters})
}

func (s *mangaWebServer) handleClose(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"closed": true})
	s.close()
}

// pagesFor loads a chapter's page list once and shares the result with
// concurrent image requests. A failed load is not cached, so a retry in the
// browser can succeed after a temporary network error.
func (s *mangaWebServer) pagesFor(ctx context.Context, index int) ([]manga.Page, error) {
	if index < 0 || index >= len(s.chapters) {
		return nil, fmt.Errorf("chapter index %d is out of range", index)
	}
	s.mu.Lock()
	if pages, ok := s.pageLists[index]; ok {
		s.mu.Unlock()
		return pages, nil
	}
	if call, ok := s.pageCalls[index]; ok {
		s.mu.Unlock()
		select {
		case <-call.done:
			return call.pages, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &webPageCall{done: make(chan struct{})}
	s.pageCalls[index] = call
	s.mu.Unlock()

	pages, err := s.provider.Pages(ctx, s.chapters[index].ID)
	if err == nil && len(pages) == 0 {
		err = fmt.Errorf("%s has no readable pages", s.chapters[index].Label())
	}
	s.mu.Lock()
	call.pages, call.err = pages, err
	if err == nil {
		s.pageLists[index] = pages
	}
	delete(s.pageCalls, index)
	close(call.done)
	s.mu.Unlock()
	return pages, err
}

func (s *mangaWebServer) handleChapterPages(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 || index >= len(s.chapters) {
		http.Error(w, "chapter not found", http.StatusNotFound)
		return
	}
	pages, err := s.pagesFor(r.Context(), index)
	if err != nil {
		http.Error(w, "could not load chapter: "+err.Error(), http.StatusBadGateway)
		return
	}
	urls := make([]string, len(pages))
	for i := range pages {
		urls[i] = "/img/" + strconv.Itoa(index) + "/" + strconv.Itoa(i)
	}
	writeJSON(w, webChapterPages{Chapter: s.chapterInfo(index), Pages: urls})
}

func (s *mangaWebServer) handleImage(w http.ResponseWriter, r *http.Request) {
	chapterIndex, err1 := strconv.Atoi(r.PathValue("index"))
	pageIndex, err2 := strconv.Atoi(r.PathValue("page"))
	if err1 != nil || err2 != nil || chapterIndex < 0 || chapterIndex >= len(s.chapters) {
		http.Error(w, "page not found", http.StatusNotFound)
		return
	}
	pages, err := s.pagesFor(r.Context(), chapterIndex)
	if err != nil {
		http.Error(w, "could not load chapter: "+err.Error(), http.StatusBadGateway)
		return
	}
	if pageIndex < 0 || pageIndex >= len(pages) {
		http.Error(w, "page not found", http.StatusNotFound)
		return
	}
	key := s.store.key(s.provider.Name(), s.chapters[chapterIndex].ID, pageIndex)
	path, err := s.store.get(r.Context(), key, pages[pageIndex])
	if err != nil {
		http.Error(w, "could not load page image: "+err.Error(), http.StatusBadGateway)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "could not read cached page", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	contentType := http.DetectContentType(head[:n])
	if !strings.HasPrefix(contentType, "image/") {
		contentType = "application/octet-stream"
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "could not read cached page", http.StatusInternalServerError)
		return
	}
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "could not read cached page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

type runningMangaWeb struct {
	URL      string
	server   *http.Server
	listener net.Listener
	closed   <-chan struct{}
	serveErr chan error
}

func startMangaWebServer(app *mangaWebServer) (*runningMangaWeb, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:           app.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()
	return &runningMangaWeb{
		URL:      "http://" + ln.Addr().String() + "/",
		server:   srv,
		listener: ln,
		closed:   app.closed,
		serveErr: serveErr,
	}, nil
}

// wait blocks until the browser hits /close or ctx is cancelled, then shuts
// the server down cleanly.
func (r *runningMangaWeb) wait(ctx context.Context) error {
	var serveErr error
	select {
	case <-ctx.Done():
	case <-r.closed:
	case serveErr = <-r.serveErr:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.server.Shutdown(shutdownCtx); err != nil {
		_ = r.server.Close()
	}
	if serveErr == nil {
		select {
		case serveErr = <-r.serveErr:
		case <-time.After(time.Second):
		}
	}
	if serveErr != nil && ctx.Err() == nil {
		return serveErr
	}
	return nil
}

// runMangaBrowser starts the local reader, opens it in the default browser,
// and keeps serving pages until the reader is quit or Ctrl+C is pressed.
func runMangaBrowser(ctx context.Context, provider manga.Provider, title string, chapters []manga.Chapter, start int, store *pageCache) error {
	app := newMangaWebServer(provider, title, chapters, start, store)
	running, err := startMangaWebServer(app)
	if err != nil {
		return fmt.Errorf("start manga reader: %w", err)
	}
	fmt.Fprintf(os.Stderr, "manga reader: %s\n", running.URL)
	fmt.Fprintln(os.Stderr, "Turn pages with Left/Right, change chapters with Up/Down. Press q in the reader or Ctrl+C here to stop.")
	if err := openBrowser(running.URL); err != nil {
		fmt.Fprintf(os.Stderr, "Could not open the browser automatically (%v).\nOpen this URL in any browser: %s\n", err, running.URL)
	}
	return running.wait(ctx)
}
