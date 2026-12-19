package search

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
)

// A Next.js lookalike serves a P-Stream-shaped /api/search payload but its
// real movie pages live at /movie/<id>. The guessed /media/... route 404s, so
// Kamui must fall back to the working direct route instead of returning a
// broken link.
func TestRunPStreamAPIFallsBackToDirectMovieRoute(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/search":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":558,"mediaType":"movie","title":"Spider-Man 2","releaseDate":"2004-06-30"}]}`)
		case "/movie/558":
			fmt.Fprint(w, `<html><head><title>Spider-Man 2</title></head><body>Spider-Man 2</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "MovieLookalike", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := server.URL + "/movie/558"
	if results[0].URL != want {
		t.Errorf("url = %q, want %q", results[0].URL, want)
	}
	if len(attempts) != 1 || attempts[0].Via != "pstream" || attempts[0].Matched != 1 {
		t.Errorf("attempt = %+v", attempts)
	}
}

func TestRunPStreamAPIFallsBackToDirectTVRoute(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/search":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":1396,"mediaType":"tv","title":"Breaking Bad","firstAirDate":"2008-01-20"}]}`)
		case "/tv/1396":
			fmt.Fprint(w, `<html><body>Breaking Bad</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "TVLookalike", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "breaking bad", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := server.URL + "/tv/1396"
	if results[0].URL != want {
		t.Errorf("url = %q, want %q", results[0].URL, want)
	}
	if len(attempts) != 1 || attempts[0].Via != "pstream" {
		t.Errorf("attempt = %+v", attempts)
	}
}

// When neither the P-Stream template nor the direct route exists, the entry is
// dropped rather than reported as a broken link.
func TestRunPStreamAPIDropsUnreachableEntries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":558,"mediaType":"movie","title":"Spider-Man 2","releaseDate":"2004-06-30"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "DeadLinks", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, attempts := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 0 {
		t.Fatalf("got %d results, want none: %+v", len(results), results)
	}
	if len(attempts) != 1 || attempts[0].Matched != 0 {
		t.Errorf("attempt = %+v", attempts)
	}
}

// The canonical P-Stream route is still preferred when it actually responds.
func TestRunPStreamAPIKeepsCanonicalRouteWhenReachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/search":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"id":558,"mediaType":"movie","title":"Spider-Man 2","releaseDate":"2004-06-30"}]}`)
		default:
			fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
		}
	}))
	defer server.Close()

	sources := []fmhy.Source{{Name: "RealPStream", URL: server.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, _ := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	want := server.URL + "/media/tmdb-movie-558-spider-man-2"
	if results[0].URL != want {
		t.Errorf("url = %q, want %q", results[0].URL, want)
	}
}

// Config-driven P-Stream sites know their exact route from config.js, so no
// page request should be wasted verifying it.
func TestRunPStreamConfigDoesNotVerifyLinks(t *testing.T) {
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/search/multi" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"id":558,"media_type":"movie","title":"Spider-Man 2","release_date":"2004-06-30"}]}`)
	}))
	defer tmdb.Close()

	oldBases := tmdbSearchBases
	tmdbSearchBases = []string{tmdb.URL + "/3"}
	defer func() { tmdbSearchBases = oldBases }()

	var mediaRequests int
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config.js":
			fmt.Fprint(w, `window.__CONFIG__ = { VITE_TMDB_READ_API_KEY: "0123456789abcdef0123456789abcdef", VITE_NORMAL_ROUTER: true };`)
		case "/media/tmdb-movie-558-spider-man-2":
			mediaRequests++
			fmt.Fprint(w, `<html><body><div id="root"></div></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	sources := []fmhy.Source{{Name: "ConfigSite", URL: site.URL + "/"}}
	cfg := DefaultConfig()
	cfg.Workers = 1

	results, _ := Run(context.Background(), sources, "spider-man 2", cfg)
	if len(results) != 1 {
		t.Fatalf("got %d results: %+v", len(results), results)
	}
	if mediaRequests != 0 {
		t.Errorf("config-driven link was verified %d times, want 0", mediaRequests)
	}
}
