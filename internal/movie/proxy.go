package movie

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// staticPhotoRe matches photo-prepend segments. The stream host prepends a
// JPEG photo to MPEG-TS data; the photo size is encoded in the file name as
// parseInt(hex,16) - parseInt(ck[:7],16).
var staticPhotoRe = regexp.MustCompile(`^/staticp/([0-9a-f]{32})/[0-9a-f]{32}/[A-Za-z0-9_-]{22}-([0-9a-f]{1,10})\.jpg$`)

// hlsProxy is a loopback HTTP server that lets mpv play a token-protected HLS
// stream. It appends the stream token to every upstream request and strips the
// photo prefix from segments.
type hlsProxy struct {
	upstream *url.URL
	token    string
	ua       string
	client   *http.Client

	server    *http.Server
	listener  net.Listener
	closeOnce sync.Once
}

func startHLSProxy(upstream *url.URL, token, ua string, client *http.Client) (*hlsProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start local stream proxy: %w", err)
	}
	p := &hlsProxy{upstream: upstream, token: token, ua: ua, client: client}
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.serveHTTP)
	p.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.server.Serve(ln) }()
	p.listener = ln
	return p, nil
}

func (p *hlsProxy) baseURL() string {
	return "http://" + p.listener.Addr().String()
}

func (p *hlsProxy) Close() {
	p.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.server.Shutdown(ctx)
		_ = p.server.Close()
	})
}

func (p *hlsProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	up := *p.upstream
	up.Path = r.URL.Path
	up.RawPath = r.URL.RawPath
	q := up.Query()
	for k, vals := range r.URL.Query() {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	if p.token != "" {
		q.Set("token", p.token)
	}
	up.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, up.String(), nil)
	if err != nil {
		http.Error(w, "bad stream request", http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", p.ua)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", p.upstream.Scheme+"://"+p.upstream.Host+"/")

	resp, err := p.client.Do(req)
	if err != nil {
		http.Error(w, "stream fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, fmt.Sprintf("upstream HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		http.Error(w, "read stream failed", http.StatusBadGateway)
		return
	}

	if m := staticPhotoRe.FindStringSubmatch(r.URL.Path); m != nil {
		if cut := photoBytes(m[1], m[2]); cut > 0 && cut < len(body) {
			body = body[cut:]
		}
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}

	if strings.HasPrefix(strings.TrimSpace(string(body)), "#EXTM3U") {
		body = []byte(p.rewritePlaylist(string(body)))
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
	} else {
		ct := resp.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// photoBytes returns how many leading bytes of a segment are the JPEG photo.
func photoBytes(ck, hexLen string) int {
	total, err := strconv.ParseInt(hexLen, 16, 64)
	if err != nil {
		return 0
	}
	prefix := ck
	if len(prefix) > 7 {
		prefix = prefix[:7]
	}
	base, err := strconv.ParseInt(prefix, 16, 64)
	if err != nil {
		return 0
	}
	diff := total - base
	if diff <= 0 || diff > 50_000_000 {
		return 0
	}
	return int(diff)
}

// rewritePlaylist points absolute URLs on the stream host back at the local
// proxy, so playlists keep working when they name the upstream host directly.
func (p *hlsProxy) rewritePlaylist(body string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		trimmed := strings.TrimRight(line, "\r")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			if u, err := url.Parse(trimmed); err == nil && u.Host == p.upstream.Host {
				lines[i] = u.RequestURI()
			}
		}
	}
	return strings.Join(lines, "\n")
}
