package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

var (
	sourcesSection string
	sourcesStarred bool
	sourcesMax     int
	sourcesJSON    bool
)

// sourceJSON is one entry of the `kamui sources --json` array.
type sourceJSON struct {
	Section string `json:"section"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Starred bool   `json:"starred"`
}

var sourcesCmd = &cobra.Command{
	Use:   "sources",
	Short: "List available sources",
	RunE:  runSources,
}

func init() {
	rootCmd.AddCommand(sourcesCmd)
	sourcesCmd.Flags().StringVar(&sourcesSection, "section", "", "only show sections containing this text (case-insensitive)")
	sourcesCmd.Flags().BoolVar(&sourcesStarred, "starred", false, "show highlighted sources only")
	sourcesCmd.Flags().IntVar(&sourcesMax, "max", 0, "stop after N sources (0 = all)")
	sourcesCmd.Flags().BoolVar(&sourcesJSON, "json", false, "print raw JSON instead of a table")
}

func runSources(cmd *cobra.Command, args []string) error {
	all, err := loadVideoSources()
	if err != nil {
		return err
	}

	sources := filter(all, sourcesSection, sourcesStarred)
	if len(sources) == 0 {
		return fmt.Errorf("no sources matched")
	}
	if sourcesMax > 0 && len(sources) > sourcesMax {
		sources = sources[:sourcesMax]
	}

	if sourcesJSON {
		if err := printSourcesJSON(sources); err != nil {
			return err
		}
	} else {
		printSources(sources)
	}
	fmt.Fprintf(os.Stderr, "\n%d sources\n", len(sources))
	return nil
}

// printSourcesJSON keeps the table's order. Sections use the catalogue's own
// casing; upper case is only how the table styles its headings.
func printSourcesJSON(sources []fmhy.Source) error {
	out := make([]sourceJSON, 0, len(sources))
	for _, s := range sources {
		out = append(out, sourceJSON{
			Section: strings.Join(s.Path, " / "),
			Name:    s.Name,
			URL:     s.URL,
			Starred: s.Starred,
		})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func printSources(sources []fmhy.Source) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)

	last := ""
	for _, s := range sources {
		group := strings.Join(s.Path, " / ")
		if group != last {
			if last != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "%s\n", strings.ToUpper(group))
			last = group
		}

		star := " "
		if s.Starred {
			star = "★"
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\n", star, s.Name, s.URL)
	}

	_ = w.Flush()
}
