package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/library"
)

func TestMatchWatchlist(t *testing.T) {
	entries := []library.Entry{
		{Title: "Dune Part Two"},
		{Title: "Hello World"},
	}

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"exact", "Dune Part Two", []string{"Dune Part Two"}},
		{"case-insensitive", "dune", []string{"Dune Part Two"}},
		{"substring", "part two", []string{"Dune Part Two"}},
		{"ambiguous", "d", []string{"Dune Part Two", "Hello World"}},
		{"no match", "zzz", nil},
		{"empty query", "", []string{"Dune Part Two", "Hello World"}},
		{"spaces", "   dune", []string{"Dune Part Two"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchWatchlist(entries, tc.query)
			if len(got) != len(tc.want) {
				t.Fatalf("matchWatchlist(%q) returned %d matches, want %d", tc.query, len(got), len(tc.want))
			}
			for i := range got {
				if got[i].Title != tc.want[i] {
					t.Errorf("matchWatchlist(%q)[%d] = %q, want %q", tc.query, i, got[i].Title, tc.want[i])
				}
			}
		})
	}
}

// runLibraryList runs `kamui library <list>` the way cobra would, without
// leaking the --json flag into later tests.
func runLibraryList(t *testing.T, list string, asJSON bool) (stdout, stderr string) {
	t.Helper()
	command, _, err := libraryCmd.Find([]string{list})
	if err != nil {
		t.Fatal(err)
	}
	if asJSON {
		if err := command.Flags().Set("json", "true"); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = command.Flags().Set("json", "false") }()
	}
	stdout, stderr, err = captureOutput(t, func() error { return command.RunE(command, nil) })
	if err != nil {
		t.Fatal(err)
	}
	return stdout, stderr
}

func TestLibraryListOutput(t *testing.T) {
	configDir, _ := setConfigTestDirs(t)
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	stored := `{
		"watchlist": [
			{"title": "Dune: Part Two", "added": "2026-12-30T10:11:12.123456789Z"},
			{"title": "Tom & Jerry", "added": "2026-12-31T01:02:03+05:30"}
		],
		"history": [{"title": "Heat", "added": "2026-12-29T00:00:00Z"}]
	}`
	if err := os.WriteFile(filepath.Join(configDir, "library.json"), []byte(stored), 0600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		list  string
		plain string
		want  []map[string]any
	}{
		{"watchlist", "1. Dune: Part Two\n2. Tom & Jerry\n", []map[string]any{
			{"title": "Dune: Part Two", "added": "2026-12-30T10:11:12Z"},
			{"title": "Tom & Jerry", "added": "2026-12-30T19:32:03Z"},
		}},
		{"history", "1. Heat\n", []map[string]any{
			{"title": "Heat", "added": "2026-12-29T00:00:00Z"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.list, func(t *testing.T) {
			stdout, stderr := runLibraryList(t, tc.list, true)
			var got []map[string]any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("JSON = %v, want %v", got, tc.want)
			}
			if stderr != "" {
				t.Errorf("unexpected stderr: %q", stderr)
			}

			if stdout, _ := runLibraryList(t, tc.list, false); stdout != tc.plain {
				t.Errorf("plain output = %q, want %q", stdout, tc.plain)
			}
		})
	}
}

func TestLibraryListJSONEmpty(t *testing.T) {
	setConfigTestDirs(t)
	for _, list := range []string{"watchlist", "history"} {
		if stdout, _ := runLibraryList(t, list, true); stdout != "[]\n" {
			t.Errorf("%s: empty JSON = %q, want []", list, stdout)
		}
	}
}
