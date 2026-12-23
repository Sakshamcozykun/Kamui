package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/anime"
	"github.com/sakshamcozykun/kamui/internal/picker"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/watch"
)

type animeFlagState struct {
	refresh bool
	workers int
	timeout time.Duration
	limit   int
	max     int
	debug   bool
	json    bool
	episode string
	sub     bool
	dub     bool
	list    bool
	print   bool
	m3u     string
	noSkip  bool
	links   bool
}

func snapshotAnimeFlags() animeFlagState {
	return animeFlagState{
		refresh: animeRefresh, workers: animeWorkers, timeout: animeTimeout,
		limit: animeLimit, max: animeMax, debug: animeDebug, json: animeJSON,
		episode: animeEpisode, sub: animeSub, dub: animeDub, list: animeList,
		print: animePrint, m3u: animeM3U, noSkip: animeNoSkip, links: animeLinks,
	}
}

func restoreAnimeFlags(s animeFlagState) {
	animeRefresh, animeWorkers, animeTimeout = s.refresh, s.workers, s.timeout
	animeLimit, animeMax, animeDebug, animeJSON = s.limit, s.max, s.debug, s.json
	animeEpisode, animeSub, animeDub = s.episode, s.sub, s.dub
	animeList, animePrint, animeM3U = s.list, s.print, s.m3u
	animeNoSkip, animeLinks = s.noSkip, s.links
}

// resetAnimeFlags gives a test the command's flag defaults and restores the
// previous values afterwards.
func resetAnimeFlags(t *testing.T) {
	t.Helper()
	saved := snapshotAnimeFlags()
	t.Cleanup(func() { restoreAnimeFlags(saved) })
	restoreAnimeFlags(animeFlagState{
		workers: 16,
		timeout: 8 * time.Second,
		limit:   25,
		max:     60,
	})
}

// fakeCatalogue replaces the FMHY fallback for a test and records its queries.
func fakeCatalogue(t *testing.T, err error) *[]string {
	t.Helper()
	var calls []string
	old := animeCatalogue
	animeCatalogue = func(query string) error {
		calls = append(calls, query)
		return err
	}
	t.Cleanup(func() { animeCatalogue = old })
	return &calls
}

// captureOutput runs fn with stdout and stderr redirected to pipes.
func captureOutput(t *testing.T, fn func() error) (stdout, stderr string, err error) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	errR, errW, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	os.Stdout, os.Stderr = outW, errW
	var outBuf, errBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&outBuf, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, errR) }()

	runErr := fn()

	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	wg.Wait()
	_ = outR.Close()
	_ = errR.Close()
	return outBuf.String(), errBuf.String(), runErr
}

// ---- fake Miruro site + stream and subtitle hosts -------------------------

const (
	testShowID   = "TestShow1234567890AbCdEf"
	testShowSlug = "test-show"
	testReferer  = "https://bee.example/"
	testOrigin   = "https://bee-origin.example/"
)

func testNum(v float64) *float64 { return &v }

// promiseRef encodes to Miruro's [\"Promise\", index] wrapper whose payload is
// the id of a chunk sent in a separate newline-delimited document.
type promiseRef struct{ chunk int }

// flattenDevalue encodes a value like SvelteKit's devalue, referencing every
// child container by its index in a flat array.
func flattenDevalue(root any) []any {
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

// buildWatchBody builds the streamed watch page data: chunks first (out of
// order) and then the data document whose Promise fields point at them.
func buildWatchBody(media, external, episodesChunk, sourcesChunk map[string]any) []byte {
	main := map[string]any{
		"media":        media,
		"externalIds":  external,
		"episodesData": promiseRef{chunk: 4},
		"sourcesData":  promiseRef{chunk: 5},
	}
	return ndjsonLines(
		map[string]any{"type": "chunk", "id": 5, "data": flattenDevalue(sourcesChunk)},
		map[string]any{"type": "chunk", "id": 4, "data": flattenDevalue(episodesChunk)},
		map[string]any{"type": "data", "nodes": []any{
			map[string]any{"type": "data", "data": flattenDevalue(map[string]any{"sessionUser": nil})},
			map[string]any{"type": "data", "data": flattenDevalue(main)},
		}},
	)
}

func testAnimeMedia() map[string]any {
	return map[string]any{
		"id":     testShowID,
		"title":  map[string]any{"english": "Test Show", "romaji": "Test Show"},
		"format": "TV", "status": "FINISHED",
		"description":   "A show used by the command tests.",
		"seasonYear":    2024,
		"episodes":      3,
		"episodeCounts": map[string]any{"raw": 3, "sub": 3, "dub": 2},
		"averageScore":  80.0,
		"genres":        []any{"Action"},
	}
}

func testAnimeExternal() map[string]any {
	return map[string]any{
		"anilist": []any{"99"},
		"mal":     []any{"99"},
		"tmdb_tv": []any{"99"},
	}
}

func testAnimeEpisodesChunk() map[string]any {
	return map[string]any{
		"episodes": []any{
			map[string]any{"id": "ep-1", "number": 1.0, "title": "First", "filler": false},
			map[string]any{"id": "ep-2", "number": 2.0, "title": "Second", "filler": false},
			map[string]any{"id": "ep-3", "number": 3.0, "title": "Third", "filler": false},
		},
		"currentEpisode": 1,
		"prevEpisode":    nil,
		"nextEpisode":    2,
	}
}

func testHLSURL(base string, ep int, track string) string {
	suffix := "s"
	if track == "dub" {
		suffix = "d"
	}
	return fmt.Sprintf("%s/hls/%d%s.m3u8", base, ep, suffix)
}

func testSubtitleURL(base string, ep int) string {
	return fmt.Sprintf("%s/sub/%ds.vtt", base, ep)
}

func testProvider(base string, ep int, track string) map[string]any {
	headers := map[string]any{"Referer": testReferer, "Origin": testOrigin}
	subs := []any{}
	if track != "dub" {
		subs = append(subs, map[string]any{
			"language": "en", "label": "English",
			"file": testSubtitleURL(base, ep), "format": "vtt", "default": true,
		})
	}
	return map[string]any{
		"provider": "bee",
		"servers": []any{map[string]any{
			"server":  "bee-1",
			"headers": headers,
			"streams": []any{map[string]any{"url": testHLSURL(base, ep, track), "format": "hls"}},
		}},
		"subtitles": subs,
	}
}

func testSources(base string, ep int, subOnly bool) map[string]any {
	tracks := []any{
		map[string]any{"track": "ssub", "providers": []any{testProvider(base, ep, "ssub")}},
	}
	if !subOnly {
		tracks = append(tracks, map[string]any{"track": "dub", "providers": []any{testProvider(base, ep, "dub")}})
	}
	return map[string]any{
		"episodeNumber": float64(ep),
		"tracks":        tracks,
		"providerOrder": []any{"bee"},
	}
}

func testSearchItem(id, title string, year, raw, sub, dub int) map[string]any {
	return map[string]any{
		"id": id,
		"external_ids": map[string]any{
			"anilist": []any{"99"}, "mal": []any{"99"}, "tmdb_tv": []any{"99"},
		},
		"title":          map[string]any{"english": title, "romaji": title},
		"format":         "TV",
		"status":         "FINISHED",
		"episode_counts": map[string]any{"raw": raw, "sub": sub, "dub": dub},
		"season_year":    year,
		"average_score":  8.5,
	}
}

func testAnimeEpisodes() []anime.Episode {
	return []anime.Episode{
		{Number: testNum(1), Title: "First", Subbed: true, Dubbed: true},
		{Number: testNum(2), Title: "Second", Subbed: true, Dubbed: true},
		{Number: testNum(3), Title: "Third", Subbed: true, Dubbed: false},
	}
}

func testAnimeShow() anime.Show {
	return anime.Show{
		AnimeID:   testShowID,
		Slug:      testShowID,
		AniListID: 99,
		MALID:     99,
		Title:     anime.Title{English: "Test Show"},
	}
}

func testAnimeAvail(lang anime.Language) []anime.Episode {
	return anime.Available(testAnimeEpisodes(), lang)
}

type animeTestServer struct {
	t          *testing.T
	srv        *httptest.Server
	watch      string
	searchDown bool // search endpoint returns 500
	watchDown  bool // watch page data returns 502
	subOnly    bool // watch sources only have a sub track
	mu         sync.Mutex
	queries    []string
	loaded     []string
	subs       []string
}

func newAnimeTestServer(t *testing.T) *animeTestServer {
	t.Helper()
	ts := &animeTestServer{t: t, watch: filepath.Join(t.TempDir(), "watch.json")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		searchDown, watchDown, subOnly := ts.searchDown, ts.watchDown, ts.subOnly
		ts.mu.Unlock()

		switch {
		case r.URL.Path == "/search/__data.json":
			q := r.URL.Query().Get("q")
			ts.mu.Lock()
			ts.queries = append(ts.queries, q)
			ts.mu.Unlock()
			if searchDown {
				http.Error(w, "site down", http.StatusInternalServerError)
				return
			}
			items := []any{}
			if q != "missing" {
				items = append(items,
					testSearchItem("OtherShow1234567890AbCdEf", "Other Show", 2020, 12, 12, 12),
					testSearchItem(testShowID, "Test Show", 2024, 3, 3, 2),
				)
			}
			body, _ := json.Marshal(map[string]any{"type": "data", "nodes": []any{
				map[string]any{"type": "data", "data": flattenDevalue(map[string]any{"items": items, "hasMore": false})},
			}})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)

		case strings.HasPrefix(r.URL.Path, "/watch/"):
			ts.serveWatch(w, r, watchDown, subOnly)

		case strings.HasPrefix(r.URL.Path, "/hls/") && strings.HasSuffix(r.URL.Path, ".m3u8"):
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:3\n")

		case strings.HasPrefix(r.URL.Path, "/sub/") && strings.HasSuffix(r.URL.Path, ".vtt"):
			ts.mu.Lock()
			ts.subs = append(ts.subs, r.URL.Path)
			ts.mu.Unlock()
			w.Header().Set("Content-Type", "text/vtt")
			fmt.Fprintf(w, "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHello from %s\n", r.URL.Path)

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	ts.srv = srv
	t.Setenv("KAMUI_MIRURO_URL", srv.URL)
	t.Setenv(watch.FileEnv, ts.watch)
	return ts
}

func (ts *animeTestServer) serveWatch(w http.ResponseWriter, r *http.Request, watchDown, subOnly bool) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/watch/"), "/")
	if len(parts) != 3 || parts[2] != "__data.json" {
		http.NotFound(w, r)
		return
	}
	id, part, ep := parts[0], parts[1], r.URL.Query().Get("ep")
	if id != testShowID {
		http.NotFound(w, r)
		return
	}
	if watchDown {
		http.Error(w, "mirror down", http.StatusBadGateway)
		return
	}
	if part == "x" {
		loc := fmt.Sprintf("/watch/%s/%s?ep=%s", testShowID, testShowSlug, url.QueryEscape(ep))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"type":"redirect","location":%q}`+"\n", loc)
		return
	}
	if part != testShowSlug {
		http.NotFound(w, r)
		return
	}
	epNum, err := strconv.Atoi(ep)
	if err != nil || epNum < 1 || epNum > 3 {
		http.NotFound(w, r)
		return
	}
	ts.mu.Lock()
	ts.loaded = append(ts.loaded, id)
	ts.mu.Unlock()
	body := buildWatchBody(testAnimeMedia(), testAnimeExternal(), testAnimeEpisodesChunk(),
		testSources(ts.srv.URL, epNum, subOnly))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(body)
}

func (ts *animeTestServer) setSearchDown(down bool) {
	ts.mu.Lock()
	ts.searchDown = down
	ts.mu.Unlock()
}

func (ts *animeTestServer) setWatchDown(down bool) {
	ts.mu.Lock()
	ts.watchDown = down
	ts.mu.Unlock()
}

func (ts *animeTestServer) setSubOnly(only bool) {
	ts.mu.Lock()
	ts.subOnly = only
	ts.mu.Unlock()
}

func (ts *animeTestServer) snapshot() (queries, loaded, subs []string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]string(nil), ts.queries...), append([]string(nil), ts.loaded...), append([]string(nil), ts.subs...)
}

// ---- pure helpers ---------------------------------------------------------

func TestAnimeQueryAndSpec(t *testing.T) {
	cases := []struct {
		args      []string
		wantQuery string
		wantSpec  string
	}{
		{[]string{"one", "piece", "1151"}, "one piece", "1151"},
		{[]string{"frieren", "12-24"}, "frieren", "12-24"},
		{[]string{"frieren", "12-"}, "frieren", "12-"},
		{[]string{"frieren", "12.5"}, "frieren", "12.5"},
		{[]string{"one piece"}, "one piece", ""},
		{[]string{"86"}, "86", ""},
		{[]string{"frieren", "abc"}, "frieren abc", ""},
		{[]string{"12", "24"}, "12", "24"},
		{nil, "", ""},
	}
	for _, tc := range cases {
		q, spec := animeQueryAndSpec(tc.args)
		if q != tc.wantQuery || spec != tc.wantSpec {
			t.Errorf("animeQueryAndSpec(%q) = %q, %q; want %q, %q", tc.args, q, spec, tc.wantQuery, tc.wantSpec)
		}
	}
}

func TestAnimeProviderDown(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"no source", fmt.Errorf("wrapped: %w", anime.ErrNoSource), false},
		{"not found", fmt.Errorf("wrapped: %w", anime.ErrNotFound), false},
		{"http error", &anime.HTTPError{URL: "https://miruro.cx/watch/x", StatusCode: 502, Status: "502 Bad Gateway"}, true},
		{"network", errors.New("dial tcp: connection refused"), true},
	}
	for _, tc := range cases {
		if got := animeProviderDown(tc.err); got != tc.want {
			t.Errorf("%s: animeProviderDown(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

func TestWriteM3U(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.m3u")
	entries := []m3uEntry{
		{Name: "Test Show - 1 - First", URL: "https://cdn.example/ep1?token=a%2Fb"},
		{Name: "Line\nBreak\rName", URL: "https://cdn.example/ep2"},
	}
	if err := writeM3U(path, entries, "Test Show 1-2 (sub)"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "#EXTM3U\n" +
		"#PLAYLIST:Test Show 1-2 (sub)\n" +
		"#EXTINF:-1,Test Show - 1 - First\n" +
		"https://cdn.example/ep1?token=a%2Fb\n" +
		"#EXTINF:-1,Line Break Name\n" +
		"https://cdn.example/ep2\n"
	if string(got) != want {
		t.Errorf("m3u = %q, want %q", got, want)
	}
	if err := writeM3U(filepath.Join(t.TempDir(), "missing", "x.m3u"), entries, "t"); err == nil {
		t.Error("writeM3U into a missing folder should fail")
	}
}

func TestFormatTweaks(t *testing.T) {
	got := formatTweaks(map[string]float64{"sub-scale": 1.5, "audio-delay": 0.15})
	if got != "audio-delay 0.15  sub-scale 1.5" {
		t.Errorf("formatTweaks = %q", got)
	}
	if formatTweaks(nil) != "" {
		t.Error("formatTweaks(nil) should be empty")
	}
}

// ---- command level: prompts, search, fallbacks ----------------------------

func TestRunAnimeCommandArgumentChecks(t *testing.T) {
	resetAnimeFlags(t)
	animeEpisode = "2"
	if err := runAnimeCommand(nil, []string{"test show", "1"}); err == nil || !strings.Contains(err.Error(), "either after the title") {
		t.Fatalf("duplicate episode error = %v", err)
	}
	resetAnimeFlags(t)
	animeSub, animeDub = true, true
	if err := runAnimeCommand(nil, []string{"test show"}); err == nil || !strings.Contains(err.Error(), "choose one") {
		t.Fatalf("--sub --dub error = %v", err)
	}
	resetAnimeFlags(t)
	animeJSON = true
	if err := runAnimeCommand(nil, nil); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("--json without title error = %v", err)
	}
}

func TestAnimeListFromSearchAndSlug(t *testing.T) {
	resetAnimeFlags(t)
	ts := newAnimeTestServer(t)
	ui := picker.New(strings.NewReader(""), io.Discard)

	animeList = true
	stdout, stderr, err := captureOutput(t, func() error {
		return runAnimeWatch(context.Background(), ui, "test show", "")
	})
	if err != nil {
		t.Fatalf("list by search: %v\nstderr: %s", err, stderr)
	}
	for _, want := range []string{
		"SD      1  First\n",
		"SD      2  Second\n",
		"S-      3  Third\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("list output missing %q:\n%s", want, stdout)
		}
	}
	queries, loaded, _ := ts.snapshot()
	if len(queries) != 1 || queries[0] != "test show" {
		t.Errorf("search queries = %v", queries)
	}
	// The exact title match wins over the first (decoy) search hit.
	if len(loaded) != 1 || loaded[0] != testShowID {
		t.Errorf("loaded shows = %v, want [%s]", loaded, testShowID)
	}

	// A Miruro show id loads the watch page directly without searching.
	stdout, stderr, err = captureOutput(t, func() error {
		return runAnimeWatch(context.Background(), ui, testShowID, "")
	})
	if err != nil {
		t.Fatalf("list by id: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "SD      1  First\n") {
		t.Errorf("id list output = %q", stdout)
	}
	queries, loaded, _ = ts.snapshot()
	if len(queries) != 1 {
		t.Errorf("loading an id should not search, queries = %v", queries)
	}
	if len(loaded) != 2 || loaded[1] != testShowID {
		t.Errorf("loaded shows = %v", loaded)
	}
}

func TestAnimeWatchURLPrintFlow(t *testing.T) {
	resetAnimeFlags(t)
	ts := newAnimeTestServer(t)
	animePrint = true
	ui := picker.New(strings.NewReader(""), io.Discard)

	watchURL := "https://miruro.cx/watch/" + testShowID + "?ep=2"
	stdout, stderr, err := captureOutput(t, func() error {
		return runAnimeWatch(context.Background(), ui, watchURL, "")
	})
	if err != nil {
		t.Fatalf("URL print: %v\nstderr: %s", err, stderr)
	}
	wantURL := ts.srv.URL + "/hls/2s.m3u8"
	if strings.TrimSpace(stdout) != wantURL {
		t.Errorf("printed URL = %q, want %q", strings.TrimSpace(stdout), wantURL)
	}
	queries, loaded, subs := ts.snapshot()
	if len(queries) != 0 {
		t.Errorf("a pasted URL should not search, queries = %v", queries)
	}
	if len(loaded) != 2 {
		t.Errorf("watch pages loaded = %d, want 2 (show + episode)", len(loaded))
	}
	if len(subs) != 1 || subs[0] != "/sub/2s.vtt" {
		t.Errorf("subtitles downloaded = %v, want [/sub/2s.vtt]", subs)
	}
}

func TestAnimeWatchFallsBackWhenNeeded(t *testing.T) {
	t.Run("no match", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		calls := fakeCatalogue(t, nil)
		ui := picker.New(strings.NewReader(""), io.Discard)
		_, stderr, err := captureOutput(t, func() error {
			return runAnimeWatch(context.Background(), ui, "missing", "")
		})
		if err != nil {
			t.Fatalf("runAnimeWatch: %v", err)
		}
		if len(*calls) != 1 || (*calls)[0] != "missing" {
			t.Errorf("fallback calls = %v, want [missing]", *calls)
		}
		if !strings.Contains(stderr, "falling back to FMHY anime links") {
			t.Errorf("stderr missing fallback notice: %s", stderr)
		}
		if queries, loaded, _ := ts.snapshot(); len(queries) != 1 || len(loaded) != 0 {
			t.Errorf("queries=%v loaded=%v", queries, loaded)
		}
	})

	t.Run("site down on search", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		ts.setSearchDown(true)
		calls := fakeCatalogue(t, nil)
		ui := picker.New(strings.NewReader(""), io.Discard)
		_, stderr, err := captureOutput(t, func() error {
			return runAnimeWatch(context.Background(), ui, "test show", "")
		})
		if err != nil {
			t.Fatalf("runAnimeWatch: %v", err)
		}
		if len(*calls) != 1 || (*calls)[0] != "test show" {
			t.Errorf("fallback calls = %v, want [test show]", *calls)
		}
		if !strings.Contains(stderr, "HTTP 500") {
			t.Errorf("stderr missing HTTP failure: %s", stderr)
		}
	})

	t.Run("missing watch page from pasted URL does not fall back", func(t *testing.T) {
		resetAnimeFlags(t)
		newAnimeTestServer(t)
		calls := fakeCatalogue(t, nil)
		ui := picker.New(strings.NewReader(""), io.Discard)
		_, _, err := captureOutput(t, func() error {
			return runAnimeWatch(context.Background(), ui, "https://miruro.cx/watch/unknown-show-xyz", "")
		})
		if err == nil || !strings.Contains(err.Error(), "no watch page") {
			t.Fatalf("error = %v, want no watch page", err)
		}
		if len(*calls) != 0 {
			t.Errorf("fallback should not run for a missing watch page; calls = %v", *calls)
		}
	})

	t.Run("fallback error is reported", func(t *testing.T) {
		resetAnimeFlags(t)
		newAnimeTestServer(t)
		fakeCatalogue(t, errors.New("catalogue offline"))
		ui := picker.New(strings.NewReader(""), io.Discard)
		_, _, err := captureOutput(t, func() error {
			return runAnimeWatch(context.Background(), ui, "missing", "")
		})
		if err == nil || !strings.Contains(err.Error(), "fallback also failed") || !strings.Contains(err.Error(), "catalogue offline") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestAnimeContinuePrompt(t *testing.T) {
	setup := func(t *testing.T, episode float64, pos *float64) (*animeTestServer, *watch.History) {
		t.Helper()
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		h := watch.Load("")
		h.Remember(testShowID, "Test Show", anime.Sub, episode, "", pos, time.Now())
		return ts, &h
	}

	t.Run("resume mid-episode", func(t *testing.T) {
		_, h := setup(t, 1, testNum(125.5))
		ui := picker.New(strings.NewReader("1\n"), io.Discard)
		out, err := animeContinuePrompt(context.Background(), ui, anime.NewClient(), h)
		if err != nil {
			t.Fatal(err)
		}
		if !out.chosen || out.idx != 0 || out.start != 125.5 || out.lang != anime.Sub || len(out.avail) != 3 {
			t.Errorf("outcome = %+v", out)
		}
		if out.show.Slug != testShowID || out.show.AnimeID != testShowID {
			t.Errorf("show ids = %q / %q", out.show.Slug, out.show.AnimeID)
		}
	})

	t.Run("menu choose search instead", func(t *testing.T) {
		_, h := setup(t, 1, testNum(50))
		ui := picker.New(strings.NewReader("2\n"), io.Discard)
		out, err := animeContinuePrompt(context.Background(), ui, anime.NewClient(), h)
		if err != nil {
			t.Fatal(err)
		}
		if out.chosen {
			t.Errorf("outcome chose continue after choosing search: %+v", out)
		}
	})

	t.Run("caught up asks for an episode", func(t *testing.T) {
		_, h := setup(t, 3, nil) // last available episode was watched
		var promptOut bytes.Buffer
		ui := picker.New(strings.NewReader("1\n2\n"), &promptOut)
		out, err := animeContinuePrompt(context.Background(), ui, anime.NewClient(), h)
		if err != nil {
			t.Fatal(err)
		}
		if !out.chosen || out.idx != 1 || out.start != 0 {
			t.Errorf("outcome = %+v, want picked episode 2 at start", out)
		}
		if !strings.Contains(promptOut.String(), "caught up at 3") {
			t.Errorf("prompt output missing caught-up label: %q", promptOut.String())
		}
	})

	t.Run("nothing to continue", func(t *testing.T) {
		resetAnimeFlags(t)
		newAnimeTestServer(t)
		h := watch.Load("")
		ui := picker.New(strings.NewReader(""), io.Discard)
		out, err := animeContinuePrompt(context.Background(), ui, anime.NewClient(), &h)
		if err != nil || out.chosen {
			t.Fatalf("outcome = %+v, %v", out, err)
		}
	})
}

func TestAnimeNoArgsPromptsAndContinues(t *testing.T) {
	resetAnimeFlags(t)
	ts := newAnimeTestServer(t)
	animePrint = true // makes the continue outcome print a URL instead of starting mpv

	h := watch.Load(ts.watch)
	h.Remember(testShowID, "Test Show", anime.Sub, 1, "First", testNum(42), time.Now())
	if err := h.Save(ts.watch); err != nil {
		t.Fatal(err)
	}
	// Menu "1" continues; with --print the resumed episode 1 resolves to the
	// fake Miruro stream host.
	var promptOut bytes.Buffer
	ui := picker.New(strings.NewReader("1\n"), &promptOut)
	ui.SetInteractive(true)
	stdout, stderr, err := captureOutput(t, func() error {
		return runAnimeWatch(context.Background(), ui, "", "")
	})
	if err != nil {
		t.Fatalf("continue flow: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, ts.srv.URL+"/hls/1s.m3u8") {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(promptOut.String(), "continue watching?") || !strings.Contains(promptOut.String(), "at 0:42") {
		t.Errorf("continue prompt = %q", promptOut.String())
	}

	// No saved history: the command asks for a title instead.
	if err := os.Remove(ts.watch); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	resetAnimeFlags(t)
	animeList = true
	promptOut.Reset()
	ui = picker.New(strings.NewReader("test show\n2\n"), &promptOut)
	ui.SetInteractive(true)
	stdout, stderr, err = captureOutput(t, func() error {
		return runAnimeWatch(context.Background(), ui, "", "")
	})
	if err != nil {
		t.Fatalf("prompt flow: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "SD      1  First\n") {
		t.Errorf("prompt list stdout = %q", stdout)
	}
	if !strings.Contains(promptOut.String(), "Other Show") || !strings.Contains(promptOut.String(), "Test Show") {
		t.Errorf("search picker output = %q", promptOut.String())
	}
}

// ---- command level: printing, m3u, fallback on resolve ---------------------

func TestAnimeDeliverPrintAndM3U(t *testing.T) {
	t.Run("print urls", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		animePrint = true
		ui := picker.New(strings.NewReader(""), io.Discard)
		play := animePlay{
			show: testAnimeShow(), avail: testAnimeAvail(anime.Sub), lang: anime.Sub,
			picked: []int{0, 1}, isRange: true,
		}
		stdout, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err != nil {
			t.Fatalf("print: %v\nstderr: %s", err, stderr)
		}
		want := ts.srv.URL + "/hls/1s.m3u8\n" +
			ts.srv.URL + "/hls/2s.m3u8\n"
		if stdout != want {
			t.Errorf("print stdout = %q, want %q", stdout, want)
		}
		if _, _, subs := ts.snapshot(); len(subs) != 0 {
			t.Errorf("multi-episode print downloaded subtitles: %v", subs)
		}
	})

	t.Run("write named m3u", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		path := filepath.Join(t.TempDir(), "my list.m3u")
		animeM3U = path
		ui := picker.New(strings.NewReader(""), io.Discard)
		play := animePlay{
			show: testAnimeShow(), avail: testAnimeAvail(anime.Sub), lang: anime.Sub,
			picked: []int{0, 1}, isRange: true,
		}
		stdout, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err != nil {
			t.Fatalf("m3u: %v\nstderr: %s", err, stderr)
		}
		abs, _ := filepath.Abs(path)
		if strings.TrimSpace(stdout) != abs {
			t.Errorf("printed path = %q, want %q", strings.TrimSpace(stdout), abs)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"#EXTM3U\n",
			"#PLAYLIST:Test Show 1-2 (sub)\n",
			"#EXTINF:-1,Test Show - 1 - First\n" + ts.srv.URL + "/hls/1s.m3u8\n",
			"#EXTINF:-1,Test Show - 2 - Second\n" + ts.srv.URL + "/hls/2s.m3u8\n",
		} {
			if !strings.Contains(string(got), want) {
				t.Errorf("playlist missing %q:\n%s", want, got)
			}
		}
		if _, _, subs := ts.snapshot(); len(subs) != 0 {
			t.Errorf("multi-episode m3u downloaded subtitles: %v", subs)
		}
	})

	t.Run("bare m3u picks a name", func(t *testing.T) {
		resetAnimeFlags(t)
		newAnimeTestServer(t)
		dir := t.TempDir()
		oldWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(oldWD) })

		animeM3U = "auto"
		ui := picker.New(strings.NewReader(""), io.Discard)
		play := animePlay{
			show: testAnimeShow(), avail: testAnimeAvail(anime.Sub), lang: anime.Sub,
			picked: []int{0}, isRange: false,
		}
		stdout, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err != nil {
			t.Fatalf("auto m3u: %v\nstderr: %s", err, stderr)
		}
		name := testShowID + "-1-sub.m3u"
		if strings.TrimSpace(stdout) != filepath.Join(dir, name) {
			t.Errorf("printed path = %q, want %q", strings.TrimSpace(stdout), filepath.Join(dir, name))
		}
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !strings.Contains(string(data), "#EXTM3U") {
			t.Errorf("auto playlist = %q, %v", data, err)
		}
	})

	t.Run("single episode print removes subtitle temp file", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		t.Setenv("TMP", tmp)
		t.Setenv("TEMP", tmp)
		animePrint = true
		ui := picker.New(strings.NewReader(""), io.Discard)
		play := animePlay{
			show: testAnimeShow(), avail: testAnimeAvail(anime.Sub), lang: anime.Sub,
			picked: []int{0},
		}
		stdout, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err != nil {
			t.Fatalf("print one: %v\nstderr: %s", err, stderr)
		}
		if strings.TrimSpace(stdout) != ts.srv.URL+"/hls/1s.m3u8" {
			t.Errorf("stdout = %q", stdout)
		}
		if _, _, subs := ts.snapshot(); len(subs) != 1 || subs[0] != "/sub/1s.vtt" {
			t.Errorf("subtitles downloaded = %v, want [/sub/1s.vtt]", subs)
		}
		if left, err := os.ReadDir(tmp); err != nil {
			t.Fatal(err)
		} else if len(left) != 0 {
			names := make([]string, len(left))
			for i, e := range left {
				names[i] = e.Name()
			}
			t.Errorf("temporary subtitle files left behind: %v", names)
		}
	})

	t.Run("watch site failure falls back to links", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		ts.setWatchDown(true)
		calls := fakeCatalogue(t, nil)
		animePrint = true
		ui := picker.New(strings.NewReader(""), io.Discard)
		play := animePlay{
			show: testAnimeShow(), avail: testAnimeAvail(anime.Sub), lang: anime.Sub,
			picked: []int{0},
		}
		_, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err != nil {
			t.Fatalf("watch failure fallback: %v\nstderr: %s", err, stderr)
		}
		if len(*calls) != 1 || (*calls)[0] != "Test Show" {
			t.Errorf("fallback calls = %v, want [Test Show]", *calls)
		}
		if !strings.Contains(stderr, "HTTP 502") || !strings.Contains(stderr, "falling back to FMHY anime links") {
			t.Errorf("stderr = %s", stderr)
		}
	})

	t.Run("no source is not a provider failure", func(t *testing.T) {
		resetAnimeFlags(t)
		ts := newAnimeTestServer(t)
		ts.setSubOnly(true)
		calls := fakeCatalogue(t, nil)
		animePrint = true
		ui := picker.New(strings.NewReader(""), io.Discard)
		avail := []anime.Episode{{Number: testNum(1), Title: "Dub Only", Subbed: false, Dubbed: true}}
		play := animePlay{
			show: testAnimeShow(), avail: avail, lang: anime.Dub, picked: []int{0},
		}
		_, stderr, err := captureOutput(t, func() error {
			return animeDeliver(context.Background(), ui, anime.NewClient(), play, "", nil)
		})
		if err == nil || !strings.Contains(err.Error(), "nothing to play") {
			t.Fatalf("error = %v, want nothing to play", err)
		}
		if len(*calls) != 0 {
			t.Errorf("ErrNoSource should not fall back; calls = %v", *calls)
		}
		if !strings.Contains(stderr, "no source for this language") {
			t.Errorf("stderr = %s", stderr)
		}
	})
}

// ---- command level: binge menu and history persistence ---------------------

func runBingeTest(t *testing.T, input string, results []player.Result, stop *int) (stdout, stderr string, err error, calls []player.BingeOptions, history watch.History, histPath string) {
	t.Helper()
	resetAnimeFlags(t)
	newAnimeTestServer(t) // only for the environment/watch path
	histPath = filepath.Join(t.TempDir(), "watch.json")
	history = watch.Load("")
	var gotCalls []player.BingeOptions
	old := animeBinge
	animeBinge = func(ctx context.Context, opt player.BingeOptions) player.Result {
		gotCalls = append(gotCalls, opt)
		return results[len(gotCalls)-1]
	}
	t.Cleanup(func() { animeBinge = old })

	stdout, stderr, err = captureOutput(t, func() error {
		ui := picker.New(strings.NewReader(input), os.Stderr)
		return bingeLoop(context.Background(), ui, anime.NewClient(), testAnimeShow(),
			testAnimeAvail(anime.Sub), anime.Sub, 0, 0, stop, "fake-mpv", histPath, &history)
	})
	return stdout, stderr, err, gotCalls, history, histPath
}

func TestBingeLoopStoppedResumeAndHistory(t *testing.T) {
	results := []player.Result{
		{Index: 0, Status: player.StatusStopped, Position: testNum(30), Volume: 55, HasVolume: true,
			Changed: map[string]float64{"audio-delay": 0.5}},
		{Index: 0, Status: player.StatusQuit, Position: testNum(12)},
	}
	// First menu takes its default, "resume 1 at 0:30"; the second session is a
	// quit so no second menu appears.
	_, stderr, _, calls, history, histPath := runBingeTest(t, "\n", results, nil)
	if len(calls) != 2 {
		t.Fatalf("binge calls = %d, want 2; stderr:\n%s", len(calls), stderr)
	}
	if calls[1].StartAt != 30 || calls[1].Start != 0 {
		t.Errorf("resumed session Start=%d StartAt=%v, want 0 and 30", calls[1].Start, calls[1].StartAt)
	}
	if calls[1].Volume == nil || *calls[1].Volume != 55 {
		t.Errorf("resumed volume = %v, want 55", calls[1].Volume)
	}
	if calls[1].Tweaks["audio-delay"] != 0.5 {
		t.Errorf("resumed tweaks = %v", calls[1].Tweaks)
	}
	if calls[1].Last != 2 {
		t.Errorf("Last = %d, want newest index 2", calls[1].Last)
	}
	rec := history.Shows[testShowID]
	if rec.Episode != 1 || rec.Position == nil || *rec.Position != 12 {
		t.Errorf("final history record = %+v, want episode 1 at 12s", rec)
	}
	if rec.Lang != anime.Sub || rec.Title != "Test Show" || rec.EpisodeTitle != "First" {
		t.Errorf("record metadata = %+v", rec)
	}
	if history.Volume == nil || *history.Volume != 55 {
		t.Errorf("saved volume = %v, want 55", history.Volume)
	}
	if history.TweaksFor(testShowID, anime.Sub)["audio-delay"] != 0.5 {
		t.Errorf("saved tweaks = %v", history.TweaksFor(testShowID, anime.Sub))
	}
	if history.Last != testShowID {
		t.Errorf("last = %q", history.Last)
	}
	onDisk := watch.Load(histPath)
	if onDisk.Shows[testShowID].Position == nil || *onDisk.Shows[testShowID].Position != 12 {
		t.Errorf("history on disk = %+v", onDisk.Shows[testShowID])
	}
}

func TestBingeLoopDoneDefaultResume(t *testing.T) {
	// Finishing an episode starts the next session at the following episode.
	// The closing result is a failed resolve with ErrNoSource, which shows the
	// unavailable menu; its default is quit.
	results := []player.Result{
		{Index: 0, Status: player.StatusDone, Watched: true, Volume: 80, HasVolume: true},
		{Index: 1, Status: player.StatusFailed, Err: fmt.Errorf("%w: dub only", anime.ErrNoSource)},
	}
	// Menu 1: next is option 1, so the default (Enter) advances to episode 2.
	// Menu 2 (unavailable): default is quit, so Enter leaves.
	_, stderr, _, calls, history, _ := runBingeTest(t, "\n\n", results, nil)
	if len(calls) != 2 {
		t.Fatalf("binge calls = %d, want 2; stderr:\n%s", len(calls), stderr)
	}
	if calls[1].Start != 1 || calls[1].StartAt != 0 {
		t.Errorf("second session Start=%d StartAt=%v, want episode index 1 from start", calls[1].Start, calls[1].StartAt)
	}
	if calls[1].Volume == nil || *calls[1].Volume != 80 {
		t.Errorf("second session volume = %v, want 80", calls[1].Volume)
	}
	rec := history.Shows[testShowID]
	if rec.Episode != 1 || rec.Position != nil {
		t.Errorf("record after finishing episode 1 = %+v, want episode 1 with nil position", rec)
	}
	if history.Volume == nil || *history.Volume != 80 {
		t.Errorf("saved volume = %v, want 80", history.Volume)
	}
	if !strings.Contains(stderr, "unavailable") {
		t.Errorf("stderr missing unavailable menu header:\n%s", stderr)
	}
}

func TestBingeLoopNextAndPick(t *testing.T) {
	t.Run("next", func(t *testing.T) {
		results := []player.Result{
			{Index: 0, Status: player.StatusDone, Watched: true},
			{Index: 1, Status: player.StatusQuit, Position: testNum(5)},
		}
		// After done: 1 next, 2 replay, 3 pick episode, 4 quit.
		_, _, _, calls, history, _ := runBingeTest(t, "1\n", results, nil)
		if len(calls) != 2 || calls[1].Start != 1 || calls[1].StartAt != 0 {
			t.Fatalf("calls = %d, second Start=%d StartAt=%v", len(calls), calls[1].Start, calls[1].StartAt)
		}
		rec := history.Shows[testShowID]
		if rec.Episode != 2 || rec.Position == nil || *rec.Position != 5 {
			t.Errorf("record = %+v, want episode 2 at 5s", rec)
		}
	})

	t.Run("pick episode clears range stop", func(t *testing.T) {
		results := []player.Result{
			{Index: 0, Status: player.StatusStopped, Position: testNum(10)},
			{Index: 2, Status: player.StatusQuit, Position: testNum(1)},
		}
		// Stopped menu: 1 resume, 2 next, 3 restart, 4 pick episode, 5 quit.
		stop := 0
		_, _, _, calls, history, _ := runBingeTest(t, "4\n3\n", results, &stop)
		if len(calls) != 2 {
			t.Fatalf("binge calls = %d, want 2", len(calls))
		}
		if calls[1].Start != 2 || calls[1].StartAt != 0 || calls[1].Last != 2 {
			t.Errorf("picked session Start=%d StartAt=%v Last=%d, want index 2, start 0, last 2",
				calls[1].Start, calls[1].StartAt, calls[1].Last)
		}
		rec := history.Shows[testShowID]
		if rec.Episode != 3 || rec.Position == nil || *rec.Position != 1 {
			t.Errorf("record = %+v, want episode 3 at 1s", rec)
		}
	})

	t.Run("stopped replay option", func(t *testing.T) {
		results := []player.Result{
			{Index: 0, Status: player.StatusStopped, Position: testNum(100)},
			{Index: 0, Status: player.StatusQuit, Position: testNum(2)},
		}
		// Stopped menu: 1 resume, 2 next, 3 restart, 4 pick episode, 5 quit.
		_, _, _, calls, history, _ := runBingeTest(t, "3\n", results, nil)
		if len(calls) != 2 || calls[1].StartAt != 0 || calls[1].Start != 0 {
			t.Fatalf("replay call Start=%d StartAt=%v", calls[1].Start, calls[1].StartAt)
		}
		if rec := history.Shows[testShowID]; rec.Position == nil || *rec.Position != 2 {
			t.Errorf("record = %+v, want position 2", rec)
		}
	})

	t.Run("quit on stopped menu", func(t *testing.T) {
		results := []player.Result{
			{Index: 0, Status: player.StatusStopped, Position: testNum(100)},
		}
		// 5 is quit in the stopped menu.
		_, _, _, calls, history, _ := runBingeTest(t, "5\n", results, nil)
		if len(calls) != 1 {
			t.Errorf("quit should stop the loop, calls = %d", len(calls))
		}
		if rec := history.Shows[testShowID]; rec.Position == nil || *rec.Position != 100 {
			t.Errorf("record = %+v, want position 100", rec)
		}
	})
}

func TestBingeLoopRangeEndAndFallback(t *testing.T) {
	t.Run("range end returns without menu", func(t *testing.T) {
		results := []player.Result{
			{Index: 1, Status: player.StatusDone, Watched: true},
		}
		stop := 1
		stdout, stderr, _, calls, history, _ := runBingeTest(t, "", results, &stop)
		if len(calls) != 1 {
			t.Errorf("range end should not open a menu; calls = %d", len(calls))
		}
		if stdout != "" {
			t.Errorf("unexpected stdout = %q", stdout)
		}
		if !strings.Contains(stderr, "Test Show 2: end of the range") {
			t.Errorf("stderr missing range message: %s", stderr)
		}
		rec := history.Shows[testShowID]
		if rec.Episode != 2 || rec.Position != nil {
			t.Errorf("record = %+v, want episode 2 watched", rec)
		}
	})

	t.Run("provider failure triggers catalogue fallback", func(t *testing.T) {
		resetAnimeFlags(t)
		newAnimeTestServer(t)
		calls := fakeCatalogue(t, nil)
		histPath := filepath.Join(t.TempDir(), "watch.json")
		history := watch.Load("")
		var bingeCalls []player.BingeOptions
		old := animeBinge
		animeBinge = func(ctx context.Context, opt player.BingeOptions) player.Result {
			bingeCalls = append(bingeCalls, opt)
			return player.Result{Index: 0, Status: player.StatusFailed,
				Err: &anime.HTTPError{URL: "https://miruro.cx/watch/" + testShowID, StatusCode: 502, Status: "502 Bad Gateway"}}
		}
		t.Cleanup(func() { animeBinge = old })
		ui := picker.New(strings.NewReader(""), io.Discard)
		_, stderr, err := captureOutput(t, func() error {
			return bingeLoop(context.Background(), ui, anime.NewClient(), testAnimeShow(),
				testAnimeAvail(anime.Sub), anime.Sub, 0, 0, nil, "fake-mpv", histPath, &history)
		})
		if err != nil {
			t.Fatalf("bingeLoop: %v", err)
		}
		if len(bingeCalls) != 1 {
			t.Errorf("binge calls = %d, want 1", len(bingeCalls))
		}
		if len(*calls) != 1 || (*calls)[0] != "Test Show" {
			t.Errorf("catalogue fallback calls = %v, want [Test Show]", *calls)
		}
		if len(history.Shows) != 0 {
			t.Errorf("a failed first episode should not save show history: %+v", history.Shows)
		}
		if !strings.Contains(stderr, "falling back to FMHY anime links") {
			t.Errorf("stderr = %s", stderr)
		}
	})
}

func TestBingeLoopResolveAndSubtitleCleanup(t *testing.T) {
	// A real resolve through the fake Miruro client: episode 2 (sub) resolves
	// to its stream host with headers and a downloaded English subtitle.
	resetAnimeFlags(t)
	ts := newAnimeTestServer(t)
	ui := picker.New(strings.NewReader(""), io.Discard)
	show := testAnimeShow()
	avail := testAnimeAvail(anime.Sub)
	resolve := makeResolver(anime.NewClient(), ui, show, avail, anime.Sub)

	info, err := resolve(context.Background(), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.URL != ts.srv.URL+"/hls/2s.m3u8" {
		t.Errorf("URL = %q", info.URL)
	}
	if info.Title != "Test Show - 2 - Second" {
		t.Errorf("Title = %q", info.Title)
	}
	if info.Provider != "bee" {
		t.Errorf("Provider = %q, want bee", info.Provider)
	}
	if info.Referer != testReferer || info.Origin != testOrigin {
		t.Errorf("headers = referer %q origin %q, want %q %q", info.Referer, info.Origin, testReferer, testOrigin)
	}
	if info.SubFile == "" || !strings.HasSuffix(info.SubFile, ".eng.vtt") {
		t.Fatalf("SubFile = %q, want a downloaded .eng.vtt file", info.SubFile)
	}
	subData, err := os.ReadFile(info.SubFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(subData), "WEBVTT") || !strings.Contains(string(subData), "/sub/2s.vtt") {
		t.Errorf("subtitle content = %q", subData)
	}
	if err := os.Remove(info.SubFile); err != nil {
		t.Fatalf("remove subtitle: %v", err)
	}

	if _, err := resolve(context.Background(), 9, nil); err == nil {
		t.Error("out-of-range index should fail")
	}

	// Dub playback resolves the dub track and does not download a subtitle.
	dubAvail := testAnimeAvail(anime.Dub)
	if len(dubAvail) != 2 {
		t.Fatalf("dub avail = %d episodes, want 2", len(dubAvail))
	}
	dubResolve := makeResolver(anime.NewClient(), ui, show, dubAvail, anime.Dub)
	dub, err := dubResolve(context.Background(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dub.URL != ts.srv.URL+"/hls/1d.m3u8" || dub.Title != "Test Show - 1 - First" {
		t.Errorf("dub stream = %+v", dub)
	}
	if dub.SubFile != "" {
		t.Errorf("dub SubFile = %q, want empty", dub.SubFile)
	}

	// The progress callback is no longer used by the Miruro resolver.
	called := false
	info, err = resolve(context.Background(), 0, func(string, float64) { called = true })
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if info.SubFile != "" {
			_ = os.Remove(info.SubFile)
		}
	}()
	if called {
		t.Error("progress callback should not be invoked")
	}
	if info.URL != ts.srv.URL+"/hls/1s.m3u8" || info.SubFile == "" {
		t.Errorf("episode 1 stream = %+v", info)
	}
	if _, _, subs := ts.snapshot(); len(subs) != 2 || subs[0] != "/sub/2s.vtt" || subs[1] != "/sub/1s.vtt" {
		t.Errorf("subtitles downloaded = %v, want [/sub/2s.vtt /sub/1s.vtt]", subs)
	}
}
