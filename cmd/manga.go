package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/manga"
	"github.com/sakshamcozykun/kamui/internal/picker"
)

var (
	mangaJSON         bool
	mangaProvider     string
	mangaLang         string
	mangaChapter      string
	mangaLinks        bool
	mangaTerminalMode bool
	mangaLimit        int
	mangaTimeout      time.Duration
)

var mangaCmd = &cobra.Command{
	Use:     "manga [flags] <title>",
	Aliases: []string{"mangas"},
	Short:   "Find manga and read it in your browser",
	Long: `kamui manga searches MangaDex, MangaPill and MangaKatana, lets you pick a
title and chapter, then opens a fast local reader in your browser. Left/Right
or h/l turn pages, Up/Down or n/p change chapter, Home/End jump to the first
or last page, m toggles fit page/fit width, and q stops the reader. This works
in any terminal on Windows, Linux, and macOS, and every chapter is available
from the reader's chapter menu. Page images are cached under Kamui's cache
folder so turning back is instant.

Use --terminal to draw pages inside the terminal instead. That works best in
Kitty, WezTerm, Ghostty, iTerm2, or a Sixel terminal; Windows Terminal and
other basic terminals fall back to coarse half-block characters.

When stdin or stdout is not a terminal (for example in a pipe or script),
results are printed as a table and Kamui exits without opening a reader.
Use --json to print the search results as JSON.

Use --links to search FMHY's manga and comic link sources instead.

Examples:
  kamui manga "berserk"
  kamui manga "one punch man" --provider mangapill
  kamui manga "vinland saga" --chapter 1
  kamui manga "berserk" --terminal
  kamui manga "berserk" --json
  kamui manga "berserk" --links`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMangaCommand(strings.Join(args, " "))
	},
}

func init() {
	rootCmd.AddCommand(mangaCmd)
	mangaCmd.Flags().StringVar(&mangaProvider, "provider", "all", "provider to use: all, mangadex, mangapill, katana")
	mangaCmd.Flags().StringVar(&mangaLang, "lang", "en", "chapter language for MangaDex")
	mangaCmd.Flags().StringVar(&mangaChapter, "chapter", "", "open this chapter number instead of asking (e.g. 1)")
	mangaCmd.Flags().BoolVar(&mangaJSON, "json", false, "print search results as JSON and exit")
	mangaCmd.Flags().BoolVar(&mangaLinks, "links", false, "search FMHY manga and comic link sources instead")
	mangaCmd.Flags().BoolVar(&mangaTerminalMode, "terminal", false, "draw pages inside the terminal instead of the browser reader")
	mangaCmd.Flags().IntVar(&mangaLimit, "limit", 15, "maximum search results to show")
	mangaCmd.Flags().DurationVar(&mangaTimeout, "timeout", 15*time.Second, "per-provider search timeout")

	// Catalogue-search flags remain available for --links. The shared names
	// (--refresh, --workers, --max, --debug) mirror the book command.
	mangaCmd.Flags().BoolVar(&readingRefresh, "refresh", false, "re-probe sites before searching (--links)")
	mangaCmd.Flags().IntVar(&readingWorkers, "workers", 16, "how many sites to search at once (--links)")
	mangaCmd.Flags().IntVar(&readingMax, "max", 80, "only use the first N wiki sources (--links; 0 = all)")
	mangaCmd.Flags().BoolVar(&readingDebug, "debug", false, "show provider timing and errors")
}

func runMangaCommand(query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return fmt.Errorf("usage: kamui manga [flags] <title>")
	}
	if mangaLinks {
		readingLimit = mangaLimit
		readingTimeout = mangaTimeout
		readingJSON = mangaJSON
		return runReadingSearch("manga", mangaSources, query)
	}

	providers, err := manga.SelectProviders(manga.DefaultProviders(), mangaProvider)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fmt.Fprintf(os.Stderr, "searching %s for %q...\n", providerLabels(providers), query)
	results, attempts := manga.Search(ctx, providers, query, manga.Options{
		Limit:   mangaLimit,
		Lang:    mangaLang,
		Timeout: mangaTimeout,
	})
	if readingDebug {
		for _, a := range attempts {
			fmt.Fprintf(os.Stderr, "  %-12s results=%-3d time=%-10s %s\n", a.Provider, a.Results, a.Duration.Round(time.Millisecond), a.Error)
		}
	}

	if mangaJSON {
		if results == nil {
			results = []manga.Manga{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if len(results) == 0 {
		var reasons []string
		for _, a := range attempts {
			if a.Error != "" {
				reasons = append(reasons, a.Provider+": "+a.Error)
			}
		}
		if len(reasons) > 0 {
			return fmt.Errorf("no manga found for %q (%s); try --provider or --links", query, strings.Join(reasons, "; "))
		}
		return fmt.Errorf("no manga found for %q; try another title, --provider or --links", query)
	}

	printMangaResults(results)

	ui := picker.New(os.Stdin, os.Stdout)
	if !ui.Interactive() {
		return nil
	}

	chosen := results[0]
	if len(results) > 1 {
		labels := make([]string, len(results))
		for i, m := range results {
			year := ""
			if m.Year > 0 {
				year = fmt.Sprintf(" (%d)", m.Year)
			}
			labels[i] = fmt.Sprintf("[%s] %s%s", m.SourceLabel, m.Title, year)
		}
		idx, err := ui.Pick(labels, "", "manga", 0)
		if err != nil {
			if errors.Is(err, picker.ErrCancelled) {
				fmt.Fprintln(os.Stderr, "cancelled")
				return nil
			}
			return err
		}
		chosen = results[idx]
	} else {
		fmt.Fprintf(os.Stderr, "using %s from %s\n", chosen.Title, chosen.SourceLabel)
	}

	var provider manga.Provider
	for _, p := range providers {
		if p.Name() == chosen.Source {
			provider = p
			break
		}
	}
	if provider == nil {
		return fmt.Errorf("provider %q is not available", chosen.Source)
	}

	fmt.Fprintf(os.Stderr, "loading chapters for %s from %s...\n", chosen.Title, chosen.SourceLabel)
	chapterCtx, cancel := context.WithTimeout(ctx, maxDuration(45*time.Second, mangaTimeout*2))
	chapters, err := provider.Chapters(chapterCtx, chosen.ID, mangaLang)
	cancel()
	if err != nil {
		return fmt.Errorf("load chapters from %s: %w", chosen.SourceLabel, err)
	}
	if len(chapters) == 0 {
		return fmt.Errorf("%s has no readable chapters for %q", chosen.SourceLabel, chosen.Title)
	}

	chapterIx := 0
	if mangaChapter != "" {
		chapterIx, err = findChapter(chapters, mangaChapter)
		if err != nil {
			return fmt.Errorf("%w (available chapters: %d, use a number such as 1)", err, len(chapters))
		}
	} else if len(chapters) > 1 {
		labels := make([]string, len(chapters))
		for i, c := range chapters {
			labels[i] = c.Label()
		}
		header := fmt.Sprintf("%s: %d chapters, choose one", chosen.Title, len(chapters))
		idx, err := ui.Pick(labels, header, "chapter", 0)
		if err != nil {
			if errors.Is(err, picker.ErrCancelled) {
				fmt.Fprintln(os.Stderr, "cancelled")
				return nil
			}
			return err
		}
		chapterIx = idx
	}

	store := newPageCache(mangaCacheDir())
	if !mangaTerminalMode {
		return runMangaBrowser(ctx, provider, chosen.Title, chapters, chapterIx, store)
	}
	session := newMangaSession(ui, os.Stdout, provider, chosen.Title, chapters, store)
	if err := session.setChapter(ctx, chapterIx); err != nil {
		return fmt.Errorf("load %s: %w", chapters[chapterIx].Label(), err)
	}
	return session.Run(ctx)
}

func printMangaResults(results []manga.Manga) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "#\tSOURCE\tTITLE\tYEAR\tSTATUS")
	for i, m := range results {
		year := ""
		if m.Year > 0 {
			year = strconv.Itoa(m.Year)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", i+1, m.SourceLabel, clipText(m.Title, 64), year, m.Status)
	}
	_ = w.Flush()
}

func providerLabels(providers []manga.Provider) string {
	labels := make([]string, len(providers))
	for i, p := range providers {
		labels[i] = p.Label()
	}
	return strings.Join(labels, ", ")
}

// findChapter locates a chapter by number, or by "first"/"last".
func findChapter(chapters []manga.Chapter, spec string) (int, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" {
		return 0, fmt.Errorf("empty chapter")
	}
	if len(chapters) == 0 {
		return 0, fmt.Errorf("no chapters available")
	}
	switch spec {
	case "first":
		return 0, nil
	case "last":
		return len(chapters) - 1, nil
	}
	number, err := strconv.ParseFloat(spec, 64)
	if err == nil {
		for i, c := range chapters {
			if c.Number == number {
				return i, nil
			}
		}
	}
	// Non-numeric specs (and numbers a provider left empty, such as specials)
	// fall back to a title match.
	for i, c := range chapters {
		if strings.Contains(strings.ToLower(c.Title), spec) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("chapter %q not found", spec)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
