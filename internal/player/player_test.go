package player

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveSubtitle(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "Dune.SRT")
	if err := os.WriteFile(valid, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(valid)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveSubtitle(valid)
	if err != nil {
		t.Fatalf("ResolveSubtitle(valid) error = %v", err)
	}
	if got != want {
		t.Errorf("ResolveSubtitle(valid) = %q, want %q", got, want)
	}

	if got, err := ResolveSubtitle("  "); err != nil || got != "" {
		t.Errorf("ResolveSubtitle(blank) = %q, %v; want empty, nil", got, err)
	}

	if _, err := ResolveSubtitle(dir); err == nil {
		t.Error("ResolveSubtitle(directory) succeeded, want error")
	}
	if _, err := ResolveSubtitle(filepath.Join(dir, "missing.srt")); err == nil {
		t.Error("ResolveSubtitle(missing) succeeded, want error")
	}

	bad := filepath.Join(dir, "poster.png")
	if err := os.WriteFile(bad, []byte("not a subtitle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveSubtitle(bad); err == nil {
		t.Error("ResolveSubtitle(unsupported extension) succeeded, want error")
	}
}

func TestPlaybackArgs(t *testing.T) {
	without := playbackArgs("Dune", "")
	if len(without) != 1 || without[0] != "--force-media-title=Dune" {
		t.Errorf("playbackArgs without subtitle = %v", without)
	}

	with := playbackArgs("Dune", `C:\subs\Dune.srt`)
	if len(with) != 2 || with[0] != "--force-media-title=Dune" || with[1] != `--sub-file=C:\subs\Dune.srt` {
		t.Errorf("playbackArgs with subtitle = %v", with)
	}
}

func writeFakeTool(t *testing.T, dir, name, unixBody, windowsBody string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, name+".cmd")
		body := strings.ReplaceAll(strings.ReplaceAll(windowsBody, "\r\n", "\n"), "\n", "\r\n")
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := filepath.Join(dir, name)
	body := "#!/bin/sh\n" + unixBody
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func prependPath(t *testing.T, dir string) {
	t.Helper()
	if old := os.Getenv("PATH"); old != "" {
		t.Setenv("PATH", dir+string(os.PathListSeparator)+old)
		return
	}
	t.Setenv("PATH", dir)
}

func TestLookPathTool(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")

	if _, err := LookPathTool("   "); err == nil {
		t.Fatal("LookPathTool(blank) succeeded, want error")
	}
	if _, err := LookPathTool("yt-dlp"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("LookPathTool(missing yt-dlp) err = %v, want clear missing error", err)
	}
	if _, err := LookPathTool("mpv"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("LookPathTool(missing mpv) err = %v, want clear missing error", err)
	}

	toolDir := t.TempDir()
	wantYTDLP := writeFakeTool(t, toolDir, "yt-dlp", "exit 0\n", "@echo off\r\nexit /b 0\r\n")
	wantMPV := writeFakeTool(t, toolDir, "mpv", "exit 0\n", "@echo off\r\nexit /b 0\r\n")
	prependPath(t, toolDir)

	gotYTDLP, err := LookPathTool("yt-dlp")
	if err != nil {
		t.Fatalf("LookPathTool(yt-dlp) err = %v", err)
	}
	if gotYTDLP != wantYTDLP {
		t.Errorf("LookPathTool(yt-dlp) = %q, want %q", gotYTDLP, wantYTDLP)
	}

	gotMPV, err := LookPathTool("mpv")
	if err != nil {
		t.Fatalf("LookPathTool(mpv) err = %v", err)
	}
	if gotMPV != wantMPV {
		t.Errorf("LookPathTool(mpv) = %q, want %q", gotMPV, wantMPV)
	}

	if runtime.GOOS == "windows" {
		pfDir := t.TempDir()
		mpvExe := filepath.Join(pfDir, "MPV Player", "mpv.exe")
		if err := os.MkdirAll(filepath.Dir(mpvExe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mpvExe, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", t.TempDir())
		t.Setenv("ProgramFiles", pfDir)
		gotPF, err := LookPathTool("mpv")
		if err != nil {
			t.Fatalf("LookPathTool(ProgramFiles mpv) err = %v", err)
		}
		if gotPF != mpvExe {
			t.Errorf("LookPathTool(ProgramFiles mpv) = %q, want %q", gotPF, mpvExe)
		}
	}
}

func TestCommandBuilders(t *testing.T) {
	ctx := context.Background()

	extCmd := extractCommand(ctx, "/fake/yt-dlp", "https://example.com/watch")
	wantExt := []string{"/fake/yt-dlp", "--no-update", "--no-warnings", "--no-playlist", "-g", "https://example.com/watch"}
	if !slices.Equal(extCmd.Args, wantExt) {
		t.Errorf("extractCommand.Args = %v, want %v", extCmd.Args, wantExt)
	}

	playCmd := playCommand(ctx, "/fake/mpv", "https://cdn.example/video.m3u8", "Dune (2021)", "/tmp/dune.srt")
	wantPlay := []string{"/fake/mpv", "--force-media-title=Dune (2021)", "--sub-file=/tmp/dune.srt", "https://cdn.example/video.m3u8"}
	if !slices.Equal(playCmd.Args, wantPlay) {
		t.Errorf("playCommand.Args = %v, want %v", playCmd.Args, wantPlay)
	}

	pageCmd := playPageCommand(ctx, "/fake/mpv", "https://example.com/watch", "Kamui stream", "/fake/yt-dlp", "/tmp/sub.vtt")
	wantPage := []string{
		"/fake/mpv",
		"--ytdl=yes",
		"--script-opts=ytdl_hook-ytdl_path=/fake/yt-dlp",
		"--force-media-title=Kamui stream",
		"--sub-file=/tmp/sub.vtt",
		"https://example.com/watch",
	}
	if !slices.Equal(pageCmd.Args, wantPage) {
		t.Errorf("playPageCommand.Args = %v, want %v", pageCmd.Args, wantPage)
	}
}

func TestExtractWithFakeBinary(t *testing.T) {
	t.Run("passes URL and trims leading and trailing lines of stdout", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "yt-dlp.args")
		writeFakeTool(t, dir, "yt-dlp",
			fmt.Sprintf("printf '%%s\\n' \"$@\" > '%s'\nprintf '\\n  https://cdn.example/first.m3u8  \\nhttps://cdn.example/second.m3u8\\n'\n", logPath),
			fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\n> \"%s\" echo(%%*\r\necho(\r\necho   https://cdn.example/first.m3u8   \r\necho https://cdn.example/second.m3u8\r\n", logPath),
		)
		prependPath(t, dir)

		pageURL := "https://example.com/watch?v=test123"
		got, err := Extract(context.Background(), pageURL, 0)
		if err != nil {
			t.Fatalf("Extract() err = %v", err)
		}
		if got != "https://cdn.example/first.m3u8" {
			t.Errorf("Extract() = %q, want %q", got, "https://cdn.example/first.m3u8")
		}

		argsData, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		args := string(argsData)
		for _, want := range []string{"--no-update", "--no-warnings", "--no-playlist", "-g", pageURL} {
			if !strings.Contains(args, want) {
				t.Errorf("yt-dlp args missing %q in %q", want, args)
			}
		}
	})

	t.Run("surfaces non-zero exit code and stderr", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeTool(t, dir, "yt-dlp",
			"echo 'ERROR: unsupported URL' >&2\nexit 42\n",
			"@echo off\r\n1>&2 echo ERROR: unsupported URL\r\nexit /b 42\r\n",
		)
		prependPath(t, dir)

		_, err := Extract(context.Background(), "https://example.com/bad", 2*time.Second)
		if err == nil {
			t.Fatal("Extract() succeeded, want error")
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 42 {
			t.Errorf("Extract() exitErr = %v (code=%v), want exit code 42", err, exitErr)
		}
		if !strings.Contains(err.Error(), "ERROR: unsupported URL") {
			t.Errorf("Extract() err = %q, want stderr text included", err.Error())
		}
	})

	t.Run("honours timeout on slow binary", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeTool(t, dir, "yt-dlp",
			"exec sleep 3\n",
			"@ping -n 4 127.0.0.1 >nul 2>&1\r\n",
		)
		prependPath(t, dir)

		start := time.Now()
		_, err := Extract(context.Background(), "https://example.com/slow", 80*time.Millisecond)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("Extract() succeeded on timed-out process, want error")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Extract() err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed >= 2*time.Second {
			t.Errorf("Extract() took %v after timeout, want < 2s", elapsed)
		}
	})

	t.Run("propagates context cancellation", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeTool(t, dir, "yt-dlp",
			"exec sleep 3\n",
			"@ping -n 4 127.0.0.1 >nul 2>&1\r\n",
		)
		prependPath(t, dir)

		// Pre-cancelled context does not even block on child cleanup.
		preCtx, preCancel := context.WithCancel(context.Background())
		preCancel()
		if _, err := Extract(preCtx, "https://example.com/precancel", 10*time.Second); !errors.Is(err, context.Canceled) {
			t.Errorf("Extract(pre-cancelled) err = %v, want context.Canceled", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(80*time.Millisecond, cancel)

		start := time.Now()
		_, err := Extract(ctx, "https://example.com/cancel", 10*time.Second)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("Extract() succeeded after cancel, want error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Extract() err = %v, want context.Canceled", err)
		}
		if elapsed >= 2*time.Second {
			t.Errorf("Extract() took %v after cancel, want < 2s", elapsed)
		}
	})

	t.Run("errors on empty URL or empty stdout or missing yt-dlp", func(t *testing.T) {
		if _, err := Extract(context.Background(), "   ", 2*time.Second); err == nil || !strings.Contains(err.Error(), "missing page URL") {
			t.Errorf("Extract(blank URL) err = %v, want missing page URL", err)
		}

		dir := t.TempDir()
		writeFakeTool(t, dir, "yt-dlp", "exit 0\n", "@echo off\r\nexit /b 0\r\n")
		prependPath(t, dir)

		if _, err := Extract(context.Background(), "https://example.com/empty", 2*time.Second); err == nil || !strings.Contains(err.Error(), "no stream URL") {
			t.Errorf("Extract(empty) err = %v, want no stream URL", err)
		}

		t.Setenv("PATH", t.TempDir())
		if _, err := Extract(context.Background(), "https://example.com/missing", 2*time.Second); err == nil || !strings.Contains(err.Error(), "yt-dlp not found") {
			t.Errorf("Extract(missing) err = %v, want yt-dlp not found", err)
		}
	})
}

func TestPlayAndPlayPageWithFakeBinary(t *testing.T) {
	t.Run("PlayPage passes URL and title and yt-dlp path and subtitle", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "mpv.args")
		writeFakeTool(t, dir, "mpv",
			fmt.Sprintf("printf '%%s\\n' \"$@\" > '%s'\n", logPath),
			fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\n> \"%s\" echo(%%*\r\n", logPath),
		)
		prependPath(t, dir)

		ytDLPPath := filepath.Join(dir, "custom yt-dlp")
		pageURL := "https://example.com/watch?v=abc"
		subPath := filepath.Join(dir, "my subs.srt")

		if err := PlayPage(context.Background(), pageURL, "Kamui Stream", ytDLPPath, subPath); err != nil {
			t.Fatalf("PlayPage() err = %v", err)
		}

		argsData, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		args := string(argsData)
		for _, want := range []string{
			"--ytdl=yes",
			"--script-opts=ytdl_hook-ytdl_path=" + ytDLPPath,
			"--force-media-title=Kamui Stream",
			"--sub-file=" + subPath,
			pageURL,
		} {
			if !strings.Contains(args, want) {
				t.Errorf("mpv args missing %q in %q", want, args)
			}
		}
	})

	t.Run("Play passes stream URL and title", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "play.args")
		writeFakeTool(t, dir, "mpv",
			fmt.Sprintf("printf '%%s\\n' \"$@\" > '%s'\n", logPath),
			fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\n> \"%s\" echo(%%*\r\n", logPath),
		)
		prependPath(t, dir)

		streamURL := "https://cdn.example/stream.m3u8"
		if err := Play(context.Background(), streamURL, "Dune (2021)", ""); err != nil {
			t.Fatalf("Play() err = %v", err)
		}
		argsData, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		args := string(argsData)
		if !strings.Contains(args, "--force-media-title=Dune (2021)") || !strings.Contains(args, streamURL) {
			t.Errorf("mpv args = %q, want title and stream URL", args)
		}
	})

	t.Run("Play and PlayPage validate URL and missing tools and non-zero exit", func(t *testing.T) {
		if err := Play(context.Background(), "  ", "Title", ""); err == nil || !strings.Contains(err.Error(), "missing stream URL") {
			t.Errorf("Play(blank URL) err = %v, want missing stream URL", err)
		}
		if err := PlayPage(context.Background(), "  ", "Title", "/fake/yt-dlp", ""); err == nil || !strings.Contains(err.Error(), "missing page URL") {
			t.Errorf("PlayPage(blank URL) err = %v, want missing page URL", err)
		}

		t.Setenv("PATH", t.TempDir())
		t.Setenv("ProgramFiles", "")
		t.Setenv("ProgramFiles(x86)", "")
		if err := PlayPage(context.Background(), "https://example.com/v", "Title", "/fake/yt-dlp", ""); err == nil || !strings.Contains(err.Error(), "mpv not found") {
			t.Errorf("PlayPage(missing mpv) err = %v, want mpv not found", err)
		}

		dir := t.TempDir()
		writeFakeTool(t, dir, "mpv", "exit 7\n", "@echo off\r\nexit /b 7\r\n")
		prependPath(t, dir)
		if err := PlayPage(context.Background(), "https://example.com/v", "Title", "   ", ""); err == nil || !strings.Contains(err.Error(), "yt-dlp not found") {
			t.Errorf("PlayPage(empty ytDLPPath) err = %v, want yt-dlp not found", err)
		}

		err := PlayPage(context.Background(), "https://example.com/v", "Title", "/fake/yt-dlp", "")
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
			t.Errorf("PlayPage(exit 7) err = %v, want exit code 7", err)
		}
	})

	t.Run("Play and PlayPage propagate context cancellation", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeTool(t, dir, "mpv",
			"exec sleep 3\n",
			"@ping -n 4 127.0.0.1 >nul 2>&1\r\n",
		)
		prependPath(t, dir)

		pageCtx, pageCancel := context.WithCancel(context.Background())
		time.AfterFunc(80*time.Millisecond, pageCancel)
		start := time.Now()
		err := PlayPage(pageCtx, "https://example.com/watch", "Title", "/fake/yt-dlp", "")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("PlayPage() err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed >= 2*time.Second {
			t.Errorf("PlayPage() took %v after cancel, want < 2s", elapsed)
		}

		playCtx, playCancel := context.WithCancel(context.Background())
		time.AfterFunc(80*time.Millisecond, playCancel)
		start = time.Now()
		err = Play(playCtx, "https://cdn.example/stream.m3u8", "Title", "")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Play() err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed >= 2*time.Second {
			t.Errorf("Play() took %v after cancel, want < 2s", elapsed)
		}
	})
}
