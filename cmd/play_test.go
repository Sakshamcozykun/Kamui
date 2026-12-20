package cmd

import (
	"fmt"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/imdb"
	"github.com/sakshamcozykun/kamui/internal/search"
)

func TestFilterByMovie(t *testing.T) {
	results := func(titles ...string) []search.Result {
		out := make([]search.Result, 0, len(titles))
		for i, title := range titles {
			out = append(out, search.Result{
				Site:  "Test",
				Title: title,
				URL:   fmt.Sprintf("https://movies.example/title/%d", i),
			})
		}
		return out
	}
	titles := func(rs []search.Result) []string {
		out := make([]string, 0, len(rs))
		for _, r := range rs {
			out = append(out, r.Title)
		}
		return out
	}
	equal := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	tests := []struct {
		name         string
		movie        imdb.Movie
		input        []string
		want         []string
		wantTolerant bool
	}{
		{
			name:  "original excludes sequels",
			movie: imdb.Movie{Title: "Dune", Year: 2021},
			input: []string{
				"Dune (2021)",
				"Dune 7.8 • 2021 • Movie",
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024)",
				"Dune (1984)",
				"Dune: Part Two",
			},
			want: []string{"Dune (2021)", "Dune 7.8 • 2021 • Movie"},
		},
		{
			name:  "sequel accepts normalized variants",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024) - watch online",
				"Dune: Part Two 2024 1080p",
				"Dune (2021)",
				"Dune: Part Three (2026)",
			},
			want: []string{
				"Dune: Part Two (2024)",
				"Dune Part 2 (2024)",
				"Dune 2 (2024) - watch online",
				"Dune: Part Two 2024 1080p",
			},
		},
		{
			name:  "articles do not block a match",
			movie: imdb.Movie{Title: "The Batman", Year: 2022},
			input: []string{"Batman (2022)", "The Batman (2022)", "Batman (1989)"},
			want:  []string{"Batman (2022)", "The Batman (2022)"},
		},
		{
			name:  "diacritics do not block a match",
			movie: imdb.Movie{Title: "Amélie", Year: 2001},
			input: []string{"Amelie (2001)", "Amélie (2001)", "Amelie (2002)"},
			want:  []string{"Amelie (2001)", "Amélie (2001)"},
		},
		{
			name:  "ampersand matches and",
			movie: imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input: []string{"Fast and Furious (2009)", "Fast & Furious (2009)", "Fast Five (2011)"},
			want:  []string{"Fast and Furious (2009)", "Fast & Furious (2009)"},
		},
		{
			name:  "strict pass wins when it has results",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{"Dune: Part Two (2024)", "Dune: Part Two (2023)"},
			want:  []string{"Dune: Part Two (2024)"},
		},
		{
			name:         "tolerant pass accepts year-1 with strong title",
			movie:        imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input:        []string{"Dune: Part Two (2023)"},
			want:         []string{"Dune: Part Two (2023)"},
			wantTolerant: true,
		},
		{
			name:         "tolerant pass accepts year+1 with strong title",
			movie:        imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input:        []string{"Dune Part 2 (2025)"},
			want:         []string{"Dune Part 2 (2025)"},
			wantTolerant: true,
		},
		{
			name:  "year off by more than one is rejected",
			movie: imdb.Movie{Title: "Dune: Part Two", Year: 2024},
			input: []string{"Dune: Part Two (2021)"},
		},
		{
			name:  "year tolerance needs a strong title match",
			movie: imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input: []string{"Fast Furious (2008)"},
		},
		{
			name:         "tolerant pass accepts loose title with exact year",
			movie:        imdb.Movie{Title: "Fast & Furious", Year: 2009},
			input:        []string{"Fast Furious (2009)"},
			want:         []string{"Fast Furious (2009)"},
			wantTolerant: true,
		},
		{
			name:  "rating fractions are not sequel numbers",
			movie: imdb.Movie{Title: "Dune", Year: 2021},
			input: []string{
				"Dune 7.8 (2021)",
				"Dune 8.5 (2021)",
				"Dune 2 (2024)",
			},
			want: []string{"Dune 7.8 (2021)", "Dune 8.5 (2021)"},
		},
		{
			name:  "sequel numbers must match even in tolerant pass",
			movie: imdb.Movie{Title: "Toy Story 4", Year: 2019},
			input: []string{
				"Toy Story 4 (2019)",
				"Toy Story 4 (2019) 4/5",
				"Toy Story 3 (2019)",
				"Toy Story 3 — 4/5",
				"Toy Story 3 — 4/5 (2019)",
			},
			want: []string{"Toy Story 4 (2019)", "Toy Story 4 (2019) 4/5"},
		},
		{
			name:  "article-only title keeps its year",
			movie: imdb.Movie{Title: "A", Year: 1998},
			input: []string{"A (1998)", "A (2000)"},
			want:  []string{"A (1998)"},
		},
		{
			name:  "year-like title number is not the release year",
			movie: imdb.Movie{Title: "1917", Year: 2019},
			input: []string{"1917 (2019)", "1917 (2018)"},
			want:  []string{"1917 (2019)"},
		},
		{
			name:  "release year comes after a title number",
			movie: imdb.Movie{Title: "Blade Runner 2049", Year: 2017},
			input: []string{"Blade Runner 2049 (2017)", "Blade Runner 2049 (2049)"},
			want:  []string{"Blade Runner 2049 (2017)"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, tolerant := filterByMovie(results(tc.input...), tc.movie)
			if !equal(titles(got), tc.want) {
				t.Fatalf("filterByMovie() = %v, want %v", titles(got), tc.want)
			}
			if tolerant != tc.wantTolerant {
				t.Fatalf("tolerant = %v, want %v", tolerant, tc.wantTolerant)
			}
		})
	}
}

func TestFilterByMovieSkipsNonMediaHosts(t *testing.T) {
	input := []search.Result{
		{Site: "GitHub", Title: "Dune (2021)", URL: "https://github.com/example/dune"},
		{Site: "Movies", Title: "Dune (2021)", URL: "https://movies.example/dune"},
	}
	got, tolerant := filterByMovie(input, imdb.Movie{Title: "Dune", Year: 2021})
	if len(got) != 1 || got[0].Site != "Movies" {
		t.Fatalf("filterByMovie() = %+v", got)
	}
	if tolerant {
		t.Fatal("tolerant = true, want false")
	}
}
