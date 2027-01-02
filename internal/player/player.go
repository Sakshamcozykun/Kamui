// Package player wraps external media tools: yt-dlp for stream extraction and
// mpv for playback.
package player

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// LookPathTool locates a media executable, including common Windows install
// directories for packages that do not register their binaries on PATH.
func LookPathTool(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("tool name is empty")
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	if runtime.GOOS == "windows" && name == "mpv" {
		for _, dir := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
			if dir == "" {
				continue
			}
			for _, subdir := range []string{"MPV Player", "mpv"} {
				candidate := filepath.Join(dir, subdir, "mpv.exe")
				if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
					return candidate, nil
				}
			}
		}
	}
	return "", fmt.Errorf("%s not found on PATH or in standard install locations", name)
}

// toolWaitDelay caps how long Go waits to close pipes if a killed child process
// left grandchildren holding stdout/stderr handles (for example .cmd wrappers).
const toolWaitDelay = 200 * time.Millisecond

func extractCommand(ctx context.Context, ytDLPPath, pageURL string) *exec.Cmd {
	// --no-update silences the "your version is older than 90 days" nag that
	// apt-installed yt-dlp prints on every run. --no-warnings drops the rest.
	cmd := exec.CommandContext(ctx, ytDLPPath, "--no-update", "--no-warnings", "--no-playlist", "-g", pageURL)
	cmd.WaitDelay = toolWaitDelay
	return cmd
}

// Extract asks yt-dlp for a direct stream URL behind a page. It returns the
// first URL yt-dlp prints, or an error if extraction fails.
func Extract(ctx context.Context, pageURL string, timeout time.Duration) (string, error) {
	pageURL = strings.TrimSpace(pageURL)
	if pageURL == "" {
		return "", fmt.Errorf("missing page URL")
	}
	ytDLPPath, err := LookPathTool("yt-dlp")
	if err != nil {
		return "", fmt.Errorf("yt-dlp not found; install it with: sudo apt install yt-dlp")
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("yt-dlp could not extract a stream: %w", err)
	}

	cmd := extractCommand(ctx, ytDLPPath, pageURL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("yt-dlp could not extract a stream: %w (%w)", ctxErr, err)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("yt-dlp could not extract a stream: %w: %s", err, msg)
		}
		return "", fmt.Errorf("yt-dlp could not extract a stream: %w", err)
	}

	url := strings.TrimSpace(string(out))
	if i := strings.IndexByte(url, '\n'); i >= 0 {
		url = strings.TrimSpace(url[:i])
	}
	if url == "" {
		return "", fmt.Errorf("yt-dlp returned no stream URL")
	}
	return url, nil
}

// subtitleExts are the local subtitle file types mpv can load for playback.
var subtitleExts = map[string]bool{
	".srt": true,
	".vtt": true,
	".ass": true,
	".ssa": true,
	".sub": true,
	".idx": true,
	".sup": true,
	".smi": true,
}

// ResolveSubtitle validates an optional local subtitle path and returns its
// absolute path. An empty path means no subtitle file was requested.
func ResolveSubtitle(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("subtitle file: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("subtitle path is a directory: %s", path)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if !subtitleExts[ext] {
		return "", fmt.Errorf("unsupported subtitle file %q; use .srt, .vtt, .ass, .ssa, .sub, .idx, .sup, or .smi", ext)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("subtitle path: %w", err)
	}
	return abs, nil
}

// playbackArgs returns the shared mpv options for playing one media file.
func playbackArgs(title, subtitle string) []string {
	args := []string{"--force-media-title=" + title}
	if subtitle != "" {
		args = append(args, "--sub-file="+subtitle)
	}
	return args
}

func mpvCommand(ctx context.Context, mpvPath string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, mpvPath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = toolWaitDelay
	return cmd
}

func playCommand(ctx context.Context, mpvPath, streamURL, title, subtitle string) *exec.Cmd {
	args := append(playbackArgs(title, subtitle), streamURL)
	return mpvCommand(ctx, mpvPath, args...)
}

func playPageCommand(ctx context.Context, mpvPath, pageURL, title, ytDLPPath, subtitle string) *exec.Cmd {
	args := []string{
		"--ytdl=yes",
		"--script-opts=ytdl_hook-ytdl_path=" + ytDLPPath,
	}
	args = append(args, playbackArgs(title, subtitle)...)
	args = append(args, pageURL)
	return mpvCommand(ctx, mpvPath, args...)
}

// Play runs mpv on a direct stream URL. It blocks until playback ends.
func Play(ctx context.Context, streamURL, title, subtitle string) error {
	streamURL = strings.TrimSpace(streamURL)
	if streamURL == "" {
		return fmt.Errorf("missing stream URL")
	}
	mpvPath, err := LookPathTool("mpv")
	if err != nil {
		return fmt.Errorf("mpv not found; install it with: sudo apt install mpv")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return runMPV(ctx, playCommand(ctx, mpvPath, streamURL, title, subtitle))
}

// PlayPage asks mpv's yt-dlp hook to resolve a supported site page. Leaving
// format selection to the hook lets mpv consume separate audio/video formats
// and avoids requiring a pre-merged format to exist.
func PlayPage(ctx context.Context, pageURL, title, ytDLPPath, subtitle string) error {
	pageURL = strings.TrimSpace(pageURL)
	if pageURL == "" {
		return fmt.Errorf("missing page URL")
	}
	mpvPath, err := LookPathTool("mpv")
	if err != nil {
		return fmt.Errorf("mpv not found; install it and ensure it is on PATH (run 'kamui doctor')")
	}
	ytDLPPath = strings.TrimSpace(ytDLPPath)
	if ytDLPPath == "" {
		return fmt.Errorf("yt-dlp not found; install it and ensure it is on PATH (run 'kamui doctor')")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return runMPV(ctx, playPageCommand(ctx, mpvPath, pageURL, title, ytDLPPath, subtitle))
}

func runMPV(ctx context.Context, cmd *exec.Cmd) error {
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("%w (%w)", ctxErr, err)
		}
		return err
	}
	return nil
}
