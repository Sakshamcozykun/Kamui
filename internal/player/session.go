package player

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/sakshamcozykun/kamui/internal/anime"
)

// FinishSlack is how close to the end an episode may be quit and still count
// as watched, in seconds.
const FinishSlack = 120.0

// tweakKeys are the per-show mpv settings carried across sessions.
var tweakKeys = []string{"audio-delay", "sub-scale", "sub-pos"}

// Status says how a playback session ended.
type Status string

const (
	// StatusDone means mpv reached the end normally (or could not be followed
	// over IPC and simply exited).
	StatusDone Status = "done"
	// StatusStopped means the viewer closed mpv mid-episode.
	StatusStopped Status = "stopped"
	// StatusFailed means the first episode could not be resolved or mpv could
	// not start, so nothing played.
	StatusFailed Status = "failed"
	// StatusQuit means Ctrl+C cancelled the session.
	StatusQuit Status = "quit"
)

// StreamInfo is one resolved episode that mpv can open. Referer and Origin
// are sent with the stream request, and SubFile is an optional local subtitle
// file for this episode. A non-empty SubFile is owned by Binge during the
// session and removed when the session ends.
type StreamInfo struct {
	URL      string
	Title    string // full window title, e.g. "ONE PIECE - 1151 - Her and Her Father's Dream!"
	Provider string // optional source name for the status line, e.g. "bee"
	Referer  string
	Origin   string
	SubFile  string
}

// streamArgs returns the mpv command-line options for one stream file.
func streamArgs(info StreamInfo) []string {
	var args []string
	if info.Referer != "" {
		args = append(args, "--referrer="+info.Referer)
	}
	if info.Origin != "" {
		args = append(args, "--http-header-fields=Origin: "+info.Origin)
	}
	if info.SubFile != "" {
		args = append(args, "--sub-file="+info.SubFile)
	}
	return args
}

// loadfileOptions builds the per-file "options" string for mpv's loadfile
// command, carrying the title, request headers and subtitle of an episode
// queued for auto-play.
func loadfileOptions(info StreamInfo) string {
	title := info.Title
	if title == "" {
		title = "Kamui"
	}
	opts := []string{TitleOption(title)}
	if info.Referer != "" {
		opts = append(opts, "referrer="+optionValue(info.Referer))
	}
	if info.Origin != "" {
		opts = append(opts, "http-header-fields="+optionValue("Origin: "+info.Origin))
	}
	if info.SubFile != "" {
		opts = append(opts, "sub-file="+optionValue(info.SubFile))
	}
	return strings.Join(opts, ",")
}

func removeFiles(paths []string) {
	for _, p := range paths {
		if p != "" {
			_ = os.Remove(p)
		}
	}
}

// ResolveFunc turns a playlist index (into the caller's episode list) into a
// direct stream URL. It is called for the first episode before mpv starts and
// in the background for the next episode while the current one plays.
type ResolveFunc func(ctx context.Context, index int, progress func(status string, percent float64)) (StreamInfo, error)

// BingeOptions configures one mpv session.
type BingeOptions struct {
	MpvPath      string
	Lang         anime.Language
	Start        int // index of the first episode
	Last         int // last index that may be auto-appended (inclusive)
	StartAt      float64
	Volume       *float64
	Tweaks       map[string]float64
	NoSkip       bool
	CacheDir     string // where the helper scripts are cached (default: user cache dir / kamui)
	PollInterval time.Duration
	Resolve      ResolveFunc
	Label        func(index int) string // e.g. "episode 1151" for messages
	OnSay        func(string)           // status messages (also printed via mpv)
	OnStart      func(StreamInfo)
	OnProgress   func(index int, status string, percent float64)
	ExtraArgs    []string // extra mpv options, mostly for tests
	// DoneWithin overrides FinishSlack for deciding whether an episode was
	// watched. Zero uses FinishSlack.
	DoneWithin float64
	// afterPoll is a test seam called on the polling goroutine after each
	// loop iteration.
	afterPoll func(*mpvIPC)
}

// Result describes where the viewer left off.
type Result struct {
	Index  int
	Status Status
	// Position is seconds into Index when Status is stopped or quit.
	Position  *float64
	Watched   bool // ended within FinishSlack of the end or inside the ending chapter
	Volume    float64
	HasVolume bool
	Changed   map[string]float64 // tweak keys whose values changed during the session
	Err       error              // set when Status is failed
}

// Finished reports whether pos counts as watched: within FinishSlack of the
// end, or at/past the ending chapter's start (ending > 0 when known).
func Finished(pos, dur, ending float64) bool {
	return finishedWithin(pos, dur, ending, FinishSlack)
}

func finishedWithin(pos, dur, ending, within float64) bool {
	if dur > 0 && dur-pos < within {
		return true
	}
	return ending > 0 && pos >= ending
}

func validNumber(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func derefFloat(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func intValue(v any) (int, bool) {
	f, ok := number(v)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	if f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

// Binge plays episodes through one mpv window, following the playlist over
// mpv's JSON IPC. While an episode plays the next one is resolved in the
// background and appended with "loadfile ... append", so episodes advance on
// their own, Enter or > (mpv's playlist-next) skips ahead, < goes back, and
// volume and fullscreen carry over. Links are fetched only one episode ahead
// so they stay fresh.
func Binge(ctx context.Context, opt BingeOptions) Result {
	res := Result{Index: opt.Start, Status: StatusDone}
	if opt.Resolve == nil {
		res.Status = StatusFailed
		res.Err = errors.New("no episode resolver")
		return res
	}
	mpvPath := opt.MpvPath
	if mpvPath == "" {
		var err error
		mpvPath, err = LookPathTool("mpv")
		if err != nil {
			res.Status = StatusFailed
			res.Err = errors.New("mpv not found; install it and ensure it is on PATH (run 'kamui doctor')")
			return res
		}
	}
	poll := opt.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	label := opt.Label
	if label == nil {
		label = func(i int) string { return fmt.Sprintf("episode %d", i+1) }
	}
	lang := opt.Lang
	if !lang.Valid() {
		lang = anime.Sub
	}

	var ipc *mpvIPC // declared early so say can print through mpv
	say := func(msg string) {
		if opt.OnSay != nil {
			opt.OnSay(msg)
		}
		if ipc != nil {
			_ = ipc.printText("kamui: " + msg)
		}
	}

	// Resolve the first episode before starting mpv, so an unavailable
	// episode fails fast with a useful error.
	first, err := opt.Resolve(ctx, opt.Start, func(status string, percent float64) {
		if opt.OnProgress != nil {
			opt.OnProgress(opt.Start, status, percent)
		}
	})
	if err != nil {
		if ctx.Err() != nil {
			res.Status = StatusQuit
			return res
		}
		res.Status = StatusFailed
		res.Err = err
		return res
	}
	subFiles := make([]string, 0, 2)
	defer func() { removeFiles(subFiles) }()
	if first.SubFile != "" {
		subFiles = append(subFiles, first.SubFile)
	}
	if first.URL == "" {
		res.Status = StatusFailed
		res.Err = errors.New("resolved stream has no URL")
		return res
	}
	if opt.OnStart != nil {
		opt.OnStart(first)
	}
	firstTitle := first.Title
	if firstTitle == "" {
		firstTitle = "Kamui"
	}

	sock, cleanupSock := sessionIPCAddress()
	defer cleanupSock()
	cacheDir := opt.CacheDir
	if cacheDir == "" {
		cacheDir = defaultScriptDir()
	}

	args := make([]string, 0, 24)
	if lang == anime.Dub {
		// Dual-audio files often flag the full English subs as default; keep
		// them off over a dub.
		args = append(args, "--alang=eng,en", "--sid=no")
	} else {
		args = append(args, "--alang=jpn,ja", "--slang=eng,en")
		if p := EnsureScript(cacheDir, "pick-subs.lua", SubPickerScript); p != "" {
			args = append(args, "--script="+p)
		}
	}
	if !opt.NoSkip {
		if p := EnsureScript(cacheDir, "skip-chapters.lua", ChapterSkipperScript); p != "" {
			args = append(args, "--script="+p)
		}
	}
	args = append(args, "--idle=no", "--input-ipc-server="+sock)
	if opt.Volume != nil && validNumber(*opt.Volume) && *opt.Volume >= 0 {
		args = append(args, fmt.Sprintf("--volume=%g", math.Round(*opt.Volume)))
	}
	for _, k := range tweakKeys {
		if v, ok := opt.Tweaks[k]; ok && validNumber(v) {
			args = append(args, fmt.Sprintf("--%s=%g", k, v))
		}
	}
	args = append(args, opt.ExtraArgs...)
	args = append(args, "--{", "--force-media-title="+firstTitle)
	args = append(args, streamArgs(first)...)
	if opt.StartAt > 0 {
		args = append(args, "--start="+strconv.FormatFloat(opt.StartAt, 'f', -1, 64))
	}
	args = append(args, first.URL, "--}")

	cmd := exec.Command(mpvPath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		res.Status = StatusFailed
		res.Err = fmt.Errorf("start mpv: %w", err)
		return res
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	exited := false
	takeExit := func() bool {
		if exited {
			return true
		}
		select {
		case <-waitCh:
			exited = true
			return true
		default:
			return false
		}
	}
	waitExit := func(d time.Duration) bool {
		if exited {
			return true
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-waitCh:
			exited = true
			return true
		case <-timer.C:
			return false
		}
	}

	ipc = connectIPC(sock, 15*time.Second, func() bool { return !takeExit() })
	if ipc == nil {
		// mpv has no IPC here (built without it, or a sandbox hiding the
		// socket). Playback still works; just wait for mpv to close.
		if exited {
			return res
		}
		select {
		case <-waitCh:
			exited = true
			res.Status = StatusDone
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			<-waitCh
			exited = true
			res.Status = StatusQuit
		}
		return res
	}

	// Prefetch context: cancelled when the session ends so an in-flight
	// resolve does not keep running in the background.
	jobCtx, cancelJobs := context.WithCancel(ctx)
	defer cancelJobs()

	type jobResult struct {
		info StreamInfo
		err  error
	}
	type prefetchJob struct {
		index int
		ch    chan jobResult
	}
	var pending *prefetchJob
	launch := func(index int) {
		job := &prefetchJob{index: index, ch: make(chan jobResult, 1)}
		pending = job
		go func() {
			info, err := opt.Resolve(jobCtx, index, nil)
			job.ch <- jobResult{info: info, err: err}
		}()
	}

	queue := []int{opt.Start} // mpv playlist entry -> caller's episode index
	cur := opt.Start
	var pos, dur *float64
	var ending float64
	began := map[string]float64{} // tweaks as mpv opened
	now := map[string]float64{}   // tweaks as they are
	nxt := opt.Start + 1
	misses := 0
	status := StatusDone

	for {
		if ctx.Err() != nil {
			status = StatusQuit
			_ = ipc.quit()
			break
		}
		if takeExit() {
			break
		}

		pv, err := ipc.get("playlist-pos")
		if err != nil {
			break // mpv is shutting down
		}
		tv, err := ipc.get("time-pos")
		if err != nil {
			break
		}
		dv, err := ipc.get("duration")
		if err != nil {
			break
		}
		vv, err := ipc.get("volume")
		if err != nil {
			break
		}
		ev, err := ipc.get("user-data/kamui/ending")
		if err != nil {
			break
		}

		entry, hasEntry := intValue(pv)
		if hasEntry && entry >= 0 && entry < len(queue) {
			if queue[entry] != cur {
				cur = queue[entry]
				pos, dur, ending = nil, nil, 0
			}
			if t, ok := number(tv); ok {
				tt := t
				pos = &tt
				if d, ok := number(dv); ok {
					dd := d
					dur = &dd
				} else {
					dur = nil
				}
				if e, ok := number(ev); ok && e > 0 {
					ending = e
				} else {
					ending = 0
				}
			}
		}
		if v, ok := number(vv); ok {
			res.Volume = v
			res.HasVolume = true
		}

		transportFailed := false
		for _, k := range tweakKeys {
			xv, gerr := ipc.get(k)
			if gerr != nil {
				transportFailed = true
				break
			}
			if x, ok := number(xv); ok {
				if _, seen := began[k]; !seen {
					began[k] = x
				}
				now[k] = x
			}
		}
		if transportFailed {
			break
		}

		// Keep one episode queued past the one playing.
		if pending == nil && hasEntry && entry == len(queue)-1 && nxt <= opt.Last && misses < 3 {
			launch(nxt)
		}
		if pending != nil {
			select {
			case jr := <-pending.ch:
				job := pending
				pending = nil
				if jr.info.SubFile != "" && (jr.err != nil || jr.info.URL == "") {
					removeFiles([]string{jr.info.SubFile})
				}
				if jr.err != nil {
					misses++
					say(fmt.Sprintf("skipping %s: %v", label(job.index), jr.err))
				} else if jr.info.URL == "" {
					misses++
					say(fmt.Sprintf("skipping %s: resolved stream has no URL", label(job.index)))
				} else {
					title := jr.info.Title
					if title == "" {
						title = "Kamui"
					}
					_, lerr := ipc.command(map[string]any{
						"name":    "loadfile",
						"url":     jr.info.URL,
						"flags":   "append",
						"options": loadfileOptions(jr.info),
					})
					if lerr != nil {
						removeFiles([]string{jr.info.SubFile})
						var me *mpvError
						if errors.As(lerr, &me) {
							misses++
							say(fmt.Sprintf("skipping %s: %v", label(job.index), lerr))
						} else {
							break // mpv is gone
						}
					} else {
						if jr.info.SubFile != "" {
							subFiles = append(subFiles, jr.info.SubFile)
						}
						queue = append(queue, job.index)
						misses = 0
						_ = ipc.printText("kamui: up next  " + title)
					}
				}
				nxt = job.index + 1
			default:
			}
		}

		if opt.afterPoll != nil {
			opt.afterPoll(ipc)
		}

		timer := time.NewTimer(poll)
		select {
		case <-waitCh:
			exited = true
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}

	cancelJobs()
	if pending != nil {
		// The prefetch may still produce a subtitle file; collect it so the
		// deferred cleanup removes it too.
		select {
		case jr := <-pending.ch:
			if jr.info.SubFile != "" {
				subFiles = append(subFiles, jr.info.SubFile)
			}
		case <-time.After(2 * time.Second):
		}
	}
	pending = nil
	_ = ipc.Close()
	if !exited {
		if !waitExit(2 * time.Second) {
			_ = cmd.Process.Kill()
			_ = waitExit(2 * time.Second)
		}
	}

	within := opt.DoneWithin
	if within <= 0 {
		within = FinishSlack
	}
	watched := pos != nil && finishedWithin(*pos, derefFloat(dur), ending, within)
	res.Index = cur
	res.Watched = watched
	if status == StatusDone && pos != nil && !watched {
		status = StatusStopped
	}
	res.Status = status
	if (status == StatusStopped || status == StatusQuit) && pos != nil {
		p := *pos
		res.Position = &p
	}
	for k, v := range now {
		if b, ok := began[k]; ok && math.Abs(v-b) > 1e-9 {
			if res.Changed == nil {
				res.Changed = map[string]float64{}
			}
			res.Changed[k] = math.Round(v*1000) / 1000
		}
	}
	return res
}
