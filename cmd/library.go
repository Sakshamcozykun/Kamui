package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sakshamcozykun/kamui/internal/library"
	"github.com/spf13/cobra"
)

var libraryCmd = &cobra.Command{Use: "library", Short: "Manage your watchlist and search history"}

var libraryPlaySubtitle string

// libraryEntryJSON is one entry of the watchlist and history --json arrays.
type libraryEntryJSON struct {
	Title string `json:"title"`
	Added string `json:"added"`
}

func printLibraryJSON(entries []library.Entry) error {
	// Start from a non-nil slice so an empty list prints [] rather than null.
	out := make([]libraryEntryJSON, 0, len(entries))
	for _, e := range entries {
		out = append(out, libraryEntryJSON{Title: e.Title, Added: e.Added.UTC().Format(time.RFC3339)})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func matchWatchlist(entries []library.Entry, query string) []library.Entry {
	var matches []library.Entry
	query = strings.TrimSpace(query)
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Title), strings.ToLower(query)) {
			matches = append(matches, e)
		}
	}
	return matches
}

func init() {
	rootCmd.AddCommand(libraryCmd)
	for _, name := range []string{"watchlist", "history"} {
		listName := name
		var asJSON bool
		listCmd := &cobra.Command{Use: listName, Short: "Show " + listName, RunE: func(cmd *cobra.Command, args []string) error {
			s, err := library.New()
			if err != nil {
				return err
			}
			entries, err := s.List(listName)
			if err != nil {
				return err
			}
			if asJSON {
				return printLibraryJSON(entries)
			}
			for i, e := range entries {
				fmt.Printf("%d. %s\n", i+1, e.Title)
			}
			return nil
		}}
		listCmd.Flags().BoolVar(&asJSON, "json", false, "print raw JSON instead of a list")
		libraryCmd.AddCommand(listCmd)
	}

	add := &cobra.Command{Use: "add <title>", Args: cobra.MinimumNArgs(1), Short: "Add a title to your watchlist", RunE: func(cmd *cobra.Command, args []string) error {
		s, e := library.New()
		if e != nil {
			return e
		}
		return s.Add("watchlist", strings.Join(args, " "))
	}}

	remove := &cobra.Command{Use: "remove <title>", Args: cobra.MinimumNArgs(1), Short: "Remove a title from your watchlist", RunE: func(cmd *cobra.Command, args []string) error {
		s, e := library.New()
		if e != nil {
			return e
		}
		return s.Remove("watchlist", strings.Join(args, " "))
	}}

	play := &cobra.Command{Use: "play [title]", Short: "Play a title from your watchlist", RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		s, e := library.New()
		if e != nil {
			return e
		}
		entries, err := s.List("watchlist")
		if err != nil {
			return err
		}

		if query == "" {
			if len(entries) == 0 {
				return fmt.Errorf("watchlist is empty")
			}
			for i, e := range entries {
				fmt.Printf("%d. %s\n", i+1, e.Title)
			}
			fmt.Fprint(os.Stderr, "\nEnter the number of your choice: ")
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil {
				return fmt.Errorf("read choice: %w", err)
			}
			choice, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil || choice < 1 || choice > len(entries) {
				fmt.Fprintln(os.Stderr, "Invalid choice, showing first result.")
				return playQuery(entries[0].Title, libraryPlaySubtitle)
			}
			return playQuery(entries[choice-1].Title, libraryPlaySubtitle)
		}

		matches := matchWatchlist(entries, query)

		if len(matches) == 0 {
			return fmt.Errorf("%q: no such title in watchlist", query)
		} else if len(matches) == 1 {
			return playQuery(matches[0].Title, libraryPlaySubtitle)
		} else {
			fmt.Printf("%q matches multiple watchlist entries:\n", query)
			for i, m := range matches {
				fmt.Printf("%d. %s\n", i+1, m.Title)
			}
			return fmt.Errorf("%q is ambiguous; be more specific", query)
		}
	}}
	play.Flags().StringVar(&libraryPlaySubtitle, "subtitle", "", "local subtitle file to load in mpv")
	libraryCmd.AddCommand(add, remove, play)
}
