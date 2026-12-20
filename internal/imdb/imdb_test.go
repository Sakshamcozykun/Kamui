package imdb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchParsesResults(t *testing.T) {
	sample := map[string]any{
		"d": []map[string]any{
			{"id": "tt1979376", "l": "Toy Story 4", "y": 2019, "q": "feature",
				"i": map[string]string{"imageUrl": "https://cdn.sakshamcozykun.dev/poster.jpg"}},
			{"id": "nm0000158", "l": "Tom Hanks", "q": "name"}, // should be filtered out
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(sample)
	}))
	defer server.Close()

	endpoint = server.URL
	defer func() { endpoint = "https://v2.sg.media-imdb.com/suggestion" }()

	client := NewClient()
	movies, err := client.Search(context.Background(), "toy story 4")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 {
		t.Fatalf("got %d movies, want 1: %+v", len(movies), movies)
	}
	m := movies[0]
	if m.ID != "tt1979376" || m.Title != "Toy Story 4" || m.Year != 2019 {
		t.Errorf("got %+v", m)
	}
	if m.Poster == "" {
		t.Error("poster not parsed")
	}
}

func TestSearchKeepsSuggestionOrderForInexactTitles(t *testing.T) {
	// IMDB ranks the correct film first even when the query has a typo.
	// Re-sorting the rest by year used to put the 2026 TV movie above it.
	sample := map[string]any{
		"d": []map[string]any{
			{"id": "tt4857886", "l": "Do Lafzon Ki Kahani", "y": 2016, "q": "feature"},
			{"id": "tt48629528", "l": "Do Pahiyon Ki Prem Kahani", "y": 2026, "q": "tvMovie"},
			{"id": "tt0482656", "l": "Do Lafzon Ki Kahani", "y": 2001, "q": "tvSeries"},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(sample)
	}))
	defer server.Close()

	endpoint = server.URL
	defer func() { endpoint = "https://v2.sg.media-imdb.com/suggestion" }()

	client := NewClient()
	movies, err := client.Search(context.Background(), "do lafzo ki kahani")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 3 {
		t.Fatalf("got %d movies: %+v", len(movies), movies)
	}
	if movies[0].ID != "tt4857886" {
		t.Errorf("first result = %s (%d), want the 2016 film", movies[0].Title, movies[0].Year)
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	client := NewClient()
	if _, err := client.Search(context.Background(), "   "); err == nil {
		t.Error("expected error for empty query")
	}
}
