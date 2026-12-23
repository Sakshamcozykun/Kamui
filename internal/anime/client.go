package anime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the anime site used for playback.
	DefaultBaseURL = "https://miruro.cx"
	// DefaultUserAgent is a normal desktop browser user agent. The site and
	// its stream hosts reject unknown clients.
	DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

	maxBodyBytes     = 32 << 20 // One Piece's episode chunk alone is around 1 MB
	maxSubtitleBytes = 8 << 20
	requestTimeout   = 25 * time.Second
)

// HTTPError reports a non-2xx response from the site or a stream host.
type HTTPError struct {
	URL        string
	StatusCode int
	Status     string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.StatusCode, e.Status)
}

// Client talks to Miruro's public pages and resolves episodes to streams.
type Client struct {
	BaseURL   string
	HTTP      *http.Client
	UserAgent string
}

// NewClient returns a Client pointed at the public site. KAMUI_MIRURO_URL
// overrides the host, which is useful for mirrors and tests.
func NewClient() *Client {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("KAMUI_MIRURO_URL")), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Client{
		BaseURL:   base,
		HTTP:      &http.Client{Timeout: requestTimeout},
		UserAgent: DefaultUserAgent,
	}
}

func (c *Client) userAgent() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return DefaultUserAgent
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// fetch downloads rawURL with optional request headers (Referer, Origin).
func (c *Client) fetch(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent())
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &HTTPError{URL: rawURL, StatusCode: resp.StatusCode, Status: resp.Status}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("response from %s is too large", req.URL.Host)
	}
	return body, nil
}

// Search returns shows matching query from the site's search page data.
func (c *Client) Search(ctx context.Context, query string) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	u := fmt.Sprintf("%s/search/__data.json?q=%s", strings.TrimRight(c.BaseURL, "/"), url.QueryEscape(query))
	body, err := c.fetch(ctx, u, nil)
	if err != nil {
		return nil, fmt.Errorf("anime search: %w", err)
	}
	var doc struct {
		Nodes []struct {
			Type string `json:"type"`
			Data []any  `json:"data"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("anime search: unexpected response: %w", err)
	}

	var items []any
	for _, node := range doc.Nodes {
		decoded, ok := decodeDevalue(node.Data).(map[string]any)
		if !ok {
			continue
		}
		if v, ok := decoded["items"]; ok {
			items, _ = v.([]any)
			break
		}
	}

	out := make([]SearchResult, 0, len(items))
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := stringValue(m["id"])
		if id == "" {
			continue
		}
		ext, _ := m["external_ids"].(map[string]any)
		counts, _ := m["episode_counts"].(map[string]any)
		title, _ := m["title"].(map[string]any)
		episodes := intValue(counts["raw"])
		if episodes == 0 {
			episodes = intValue(m["episode_count"])
		}
		out = append(out, SearchResult{
			AnimeID:      id,
			AniListID:    firstID(ext, "anilist"),
			MALID:        firstID(ext, "mal"),
			TMDBID:       firstID(ext, "tmdb_tv"),
			Title:        parseTitle(title),
			Format:       stringValue(m["format"]),
			Status:       stringValue(m["status"]),
			SeasonYear:   intValue(m["season_year"]),
			Episodes:     episodes,
			Subbed:       intValue(counts["sub"]),
			Dubbed:       intValue(counts["dub"]),
			AverageScore: floatValue(m["average_score"]),
		})
	}
	return out, nil
}

// Load reads a show's watch page data and returns the show plus its episode
// list. A missing or unknown show returns ErrNotFound.
func (c *Client) Load(ctx context.Context, id string) (Show, []Episode, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Show{}, nil, fmt.Errorf("missing anime id")
	}
	body, err := c.fetchWatch(ctx, id, "1")
	if err != nil {
		return Show{}, nil, fmt.Errorf("load anime %s: %w", id, err)
	}
	page, err := parseWatchPage(body)
	if err != nil {
		return Show{}, nil, fmt.Errorf("load anime %s: %w", id, err)
	}
	if page.media == nil {
		return Show{}, nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	show := parseShow(page.media, page.external)
	if show.AnimeID == "" {
		show.AnimeID = id
	}
	show.Slug = show.AnimeID
	eps := page.episodes(show.Subbed, show.Dubbed)
	return show, eps, nil
}

// Resolve turns an episode into a stream mpv can open. The stream host's
// Referer and Origin headers are returned with it, and for English-subs
// playback (withSubtitle) the provider's English subtitle is downloaded to a
// temporary local file. The caller owns that file and should remove it after
// playback.
//
// Candidate providers are tried in the site's order, with the known-fast
// direct hosts first. Every candidate is probed before it is selected, so a
// dead mirror falls through to the next one.
func (c *Client) Resolve(ctx context.Context, show Show, ep Episode, lang Language, withSubtitle bool) (Stream, error) {
	if lang != Sub && lang != Dub {
		return Stream{}, fmt.Errorf("%w: %s", ErrNoSource, lang)
	}
	id := show.AnimeID
	if id == "" {
		id = show.Slug
	}
	if id == "" {
		return Stream{}, fmt.Errorf("%w: show has no id", ErrNoSource)
	}
	body, err := c.fetchWatch(ctx, id, ep.NumLabel())
	if err != nil {
		return Stream{}, fmt.Errorf("resolve episode %s: %w", ep.NumLabel(), err)
	}
	page, err := parseWatchPage(body)
	if err != nil {
		return Stream{}, fmt.Errorf("resolve episode %s: %w", ep.NumLabel(), err)
	}
	if page.sources == nil {
		return Stream{}, fmt.Errorf("%w: %s episode %s", ErrNoSource, lang, ep.NumLabel())
	}
	if n, ok := numberValue(page.sources["episodeNumber"]); ok && n != ep.Num() {
		return Stream{}, fmt.Errorf("%w: episode %s is not on the site", ErrNoSource, ep.NumLabel())
	}

	tracks := parseTracks(page.sources)
	order := map[string]int{}
	if list, ok := page.sources["providerOrder"].([]any); ok {
		for i, raw := range list {
			if name, ok := raw.(string); ok {
				order[name] = i
			}
		}
	}

	trackNames := []string{"dub"}
	if lang == Sub {
		trackNames = []string{"ssub", "sub"}
	}

	var fallback *Stream
	for _, wantTrack := range trackNames {
		for _, tr := range tracks {
			if tr.name != wantTrack {
				continue
			}
			for _, prov := range orderProviders(tr.providers, order) {
				sub, hasSub := prov.englishSubtitle()
				for _, srv := range prov.servers {
					for _, st := range srv.streams {
						if err := c.checkStream(ctx, st, srv); err != nil {
							continue
						}
						stream := Stream{
							URL:      st.url,
							Provider: prov.name,
							Referer:  srv.referer,
							Origin:   srv.origin,
						}
						if lang == Dub {
							return stream, nil
						}
						if hasSub {
							if !withSubtitle {
								return stream, nil
							}
							path, serr := c.saveSubtitle(ctx, sub.file, srv)
							if serr == nil {
								stream.SubFile = path
								return stream, nil
							}
						}
						// Remember the first working picture stream. Keep
						// looking for a provider that also has subtitles.
						if fallback == nil {
							fb := stream
							fallback = &fb
						}
					}
				}
			}
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return Stream{}, fmt.Errorf("%w: %s episode %s", ErrNoSource, lang, ep.NumLabel())
}

// fetchWatch requests a watch page's __data.json. The "x" slug endpoint
// answers with a redirect object to the canonical slug; follow it (and put
// /__data.json back before the query) until the page data arrives.
func (c *Client) fetchWatch(ctx context.Context, id, ep string) ([]byte, error) {
	rawURL := fmt.Sprintf("%s/watch/%s/x/__data.json?ep=%s",
		strings.TrimRight(c.BaseURL, "/"), url.PathEscape(id), url.QueryEscape(ep))
	for hop := 0; hop < 4; hop++ {
		body, err := c.fetch(ctx, rawURL, nil)
		if err != nil {
			var he *HTTPError
			if errors.As(err, &he) && he.StatusCode >= 400 && he.StatusCode < 500 {
				return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
			}
			return nil, err
		}
		first, _, _ := bytes.Cut(body, []byte("\n"))
		first = bytes.TrimSpace(first)
		if len(first) == 0 || first[0] != '{' {
			return body, nil
		}
		var head struct {
			Type     string `json:"type"`
			Location string `json:"location"`
		}
		if json.Unmarshal(first, &head) != nil || head.Type != "redirect" {
			return body, nil
		}
		loc := strings.TrimSpace(head.Location)
		if loc == "" {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		base, err := url.Parse(rawURL)
		if err != nil {
			return nil, err
		}
		ref, err := url.Parse(loc)
		if err != nil {
			return nil, err
		}
		target := base.ResolveReference(ref)
		if target.Path == "" || target.Path == "/" {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		if !strings.HasSuffix(target.Path, "/__data.json") {
			target.Path = strings.TrimRight(target.Path, "/") + "/__data.json"
			target.RawPath = ""
		}
		rawURL = target.String()
	}
	return nil, fmt.Errorf("watch page for %s redirected too many times", id)
}

// watchPage is the decoded subset of a watch page's streamed data.
type watchPage struct {
	media    map[string]any
	external map[string]any
	epChunk  map[string]any
	sources  map[string]any
}

func (p *watchPage) episodes(subbed, dubbed int) []Episode {
	if p.epChunk == nil {
		return nil
	}
	list, _ := p.epChunk["episodes"].([]any)
	out := make([]Episode, 0, len(list))
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		n, ok := numberValue(m["number"])
		if !ok {
			continue
		}
		filler, _ := m["filler"].(bool)
		out = append(out, Episode{
			Number: &n,
			Title:  stringValue(m["title"]),
			Filler: filler,
			Subbed: hasRelease(n, subbed),
			Dubbed: hasRelease(n, dubbed),
		})
	}
	return out
}

// hasRelease reports whether episode n is among the first count released
// episodes in a language. Miruro lists a show's total episode count per
// language (for example sub 1180, dub 1165) rather than per-episode flags.
func hasRelease(n float64, count int) bool {
	return count > 0 && n >= 0 && n <= float64(count)
}

// parseWatchPage reads SvelteKit's newline-delimited watch data: a "data"
// document with node payloads followed by "chunk" documents. Promise
// references inside node payloads point at those chunks.
func parseWatchPage(body []byte) (*watchPage, error) {
	type rawLine struct {
		Type  string `json:"type"`
		Nodes []struct {
			Type string `json:"type"`
			Data []any  `json:"data"`
		} `json:"nodes"`
		ID   any   `json:"id"`
		Data []any `json:"data"`
	}
	var docs []rawLine
	chunks := map[int]any{}
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var doc rawLine
		if err := json.Unmarshal(line, &doc); err != nil {
			return nil, fmt.Errorf("unexpected page data: %w", err)
		}
		switch doc.Type {
		case "data":
			docs = append(docs, doc)
		case "chunk":
			if id, ok := devalueIndex(doc.ID); ok {
				chunks[id] = decodeDevalue(doc.Data)
			}
		}
	}
	page := &watchPage{}
	for _, doc := range docs {
		for _, node := range doc.Nodes {
			decoded, ok := decodeDevalueChunks(node.Data, chunks).(map[string]any)
			if !ok {
				continue
			}
			media, hasMedia := decoded["media"]
			if !hasMedia {
				continue
			}
			page.media, _ = media.(map[string]any)
			page.external, _ = decoded["externalIds"].(map[string]any)
			page.epChunk = chunkMap(decoded["episodesData"], chunks)
			page.sources = chunkMap(decoded["sourcesData"], chunks)
			return page, nil
		}
	}
	return page, nil
}

func chunkMap(v any, chunks map[int]any) map[string]any {
	if id, ok := devalueIndex(v); ok {
		if c, ok := chunks[id]; ok {
			v = c
		}
	}
	m, _ := v.(map[string]any)
	return m
}

func parseShow(media, external map[string]any) Show {
	counts, _ := media["episodeCounts"].(map[string]any)
	raw := intValue(counts["raw"])
	if raw == 0 {
		raw = intValue(media["episodes"])
	}
	title, _ := media["title"].(map[string]any)
	genres := make([]string, 0)
	if list, ok := media["genres"].([]any); ok {
		for _, g := range list {
			if s := stringValue(g); s != "" {
				genres = append(genres, s)
			}
		}
	}
	return Show{
		AnimeID:       stringValue(media["id"]),
		AniListID:     firstID(external, "anilist"),
		MALID:         firstID(external, "mal"),
		TMDBID:        firstID(external, "tmdb_tv"),
		Title:         parseTitle(title),
		Format:        stringValue(media["format"]),
		Status:        stringValue(media["status"]),
		Description:   stringValue(media["description"]),
		SeasonYear:    intValue(media["seasonYear"]),
		EpisodesTotal: raw,
		Subbed:        intValue(counts["sub"]),
		Dubbed:        intValue(counts["dub"]),
		AverageScore:  floatValue(media["averageScore"]),
		Genres:        genres,
	}
}

func parseTitle(m map[string]any) Title {
	return Title{
		English: stringValue(m["english"]),
		Romaji:  stringValue(m["romaji"]),
		Native:  stringValue(m["native"]),
	}
}

func firstID(m map[string]any, key string) int {
	list, ok := m[key].([]any)
	if !ok || len(list) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(stringValue(list[0])))
	return n
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

func numberValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}

func intValue(v any) int {
	n, ok := numberValue(v)
	if !ok || n != float64(int(n)) {
		return 0
	}
	return int(n)
}

func floatValue(v any) float64 {
	n, _ := numberValue(v)
	return n
}

// ---- stream candidates ---------------------------------------------------

type subtitleSource struct {
	language  string
	label     string
	file      string
	isDefault bool
}

type streamSource struct {
	url    string
	format string
}

type serverSource struct {
	name    string
	referer string
	origin  string
	streams []streamSource
}

type providerSource struct {
	name      string
	servers   []serverSource
	subtitles []subtitleSource
}

type trackSource struct {
	name      string
	providers []providerSource
}

func parseTracks(sources map[string]any) []trackSource {
	rawTracks, _ := sources["tracks"].([]any)
	out := make([]trackSource, 0, len(rawTracks))
	for _, rt := range rawTracks {
		tm, ok := rt.(map[string]any)
		if !ok {
			continue
		}
		tr := trackSource{name: stringValue(tm["track"])}
		rawProviders, _ := tm["providers"].([]any)
		for _, rp := range rawProviders {
			pm, ok := rp.(map[string]any)
			if !ok {
				continue
			}
			prov := providerSource{name: stringValue(pm["provider"])}
			if subs, ok := pm["subtitles"].([]any); ok {
				for _, rs := range subs {
					sm, ok := rs.(map[string]any)
					if !ok {
						continue
					}
					def, _ := sm["default"].(bool)
					prov.subtitles = append(prov.subtitles, subtitleSource{
						language:  stringValue(sm["language"]),
						label:     stringValue(sm["label"]),
						file:      stringValue(sm["file"]),
						isDefault: def,
					})
				}
			}
			if servers, ok := pm["servers"].([]any); ok {
				for _, rs := range servers {
					sm, ok := rs.(map[string]any)
					if !ok {
						continue
					}
					srv := serverSource{name: stringValue(sm["server"])}
					if hm, ok := sm["headers"].(map[string]any); ok {
						for k, v := range hm {
							s := stringValue(v)
							switch strings.ToLower(k) {
							case "referer":
								srv.referer = s
							case "origin":
								srv.origin = s
							}
						}
					}
					if streams, ok := sm["streams"].([]any); ok {
						for _, rst := range streams {
							stm, ok := rst.(map[string]any)
							if !ok {
								continue
							}
							u := stringValue(stm["url"])
							if u == "" {
								continue
							}
							srv.streams = append(srv.streams, streamSource{url: u, format: stringValue(stm["format"])})
						}
					}
					if len(srv.streams) > 0 {
						prov.servers = append(prov.servers, srv)
					}
				}
			}
			tr.providers = append(tr.providers, prov)
		}
		out = append(out, tr)
	}
	return out
}

// orderProviders keeps the site's provider order but puts the direct hosts
// that mpv opens quickly and reliably first. sun and hop are valid fallbacks;
// sun's manifest takes tens of seconds to open and hop's segment hosts are
// often stale.
func orderProviders(providers []providerSource, order map[string]int) []providerSource {
	rank := func(p providerSource) int {
		switch p.name {
		case "bee":
			return 0
		case "sun":
			return 100
		case "hop":
			return 200
		}
		if i, ok := order[p.name]; ok {
			return 300 + i
		}
		return 900
	}
	out := append([]providerSource(nil), providers...)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

func (p providerSource) englishSubtitle() (subtitleSource, bool) {
	var best subtitleSource
	found := false
	for _, s := range p.subtitles {
		if !isEnglishSubtitle(s) || !isHTTPURL(s.file) {
			continue
		}
		if !found || (s.isDefault && !best.isDefault) {
			best, found = s, true
		}
	}
	return best, found
}

func isEnglishSubtitle(s subtitleSource) bool {
	lang := strings.ToLower(strings.TrimSpace(s.language))
	if lang == "en" || strings.HasPrefix(lang, "en-") || strings.HasPrefix(lang, "en_") || strings.HasPrefix(lang, "english") {
		return true
	}
	return strings.Contains(strings.ToLower(s.label), "english")
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (s serverSource) headers() map[string]string {
	h := map[string]string{}
	if s.referer != "" {
		h["Referer"] = s.referer
	}
	if s.origin != "" {
		h["Origin"] = s.origin
	}
	return h
}

// checkStream fetches the stream URL (with the host's headers) and, for HLS,
// checks that an m3u8 playlist answers. This filters dead mirrors before mpv
// is started.
func (c *Client) checkStream(ctx context.Context, st streamSource, srv serverSource) error {
	pctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, st.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.userAgent())
	for k, v := range srv.headers() {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{URL: st.url, StatusCode: resp.StatusCode, Status: resp.Status}
	}
	path := strings.ToLower(req.URL.Path)
	if st.format == "hls" || strings.HasSuffix(path, ".m3u8") {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		head = bytes.TrimPrefix(bytes.TrimSpace(head), []byte{0xEF, 0xBB, 0xBF})
		if !bytes.HasPrefix(head, []byte("#EXTM3U")) {
			return errors.New("stream host did not return an HLS playlist")
		}
	}
	return nil
}

// saveSubtitle downloads the subtitle file with the stream host's headers,
// checks that it really is a subtitle, and saves it locally with an English
// language suffix so mpv selects it for sub playback. The returned path is
// owned by the caller.
func (c *Client) saveSubtitle(ctx context.Context, subtitleURL string, srv serverSource) (string, error) {
	if !isHTTPURL(subtitleURL) {
		return "", errors.New("subtitle URL is not HTTP")
	}
	pctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, subtitleURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.userAgent())
	for k, v := range srv.headers() {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &HTTPError{URL: subtitleURL, StatusCode: resp.StatusCode, Status: resp.Status}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxSubtitleBytes {
		return "", errors.New("subtitle file is too large")
	}
	ext, ok := subtitleExt(body)
	if !ok {
		return "", errors.New("subtitle host did not return a subtitle file")
	}
	f, err := os.CreateTemp("", "kamui-sub-*.eng"+ext)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	_ = os.Chmod(name, 0o600)
	return name, nil
}

// subtitleExt recognizes WebVTT, ASS/SSA and SubRip content and returns the
// matching file extension.
func subtitleExt(body []byte) (string, bool) {
	trim := bytes.TrimPrefix(bytes.TrimSpace(body), []byte{0xEF, 0xBB, 0xBF})
	if bytes.HasPrefix(bytes.ToLower(trim), []byte("webvtt")) {
		return ".vtt", true
	}
	head := trim
	if len(head) > 4096 {
		head = head[:4096]
	}
	lower := bytes.ToLower(head)
	if bytes.Contains(lower, []byte("[script info]")) || bytes.Contains(lower, []byte("[events]")) {
		return ".ass", true
	}
	if bytes.Contains(lower, []byte("-->")) {
		return ".srt", true
	}
	return "", false
}
