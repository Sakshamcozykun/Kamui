package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/sakshamcozykun/kamui/internal/picker"
)

// Outcome says why an audio session ended.
type Outcome int

const (
	// AudioEnded means mpv finished on its own, successfully or not.
	AudioEnded Outcome = iota
	// AudioNext means the listener skipped to a track outside this session.
	AudioNext
	// AudioQuit means the listener stopped playback.
	AudioQuit
)

const (
	audioPoll         = 250 * time.Millisecond
	vizPoll           = 80 * time.Millisecond
	audioExitGrace    = 2 * time.Second
	astatsFilterLabel = "kamui_stats"
)

// AudioSnapshot holds the playback state passed to an optional AudioRenderer.
type AudioSnapshot struct {
	Title    string
	Position float64
	Duration float64
	Track    int // 1-based; 0 when unknown
	Tracks   int
	Paused   bool
	// RawAstats holds af-metadata/kamui_stats when mpv's lavfi astats filter is active.
	RawAstats any
}

// AudioRenderer draws custom inline playback frames during PlayAudio (such as
// the --visualize spectrum display). Close is always called before raw mode is
// restored when the session ends (including on Ctrl+C and SIGTERM).
type AudioRenderer interface {
	Render(snap AudioSnapshot, width int)
	Clear()
	Close()
}

// AudioOptions configures one mpv audio session.
type AudioOptions struct {
	MpvPath string
	Args    []string // mpv options and media, without IPC or terminal options
	Stdin   *os.File // piped audio; nil shares the terminal with mpv
	Console *Console // nil plays without a now-playing line
	// Renderer, when non-nil, replaces the single-line now-playing status
	// with a custom inline renderer (e.g. --visualize).
	Renderer AudioRenderer
	// Track and Tracks give the queue position (1-based) when every track gets
	// its own mpv. Leave them zero to follow mpv's own playlist.
	Track, Tracks int
	// OnTrackChange, when non-nil, is called whenever the active 1-based
	// queue position changes during playback.
	OnTrackChange func(track int)
}

// PlayAudio runs mpv until playback ends and shows a now-playing line on the
// console, fed by property events from mpv's JSON IPC. When mpv has no usable
// IPC it keeps the terminal, with its own status line and keys.
func PlayAudio(ctx context.Context, opt AudioOptions) (Outcome, error) {
	stdin := opt.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	if opt.Console == nil {
		// Nobody can see a line that updates in place. Without this option mpv
		// writes a new status line several times per second.
		args := append([]string{"--msg-level=statusline=no"}, opt.Args...)
		cmd := exec.CommandContext(ctx, opt.MpvPath, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, os.Stdout, os.Stderr
		return AudioEnded, cmd.Run()
	}

	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	sock, cleanupSock := sessionIPCAddress()
	defer cleanupSock()

	// mpv keeps its terminal output until followAudio takes over, so playback
	// still has a status line and keys when IPC is unavailable. mpv.exe on
	// Windows switches to its GUI mode when it is started in a terminal, which
	// would open a blank window and idle after the last track.
	mpvArgs := append([]string{"--idle=no", "--force-window=no", "--input-ipc-server=" + sock}, opt.Args...)
	cmd := exec.Command(opt.MpvPath, mpvArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return AudioEnded, fmt.Errorf("start mpv: %w", err)
	}
	exited := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = cmd.Wait()
		close(exited)
	}()

	ipc := connectIPC(sock, 15*time.Second, func() bool {
		select {
		case <-exited:
			return false
		default:
			return ctx.Err() == nil
		}
	})
	outcome := AudioEnded
	if ipc != nil {
		outcome = followAudio(ctx, ipc, exited, opt)
	} else if strings.EqualFold(filepath.Ext(opt.MpvPath), ".exe") {
		// mpv.exe cannot print its own status line, unlike mpv.com and mpv on
		// other systems, so say why nothing is shown.
		select {
		case <-exited:
		case <-ctx.Done():
		default:
			fmt.Fprintln(os.Stderr, "mpv controls are unavailable; still playing. Press Ctrl+C to stop.")
		}
	}
	if outcome == AudioEnded {
		select {
		case <-exited:
			if ctx.Err() == nil {
				if exitErr != nil && opt.Renderer != nil {
					opt.Renderer.Clear()
				}
				return AudioEnded, exitErr
			}
		case <-ctx.Done():
		}
		outcome = AudioQuit
	}

	// Playback was stopped on purpose, so mpv's exit status does not matter.
	select {
	case <-exited:
	case <-time.After(audioExitGrace):
		_ = cmd.Process.Kill()
		<-exited
	}
	return outcome, nil
}

// audioState is the playback state collected from mpv property events.
type audioState struct {
	title     string
	pos, dur  float64
	entry     int // 0-based playlist position, negative while unknown
	count     int
	paused    bool
	rawAstats any
}

// audioProperties are the mpv properties behind the now-playing line.
var audioProperties = []string{"media-title", "time-pos", "duration", "playlist-pos", "playlist-count", "pause"}

// apply updates the state from one line of mpv's IPC stream. Anything other
// than a property change is ignored. An event without data means that the
// property has no value at the moment, for example between two tracks.
func (s *audioState) apply(line []byte) {
	var ev struct {
		Event string `json:"event"`
		Name  string `json:"name"`
		Data  any    `json:"data"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Event != "property-change" {
		return
	}
	switch ev.Name {
	case "media-title":
		title, _ := ev.Data.(string)
		s.title = plainText(title)
	case "time-pos":
		s.pos, _ = number(ev.Data)
	case "duration":
		s.dur, _ = number(ev.Data)
	case "playlist-pos":
		entry, ok := intValue(ev.Data)
		if !ok {
			entry = -1
		}
		s.entry = entry
	case "playlist-count":
		s.count, _ = intValue(ev.Data)
	case "pause":
		s.paused, _ = ev.Data.(bool)
	case "af-metadata/" + astatsFilterLabel:
		s.rawAstats = ev.Data
	}
}

// queue returns the 1-based position and length of the queue.
func (s *audioState) queue(opt AudioOptions) (track, tracks int) {
	if opt.Tracks > 0 {
		return opt.Track, opt.Tracks
	}
	return s.entry + 1, s.count
}

// line renders the state for a terminal of the given width, shortening the
// title when needed.
func (s *audioState) line(opt AudioOptions, width int) string {
	head := ""
	if track, tracks := s.queue(opt); tracks > 1 && track > 0 {
		head = fmt.Sprintf("[%d/%d] ", track, tracks)
	}
	tail := "  " + clock(s.pos)
	if s.dur > 0 {
		tail += " / " + clock(s.dur)
	}
	if s.paused {
		tail += "  (paused)"
	}
	title := s.title
	if title == "" {
		title = "Loading..."
	}
	if width <= 0 {
		width = 80
	}
	width-- // writing the last column wraps on some terminals
	return fitWidth(head+fitWidth(title, width-displayWidth(head+tail))+tail, width)
}

// keyHelp lists the keys that work for a queue of the given length.
func keyHelp(tracks int) string {
	if tracks > 1 {
		return "Keys: n next, p pause/play, q quit"
	}
	return "Keys: p pause/play, q quit"
}

// clock formats seconds as m:ss, or h:mm:ss from one hour.
func clock(seconds float64) string {
	if !validNumber(seconds) || seconds < 0 || seconds > math.MaxInt32 {
		seconds = 0
	}
	t := int(seconds)
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// followAudio takes over the terminal from mpv, keeps the now-playing line up
// to date and handles keys. It closes ipc before returning. AudioEnded means
// that mpv exited or its IPC was lost, and the caller waits for the process.
func followAudio(ctx context.Context, ipc *mpvIPC, exited <-chan struct{}, opt AudioOptions) Outcome {
	defer ipc.Close()
	state := audioState{entry: -1}
	ipc.onEvent = state.apply
	if !subscribeAudio(ipc) {
		return AudioEnded // mpv still owns the terminal and keeps working
	}

	// mpv released the terminal in subscribeAudio, so raw mode starts from a
	// clean state and there is only one reader for the keys.
	keys, restore := opt.Console.startKeys()
	defer restore()

	var status *statusLine
	if opt.Renderer != nil {
		// Restore cursor / clear renderer state before raw mode is undone.
		defer opt.Renderer.Close()
	} else {
		// mpv may have printed its own status before the handover, so the first
		// draw clears the whole line.
		status = &statusLine{out: opt.Console.out, used: opt.Console.width() - 1}
		defer status.finish()
	}

	statsTried := false

	pollInterval := audioPoll
	if opt.Renderer != nil {
		pollInterval = vizPoll
	}
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	helpShown := keys == nil || opt.Renderer != nil
	lastTrack := 0
	for {
		track, tracks := state.queue(opt)
		if opt.OnTrackChange != nil && track > 0 && track != lastTrack {
			lastTrack = track
			opt.OnTrackChange(track)
		}
		if opt.Renderer != nil {
			if !statsTried && (state.dur > 0 || state.pos > 0) {
				statsTried = true
				spec := "@" + astatsFilterLabel + ":lavfi=[astats=metadata=1:reset=1]"
				if _, err := ipc.command([]any{"af", "add", spec}); err != nil {
					if lostIPC(err) {
						return AudioEnded
					}
				} else if _, err := ipc.command([]any{"observe_property", len(audioProperties) + 1, "af-metadata/" + astatsFilterLabel}); lostIPC(err) {
					return AudioEnded
				}
			}
			opt.Renderer.Render(AudioSnapshot{
				Title:     state.title,
				Position:  state.pos,
				Duration:  state.dur,
				Track:     track,
				Tracks:    tracks,
				Paused:    state.paused,
				RawAstats: state.rawAstats,
			}, opt.Console.width())
		} else {
			// The keys get a line of their own, so a narrow terminal cannot push
			// them out. Whether n is one of them is known with the queue length.
			if !helpShown && tracks > 0 {
				status.draw(keyHelp(tracks))
				status.finish()
				helpShown = true
			}
			status.draw(state.line(opt, opt.Console.width()))
		}
		// Events are only read while a command waits for its reply, so each
		// turn sends one. client_name is a query without side effects.
		request := []any{"client_name"}
		select {
		case <-exited:
			return AudioEnded
		case <-ctx.Done():
			_ = ipc.quit()
			return AudioQuit
		case key := <-keys:
			switch {
			case key.Kind == picker.KeyInterrupt || isRune(key, 'q'):
				_ = ipc.quit()
				return AudioQuit
			case isRune(key, 'p') || isRune(key, ' '):
				request = []any{"cycle", "pause"}
			case isRune(key, 'n'):
				if opt.Tracks == 0 {
					request = []any{"playlist-next", "weak"}
				} else if opt.Track < opt.Tracks {
					_ = ipc.quit()
					return AudioNext
				}
			}
		case <-tick.C:
		}
		if _, err := ipc.command(request); lostIPC(err) {
			return AudioEnded
		}
	}
}

// isRune reports whether key is the letter r in either case.
func isRune(key picker.Key, r rune) bool {
	return key.Kind == picker.KeyChar && unicode.ToLower(key.Rune) == r
}

// subscribeAudio asks mpv for property events and then turns mpv's own
// terminal output and keys off. It reports false when mpv refuses, in which
// case mpv keeps the terminal.
func subscribeAudio(ipc *mpvIPC) bool {
	commands := [][]any{{"enable_event", "property-change"}}
	for i, name := range audioProperties {
		commands = append(commands, []any{"observe_property", i + 1, name})
	}
	commands = append(commands, []any{"set_property", "terminal", false})
	for _, command := range commands {
		if _, err := ipc.command(command); err != nil {
			return false
		}
	}
	return true
}

// lostIPC tells a broken connection from an error reply, which mpv also sends
// for harmless cases such as skipping past the last track.
func lostIPC(err error) bool {
	var reply *mpvError
	return err != nil && !errors.As(err, &reply)
}

// TitledMedia returns mpv arguments that play url under its own title, also
// when it is one of several playlist entries.
func TitledMedia(title, url string) []string {
	if title = strings.TrimSpace(title); title == "" {
		return []string{url}
	}
	return []string{"--{", "--force-media-title=" + title, url, "--}"}
}
