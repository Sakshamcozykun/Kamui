package player

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/picker"
)

func propertyChange(name, data string) string {
	if data == "" {
		return fmt.Sprintf(`{"event":"property-change","id":1,"name":%q}`, name)
	}
	return fmt.Sprintf(`{"event":"property-change","id":1,"name":%q,"data":%s}`, name, data)
}

func TestAudioStateApply(t *testing.T) {
	playing := audioState{title: "Song", pos: 12.5, dur: 200, entry: 1, count: 3}
	tests := []struct {
		name string
		line string
		want func(*audioState)
	}{
		{"title", propertyChange("media-title", `"New"`), func(s *audioState) { s.title = "New" }},
		{"title with terminal codes", propertyChange("media-title", `"a\u001b[2J\r\nb"`), func(s *audioState) { s.title = "a[2J b" }},
		{"title gone", propertyChange("media-title", ""), func(s *audioState) { s.title = "" }},
		{"position", propertyChange("time-pos", "61.2"), func(s *audioState) { s.pos = 61.2 }},
		{"position gone", propertyChange("time-pos", ""), func(s *audioState) { s.pos = 0 }},
		{"duration", propertyChange("duration", "90"), func(s *audioState) { s.dur = 90 }},
		{"duration null", propertyChange("duration", "null"), func(s *audioState) { s.dur = 0 }},
		{"entry", propertyChange("playlist-pos", "2"), func(s *audioState) { s.entry = 2 }},
		{"entry gone", propertyChange("playlist-pos", ""), func(s *audioState) { s.entry = -1 }},
		{"count", propertyChange("playlist-count", "15"), func(s *audioState) { s.count = 15 }},
		{"pause", propertyChange("pause", "true"), func(s *audioState) { s.paused = true }},
		{"wrong type", propertyChange("time-pos", `"soon"`), func(s *audioState) { s.pos = 0 }},
		{"other property", propertyChange("volume", "50"), func(*audioState) {}},
		{"other event", `{"event":"end-file","reason":"eof"}`, func(*audioState) {}},
		{"reply", `{"request_id":3,"error":"success","data":1}`, func(*audioState) {}},
		{"noise", `not json`, func(*audioState) {}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, want := playing, playing
			got.apply([]byte(tc.line + "\n"))
			tc.want(&want)
			if got != want {
				t.Fatalf("state = %+v, want %+v", got, want)
			}
		})
	}
}

func TestAudioStateLine(t *testing.T) {
	queue := audioState{title: "Song", pos: 83, dur: 225, entry: 2, count: 15}
	paused, long := queue, queue
	paused.paused = true
	long.title = "A title that is too long for this terminal"
	tests := []struct {
		name  string
		state audioState
		opt   AudioOptions
		width int
		want  string
	}{
		{"queue", queue, AudioOptions{}, 100, "[3/15] Song  1:23 / 3:45"},
		{"paused", paused, AudioOptions{}, 100, "[3/15] Song  1:23 / 3:45  (paused)"},
		{"single track", audioState{title: "Song", count: 1}, AudioOptions{}, 100, "Song  0:00"},
		{"loading", audioState{entry: -1}, AudioOptions{}, 100, "Loading...  0:00"},
		{"one mpv per track", audioState{title: "Song", count: 1}, AudioOptions{Track: 2, Tracks: 4}, 100, "[2/4] Song  0:00"},
		{"long title", long, AudioOptions{}, 40, "[3/15] A title that is...  1:23 / 3:45"},
		{"unknown width", queue, AudioOptions{}, 0, "[3/15] Song  1:23 / 3:45"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.line(tc.opt, tc.width); got != tc.want {
				t.Fatalf("line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAudioStateLineNeverWraps(t *testing.T) {
	for _, title := range []string{strings.Repeat("long title ", 20), strings.Repeat("夜に駆ける", 20), "e\u0301" + strings.Repeat("🎵", 60)} {
		state := audioState{title: title, pos: 4000, dur: 5000, entry: 9, count: 15, paused: true}
		for width := 1; width <= 200; width++ {
			if got := displayWidth(state.line(AudioOptions{}, width)); got >= width {
				t.Fatalf("width %d: line takes %d cells", width, got)
			}
		}
	}
}

func TestClock(t *testing.T) {
	for seconds, want := range map[float64]string{-1: "0:00", 0: "0:00", 59.9: "0:59", 60: "1:00", 3599: "59:59", 3600: "1:00:00", 7325: "2:02:05", 1e300: "0:00"} {
		if got := clock(seconds); got != want {
			t.Errorf("clock(%v) = %q, want %q", seconds, got, want)
		}
	}
}

func TestStatusLineOverwritesInPlace(t *testing.T) {
	var out bytes.Buffer
	line := &statusLine{out: &out}
	line.draw("long text")
	line.draw("long text") // unchanged text is not written again
	line.draw("夜")
	line.finish()
	line.finish()
	if got, want := out.String(), "\rlong text\r夜"+strings.Repeat(" ", 7)+"\r\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestTitledMedia(t *testing.T) {
	if got, want := TitledMedia(`A, "B"`, "https://x"), []string{"--{", `--force-media-title=A, "B"`, "https://x", "--}"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := TitledMedia(" ", "https://x"), []string{"https://x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// testConsole records output and feeds scripted keys.
type testConsole struct {
	*Console
	mu       sync.Mutex
	buf      bytes.Buffer
	input    chan picker.Key
	raw      int // sessions in raw mode right now
	rawCount int
	cols     int
}

func (c *testConsole) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *testConsole) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *testConsole) setWidth(cols int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cols = cols
}

func (c *testConsole) rawState() (now, total int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.raw, c.rawCount
}

func newTestConsole(t *testing.T) *testConsole {
	c := &testConsole{input: make(chan picker.Key), cols: 100}
	t.Cleanup(func() { close(c.input) })
	c.Console = &Console{
		out: c,
		width: func() int {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.cols
		},
		raw: func() (func(), error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.raw++
			c.rawCount++
			return func() {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.raw--
			}, nil
		},
		next: func() (picker.Key, error) {
			key, ok := <-c.input
			if !ok {
				return picker.Key{}, errors.New("closed")
			}
			return key, nil
		},
	}
	return c
}

func (c *testConsole) press(r rune) { c.input <- picker.Key{Kind: picker.KeyChar, Rune: r} }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// audioSession runs followAudio against a fake IPC server.
type audioSession struct {
	console *testConsole
	mpv     *fakeMpv
	server  net.Conn
	exited  chan struct{}
	cancel  context.CancelFunc
	result  chan Outcome
}

// send writes event lines the way mpv does: on its own, between replies.
func (s *audioSession) send(events ...string) {
	go func() {
		for _, event := range events {
			_, _ = s.server.Write([]byte(event + "\n"))
		}
	}()
}

func (s *audioSession) sent(command ...any) bool {
	return slices.ContainsFunc(s.mpv.recorded(), func(c any) bool { return reflect.DeepEqual(c, command) })
}

func (s *audioSession) outcome(t *testing.T) Outcome {
	t.Helper()
	select {
	case got := <-s.result:
		if now, _ := s.console.rawState(); now != 0 {
			t.Fatal("terminal was left in raw mode")
		}
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("session did not end")
		return 0
	}
}

func startAudioSession(t *testing.T, opt AudioOptions, reject string) *audioSession {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	s := &audioSession{console: newTestConsole(t), server: server, exited: make(chan struct{}), cancel: cancel, result: make(chan Outcome, 1)}
	s.mpv = startFakeMpv(t, server, &fakeMpv{onCommand: func(cmd any) (any, string, bool) {
		args, _ := cmd.([]any)
		if len(args) > 0 && args[0] == reject {
			return nil, "invalid parameter", true
		}
		return nil, "success", true
	}})
	t.Cleanup(func() { cancel(); client.Close(); server.Close() })
	opt.Console = s.console.Console
	go func() { s.result <- followAudio(ctx, newIPC(client), s.exited, opt) }()
	return s
}

func TestFollowAudioShowsEventsAndHandlesKeys(t *testing.T) {
	s := startAudioSession(t, AudioOptions{}, "")
	s.send(
		propertyChange("playlist-count", "2"),
		propertyChange("playlist-pos", "0"),
		propertyChange("media-title", `"First"`),
		propertyChange("duration", "125"),
		propertyChange("time-pos", "3.4"),
	)
	waitFor(t, "first track", func() bool {
		return strings.Contains(s.console.text(), "[1/2] First  0:03 / 2:05")
	})
	if first, _, _ := strings.Cut(strings.TrimPrefix(s.console.text(), "\r"), "\r"); displayWidth(first) != 99 {
		t.Fatalf("first draw does not clear the line: %q", first)
	}
	s.console.press('p')
	waitFor(t, "pause command", func() bool { return s.sent("cycle", "pause") })
	s.console.press('N')
	waitFor(t, "next command", func() bool { return s.sent("playlist-next", "weak") })
	s.send(propertyChange("playlist-pos", "1"), propertyChange("media-title", `"Second"`))
	waitFor(t, "second track", func() bool { return strings.Contains(s.console.text(), "[2/2] Second") })
	if s.sent("quit") {
		t.Fatal("quit was sent too early")
	}
	s.console.press('q')
	if got := s.outcome(t); got != AudioQuit {
		t.Fatalf("outcome = %v, want quit", got)
	}
	if !s.sent("quit") || !s.sent("set_property", "terminal", false) {
		t.Fatalf("commands = %v", s.mpv.recorded())
	}
	out := s.console.text()
	if strings.Count(out, "Keys: n next, p pause/play, q quit") != 1 {
		t.Fatalf("keys should be explained exactly once: %q", out)
	}
	if !strings.HasSuffix(out, "\r\n") || strings.Count(out, "\n") != 2 {
		t.Fatalf("want one line with keys and one updating line: %q", out)
	}
}

func TestFollowAudioExplainsKeysInNarrowTerminal(t *testing.T) {
	for tracks, want := range map[string]string{"1": "Keys: p pause/play, q quit", "15": "Keys: n next, p pause/play, q quit"} {
		s := startAudioSession(t, AudioOptions{}, "")
		s.console.setWidth(40)
		s.send(propertyChange("playlist-count", tracks), propertyChange("media-title", `"A title that is much too long for this terminal"`))
		waitFor(t, "keys for "+tracks, func() bool { return strings.Contains(s.console.text(), "\r"+want) })
		s.console.press('q')
		s.outcome(t)
	}
}

func TestFollowAudioCtrlCQuits(t *testing.T) {
	s := startAudioSession(t, AudioOptions{}, "")
	s.console.input <- picker.Key{Kind: picker.KeyInterrupt}
	if got := s.outcome(t); got != AudioQuit || !s.sent("quit") {
		t.Fatalf("outcome = %v, commands = %v", got, s.mpv.recorded())
	}
}

func TestFollowAudioNextWithOneMpvPerTrack(t *testing.T) {
	s := startAudioSession(t, AudioOptions{Track: 1, Tracks: 2}, "")
	s.console.press('n')
	if got := s.outcome(t); got != AudioNext || !s.sent("quit") {
		t.Fatalf("outcome = %v, commands = %v", got, s.mpv.recorded())
	}

	// There is nothing after the last track, so the key must not stop it.
	s = startAudioSession(t, AudioOptions{Track: 2, Tracks: 2}, "")
	s.console.press('n')
	s.console.press('p')
	waitFor(t, "pause command", func() bool { return s.sent("cycle", "pause") })
	if s.sent("quit") {
		t.Fatal("next on the last track stopped playback")
	}
}

func TestFollowAudioContextCancelled(t *testing.T) {
	s := startAudioSession(t, AudioOptions{}, "")
	s.cancel()
	if got := s.outcome(t); got != AudioQuit {
		t.Fatalf("outcome = %v, want quit", got)
	}
}

func TestFollowAudioEndsWithMpv(t *testing.T) {
	s := startAudioSession(t, AudioOptions{}, "")
	close(s.exited)
	if got := s.outcome(t); got != AudioEnded {
		t.Fatalf("outcome = %v, want ended", got)
	}
}

func TestFollowAudioGivesTerminalBackWhenIPCIsLost(t *testing.T) {
	s := startAudioSession(t, AudioOptions{}, "")
	waitFor(t, "status line", func() bool { return s.console.text() != "" })
	s.server.Close()
	if got := s.outcome(t); got != AudioEnded {
		t.Fatalf("outcome = %v, want ended", got)
	}
}

func TestFollowAudioLeavesTerminalToMpvWhenRefused(t *testing.T) {
	for _, command := range []string{"enable_event", "observe_property", "set_property"} {
		s := startAudioSession(t, AudioOptions{}, command)
		if got := s.outcome(t); got != AudioEnded {
			t.Fatalf("%s: outcome = %v, want ended", command, got)
		}
		if _, raw := s.console.rawState(); raw != 0 || s.console.text() != "" {
			t.Fatalf("%s: console was used: raw %d, output %q", command, raw, s.console.text())
		}
	}
}

func TestPlayAudioReportsMissingPlayer(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-mpv")
	for _, console := range []*Console{nil, newTestConsole(t).Console} {
		if _, err := PlayAudio(context.Background(), AudioOptions{MpvPath: missing, Console: console}); err == nil {
			t.Fatal("expected an error when mpv cannot start")
		}
	}
}

// ipcLeftovers lists IPC folders in the temporary folder of this test.
func ipcLeftovers(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, "kamui-ipc-*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestPlayAudioWithMpv(t *testing.T) {
	mpv, err := LookPathTool("mpv")
	if testing.Short() || err != nil {
		t.Skip("needs mpv")
	}
	tmp := t.TempDir()
	if runtime.GOOS != "windows" {
		// Socket paths are limited to about 100 bytes, so keep this one short.
		if tmp, err = os.MkdirTemp("/tmp", "np"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(tmp) })
		t.Setenv("TMPDIR", tmp)
	}
	base := []string{"--no-config", "--ao=null", "--no-video"}
	tone := func(title string, seconds int) []string {
		return TitledMedia(title, fmt.Sprintf("av://lavfi:sine=d=%d", seconds))
	}
	type result struct {
		outcome Outcome
		err     error
	}
	play := func(c *testConsole, args ...string) <-chan result {
		done := make(chan result, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			outcome, err := PlayAudio(ctx, AudioOptions{MpvPath: mpv, Args: append(slices.Clone(base), args...), Console: c.Console})
			done <- result{outcome, err}
		}()
		return done
	}

	t.Run("queue and keys", func(t *testing.T) {
		c := newTestConsole(t)
		done := play(c, append(tone(`One, "A"`, 60), tone("Two", 60)...)...)
		waitFor(t, "first track", func() bool { return strings.Contains(c.text(), `[1/2] One, "A"  0:01`) })
		c.press('p')
		waitFor(t, "pause", func() bool { return strings.Contains(c.text(), "(paused)") })
		c.press('p')
		c.press('n')
		waitFor(t, "second track", func() bool { return strings.Contains(c.text(), "[2/2] Two  0:01") })
		c.press('q')
		if got := <-done; got.outcome != AudioQuit || got.err != nil {
			t.Fatalf("result = %+v", got)
		}
		if left := ipcLeftovers(t, tmp); len(left) != 0 {
			t.Fatalf("IPC files left behind: %v", left)
		}
	})
	t.Run("plays to the end", func(t *testing.T) {
		if got := <-play(newTestConsole(t), tone("Short", 1)...); got.outcome != AudioEnded || got.err != nil {
			t.Fatalf("result = %+v", got)
		}
	})
	t.Run("reports a media failure", func(t *testing.T) {
		if got := <-play(newTestConsole(t), filepath.Join(tmp, "missing.mp3")); got.outcome != AudioEnded || got.err == nil {
			t.Fatalf("result = %+v, want a playback error", got)
		}
	})
}

type recordingRenderer struct {
	mu     sync.Mutex
	events []string
	snaps  []AudioSnapshot
}

func (r *recordingRenderer) Render(snap AudioSnapshot, _ int) {
	r.mu.Lock()
	r.snaps = append(r.snaps, snap)
	r.mu.Unlock()
}

func (r *recordingRenderer) Clear() {}

func (r *recordingRenderer) Close() {
	r.mu.Lock()
	r.events = append(r.events, "renderer_close")
	r.mu.Unlock()
}

func TestFollowAudioRendererClosesBeforeRestoreOnCancel(t *testing.T) {
	rend := &recordingRenderer{}
	c := newTestConsole(t)
	c.Console.raw = func() (func(), error) {
		return func() {
			rend.mu.Lock()
			rend.events = append(rend.events, "raw_restore")
			rend.mu.Unlock()
		}, nil
	}
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	startFakeMpv(t, server, &fakeMpv{onCommand: func(cmd any) (any, string, bool) {
		return nil, "success", true
	}})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan Outcome, 1)
	go func() {
		result <- followAudio(ctx, newIPC(client), make(chan struct{}), AudioOptions{
			Console:  c.Console,
			Renderer: rend,
		})
	}()
	waitFor(t, "renderer received snapshot", func() bool {
		rend.mu.Lock()
		defer rend.mu.Unlock()
		return len(rend.snaps) > 0
	})
	cancel()
	if got := <-result; got != AudioQuit {
		t.Fatalf("outcome = %v, want AudioQuit", got)
	}
	rend.mu.Lock()
	events := slices.Clone(rend.events)
	rend.mu.Unlock()
	if !slices.Equal(events, []string{"renderer_close", "raw_restore"}) {
		t.Fatalf("cleanup order = %v, want [renderer_close raw_restore]", events)
	}
}

// The test binary stands in for an mpv without IPC when this variable is set.
const fakeMpvEnv = "KAMUI_TEST_MPV_WITHOUT_IPC"

func init() {
	if os.Getenv(fakeMpvEnv) != "" {
		fmt.Println("mpv status line", os.Args[1:])
		os.Exit(0)
	}
}

func TestPlayAudioLeavesTerminalToMpvWithoutIPC(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeMpvEnv, "1")
	out, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()

	rend := &recordingRenderer{}
	outcome, err := PlayAudio(context.Background(), AudioOptions{
		MpvPath:  self,
		Args:     []string{"song"},
		Console:  newTestConsole(t).Console,
		Renderer: rend,
	})
	if outcome != AudioEnded || err != nil {
		t.Fatalf("PlayAudio = %v, %v", outcome, err)
	}
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "mpv status line") || strings.Contains(string(got), "--no-terminal") {
		t.Fatalf("mpv should keep its own status line without IPC, got %q", got)
	}
	if !strings.Contains(string(got), "--idle=no") {
		t.Fatalf("mpv must exit after the last track, got %q", got)
	}
	if len(rend.snaps) != 0 {
		t.Fatal("the visualizer should not draw without IPC")
	}
}

func TestFollowAudioOnTrackChange(t *testing.T) {
	var mu sync.Mutex
	var changed []int
	s := startAudioSession(t, AudioOptions{
		OnTrackChange: func(track int) {
			mu.Lock()
			changed = append(changed, track)
			mu.Unlock()
		},
	}, "")

	s.send(
		propertyChange("playlist-count", "3"),
		propertyChange("playlist-pos", "0"),
		propertyChange("media-title", `"Track 1"`),
	)
	waitFor(t, "track 1", func() bool {
		return strings.Contains(s.console.text(), "[1/3] Track 1")
	})

	// Transient unset playlist-pos between tracks must be ignored.
	s.send(propertyChange("playlist-pos", ""))
	time.Sleep(100 * time.Millisecond)

	s.send(
		propertyChange("playlist-pos", "1"),
		propertyChange("media-title", `"Track 2"`),
	)
	waitFor(t, "track 2", func() bool {
		return strings.Contains(s.console.text(), "[2/3] Track 2")
	})

	s.send(
		propertyChange("playlist-pos", "2"),
		propertyChange("media-title", `"Track 3"`),
	)
	waitFor(t, "track 3", func() bool {
		return strings.Contains(s.console.text(), "[3/3] Track 3")
	})

	s.console.press('q')
	if got := s.outcome(t); got != AudioQuit {
		t.Fatalf("outcome = %v, want AudioQuit", got)
	}
	mu.Lock()
	got := slices.Clone(changed)
	mu.Unlock()
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("OnTrackChange = %v, want [1 2 3]", got)
	}
}
