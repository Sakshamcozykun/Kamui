package cmd

import (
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
		fmt.Fprintln(out, "Library: unavailable")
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
		fmt.Fprintln(out, "Catalogue cache: unavailable")
		fmt.Fprintln(out, "Probe cache: unavailable")
		return
	}
	fmt.Fprintf(out, "Cache directory: %s\n", dir)
	info, err := os.Stat(filepath.Join(dir, "fmhy", fmhy.DocVideo))
	switch {
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "Catalogue cache: missing")
	case err != nil || !info.Mode().IsRegular():
		fmt.Fprintln(out, "Catalogue cache: unavailable")
	default:
		age := max(0, now.Sub(info.ModTime())).Truncate(time.Minute)
		fmt.Fprintf(out, "Catalogue cache: %s old\n", age)
	}

	snapshot, err := probe.ReadSnapshot(filepath.Join(dir, "probe.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "Probe cache: missing")
	case err != nil || snapshot.Taken.IsZero():
		fmt.Fprintln(out, "Probe cache: unavailable")
	default:
		status := "fresh"
		if now.Sub(snapshot.Taken) > probeTTL {
			status = "stale"
		}
		fmt.Fprintf(out, "Probe cache: %d entries (%s)\n", len(snapshot.Results), status)
	}
}

func init() { rootCmd.AddCommand(configCmd) }
