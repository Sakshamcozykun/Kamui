package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sakshamcozykun/kamui/internal/extras"
	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

const probeTTL = 12 * time.Hour

// nonMediaHosts are domains the wiki lists for discussion, metadata or tools
// rather than streaming. Probing and searching them wastes workers and can
// produce links that are not playable.
var nonMediaHosts = []string{
	"github.com",
	"githubusercontent.com",
	"wikipedia.org",
	"reddit.com",
	"imdb.com",
	"google.com",
	"fmhy.net",
}

// isNonMediaHost reports whether host is, or belongs to, one of the metadata
// hosts above.
func isNonMediaHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, bad := range nonMediaHosts {
		if host == bad || strings.HasSuffix(host, "."+bad) {
			return true
		}
	}
	return false
}

// searchableSources removes wiki entries that cannot be searched as streaming
// sites. It runs before probing so --max and worker limits are spent on real
// sources.
func searchableSources(sources []fmhy.Source) []fmhy.Source {
	out := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		if isNonMediaHost(s.Host()) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// cacheDir returns ~/.cache/kamui on Linux, or "" if the OS will not say,
// which disables caching.
func cacheDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "kamui")
}

// filter keeps the sources the user asked for. Kept as its own function so it
// can be tested and reused by the probe and search commands.
func filter(sources []fmhy.Source, section string, starredOnly bool) []fmhy.Source {
	section = strings.ToLower(section)

	out := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		if starredOnly && !s.Starred {
			continue
		}
		if section != "" && !strings.Contains(strings.ToLower(strings.Join(s.Path, " ")), section) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// animeSources keeps only the wiki's anime streaming sections. Other anime
// sections (downloads, torrents, tracking databases) are not playable sites,
// so they are skipped.
func animeSources(sources []fmhy.Source) []fmhy.Source {
	return sourcesMatching(sources, func(path string) bool {
		return strings.Contains(path, "anime streaming")
	})
}

// mangaSources keeps manga and comic reading sites, skipping readers, tools,
// trackers and recommendation lists because those do not host titles.
func mangaSources(sources []fmhy.Source) []fmhy.Source {
	return sourcesMatching(sources, func(path string) bool {
		if !strings.Contains(path, "manga") && !strings.Contains(path, "comics") {
			return false
		}
		for _, skip := range []string{"reader", "tool", "tracking", "recommendation", "database"} {
			if strings.Contains(path, skip) {
				return false
			}
		}
		return true
	})
}

// novelSources keeps light novel and web novel reading sites.
func novelSources(sources []fmhy.Source) []fmhy.Source {
	return sourcesMatching(sources, func(path string) bool {
		return strings.Contains(path, "light novels") || strings.Contains(path, "web novels")
	})
}

// bookSources keeps general ebook sites and public-domain/PDF libraries,
// skipping readers, tools and Kindle utilities.
func bookSources(sources []fmhy.Source) []fmhy.Source {
	return sourcesMatching(sources, func(path string) bool {
		if strings.Contains(path, "audiobook") || strings.Contains(path, "fanfiction") {
			return false
		}
		for _, skip := range []string{"reader", "tool", "kindle", "tracking", "recommendation"} {
			if strings.Contains(path, skip) {
				return false
			}
		}
		return strings.Contains(path, "ebook") ||
			strings.Contains(path, "public domain") ||
			strings.Contains(path, "pdf search") ||
			strings.Contains(path, "calibre")
	})
}

// pdfCatalogueParts are the hosts that serve full-text PDF/ebook files. It is
// intentionally narrower than bookSources: a metadata catalogue only tells you
// where to buy a book, which is not what a PDF search is asking for.
var pdfCatalogueParts = []string{
	"libgen", "annas-archive", "z-lib", "z-library", "wwi-p",
	"pdfroom", "ebookpdf", "kupdf", "epdf", "pdfcookie", "pdfdrive", "pdf-giant",
	"oceanofpdf", "idoc.tips", "welib", "flibusta", "bdebooks",
	"ebooks1001", "freebannedbooks", "ebookoz", "open-slum", "justfreebooks",
}

// pdfSources keeps the full-text book catalogues, including the PDF Search
// section of the wiki. Open Library and similar metadata sites are excluded;
// their entries often only offer a "buy" link.
func pdfSources(sources []fmhy.Source) []fmhy.Source {
	out := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		host := s.Host()
		path := strings.ToLower(strings.Join(s.Path, " "))
		if !strings.Contains(path, "pdf search") && !hostContainsAny(host, pdfCatalogueParts) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func hostContainsAny(host string, parts []string) bool {
	if host == "" {
		return false
	}
	for _, part := range parts {
		if strings.Contains(host, part) {
			return true
		}
	}
	return false
}

func sourcesMatching(sources []fmhy.Source, match func(path string) bool) []fmhy.Source {
	out := make([]fmhy.Source, 0, len(sources))
	for _, s := range sources {
		if match(strings.ToLower(strings.Join(s.Path, " "))) {
			out = append(out, s)
		}
	}
	return out
}

// loadSources fetches (or reads from cache) the video wiki and returns its
// deduplicated, searchable sources, including sites curated from other
// community lists.
func loadSources() ([]fmhy.Source, error) {
	sources, err := loadDoc(fmhy.DocVideo)
	if err != nil {
		return nil, err
	}
	return searchableSources(sources), nil
}

// loadReadingSources fetches the books/comics wiki.
func loadReadingSources() ([]fmhy.Source, error) {
	return loadDoc(fmhy.DocReading)
}

func loadDoc(doc string) ([]fmhy.Source, error) {
	client := fmhy.NewClient(cacheDir())
	body, err := client.Fetch(context.Background(), doc)
	if err != nil {
		return nil, err
	}
	sources := fmhy.Dedupe(fmhy.Parse(string(body)))
	return appendOtherLists(sources), nil
}

// appendOtherLists adds sources that are not in FMHY, skipping any site that
// the wiki already has (hostnames are compared the same way as fmhy.Dedupe).
func appendOtherLists(sources []fmhy.Source) []fmhy.Source {
	seen := make(map[string]bool, len(sources))
	for _, s := range sources {
		seen[s.Host()] = true
	}

	out := make([]fmhy.Source, 0, len(sources)+96)
	out = append(out, sources...)
	for _, s := range extras.Sources() {
		host := s.Host()
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		out = append(out, s)
	}
	return out
}

// limitSources applies --max to wiki sources only. Sources from other lists
// are a small curated addition and are always kept, so a low --max does not
// silently hide them in the category commands.
func limitSources(sources []fmhy.Source, max int) []fmhy.Source {
	if max <= 0 {
		return sources
	}
	out := make([]fmhy.Source, 0, len(sources))
	taken := 0
	for _, s := range sources {
		if extras.IsExtra(s) || taken < max {
			if !extras.IsExtra(s) {
				taken++
			}
			out = append(out, s)
		}
	}
	return out
}
