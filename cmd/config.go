package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/library"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/probe"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Show Kamui configuration status",
	RunE:  runConfig,
}

func runConfig(cmd *cobra.Command, _ []string) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	path := filepath.Join(dir, "kamui", "config.json")
	_, err = os.Stat(path)
	fmt.Fprintf(out, "Config file: %s\nOMDb key: ", path)
	if err == nil || os.Getenv("OMDB_API_KEY") != "" {
		fmt.Fprintln(out, "configured")
	} else {
		fmt.Fprintln(out, "not configured; run 'kamui poster'")
	}

	printCacheStatus(out, cacheDir(), time.Now())
	watchlist, history, err := library.Counts()
	if err != nil {
		fmt.Fprintf(out, "Library: unavailable (%s)\n", diagnosticError(err))
	} else {
		fmt.Fprintf(out, "Library: %d watchlist, %d history\n", watchlist, history)
	}

	tools := []string{"mpv", "yt-dlp", "ffmpeg"}
	fmt.Fprint(out, "Tools: ")
	for i, name := range tools {
		if i > 0 {
			fmt.Fprint(out, ", ")
		}
		status := "missing"
		if _, err := player.LookPathTool(name); err == nil {
			status = "found"
		}
		fmt.Fprintf(out, "%s %s", name, status)
	}
	fmt.Fprintln(out)
	return nil
}

func printCacheStatus(out io.Writer, dir string, now time.Time) {
	if dir == "" {
		fmt.Fprintln(out, "Cache directory: unavailable")
		fmt.Fprintln(out, "Video catalogue cache: unavailable")
		fmt.Fprintln(out, "Probe cache: unavailable")
		return
	}
	fmt.Fprintf(out, "Cache directory: %s\n", dir)
	info, err := os.Stat(filepath.Join(dir, "fmhy", fmhy.DocVideo))
	switch {
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "Video catalogue cache: missing")
	case err != nil:
		fmt.Fprintf(out, "Video catalogue cache: unavailable (%s)\n", diagnosticError(err))
	case !info.Mode().IsRegular():
		fmt.Fprintln(out, "Video catalogue cache: unavailable (not a regular file)")
	default:
		// The body mtime is not a freshness guarantee: HTTP 304 reuses it.
		fmt.Fprintf(out, "Video catalogue cache: cached %s ago\n", cacheAge(now.Sub(info.ModTime())))
	}

	snapshot, err := probe.ReadSnapshot(filepath.Join(dir, "probe.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "Probe cache: missing")
	case err != nil:
		fmt.Fprintf(out, "Probe cache: unavailable (%s)\n", diagnosticError(err))
	case snapshot.Taken.IsZero():
		fmt.Fprintln(out, "Probe cache: unavailable (missing timestamp)")
	default:
		status := "fresh"
		if now.Sub(snapshot.Taken) > probeTTL {
			status = "stale"
		}
		fmt.Fprintf(out, "Probe cache: %d entries (%s)\n", len(snapshot.Results), status)
	}
}

func cacheAge(age time.Duration) string {
	if age < time.Minute {
		return "<1m"
	}
	minutes := int64(age / time.Minute)
	hours, rest := minutes/60, minutes%60
	switch {
	case hours == 0:
		return fmt.Sprintf("%dm", rest)
	case rest == 0:
		return fmt.Sprintf("%dh", hours)
	default:
		return fmt.Sprintf("%dh%dm", hours, rest)
	}
}

func diagnosticError(err error) string {
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.As(err, &syntax), errors.As(err, &mismatch):
		return "invalid data"
	default:
		return "read failed"
	}
}

func init() { rootCmd.AddCommand(configCmd) }
