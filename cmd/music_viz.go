package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/cozykun/goimg"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/visualizer"
	"golang.org/x/term"
)

// musicVizFlag controls the --visualize / --viz mode, which is on by default.
var musicVizFlag bool

// shouldVisualize reports whether the inline ANSI visualizer should run.
// Non-TTY stdout, dumb terminals, NO_COLOR, and consoles without VT support
// disable visual output and fall back cleanly to the plain single-line status.
func shouldVisualize(flagOn bool, out *os.File) bool {
	if !flagOn || out == nil {
		return false
	}
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	if !term.IsTerminal(int(out.Fd())) {
		return false
	}
	restore, ok := enableVT(out)
	restore()
	return ok
}

// coverState shares cover-tracking state and an async cover fetch channel
// across fallback retries and consecutive piped radio tracks.
type coverState struct {
	lastURL       string
	wantURL       string
	suppressedURL string
	lines         int
	mu            sync.Mutex
	cached        coverResult
	fetchingURL   string
}

type coverResult struct {
	url   string
	data  []byte
	lines int
	cols  int // terminal width the cover was rendered for
}

// vizRenderer implements player.AudioRenderer on top of player.PlayAudio's
// shared IPC, key reader, raw-mode handling, and signal cleanup.
type vizRenderer struct {
	out            *os.File
	fallbackTitle  string
	coverURLs      []string
	coverTracks    []musicTrack
	artClient      *http.Client
	artCacheDir    string
	cs             *coverState
	rend           *visualizer.Renderer
	drawnLines     int
	lastDrawn      int
	endedNewline   bool
	cursorHidden   bool
	restoreVT      func()
	tick           uint64
	lastWidth      int
	lastRows       int
	resizing       bool
	resizeTicks    int
	stableRowTicks int
	resized        bool
	cursor         func() (row, cols, rows int, ok bool)
}

func newVizRenderer(out *os.File, fallbackTitle string, coverURLs []string, cs *coverState) *vizRenderer {
	if out == nil {
		out = os.Stdout
	}
	if cs == nil {
		cs = &coverState{}
	}
	width := 80
	if w, _, err := term.GetSize(int(out.Fd())); err == nil && w > 0 {
		width = w
	}
	v := &vizRenderer{
		out:           out,
		fallbackTitle: fallbackTitle,
		coverURLs:     coverURLs,
		cs:            cs,
		rend: visualizer.New(visualizer.Config{
			// Reserve the last column so lines never auto-wrap on Windows consoles.
			Width:    max(width-1, 24),
			Height:   3,
			UseColor: true,
		}),
	}
	v.cursor = func() (int, int, int, bool) { return consoleCursorRow(out) }
	return v
}

func newVizRendererWithTracks(out *os.File, fallbackTitle string, tracks []musicTrack, cs *coverState) *vizRenderer {
	coverURLs := make([]string, len(tracks))
	for i, track := range tracks {
		coverURLs[i] = trackPrimaryCoverURL(track)
	}
	v := newVizRenderer(out, fallbackTitle, coverURLs, cs)
	v.coverTracks = tracks
	v.artCacheDir = musicArtCacheDir()
	return v
}

func (v *vizRenderer) Render(snap player.AudioSnapshot, width int) {
	if !v.cursorHidden {
		if v.restoreVT == nil && term.IsTerminal(int(v.out.Fd())) {
			v.restoreVT, _ = enableVT(v.out)
		}
		fmt.Fprint(v.out, "\x1b[?25l")
		v.cursorHidden = true
	}
	if width <= 0 && v.cursor != nil {
		if _, w, _, ok := v.cursor(); ok && w > 0 {
			width = w
		}
	}
	if width <= 0 {
		// Terminal size unknown (for example while minimized): do not draw,
		// because a blind frame would be reflowed into scrollback on restore.
		return
	}
	v.rend.Resize(max(width-1, 24))
	rows := 0
	if _, h, err := term.GetSize(int(v.out.Fd())); err == nil && h > 0 {
		rows = h
	} else if v.cursor != nil {
		if _, _, h, ok := v.cursor(); ok && h > 0 {
			rows = h
		}
	}
	if rows <= 0 {
		rows = v.lastRows
	}
	v.renderWithRows(snap, width, rows)
}

func (v *vizRenderer) renderWithRows(snap player.AudioSnapshot, width, rows int) {
	title := strings.TrimSpace(snap.Title)
	if title == "" {
		title = v.fallbackTitle
	}
	state := visualizer.State{
		Title:    visualizer.SanitizeTitle(title),
		Elapsed:  snap.Position,
		Duration: snap.Duration,
		Paused:   snap.Paused,
		Tick:     v.tick,
	}
	v.tick++
	if snap.Tracks > 1 && snap.Track > 0 {
		state.PlaylistPos = snap.Track - 1
		state.PlaylistCount = snap.Tracks
	} else {
		state.PlaylistPos = -1
	}
	if rms, peak, left, right, ok := visualizer.ParseAstatsMetadata(snap.RawAstats); ok {
		state.HasAudio = true
		state.RMSDB = rms
		state.PeakDB = peak
		state.LeftDB = left
		state.RightDB = right
	}

	if v.handleResize(width, rows) {
		return
	}
	if v.resized {
		v.stableRowTicks++
		if v.stableRowTicks >= 5 {
			v.resized = false
			// The resize bounce is over; allow the cover to redraw now that
			// the terminal size is stable again.
			v.cs.suppressedURL = ""
		}
	}

	singleLine := (width > 0 && width < 25) || (rows > 0 && rows <= 3)
	targetH := 3
	targetVizLines := 5
	if singleLine {
		targetVizLines = 1
	} else if rows > 0 && rows < 6 {
		// Reserve 2 rows for title + progress and 1 safety row so redraws
		// never scroll the viewport.
		targetH = max(rows-3, 1)
		targetVizLines = targetH + 2
	}

	// Only draw cover art when the actual cover + visualizer + 1 safety row
	// strictly fit inside the current viewport. Once a shrink forces us to clear
	// the current track's cover, suppress redrawing it for that same track so
	// resize bounces never stamp duplicate cover blocks into scrollback.
	if v.cs.lines > 0 && rows > 0 && v.cs.lines+targetVizLines+1 > rows {
		if v.cs.lastURL != "" {
			v.cs.suppressedURL = v.cs.lastURL
		}
		v.Clear()
	} else if rows == 0 || rows >= 12 {
		pos := max(state.PlaylistPos, 0)
		nextURL := coverForPosition(v.coverURLs, pos)
		track, ok := trackForPosition(v.coverTracks, pos)
		if !ok {
			track = musicTrack{Thumbnail: nextURL}
		}
		v.requestCoverForTrack(track, nextURL)
		v.applyReadyCover(rows, targetVizLines, width)
	}

	var lines []string
	if singleLine {
		line := visualizer.FormatPlainStatus(state)
		if width > 0 {
			line = visualizer.Truncate(line, max(width-1, 1))
		}
		lines = []string{line}
	} else {
		if v.rend.Height() != targetH {
			if v.drawnLines > 0 {
				up := v.drawnLines - 1
				if up > 0 {
					fmt.Fprintf(v.out, "\x1b[%dA", up)
				}
				fmt.Fprint(v.out, "\r\x1b[J")
				v.drawnLines = 0
			}
			v.rend.SetHeight(targetH)
		}
		lines = v.rend.RenderLines(state)
	}
	if v.drawnLines > 0 && len(lines) < v.drawnLines {
		up := v.drawnLines - 1
		if up > 0 {
			fmt.Fprintf(v.out, "\x1b[%dA", up)
		}
		fmt.Fprint(v.out, "\r\x1b[J")
		v.drawnLines = 0
	}

	var buf strings.Builder
	// Redraw by moving up from the last line of the frame we drew last time.
	// This only needs the cursor to be where the previous frame ended, which
	// every terminal keeps across in-place redraws. Reading the console cursor
	// row (or using absolute row moves) is unreliable in ConPTY terminals
	// such as VS Code, where the reported row can differ from the visible
	// viewport and leaves old frames stacked above the new one. A resize clears
	// the screen and redraws the frame from the top-left so this count stays
	// exact.
	if v.drawnLines > 1 {
		fmt.Fprintf(&buf, "\x1b[%dA", v.drawnLines-1)
	}
	for i, line := range lines {
		if i > 0 {
			buf.WriteString("\r\n")
		}
		buf.WriteString("\r\x1b[2K")
		buf.WriteString(line)
	}
	buf.WriteString("\x1b[J")
	v.drawnLines = len(lines)
	v.lastDrawn = len(lines)
	v.endedNewline = false
	_, _ = io.WriteString(v.out, buf.String())
}

// resizeSettleTicks is how many consecutive polls a new terminal size must be
// stable before the viewport is cleared and the frame redrawn. Windows
// conhost/ConPTY reflow old lines asynchronously after a resize, so clearing
// too early lets wrapped bar fragments survive. handleResize reports whether
// the renderer must skip drawing this tick.
const resizeSettleTicks = 15

func (v *vizRenderer) handleResize(width, rows int) bool {
	if v.lastWidth == 0 && v.lastRows == 0 {
		if width > 0 {
			v.lastWidth = width
		}
		if rows > 0 {
			v.lastRows = rows
		}
		return false
	}
	widthChanged := width > 0 && width != v.lastWidth
	rowsChanged := rows > 0 && rows != v.lastRows
	if widthChanged || rowsChanged {
		// Suppress redrawing this track's cover if it was visible before a
		// shrink, so resize bounces never stamp duplicate cover blocks.
		if rowsChanged && rows > 0 && rows < v.lastRows && v.cs.lines > 0 && v.cs.lastURL != "" {
			v.cs.suppressedURL = v.cs.lastURL
		}
		// A horizontal size change makes any cached cover the wrong width.
		// Drop the cache so the cover is re-rendered for the new width.
		if widthChanged {
			v.cs.mu.Lock()
			v.cs.cached = coverResult{}
			v.cs.fetchingURL = ""
			v.cs.mu.Unlock()
			v.cs.suppressedURL = ""
		}
		if width > 0 {
			v.lastWidth = width
		}
		if rows > 0 {
			v.lastRows = rows
		}
		v.resizing = true
		v.resizeTicks = 0
		v.drawnLines = 0
		v.lastDrawn = 0
		// Clear immediately so ConPTY cannot reprint stale rows while the size
		// keeps changing during a drag.
		clearConsoleViewport(v.out)
		return true
	}
	if !v.resizing {
		return false
	}
	v.resizeTicks++
	// Clear every poll while resizing. ConPTY may reflow and reprint after any
	// individual clear, so repeating it keeps stale horizontal fragments from
	// surviving until the size finally settles.
	clearConsoleViewport(v.out)
	if v.resizeTicks < resizeSettleTicks {
		return true
	}
	// The size is stable. Clear once more, then let the caller draw one fresh
	// frame at the top-left. For a horizontal change, erase scrollback too so
	// wrapped fragments cannot be scrolled back into view. For a vertical-only
	// change, keep saved shell output.
	clearConsoleViewport(v.out)
	v.drawnLines = 0
	v.lastDrawn = 0
	v.endedNewline = false
	v.cs.lines = 0
	v.cs.lastURL = ""
	v.cs.suppressedURL = ""
	v.resizing = false
	v.resized = true
	v.stableRowTicks = 0
	return false
}

func (v *vizRenderer) Clear() {
	// Clear may run after Close has restored the original console mode, so
	// make sure VT processing is active while these sequences are written.
	restoreVT, _ := enableVT(v.out)
	defer restoreVT()
	rows := v.drawnLines
	extra := 0
	if v.endedNewline {
		rows = v.lastDrawn
		extra = 1
	}
	up := v.cs.lines + extra
	if rows > 1 {
		up += rows - 1
	}
	if up > 0 {
		fmt.Fprintf(v.out, "\x1b[%dA\r\x1b[J", up)
	} else if rows > 0 {
		fmt.Fprint(v.out, "\r\x1b[J")
	}
	v.drawnLines = 0
	v.lastDrawn = 0
	v.endedNewline = false
	v.cs.lines = 0
	v.cs.lastURL = ""
}

func (v *vizRenderer) Close() {
	if v.drawnLines > 0 {
		fmt.Fprint(v.out, "\r\n")
		v.lastDrawn = v.drawnLines
		v.endedNewline = true
		v.drawnLines = 0
	}
	if v.cursorHidden {
		fmt.Fprint(v.out, "\x1b[?25h")
		v.cursorHidden = false
	}
	if v.restoreVT != nil {
		v.restoreVT()
		v.restoreVT = nil
	}
}

func trackForPosition(tracks []musicTrack, pos int) (musicTrack, bool) {
	if len(tracks) == 0 {
		return musicTrack{}, false
	}
	if pos < 0 || pos >= len(tracks) {
		return tracks[0], true
	}
	return tracks[pos], true
}

func (v *vizRenderer) requestCover(nextURL string) {
	v.requestCoverForTrack(musicTrack{Thumbnail: nextURL}, nextURL)
}

func (v *vizRenderer) requestCoverForTrack(track musicTrack, nextURL string) {
	if nextURL == "" && len(trackCoverURLs(track)) == 0 {
		return
	}
	if nextURL == "" {
		nextURL = trackPrimaryCoverURL(track)
	}
	v.cs.mu.Lock()
	// Reuse the cached cover for an unchanged track unless the cache was
	// invalidated (for example by a resize); then fetch it again.
	alreadyCached := v.cs.cached.url == nextURL && len(v.cs.cached.data) > 0
	fetchInProgress := v.cs.fetchingURL == nextURL
	if nextURL == v.cs.wantURL && alreadyCached {
		v.cs.mu.Unlock()
		return
	}
	previousURL := v.cs.lastURL
	if nextURL != v.cs.wantURL {
		v.cs.wantURL = nextURL
		v.cs.suppressedURL = ""
	}
	if !alreadyCached && !fetchInProgress {
		v.cs.fetchingURL = nextURL
	}
	v.cs.mu.Unlock()
	// A new track must not keep showing the previous track's cover while its
	// own cover loads or fails to load. Erase the displayed cover now but keep
	// cached image data so a successful cache hit still reuses it.
	if previousURL != "" && previousURL != nextURL && v.cs.lines > 0 {
		v.Clear()
	}
	if alreadyCached {
		return
	}
	if fetchInProgress {
		return
	}
	cacheDir := v.artCacheDir
	if cacheDir == "" && len(v.coverTracks) > 0 {
		cacheDir = musicArtCacheDir()
	}
	client := v.artClient
	if client == nil {
		client = defaultMusicArtClient
	}
	cfg, cols, ok := prepareInlineCoverConfig(v.out)
	if !ok {
		v.cs.mu.Lock()
		if v.cs.fetchingURL == nextURL {
			v.cs.fetchingURL = ""
		}
		v.cs.mu.Unlock()
		return
	}
	go func(u string, tr musicTrack, renderCfg goimg.Config, termCols int, dir string, c *http.Client) {
		res := renderInlineTrackCover(tr, u, renderCfg, termCols, dir, c)
		v.cs.mu.Lock()
		v.cs.fetchingURL = ""
		if len(res.data) > 0 && res.url == v.cs.wantURL {
			v.cs.cached = res
		}
		v.cs.mu.Unlock()
	}(nextURL, track, cfg, cols, cacheDir, client)
}

func (v *vizRenderer) applyReadyCover(rows, vizLines, width int) {
	if rows > 0 && v.resized {
		return
	}
	v.cs.mu.Lock()
	ready := v.cs.cached
	want := v.cs.wantURL
	v.cs.mu.Unlock()
	if ready.url != want || len(ready.data) == 0 || ready.url == v.cs.lastURL || ready.url == v.cs.suppressedURL {
		return
	}
	// A cover rendered for a wider terminal would wrap after a horizontal
	// shrink, which corrupts the line count used to clear and redraw frames.
	if ready.cols > 0 && width > 0 && ready.cols > width {
		return
	}
	if rows > 0 && ready.lines+vizLines+1 > rows {
		return
	}
	v.Clear()
	_, _ = v.out.Write(ready.data)
	v.cs.lines = ready.lines
	v.cs.lastURL = ready.url
	// The cursor now sits below the cover and the next render draws the frame
	// there with a relative move up from its own last line.
}

// youtubeThumbnailURL returns the letterbox-free 16:9 thumbnail URL for a YouTube video ID.
func youtubeThumbnailURL(videoID string) string {
	id := strings.TrimSpace(videoID)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\?#`) {
		return ""
	}
	return "https://i.ytimg.com/vi/" + url.PathEscape(id) + "/mqdefault.jpg"
}

// fetchTrackCover renders inline album art into memory via goimg, trims extra
// trailing blank lines, and converts bare LF to CRLF for raw-mode textual
// half-block output. Binary graphics protocols (sixel/kitty/iTerm2) keep their
// payload bytes untouched.
func fetchTrackCover(coverURL string, out *os.File) coverResult {
	return fetchTrackCoverWith(musicTrack{Thumbnail: coverURL}, coverURL, out, musicArtCacheDir(), defaultMusicArtClient)
}

func fetchTrackCoverWith(track musicTrack, coverURL string, out *os.File, cacheDir string, client *http.Client) coverResult {
	res := coverResult{url: coverURL}
	if coverURL == "" && len(trackCoverURLs(track)) == 0 {
		return res
	}
	cfg, cols, ok := prepareInlineCoverConfig(out)
	if !ok {
		return res
	}
	return renderInlineTrackCover(track, coverURL, cfg, cols, cacheDir, client)
}

func prepareInlineCoverConfig(out *os.File) (goimg.Config, int, bool) {
	decision, ok := shouldRenderMusicArt(out, musicNoArtFlag, false)
	if !ok {
		return goimg.Config{}, 0, false
	}
	envGoimg := os.Getenv("GOIMG_PROTOCOL")
	proto := resolveAutoProtocol(decision.Protocol, envGoimg)
	cfg := goimg.Config{
		Protocol: proto,
	}
	var colsOut int
	if cols, rows, err := term.GetSize(int(out.Fd())); err == nil && cols > 0 && rows > 0 {
		colsOut = cols
		// Cap inline cover height at 10 rows so cover + 5-row visualizer
		// stays inside standard terminal panes without pushing to scrollback.
		maxRows := rows - 7
		if maxRows > 10 {
			maxRows = 10
		}
		if maxRows < 5 {
			maxRows = 5
		}
		switch proto {
		case goimg.ProtocolSixel, goimg.ProtocolKitty, goimg.ProtocolITerm2:
			cfg.MaxWidth = max(cols-1, 1) * 10
			cfg.MaxHeight = maxRows * 10
		default:
			w := cols - 1
			if w < 1 {
				w = 1
			}
			if w > 48 {
				w = 48
			}
			cfg.MaxWidth = w
			cfg.MaxHeight = maxRows * 2
		}
	} else if proto == goimg.ProtocolHalfblock {
		cfg.MaxWidth, cfg.MaxHeight = 32, 72
	}
	return cfg, colsOut, true
}

func renderInlineTrackCover(track musicTrack, coverURL string, cfg goimg.Config, cols int, cacheDir string, client *http.Client) coverResult {
	res := coverResult{url: coverURL, cols: cols}
	decoded, err := loadTrackArtWith(context.Background(), track, cacheDir, client)
	if err != nil || decoded == nil {
		return res
	}

	r, w, err := os.Pipe()
	if err != nil {
		return res
	}

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()

	cfg.Output = w
	img := goimg.New(cfg)
	viewErr := img.RenderImage(decoded)
	_ = w.Close()
	<-done
	_ = r.Close()

	if viewErr != nil && !isSyncError(viewErr) {
		return res
	}
	trimmed := trimCoverTrailingBlankLines(buf.Bytes())
	if len(trimmed) == 0 {
		return res
	}
	res.data = normalizeCoverNewlines(trimmed)
	res.lines = bytes.Count(res.data, []byte("\n"))
	return res
}

// trimCoverTrailingBlankLines removes extra trailing empty lines while keeping
// internal ANSI image sequences intact, ending with exactly one newline.
func trimCoverTrailingBlankLines(raw []byte) []byte {
	trimmed := bytes.TrimRight(raw, "\r\n")
	if len(trimmed) == 0 {
		return nil
	}
	return append(trimmed, '\n')
}

// isBinaryGraphics reports whether payload uses a native terminal image
// protocol (Sixel, Kitty, or iTerm2) whose bytes must not be newline-rewritten.
func isBinaryGraphics(data []byte) bool {
	return bytes.HasPrefix(data, []byte("\x1bP")) ||
		bytes.HasPrefix(data, []byte("\x1b_G")) ||
		bytes.HasPrefix(data, []byte("\x1b]1337;"))
}

// normalizeCoverNewlines ensures textual half-block output uses CRLF so rows
// always start at column 0 when raw mode disables OPOST on Unix terminals.
func normalizeCoverNewlines(data []byte) []byte {
	if len(data) == 0 || isBinaryGraphics(data) {
		return data
	}
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(normalized, []byte("\n"), []byte("\r\n"))
}

// coverForPosition returns the cover URL for a playlist index, falling back
// to the first entry when the index is unavailable.
func coverForPosition(covers []string, pos int) string {
	if len(covers) == 0 {
		return ""
	}
	if pos >= 0 && pos < len(covers) {
		return covers[pos]
	}
	return covers[0]
}
