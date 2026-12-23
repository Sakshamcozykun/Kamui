// Package picker provides the small interactive prompts used by kamui anime:
// a live-filtering picker with arrow keys, a numbered menu with a default,
// and a plain line prompt. When the terminal cannot run the interactive UI
// it falls back to numbered input so pipes and CI still work.
package picker

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// ErrCancelled is returned when the viewer presses Esc/Ctrl+C or input ends.
var ErrCancelled = errors.New("cancelled")

const (
	ansiDim     = "\x1b[2m"
	ansiReverse = "\x1b[7m"
	ansiReset   = "\x1b[0m"
	ansiClear   = "\x1b[K"
)

// UI owns the input and output streams for prompts. Create it with New so
// terminal detection happens once.
type UI struct {
	In  io.Reader
	Out io.Writer

	interactive bool
	inFile      *os.File
	outFile     *os.File
	br          *bufio.Reader

	// Test seams used by the interactive loop tests.
	makeRaw func() (func(), error)
	keys    func() (key, error)
	size    func() (int, int)
	wait    func(time.Duration) bool
}

// New returns a UI for in/out. The arrow-key picker is enabled only when
// both streams are terminals; otherwise prompts fall back to numbered input.
func New(in io.Reader, out io.Writer) *UI {
	u := &UI{In: in, Out: out}
	inFile, inOK := in.(*os.File)
	outFile, outOK := out.(*os.File)
	if inOK && outOK && term.IsTerminal(int(inFile.Fd())) && term.IsTerminal(int(outFile.Fd())) {
		u.interactive = true
		u.inFile = inFile
		u.outFile = outFile
	}
	return u
}

// Interactive reports whether the live picker will run for this UI.
func (u *UI) Interactive() bool { return u.interactive }

// SetInteractive overrides terminal detection. It is meant for tests and
// scripted callers that want the interactive prompt flow on pipe streams.
// If the streams cannot switch to raw mode, prompts fall back to typed
// numbers while keeping the interactive flow (no automatic picks).
func (u *UI) SetInteractive(on bool) { u.interactive = on }

func (u *UI) reader() *bufio.Reader {
	if u.br == nil {
		u.br = bufio.NewReader(u.In)
	}
	return u.br
}

func (u *UI) startRaw() (func(), error) {
	if u.makeRaw != nil {
		return u.makeRaw()
	}
	if u.inFile == nil {
		return nil, errors.New("input is not a terminal")
	}
	st, err := term.MakeRaw(int(u.inFile.Fd()))
	if err != nil {
		return nil, err
	}
	restoreOut := enableVT(u.outFile)
	return func() {
		restoreOut()
		_ = term.Restore(int(u.inFile.Fd()), st)
	}, nil
}

func (u *UI) readKey() (key, error) {
	if u.keys != nil {
		return u.keys()
	}
	ks := &keySource{br: u.reader(), wait: u.wait}
	if u.wait == nil && u.inFile != nil {
		f := u.inFile
		ks.wait = func(d time.Duration) bool { return waitReadable(f, d) }
	}
	return ks.next()
}

func (u *UI) terminalSize() (int, int) {
	if u.size != nil {
		return u.size()
	}
	if u.outFile != nil {
		if cols, rows, err := term.GetSize(int(u.outFile.Fd())); err == nil && cols > 0 && rows > 0 {
			return cols, rows
		}
	}
	return 80, 24
}

func (u *UI) readLine() (string, error) {
	line, err := u.reader().ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	if err != nil {
		if errors.Is(err, io.EOF) && line != "" {
			return line, nil
		}
		return line, err
	}
	return line, nil
}

// Prompt prints prompt and reads one trimmed line. EOF with no input returns
// ErrCancelled.
func (u *UI) Prompt(prompt string) (string, error) {
	fmt.Fprint(u.Out, prompt)
	line, err := u.readLine()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return "", ErrCancelled
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// filterIndices returns indices of labels matching query. Labels that start
// with the query are ranked above labels that only contain it; spaces are
// ignored, and case does not matter.
func filterIndices(labels []string, query string) []int {
	q := strings.ToLower(strings.ReplaceAll(query, " ", ""))
	if q == "" {
		out := make([]int, len(labels))
		for i := range labels {
			out[i] = i
		}
		return out
	}
	prefix := make([]int, 0, len(labels))
	sub := make([]int, 0, len(labels))
	for i, label := range labels {
		t := strings.ToLower(strings.ReplaceAll(label, " ", ""))
		switch {
		case strings.HasPrefix(t, q):
			prefix = append(prefix, i)
		case strings.Contains(t, q):
			sub = append(sub, i)
		}
	}
	return append(prefix, sub...)
}

// Pick shows labels after header and returns the chosen index. The viewer
// can type to filter, move with the up/down arrows, and press Enter. initial
// is the starting selection. ErrCancelled is returned on Esc/Ctrl+C.
func (u *UI) Pick(labels []string, header, noun string, initial int) (int, error) {
	if len(labels) == 0 {
		return 0, ErrCancelled
	}
	if initial < 0 {
		initial = 0
	}
	if initial >= len(labels) {
		initial = len(labels) - 1
	}
	if !u.interactive {
		return u.selectFallback(labels, header, noun, initial)
	}
	restore, err := u.startRaw()
	if err != nil {
		return u.selectFallback(labels, header, noun, initial)
	}
	defer restore()
	return u.runPicker(labels, header, noun, initial)
}

func (u *UI) runPicker(labels []string, header, noun string, initial int) (int, error) {
	if header != "" {
		fmt.Fprintln(u.Out, header)
	}
	query := ""
	sel := initial
	drawn := 0
	for {
		cols, rows := u.terminalSize()
		if cols < 20 {
			cols = 80
		}
		if rows < 8 {
			rows = 24
		}
		width := cols - 4
		if width < 10 {
			width = 10
		}
		maxRows := rows - 6
		if maxRows < 3 {
			maxRows = 3
		}
		if maxRows > 15 {
			maxRows = 15
		}

		view := filterIndices(labels, query)
		if len(view) == 0 {
			sel = 0
		} else if sel < 0 {
			sel = 0
		} else if sel >= len(view) {
			sel = len(view) - 1
		}
		start := 0
		if len(view) > maxRows {
			start = sel - maxRows + 1
			if start < 0 {
				start = 0
			}
			if start > len(view)-maxRows {
				start = len(view) - maxRows
			}
		}
		end := start + maxRows
		if end > len(view) {
			end = len(view)
		}

		lines := make([]string, 0, maxRows+4)
		hint := clip("type to filter · ↑/↓ move · Enter select · Esc cancel", cols-1)
		lines = append(lines, ansiDim+hint+ansiReset+ansiClear)
		lines = append(lines, "> "+tailClip(singleLine(query), width)+ansiClear)
		for i := start; i < end; i++ {
			label := clip(singleLine(labels[view[i]]), width)
			if i == sel {
				lines = append(lines, ansiReverse+" > "+label+ansiReset+ansiClear)
			} else {
				lines = append(lines, "   "+label+ansiClear)
			}
		}
		if len(view) == 0 {
			lines = append(lines, ansiDim+"  (no match)"+ansiReset+ansiClear)
		}
		lines = append(lines, ansiDim+fmt.Sprintf("  %d/%d %s", len(view), len(labels), noun)+ansiReset+ansiClear)

		var b strings.Builder
		if drawn > 0 {
			fmt.Fprintf(&b, "\x1b[%dA", drawn)
		}
		b.WriteString("\r")
		b.WriteString(strings.Join(lines, "\n"))
		b.WriteString("\x1b[J\n")
		fmt.Fprint(u.Out, b.String())
		drawn = len(lines)

		k, err := u.readKey()
		if err != nil {
			fmt.Fprintln(u.Out)
			return 0, ErrCancelled
		}
		switch k.kind {
		case keyChar:
			query += string(k.r)
			sel = 0
		case keyBack:
			if rs := []rune(query); len(rs) > 0 {
				query = string(rs[:len(rs)-1])
			}
			sel = 0
		case keyUp:
			if sel > 0 {
				sel--
			}
		case keyDown:
			if len(view) > 0 && sel < len(view)-1 {
				sel++
			}
		case keyEnter:
			if len(view) == 0 {
				continue
			}
			return view[sel], nil
		case keyEsc, keyInterrupt, keyEOF:
			fmt.Fprintln(u.Out)
			return 0, ErrCancelled
		}
	}
}

func (u *UI) selectFallback(labels []string, header, noun string, initial int) (int, error) {
	if header != "" {
		fmt.Fprintln(u.Out, header)
	}
	const maxShown = 25
	shown := len(labels)
	if shown > maxShown {
		shown = maxShown
	}
	for i := 0; i < shown; i++ {
		fmt.Fprintf(u.Out, "  %d. %s\n", i+1, singleLine(labels[i]))
	}
	if shown < len(labels) {
		fmt.Fprintf(u.Out, "  ... and %d more (%s)\n", len(labels)-shown, noun)
	}
	fmt.Fprintf(u.Out, "Enter number [default %d]: ", initial+1)
	line, err := u.readLine()
	if err != nil {
		if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
			return 0, ErrCancelled
		}
		return 0, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return initial, nil
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(labels) {
		return 0, fmt.Errorf("invalid choice %q", line)
	}
	return n - 1, nil
}

// Menu prints numbered options and returns the chosen index. In a terminal a
// single digit selects immediately and Enter takes defaultIdx. Outside a
// terminal a number is typed on stdin, and an empty line takes the default.
func (u *UI) Menu(labels []string, defaultIdx int, header string) (int, error) {
	if len(labels) == 0 {
		return 0, ErrCancelled
	}
	if defaultIdx < 0 || defaultIdx >= len(labels) {
		defaultIdx = 0
	}
	if header != "" {
		fmt.Fprintln(u.Out, header)
	}
	for i, label := range labels {
		mark := ""
		if i == defaultIdx {
			mark = " (default)"
		}
		fmt.Fprintf(u.Out, "  %d. %s%s\n", i+1, singleLine(label), mark)
	}
	if !u.interactive {
		return u.menuFallback(defaultIdx, len(labels))
	}

	restore, err := u.startRaw()
	if err != nil {
		return u.menuFallback(defaultIdx, len(labels))
	}
	defer restore()
	fmt.Fprintf(u.Out, "%spress a number, or Enter for default: %s", ansiDim, ansiReset)
	typed := ""
	for {
		k, err := u.readKey()
		if err != nil {
			fmt.Fprintln(u.Out)
			return 0, ErrCancelled
		}
		switch k.kind {
		case keyEnter:
			if typed == "" {
				fmt.Fprintln(u.Out)
				return defaultIdx, nil
			}
			n, convErr := strconv.Atoi(typed)
			if convErr == nil && n >= 1 && n <= len(labels) {
				fmt.Fprintln(u.Out)
				return n - 1, nil
			}
			typed = ""
		case keyChar:
			if k.r < '1' || k.r > '9' {
				continue
			}
			if len(labels) <= 9 {
				fmt.Fprintln(u.Out)
				return int(k.r - '1'), nil
			}
			if len(typed) < 3 {
				typed += string(k.r)
			}
		case keyBack:
			if len(typed) > 0 {
				typed = typed[:len(typed)-1]
			}
		case keyEsc, keyInterrupt, keyEOF:
			fmt.Fprintln(u.Out)
			return 0, ErrCancelled
		}
	}
}

// menuFallback reads a numbered choice from the line reader. An empty line
// or end of input takes the default.
func (u *UI) menuFallback(defaultIdx, count int) (int, error) {
	fmt.Fprintf(u.Out, "choice [%d]: ", defaultIdx+1)
	line, err := u.readLine()
	if err != nil {
		if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
			return defaultIdx, nil
		}
		return 0, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultIdx, nil
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > count {
		return 0, fmt.Errorf("invalid choice %q", line)
	}
	return n - 1, nil
}

func singleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= width {
		return s
	}
	return string(rs[:width])
}

func tailClip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= width {
		return s
	}
	return string(rs[len(rs)-width:])
}
