package cmd

import (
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
