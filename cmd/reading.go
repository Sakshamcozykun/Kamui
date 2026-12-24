package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/search"
)

var (
	readingRefresh bool
	readingWorkers int
	readingTimeout time.Duration
	readingLimit   int
	readingMax     int
	readingDebug   bool
	readingJSON    bool
)

var bookCmd = &cobra.Command{
	Use:     "book [flags] <title>",
	Aliases: []string{"books"},
	Short:   "Search ebooks, PDFs and novels",
	Long: `kamui book searches ebook libraries, public-domain and PDF book catalogues,
and light/web novel sources together in one search.

It uses the wiki's Ebooks, PDF Search and Light Novels sections (plus curated
extras), skips readers, tools and tracking databases, and filters out metadata
catalogues that only offer a "buy" link.

Examples:
  kamui book "dune"
  kamui book "the hobbit" --limit 10
  kamui book "overlord"
  kamui book "1984" --refresh`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runReadingSearch("book", bookSources, strings.Join(args, " "))
	},
}

func init() {
	rootCmd.AddCommand(bookCmd)
	bookCmd.Flags().BoolVar(&readingRefresh, "refresh", false, "re-probe sites before searching")
	bookCmd.Flags().IntVar(&readingWorkers, "workers", 16, "how many sites to search at once")
	bookCmd.Flags().DurationVar(&readingTimeout, "timeout", 8*time.Second, "per-request timeout")
	bookCmd.Flags().IntVar(&readingLimit, "limit", 25, "maximum results to show")
	bookCmd.Flags().IntVar(&readingMax, "max", 80, "only use the first N wiki sources (other lists are always included; 0 = all)")
	bookCmd.Flags().BoolVar(&readingDebug, "debug", false, "show what each site did")
	bookCmd.Flags().BoolVar(&readingJSON, "json", false, "print raw JSON instead of a table")
}

// runReadingSearch is shared by the book command and manga --links.
func runReadingSearch(label string, selectSources func([]fmhy.Source) []fmhy.Source, query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return fmt.Errorf("usage: kamui %s [flags] <title>", label)
	}

	fmt.Fprintf(os.Stderr, "loading %s sources for %q...\n", label, query)
	all, err := loadReadingSources()
	if err != nil {
		return err
	}
	sources := selectSources(all)
	if len(sources) == 0 {
		return fmt.Errorf("no %s sources found in the catalogue", label)
	}
	sources = limitSources(sources, readingMax)

	fmt.Fprintf(os.Stderr, "checking %d %s sources for availability...\n", len(sources), label)
	alive, err := aliveSources(sources, readingRefresh)
	if err != nil {
		return err
	}
	if len(alive) == 0 {
		return fmt.Errorf("no reachable %s sources; try 'kamui %s %q --refresh'", label, label, query)
	}

	cfg := search.DefaultConfig()
	cfg.Workers = readingWorkers
	cfg.Timeout = readingTimeout
	cfg.Limit = readingLimit
	if label == "book" {
		// Ebook and PDF catalogues use more varied search URLs than the
		// streaming sites the generic engine was built for, and titles are
		// often censored ("F*ck") or suffixed with format metadata.
		cfg.Paths = bookSearchPaths
		cfg.UserAgent = browserUserAgent
		cfg.Loose = true
	}
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d %s sites checked\n", done, total, label)
		}
	}

	fmt.Fprintf(os.Stderr, "searching %d live %s sites for %q...\n", len(alive), label, query)
	searchCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	results, attempts := search.Run(searchCtx, alive, query, cfg)

	if readingDebug {
		for _, a := range attempts {
			fmt.Fprintf(os.Stderr, "  %-28s code=%-4s anchors=%-4s matched=%-3s via=%-10s %s\n",
				a.Host, itoa(a.Code), itoa(a.Anchors), itoa(a.Matched), a.Via, a.Err)
		}
	}

	results = filterReadingResults(results)

	if readingJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if len(results) == 0 {
		return fmt.Errorf("no %s results for %q; try the full title or '--refresh'", label, query)
	}

	printSearch(results)
	return nil
}

var bookSearchPaths = []string{
	"/search?q=%[1]s",       // Anna's Archive, PDF Drive
	"/search?query=%[1]s",   // PDF Room
	"/?s=%[1]s",             // WordPress ebook sites
	"/search?s=%[1]s",       // ePDF
	"/search?keyword=%[1]s", // KuPDF
	"/index.php?req=%[1]s",  // Library Genesis
	"/search/%[2]s",
}

const browserUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

// nonContentHosts are platforms that host discussions, code or social posts,
// not readable books, manga or novels.
var nonContentHosts = []string{
	"github.com", "gitlab.com", "reddit.com", "wikipedia.org",
	"discord.com", "discord.gg", "t.me", "telegram.me",
	"youtube.com", "youtu.be", "x.com", "twitter.com",
	"facebook.com", "instagram.com",
}

// metadataHosts are catalogues that list a book but do not serve the file.
// Their pages routinely say "buy now" or "not available", so they are not
// useful as a result for a book/PDF search.
var metadataHosts = []string{
	"openlibrary.org", "worldcat.org", "goodreads.com", "bookshop.org",
	"amazon.", "barnesandnoble.com", "isbnsearch.org", "isfdb.org",
}

func filterReadingResults(results []search.Result) []search.Result {
	out := results[:0]
	for _, r := range results {
		u, err := url.Parse(r.URL)
		if err != nil {
			continue
		}
		host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		skip := false
		for _, bad := range append(nonContentHosts, metadataHosts...) {
			if host == bad || strings.HasSuffix(host, "."+bad) ||
				(strings.Contains(bad, ".") && strings.HasPrefix(host, bad)) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, r)
		}
	}
	return out
}
