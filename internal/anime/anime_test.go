package anime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

const (
	fixtureShowID   = "wHWR9m4VQ8GLW4GP9_ZTblQXn9f0phB8"
	fixtureShowSlug = "frieren-beyond-journeys-end"
)

// promiseRef encodes to SvelteKit's ["Promise", index] wrapper whose payload
// is the id of a chunk sent in a separate newline-delimited document.
type promiseRef struct{ chunk int }

// encodeFlat encodes a value the way SvelteKit's devalue does: a flat array in
// which every container references its children by index.
func encodeFlat(root any) []any {
	var out []any
	var put func(any) int
	put = func(v any) int {
		i := len(out)
		out = append(out, nil)
		switch x := v.(type) {
		case map[string]any:
			m := make(map[string]any, len(x))
			out[i] = m
			for k, child := range x {
				m[k] = float64(put(child))
			}
		case []any:
			s := make([]any, len(x))
			out[i] = s
			for j, child := range x {
				s[j] = float64(put(child))
			}
		case promiseRef:
			idIdx := put(float64(x.chunk))
			out[i] = []any{"Promise", float64(idIdx)}
		default:
			out[i] = v
		}
		return i
	}
	put(root)
	return out
}

func ndjsonLines(docs ...any) []byte {
	var b bytes.Buffer
	for _, doc := range docs {
		raw, err := json.Marshal(doc)
		if err != nil {
			panic(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// buildWatchBody returns the streamed watch page data: chunks first (out of
// order) and then the data document whose Promise fields point at them.
func buildWatchBody(media, external, episodesChunk, sourcesChunk map[string]any) []byte {
	main := map[string]any{
		"media":        media,
		"externalIds":  external,
		"episodesData": promiseRef{chunk: 4},
		"sourcesData":  promiseRef{chunk: 5},
	}
	return ndjsonLines(
		map[string]any{"type": "chunk", "id": 5, "data": encodeFlat(sourcesChunk)},
		map[string]any{"type": "chunk", "id": 4, "data": encodeFlat(episodesChunk)},
		map[string]any{"type": "data", "nodes": []any{
			map[string]any{"type": "data", "data": encodeFlat(map[string]any{"sessionUser": nil})},
			map[string]any{"type": "data", "data": encodeFlat(main)},
		}},
	)
}

func fixtureMedia() map[string]any {
	return map[string]any{
		"id":          fixtureShowID,
		"title":       map[string]any{"english": "Frieren: Beyond Journey's End", "romaji": "Sousou no Frieren", "native": "葬送のフリーレン"},
		"format":      "TV",
		"status":      "FINISHED",
		"description": "An elf mage sets out on a new adventure.",
		"seasonYear":  2023,
		"episodes":    3,
		"episodeCounts": map[string]any{
			"raw": 3, "sub": 3, "dub": 2,
		},
		"averageScore": 91,
		"genres":       []any{"Adventure", "Fantasy"},
	}
}

func fixtureExternal() map[string]any {
	return map[string]any{
		"anilist": []any{"154587"},
		"mal":     []any{"52991"},
		"tmdb_tv": []any{"209867"},
	}
}

func fixtureEpisodesChunk() map[string]any {
	return map[string]any{
		"episodes": []any{
			map[string]any{"id": "ep-1", "number": 1, "title": "The Journey's End", "filler": false},
			map[string]any{"id": "ep-2", "number": 2, "title": "The Magic to Meet", "filler": false},
			map[string]any{"id": "ep-3", "number": 3, "title": "A Filler Outing", "filler": true},
		},
		"currentEpisode": 1,
		"prevEpisode":    nil,
		"nextEpisode":    2,
	}
}

func fStream(format, url string) map[string]any {
	return map[string]any{"url": url, "format": format}
}

func fServer(name, referer, origin string, streams ...map[string]any) map[string]any {
	list := make([]any, len(streams))
	for i, s := range streams {
		list[i] = s
	}
	headers := map[string]any{}
	if referer != "" {
		headers["Referer"] = referer
	}
	if origin != "" {
		headers["Origin"] = origin
	}
	return map[string]any{"server": name, "headers": headers, "streams": list}
}

func fSub(language, label, file string, def bool) map[string]any {
	return map[string]any{"language": language, "label": label, "file": file, "format": "vtt", "default": def}
}

func fProvider(name string, servers []any, subs ...map[string]any) map[string]any {
	subList := make([]any, len(subs))
	for i, s := range subs {
		subList[i] = s
	}
	return map[string]any{"provider": name, "servers": servers, "subtitles": subList}
}

func fTrack(name string, providers ...map[string]any) map[string]any {
	list := make([]any, len(providers))
	for i, p := range providers {
		list[i] = p
	}
	return map[string]any{"track": name, "providers": list}
}

func fSources(ep any, order []any, tracks ...map[string]any) map[string]any {
	list := make([]any, len(tracks))
	for i, tr := range tracks {
		list[i] = tr
	}
	return map[string]any{"episodeNumber": ep, "tracks": list, "providerOrder": order}
}

type testRequest struct {
	Method     string
	Path       string
	RawQuery   string
	RequestURI string
	UserAgent  string
	Referer    string
	Origin     string
}

type requestLog struct {
	mu   sync.Mutex
	reqs []testRequest
}

func (l *requestLog) record(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, testRequest{
		Method:     r.Method,
		Path:       r.URL.Path,
		RawQuery:   r.URL.RawQuery,
		RequestURI: r.URL.RequestURI(),
		UserAgent:  r.Header.Get("User-Agent"),
		Referer:    r.Header.Get("Referer"),
		Origin:     r.Header.Get("Origin"),
	})
}

func (l *requestLog) all() []testRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]testRequest(nil), l.reqs...)
}

func (l *requestLog) find(requestURI string) (testRequest, bool) {
	for _, r := range l.all() {
		if r.RequestURI == requestURI {
			return r, true
		}
	}
	return testRequest{}, false
}

type siteFile struct {
	status int
	body   string
}

// testSite is a fake Miruro site plus stream and subtitle hosts.
type testSite struct {
	srv      *httptest.Server
	log      *requestLog
	watch    map[string][]byte // episode query -> canonical watch data
	files    map[string]siteFile
	direct   bool   // serve canonical data from /x/ instead of a redirect
	noWatch  bool   // every watch page is 404
	location string // custom /x/ redirect location
}

func newTestSite(t *testing.T, setup func(site *testSite)) *testSite {
	t.Helper()
	site := &testSite{log: &requestLog{}}
	site.srv = httptest.NewUnstartedServer(http.HandlerFunc(site.serve))
	// Start sets URL only once the listener starts serving; make it available
	// to setup so fixtures can embed absolute stream and subtitle URLs.
	site.srv.URL = "http://" + site.srv.Listener.Addr().String()
	if setup != nil {
		setup(site)
	}
	site.srv.Start()
	t.Cleanup(site.srv.Close)
	return site
}

func (s *testSite) serve(w http.ResponseWriter, r *http.Request) {
	s.log.record(r)
	p := r.URL.Path
	if strings.HasPrefix(p, "/watch/") {
		s.serveWatch(w, r)
		return
	}
	if f, ok := s.files[r.URL.RequestURI()]; ok {
		writeSiteFile(w, f)
		return
	}
	if f, ok := s.files[p]; ok {
		writeSiteFile(w, f)
		return
	}
	http.NotFound(w, r)
}

func writeSiteFile(w http.ResponseWriter, f siteFile) {
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	fmt.Fprint(w, f.body)
}

func (s *testSite) serveWatch(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/watch/"), "/")
	if len(parts) != 3 || parts[2] != "__data.json" {
		http.NotFound(w, r)
		return
	}
	id, part, ep := parts[0], parts[1], r.URL.Query().Get("ep")
	if id != fixtureShowID || s.noWatch {
		http.NotFound(w, r)
		return
	}
	if part == "x" {
		if s.direct {
			s.serveWatchData(w, r, ep)
			return
		}
		loc := s.location
		if loc == "" {
			loc = "/watch/" + fixtureShowID + "/" + fixtureShowSlug + "?ep=" + ep
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"type":"redirect","location":%q}`+"\n", loc)
		return
	}
	if part != fixtureShowSlug {
		http.NotFound(w, r)
		return
	}
	s.serveWatchData(w, r, ep)
}

func (s *testSite) serveWatchData(w http.ResponseWriter, r *http.Request, ep string) {
	body, ok := s.watch[ep]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(body)
}

func newSiteClient(site *testSite) *Client {
	return &Client{BaseURL: site.srv.URL, HTTP: site.srv.Client(), UserAgent: "kamui-test"}
}

// searchNode builds one search page node holding the given items.
func searchNode(items ...any) map[string]any {
	return map[string]any{
		"type": "data",
		"data": encodeFlat(map[string]any{"items": items, "hasMore": false}),
	}
}

func searchItem(id string) map[string]any {
	return map[string]any{
		"id": id,
		"external_ids": map[string]any{
			"anilist": []any{"21"},
			"mal":     []any{"21"},
			"tmdb_tv": []any{"37854"},
		},
		"title":          map[string]any{"english": "ONE PIECE", "romaji": "ONE PIECE"},
		"format":         "TV",
		"status":         "RELEASING",
		"episode_counts": map[string]any{"raw": 1180, "sub": 1180, "dub": 1157},
		"season_year":    1999,
		"average_score":  88,
	}
}

func TestSearch(t *testing.T) {
	var log requestLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		if r.URL.Path != "/search/__data.json" {
			http.NotFound(w, r)
			return
		}
		layout := map[string]any{"type": "data", "data": encodeFlat(map[string]any{"branding": map[string]any{"mark": "x"}})}
		body, _ := json.Marshal(map[string]any{"type": "data", "nodes": []any{
			layout,
			searchNode(searchItem("one-piece-id-123"), "junk", map[string]any{"id": "", "title": map[string]any{"english": "bad"}}),
		}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}

	got, err := c.Search(context.Background(), "  one piece  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("Search returned %d results: %+v", len(got), got)
	}
	r := got[0]
	if r.AnimeID != "one-piece-id-123" || r.AniListID != 21 || r.MALID != 21 || r.TMDBID != 37854 {
		t.Errorf("ids = %+v", r)
	}
	if r.Title.Display() != "ONE PIECE" || r.Title.Romaji != "ONE PIECE" {
		t.Errorf("title = %+v", r.Title)
	}
	if r.Format != "TV" || r.Status != "RELEASING" || r.SeasonYear != 1999 {
		t.Errorf("metadata = %+v", r)
	}
	if r.Episodes != 1180 || r.Subbed != 1180 || r.Dubbed != 1157 || r.AverageScore != 88 {
		t.Errorf("counts = %+v", r)
	}
	if want := "ONE PIECE  (TV, 1999, dub 1157)"; r.Label() != want {
		t.Errorf("Label() = %q, want %q", r.Label(), want)
	}

	reqs := log.all()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].Path != "/search/__data.json" || reqs[0].RawQuery != "q=one+piece" {
		t.Errorf("search request = %q?%q", reqs[0].Path, reqs[0].RawQuery)
	}
	if reqs[0].UserAgent != "kamui-test" {
		t.Errorf("User-Agent = %q", reqs[0].UserAgent)
	}
}

func TestSearchEmptyQueryAndBadResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<html>not data</html>")
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}
	if got, err := c.Search(context.Background(), "   "); err != nil || got != nil {
		t.Errorf("Search(empty) = %v, %v", got, err)
	}
	if _, err := c.Search(context.Background(), "frieren"); err == nil || !strings.Contains(err.Error(), "unexpected response") {
		t.Errorf("Search(bad body) error = %v", err)
	}
}

func TestSearchHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}
	_, err := c.Search(context.Background(), "frieren")
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusNotFound {
		t.Fatalf("Search error = %v, want HTTPError 404", err)
	}
}

func TestLoad(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), fSources(1, []any{"sun"})),
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	if show.AnimeID != fixtureShowID || show.Slug != fixtureShowID {
		t.Errorf("ids = %q / %q", show.AnimeID, show.Slug)
	}
	if show.AniListID != 154587 || show.MALID != 52991 || show.TMDBID != 209867 {
		t.Errorf("external ids = %+v", show)
	}
	if show.Title.Display() != "Frieren: Beyond Journey's End" || show.Title.Romaji != "Sousou no Frieren" || show.Title.Native != "葬送のフリーレン" {
		t.Errorf("title = %+v", show.Title)
	}
	if show.Format != "TV" || show.Status != "FINISHED" || show.SeasonYear != 2023 {
		t.Errorf("metadata = %+v", show)
	}
	if show.Description != "An elf mage sets out on a new adventure." || show.AverageScore != 91 {
		t.Errorf("show = %+v", show)
	}
	if show.EpisodesTotal != 3 || show.Subbed != 3 || show.Dubbed != 2 {
		t.Errorf("counts = total %d sub %d dub %d", show.EpisodesTotal, show.Subbed, show.Dubbed)
	}
	if len(show.Genres) != 2 || show.Genres[0] != "Adventure" || show.Genres[1] != "Fantasy" {
		t.Errorf("genres = %v", show.Genres)
	}
	if len(eps) != 3 {
		t.Fatalf("got %d episodes, want 3", len(eps))
	}
	if eps[0].NumLabel() != "1" || eps[0].Title != "The Journey's End" || eps[0].IsFiller() || !eps[0].Has(Sub) || !eps[0].Has(Dub) {
		t.Errorf("episode 1 = %+v", eps[0])
	}
	if eps[1].NumLabel() != "2" || !eps[1].Has(Sub) || !eps[1].Has(Dub) {
		t.Errorf("episode 2 = %+v", eps[1])
	}
	// Miruro gives show-wide sub/dub episode counts, not per-episode flags;
	// episode 3 is past the 2 dubbed episodes.
	if !eps[2].IsFiller() || !eps[2].Has(Sub) || eps[2].Has(Dub) {
		t.Errorf("episode 3 = %+v", eps[2])
	}
	if got, want := eps[2].Label(), "    3  A Filler Outing  [filler]"; got != want {
		t.Errorf("episode 3 label = %q, want %q", got, want)
	}

	reqs := site.log.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].RequestURI != "/watch/"+fixtureShowID+"/x/__data.json?ep=1" {
		t.Errorf("first request = %q", reqs[0].RequestURI)
	}
	if reqs[1].RequestURI != "/watch/"+fixtureShowID+"/"+fixtureShowSlug+"/__data.json?ep=1" {
		t.Errorf("second request = %q", reqs[1].RequestURI)
	}
	for _, r := range reqs {
		if r.UserAgent != "kamui-test" {
			t.Errorf("User-Agent for %s = %q", r.RequestURI, r.UserAgent)
		}
	}
}

func TestLoadDirectData(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		s.direct = true
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), fSources(1, nil)),
		}
	})
	show, eps, err := newSiteClient(site).Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	if show.AnimeID != fixtureShowID || len(eps) != 3 {
		t.Fatalf("show=%+v eps=%d", show, len(eps))
	}
	if reqs := site.log.all(); len(reqs) != 1 || reqs[0].RequestURI != "/watch/"+fixtureShowID+"/x/__data.json?ep=1" {
		t.Errorf("requests = %+v", reqs)
	}
}

func TestLoadNotFound(t *testing.T) {
	t.Run("404", func(t *testing.T) {
		site := newTestSite(t, func(s *testSite) { s.noWatch = true })
		if _, _, err := newSiteClient(site).Load(context.Background(), fixtureShowID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound", err)
		}
	})
	t.Run("unknown id", func(t *testing.T) {
		site := newTestSite(t, func(s *testSite) {
			s.watch = map[string][]byte{"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), fSources(1, nil))}
		})
		if _, _, err := newSiteClient(site).Load(context.Background(), "unknown-id"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound", err)
		}
	})
	t.Run("redirect home", func(t *testing.T) {
		site := newTestSite(t, func(s *testSite) { s.location = "/" })
		if _, _, err := newSiteClient(site).Load(context.Background(), fixtureShowID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound", err)
		}
	})
	t.Run("empty page", func(t *testing.T) {
		body := ndjsonLines(map[string]any{
			"type": "data",
			"nodes": []any{
				map[string]any{"type": "data", "data": encodeFlat(map[string]any{"sessionUser": nil})},
			},
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		}))
		defer srv.Close()
		c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}
		if _, _, err := c.Load(context.Background(), fixtureShowID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound", err)
		}
	})
	t.Run("server error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusBadGateway)
		}))
		defer srv.Close()
		c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}
		_, _, err := c.Load(context.Background(), fixtureShowID)
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("error = %v, want a non-NotFound failure", err)
		}
		var he *HTTPError
		if !errors.As(err, &he) || he.StatusCode != http.StatusBadGateway {
			t.Errorf("error = %v, want wrapped HTTPError 502", err)
		}
	})
	t.Run("redirect loop", func(t *testing.T) {
		var hits int
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			fmt.Fprint(w, `{"type":"redirect","location":"/watch/x/y?ep=1"}`)
		}))
		defer srv.Close()
		c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), UserAgent: "kamui-test"}
		_, _, err := c.Load(context.Background(), "x")
		if err == nil || !strings.Contains(err.Error(), "redirected too many times") {
			t.Fatalf("error = %v, want redirect limit", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if hits != 4 {
			t.Errorf("requests = %d, want 4", hits)
		}
	})
}

func TestResolveSubPrefersWorkingSubtitle(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"kiwi", "ally"},
			fTrack("ssub",
				fProvider("kiwi",
					[]any{fServer("kiwi-1", "https://kiwi.example/", "https://kiwi-origin.example/",
						fStream("hls", base+"/hls/kiwi.m3u8"))},
					fSub("en", "English", base+"/sub/kiwi.vtt", true),
				),
				fProvider("ally",
					[]any{
						fServer("ally-dead", "https://dead.example/", "",
							fStream("hls", base+"/hls/dead.m3u8")),
						fServer("ally-2", "https://ally.example/", "https://ally-origin.example/",
							fStream("hls", base+"/hls/ally.m3u8")),
					},
					fSub("es", "Spanish", base+"/sub/ally.es.vtt", true),
					fSub("en", "English", base+"/sub/ally.vtt", true),
				),
			),
			fTrack("sub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "",
						fStream("hls", base+"/hls/sun.m3u8"))},
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/kiwi.m3u8":   {body: "#EXTM3U\n#EXT-X-VERSION:3\n"},
			"/sub/kiwi.vtt":    {status: http.StatusNotFound, body: "gone"},
			"/hls/ally.m3u8":   {body: "#EXTM3U\n#EXT-X-VERSION:3\n"},
			"/sub/ally.vtt":    {body: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHello\n"},
			"/hls/sun.m3u8":    {body: "#EXTM3U\n"},
			"/sub/ally.es.vtt": {body: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHola\n"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if stream.SubFile != "" {
			_ = os.Remove(stream.SubFile)
		}
	})

	if stream.Provider != "ally" {
		t.Errorf("Provider = %q, want ally whose subtitle works", stream.Provider)
	}
	if want := site.srv.URL + "/hls/ally.m3u8"; stream.URL != want {
		t.Errorf("URL = %q, want %q", stream.URL, want)
	}
	if stream.Referer != "https://ally.example/" || stream.Origin != "https://ally-origin.example/" {
		t.Errorf("headers = referer %q origin %q", stream.Referer, stream.Origin)
	}
	if stream.SubFile == "" || !strings.HasSuffix(stream.SubFile, ".eng.vtt") {
		t.Fatalf("SubFile = %q, want a downloaded .eng.vtt file", stream.SubFile)
	}
	sub, err := os.ReadFile(stream.SubFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sub), "Hello") {
		t.Errorf("subtitle content = %q", string(sub))
	}

	wantReqs := []struct {
		uri, referer, origin string
	}{
		{"/watch/" + fixtureShowID + "/x/__data.json?ep=1", "", ""},
		{"/watch/" + fixtureShowID + "/" + fixtureShowSlug + "/__data.json?ep=1", "", ""},
		{"/hls/dead.m3u8", "https://dead.example/", ""},
		{"/hls/kiwi.m3u8", "https://kiwi.example/", "https://kiwi-origin.example/"},
		{"/sub/kiwi.vtt", "https://kiwi.example/", "https://kiwi-origin.example/"},
		{"/hls/ally.m3u8", "https://ally.example/", "https://ally-origin.example/"},
		{"/sub/ally.vtt", "https://ally.example/", "https://ally-origin.example/"},
	}
	for _, w := range wantReqs {
		req, ok := site.log.find(w.uri)
		if !ok {
			t.Errorf("missing request %s (all: %+v)", w.uri, site.log.all())
			continue
		}
		if req.Referer != w.referer || req.Origin != w.origin {
			t.Errorf("%s headers = referer %q origin %q, want %q %q", w.uri, req.Referer, req.Origin, w.referer, w.origin)
		}
		if req.UserAgent != "kamui-test" {
			t.Errorf("%s User-Agent = %q", w.uri, req.UserAgent)
		}
	}
	for _, r := range site.log.all() {
		if r.RequestURI == "/hls/sun.m3u8" || strings.HasPrefix(r.RequestURI, "/sub/ally.es") {
			t.Errorf("unexpected request %s", r.RequestURI)
		}
	}
}

func TestResolveSubFallsBackToStreamWithoutSubtitle(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", base+"/hls/sun.m3u8"))},
					fSub("en", "English", base+"/sub/sun.vtt", true),
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/sun.m3u8": {body: "#EXTM3U\n"},
			// The subtitle URL says .vtt but the host hands back an error page.
			"/sub/sun.vtt": {body: "<!DOCTYPE html><html>blocked</html>"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, true)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Provider != "sun" || stream.URL != site.srv.URL+"/hls/sun.m3u8" {
		t.Errorf("stream = %+v", stream)
	}
	if stream.SubFile != "" {
		t.Errorf("SubFile = %q, want empty when the host returns no subtitle", stream.SubFile)
		if _, statErr := os.Stat(stream.SubFile); statErr == nil {
			_ = os.Remove(stream.SubFile)
		}
	}
	if _, ok := site.log.find("/sub/sun.vtt"); !ok {
		t.Errorf("subtitle URL was not tried")
	}
}

func TestResolveSubWithoutEnglishSubtitleSkipsDownload(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", base+"/hls/sun.m3u8"))},
					fSub("es", "Spanish", base+"/sub/sun.es.vtt", true),
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/sun.m3u8": {body: "#EXTM3U\n"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, true)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Provider != "sun" || stream.SubFile != "" {
		t.Errorf("stream = %+v", stream)
	}
	if _, ok := site.log.find("/sub/sun.es.vtt"); ok {
		t.Errorf("non-English subtitle was downloaded")
	}
}

func TestResolveSubFallsFromSSUBToSubTrack(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun", "hop"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", base+"/hls/dead.m3u8"))},
				),
			),
			fTrack("sub",
				fProvider("hop",
					[]any{fServer("hop-1", "https://hop.example/", "", fStream("hls", base+"/hls/hop.m3u8"))},
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/hop.m3u8": {body: "#EXTM3U\n"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, true)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Provider != "hop" || stream.URL != site.srv.URL+"/hls/hop.m3u8" || stream.Referer != "https://hop.example/" {
		t.Errorf("stream = %+v", stream)
	}
	if stream.SubFile != "" {
		t.Errorf("SubFile = %q, want empty", stream.SubFile)
	}
	if _, ok := site.log.find("/hls/dead.m3u8"); !ok {
		t.Errorf("ssub stream was not probed before falling back to sub track")
	}
}

func TestResolveDubUsesDubTrackWithoutSubtitle(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun", "kiwi"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", base+"/hls/sun.m3u8"))},
					fSub("en", "English", base+"/sub/sun.vtt", true),
				),
			),
			fTrack("dub",
				fProvider("kiwi",
					[]any{fServer("kiwi-1", "https://kiwi.example/", "https://kiwi-origin.example/",
						fStream("hls", base+"/hls/kiwi.m3u8"))},
					fSub("en", "English", base+"/sub/kiwi.vtt", true),
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/sun.m3u8":  {body: "#EXTM3U\n"},
			"/hls/kiwi.m3u8": {body: "#EXTM3U\n"},
			"/sub/sun.vtt":   {body: "WEBVTT\n"},
			"/sub/kiwi.vtt":  {body: "WEBVTT\n"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Dub, true)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Provider != "kiwi" || stream.URL != site.srv.URL+"/hls/kiwi.m3u8" {
		t.Errorf("stream = %+v", stream)
	}
	if stream.Referer != "https://kiwi.example/" || stream.Origin != "https://kiwi-origin.example/" {
		t.Errorf("headers = %q / %q", stream.Referer, stream.Origin)
	}
	if stream.SubFile != "" {
		t.Errorf("SubFile = %q, want empty for dub", stream.SubFile)
	}
	for _, r := range site.log.all() {
		if r.Path == "/hls/sun.m3u8" || strings.HasPrefix(r.Path, "/sub/") {
			t.Errorf("unexpected request %s for a dub", r.RequestURI)
		}
	}
}

func TestResolveMissingTrackOrEpisode(t *testing.T) {
	baseSite := func(sources map[string]any) *testSite {
		return newTestSite(t, func(s *testSite) {
			s.watch = map[string][]byte{
				"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
				"2": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
			}
		})
	}

	t.Run("no dub track", func(t *testing.T) {
		site := baseSite(fSources(1, []any{"sun"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", siteURLPlaceholder+"/hls/sun.m3u8"))},
					fSub("en", "English", siteURLPlaceholder+"/sub/sun.vtt", true),
				),
			),
		))
		// Rewrite placeholder URLs now that the server has an address.
		rewritePlaceholder(site)
		c := newSiteClient(site)
		show, eps, err := c.Load(context.Background(), fixtureShowID)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Resolve(context.Background(), show, eps[0], Dub, false)
		if !errors.Is(err, ErrNoSource) {
			t.Fatalf("Resolve(dub) error = %v, want ErrNoSource", err)
		}
		if !strings.Contains(err.Error(), "episode 1") {
			t.Errorf("error should name the episode: %v", err)
		}
		for _, r := range site.log.all() {
			if strings.HasPrefix(r.Path, "/hls/") {
				t.Errorf("stream probed without a dub track: %s", r.RequestURI)
			}
		}
	})

	t.Run("episode number mismatch", func(t *testing.T) {
		site := baseSite(fSources(1, []any{"sun"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", siteURLPlaceholder+"/hls/sun.m3u8"))},
				),
			),
		))
		rewritePlaceholder(site)
		c := newSiteClient(site)
		show, _, err := c.Load(context.Background(), fixtureShowID)
		if err != nil {
			t.Fatal(err)
		}
		n := 2.0
		stream, err := c.Resolve(context.Background(), show, Episode{Number: &n}, Sub, false)
		if !errors.Is(err, ErrNoSource) {
			t.Fatalf("Resolve(ep 2 with ep 1 sources) = %+v, %v; want ErrNoSource", stream, err)
		}
		if !strings.Contains(err.Error(), "not on the site") {
			t.Errorf("error = %v, want episode mismatch explanation", err)
		}
		for _, r := range site.log.all() {
			if strings.HasPrefix(r.Path, "/hls/") {
				t.Errorf("stream probed despite episode mismatch: %s", r.RequestURI)
			}
		}
	})
}

const siteURLPlaceholder = "{BASE}"

// rewritePlaceholder replaces the base URL placeholder in a fixture site's
// watch bodies now that the test server is listening.
func rewritePlaceholder(site *testSite) {
	for ep, body := range site.watch {
		site.watch[ep] = bytes.ReplaceAll(body, []byte(siteURLPlaceholder), []byte(site.srv.URL))
	}
}

func TestResolveAllStreamsDead(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun", "hop", "kiwi"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("hls", base+"/hls/dead.m3u8"))},
					fSub("en", "English", base+"/sub/sun.vtt", true),
				),
				fProvider("hop",
					[]any{fServer("hop-1", "https://hop.example/", "", fStream("hls", base+"/hls/notplaylist.m3u8"))},
				),
				// embed-only provider: no direct streams
				fProvider("kiwi",
					[]any{fServer("kiwi-1", "", "")},
					fSub("en", "English", base+"/sub/kiwi.vtt", true),
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/hls/notplaylist.m3u8": {body: "<html>not a playlist</html>"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, true)
	if !errors.Is(err, ErrNoSource) {
		t.Fatalf("Resolve = %+v, %v; want ErrNoSource", stream, err)
	}
	for _, uri := range []string{"/hls/dead.m3u8", "/hls/notplaylist.m3u8"} {
		if _, ok := site.log.find(uri); !ok {
			t.Errorf("did not probe %s", uri)
		}
	}
	for _, r := range site.log.all() {
		if r.Path == "/sub/sun.vtt" || r.Path == "/sub/kiwi.vtt" {
			t.Errorf("subtitle downloaded despite no working stream: %s", r.RequestURI)
		}
	}
}

func TestResolveAcceptsDirectFileStream(t *testing.T) {
	site := newTestSite(t, func(s *testSite) {
		base := s.srv.URL
		sources := fSources(1, []any{"sun"},
			fTrack("ssub",
				fProvider("sun",
					[]any{fServer("sun-1", "https://sun.example/", "", fStream("mp4", base+"/files/ep1.mp4"))},
				),
			),
		)
		s.watch = map[string][]byte{
			"1": buildWatchBody(fixtureMedia(), fixtureExternal(), fixtureEpisodesChunk(), sources),
		}
		s.files = map[string]siteFile{
			"/files/ep1.mp4": {body: "not a playlist"},
		}
	})
	c := newSiteClient(site)
	show, eps, err := c.Load(context.Background(), fixtureShowID)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Resolve(context.Background(), show, eps[0], Sub, false)
	if err != nil {
		t.Fatal(err)
	}
	if stream.URL != site.srv.URL+"/files/ep1.mp4" || stream.Provider != "sun" {
		t.Errorf("stream = %+v", stream)
	}
}

func TestOrderProviders(t *testing.T) {
	providers := []providerSource{
		{name: "ally"}, {name: "sun"}, {name: "bee"}, {name: "hop"},
		{name: "kiwi"}, {name: "unknown"}, {name: "cog"},
	}
	order := map[string]int{"sun": 0, "bee": 1, "hop": 2, "ally": 3, "kiwi": 4, "cog": 5}
	got := orderProviders(providers, order)
	want := []string{"bee", "sun", "hop", "ally", "kiwi", "cog", "unknown"}
	if len(got) != len(want) {
		t.Fatalf("got %d providers, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].name != want[i] {
			t.Errorf("position %d = %q, want %q (all: %v)", i, got[i].name, want[i], names(got))
		}
	}
}

func names(providers []providerSource) []string {
	out := make([]string, len(providers))
	for i, p := range providers {
		out[i] = p.name
	}
	return out
}

func TestEnglishSubtitleSelection(t *testing.T) {
	p := providerSource{subtitles: []subtitleSource{
		{language: "es", label: "Spanish", file: "https://x.example/es.vtt", isDefault: true},
		{language: "en", label: "English", file: "https://x.example/en.vtt"},
		{language: "en", label: "English (default)", file: "https://x.example/en-default.vtt", isDefault: true},
	}}
	got, ok := p.englishSubtitle()
	if !ok || got.file != "https://x.example/en-default.vtt" {
		t.Errorf("englishSubtitle() = %+v, %v; want default English", got, ok)
	}

	p = providerSource{subtitles: []subtitleSource{
		{language: "es", label: "Spanish", file: "https://x.example/es.vtt", isDefault: true},
		{language: "en-US", label: "English (US)", file: "https://x.example/en-us.vtt"},
	}}
	got, ok = p.englishSubtitle()
	if !ok || got.file != "https://x.example/en-us.vtt" {
		t.Errorf("englishSubtitle() = %+v, %v; want en-US", got, ok)
	}

	p = providerSource{subtitles: []subtitleSource{
		{language: "", label: "English CC", file: "https://x.example/cc.vtt"},
	}}
	got, ok = p.englishSubtitle()
	if !ok || got.file != "https://x.example/cc.vtt" {
		t.Errorf("englishSubtitle() = %+v, %v; want label match", got, ok)
	}

	p = providerSource{subtitles: []subtitleSource{
		{language: "en", label: "English", file: "not a url"},
		{language: "es", label: "Spanish", file: "https://x.example/es.vtt"},
	}}
	if got, ok := p.englishSubtitle(); ok {
		t.Errorf("englishSubtitle() = %+v, true; want no usable English subtitle", got)
	}
}

func TestSubtitleExt(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
		ok   bool
	}{
		{"vtt", "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHello\n", ".vtt", true},
		{"vtt bom", "\xef\xbb\xbfWEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n", ".vtt", true},
		{"vtt case", "webvtt", ".vtt", true},
		{"ass", "[Script Info]\nTitle: ep1\n\n[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,Hello\n", ".ass", true},
		{"srt", "1\n00:00:01,000 --> 00:00:02,000\nHello\n", ".srt", true},
		{"html", "<!DOCTYPE html><html><body>blocked</body></html>", "", false},
		{"json", `{"error":"not found"}`, "", false},
		{"empty", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := subtitleExt([]byte(tc.body))
			if got != tc.want || ok != tc.ok {
				t.Errorf("subtitleExt() = %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestDecodeDevalueSharedAndSequences(t *testing.T) {
	data := []any{
		map[string]any{"a": float64(1), "b": float64(1), "c": float64(2), "date": float64(3), "missing": float64(-1)},
		map[string]any{"x": float64(4)},
		[]any{float64(1), float64(4)},
		[]any{"Date", "2026-01-02T03:04:05Z"},
		"leaf",
	}
	got, ok := decodeDevalue(data).(map[string]any)
	if !ok {
		t.Fatal("decoded value is not a map")
	}
	a := got["a"].(map[string]any)
	b := got["b"].(map[string]any)
	if a["x"] != "leaf" || b["x"] != "leaf" {
		t.Errorf("shared object not decoded: %#v %#v", a, b)
	}
	a["mutated"] = true
	if b["mutated"] != true {
		t.Errorf("shared reference was copied")
	}
	list := got["c"].([]any)
	if list[0].(map[string]any)["x"] != "leaf" || list[1] != "leaf" {
		t.Errorf("list reference = %#v", got["c"])
	}
	if got["date"] != "2026-01-02T03:04:05Z" {
		t.Errorf("date wrapper = %#v", got["date"])
	}
	if got["missing"] != nil {
		t.Errorf("negative index = %#v, want nil", got["missing"])
	}
}

func TestDecodeDevalueResolvesPromiseChunks(t *testing.T) {
	chunks := map[int]any{
		4: map[string]any{"episodes": []any{"pilot"}},
	}
	flat := encodeFlat(map[string]any{
		"episodesData": promiseRef{chunk: 4},
		"sourcesData":  promiseRef{chunk: 9},
	})
	decoded, ok := decodeDevalueChunks(flat, chunks).(map[string]any)
	if !ok {
		t.Fatal("decoded value is not a map")
	}
	ep, ok := decoded["episodesData"].(map[string]any)
	if !ok {
		t.Fatalf("episodesData = %#v, want resolved chunk map", decoded["episodesData"])
	}
	list, _ := ep["episodes"].([]any)
	if len(list) != 1 || list[0] != "pilot" {
		t.Errorf("resolved episodes = %#v", ep["episodes"])
	}
	// A Promise whose chunk is missing keeps the chunk id.
	if n, ok := devalueIndex(decoded["sourcesData"]); !ok || n != 9 {
		t.Errorf("unresolved promise = %#v, want chunk id 9", decoded["sourcesData"])
	}
}

func TestDevalueIndexSpecialNumbers(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want int
		ok   bool
	}{
		{"float integer", float64(7), 7, true},
		{"int", 8, 8, true},
		{"negative", float64(-1), -1, true},
		{"fraction", 1.5, 0, false},
		{"nan", math.NaN(), 0, false},
		{"inf", math.Inf(1), 0, false},
		{"string", "3", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := devalueIndex(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Errorf("devalueIndex(%v) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}
