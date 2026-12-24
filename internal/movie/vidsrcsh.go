package movie

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultVidSrcBase = "https://vidsrc.sh"

// vidSrcSH resolves movies through vidsrc.sh. The embed hands over to a
// player page whose config names the stream API; the API returns either plain
// stream URLs or URLs encrypted by a WebAssembly decryptor. Stream hosts then
// require a short-lived token on every playlist and segment request.
type vidSrcSH struct {
	client *http.Client
	base   string
	ua     string
}

func newVidSrcSH(client *http.Client) *vidSrcSH {
	return &vidSrcSH{client: client, base: defaultVidSrcBase, ua: defaultUserAgent}
}

func (v *vidSrcSH) Name() string { return "vidsrc" }

func (v *vidSrcSH) Resolve(ctx context.Context, target Target) (*Playback, error) {
	streamURLs, genToken, err := v.discover(ctx, target.IMDBID)
	if err != nil {
		return nil, err
	}

	first, err := url.Parse(streamURLs[0])
	if err != nil || (first.Scheme != "http" && first.Scheme != "https") || first.Host == "" {
		return nil, fmt.Errorf("stream API returned an unusable URL")
	}
	origin := first.Scheme + "://" + first.Host

	token, err := v.streamToken(ctx, origin, genToken)
	if err != nil {
		return nil, err
	}
	proxy, err := startHLSProxy(&url.URL{Scheme: first.Scheme, Host: first.Host}, token, v.ua, v.client)
	if err != nil {
		return nil, err
	}
	local := proxy.baseURL() + first.RequestURI()

	if err := probePlayback(ctx, local); err != nil {
		proxy.Close()
		return nil, err
	}
	return &Playback{
		URL:      local,
		Title:    target.Title,
		Provider: v.Name(),
		close:    proxy.Close,
	}, nil
}

func (v *vidSrcSH) discover(ctx context.Context, imdbID string) ([]string, string, error) {
	base := strings.TrimRight(v.base, "/")
	body, err := v.get(ctx, base+"/vs_src.php?type=movie&id="+url.QueryEscape(imdbID), base+"/", "", 256<<10)
	if err != nil {
		return nil, "", fmt.Errorf("embed lookup: %w", err)
	}
	var srcResp struct {
		Src string `json:"src"`
	}
	if err := json.Unmarshal(body, &srcResp); err != nil || strings.TrimSpace(srcResp.Src) == "" {
		return nil, "", errors.New("embed lookup returned no player")
	}
	embedURL := strings.TrimSpace(srcResp.Src)
	embedBase, err := url.Parse(embedURL)
	if err != nil || embedBase.Host == "" {
		return nil, "", errors.New("embed lookup returned an invalid player URL")
	}

	embedBody, err := v.get(ctx, embedURL, base+"/", "", 512<<10)
	if err != nil {
		return nil, "", fmt.Errorf("player embed: %w", err)
	}
	cfgRaw, ok := extractJSObject(string(embedBody), "window.CFG")
	if !ok {
		return nil, "", errors.New("player embed has no configuration")
	}
	var cfg struct {
		PlayerURL string `json:"playerUrl"`
	}
	if err := json.Unmarshal([]byte(cfgRaw), &cfg); err != nil || strings.TrimSpace(cfg.PlayerURL) == "" {
		return nil, "", errors.New("player embed configuration has no player URL")
	}
	playerURL := strings.TrimSpace(cfg.PlayerURL)
	playerRef, err := url.Parse(playerURL)
	if err != nil {
		return nil, "", errors.New("player embed configuration has an invalid player URL")
	}
	if !playerRef.IsAbs() {
		playerRef = embedBase.ResolveReference(playerRef)
		playerURL = playerRef.String()
	}
	playerOrigin := playerRef.Scheme + "://" + playerRef.Host

	playerBody, err := v.get(ctx, playerURL, embedURL, "", 512<<10)
	if err != nil {
		return nil, "", fmt.Errorf("player page: %w", err)
	}
	configRaw, ok := extractJSObject(string(playerBody), "window.CONFIG")
	if !ok {
		return nil, "", errors.New("player page has no configuration")
	}
	var pcfg struct {
		API      string `json:"api"`
		APIToken string `json:"apiToken"`
	}
	if err := json.Unmarshal([]byte(configRaw), &pcfg); err != nil || strings.TrimSpace(pcfg.API) == "" {
		return nil, "", errors.New("player configuration has no stream API")
	}

	apiURL := strings.TrimSpace(pcfg.API)
	sep := "?"
	if strings.Contains(apiURL, "?") {
		sep = "&"
	}
	apiURL += sep + "api_token=" + url.QueryEscape(pcfg.APIToken)
	data, err := v.get(ctx, apiURL, playerOrigin+"/", playerOrigin, 1<<20)
	if err != nil {
		return nil, "", fmt.Errorf("stream API: %w", err)
	}

	var sr streamResponse
	if err := json.Unmarshal(data, &sr); err != nil {
		return nil, "", fmt.Errorf("decode stream API response: %w", err)
	}
	if sr.StatusCode != "" && sr.StatusCode != "200" {
		msg := firstNonEmpty(sr.Error, sr.Message, sr.StatusCode)
		return nil, "", fmt.Errorf("stream API: %s", msg)
	}

	urls, err := v.decodeStreamURLs(ctx, sr, apiURL)
	if err != nil {
		return nil, "", err
	}
	genToken := firstNonEmpty(sr.GenToken, pcfg.APIToken)
	return urls, genToken, nil
}

type streamResponse struct {
	StatusCode string `json:"status_code"`
	Error      string `json:"error"`
	Message    string `json:"message"`
	Data       struct {
		Title      string          `json:"title"`
		FileName   string          `json:"file_name"`
		StreamURLs json.RawMessage `json:"stream_urls"`
	} `json:"data"`
	GenToken string `json:"gen_token"`
	VS       struct {
		W       json.RawMessage `json:"w"`
		WasmURL string          `json:"wasm_url"`
		Wasm    string          `json:"wasm"`
	} `json:"vs"`
}

func (v *vidSrcSH) decodeStreamURLs(ctx context.Context, sr streamResponse, apiURL string) ([]string, error) {
	raw := strings.TrimSpace(string(sr.Data.StreamURLs))
	if raw == "" || raw == "null" {
		return nil, errors.New("stream API returned no sources")
	}

	var rawURLs []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal(sr.Data.StreamURLs, &rawURLs); err != nil {
			return nil, fmt.Errorf("decode stream_urls: %w", err)
		}
	} else {
		var enc string
		if err := json.Unmarshal(sr.Data.StreamURLs, &enc); err != nil {
			return nil, fmt.Errorf("decode stream_urls: %w", err)
		}
		wasmBytes, err := v.wasmBytes(ctx, sr, apiURL)
		if err != nil {
			return nil, err
		}
		rawURLs, err = decryptStreamURLs(ctx, enc, wasmBytes)
		if err != nil {
			return nil, err
		}
	}

	apiRef, _ := url.Parse(apiURL)
	out := make([]string, 0, len(rawURLs))
	for _, entry := range rawURLs {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		u, err := url.Parse(entry)
		if err != nil {
			continue
		}
		if !u.IsAbs() && apiRef != nil {
			u = apiRef.ResolveReference(u)
		}
		if (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			out = append(out, u.String())
		}
	}
	if len(out) == 0 {
		return nil, errors.New("stream API returned no usable URLs")
	}
	return out, nil
}

func (v *vidSrcSH) wasmBytes(ctx context.Context, sr streamResponse, apiURL string) ([]byte, error) {
	if u := strings.TrimSpace(sr.VS.WasmURL); u != "" {
		wasmURL := u
		if ref, err := url.Parse(apiURL); err == nil {
			if parsed, perr := url.Parse(wasmURL); perr == nil && !parsed.IsAbs() {
				wasmURL = ref.ResolveReference(parsed).String()
			}
		}
		body, err := v.get(ctx, wasmURL, "", "", 8<<20)
		if err != nil {
			return nil, fmt.Errorf("download stream decryptor: %w", err)
		}
		return body, nil
	}
	if enc := strings.TrimSpace(sr.VS.Wasm); enc != "" {
		body, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, fmt.Errorf("decode inline stream decryptor: %w", err)
		}
		return body, nil
	}
	return nil, errors.New("stream API did not provide a decryptor")
}

func (v *vidSrcSH) streamToken(ctx context.Context, origin, genToken string) (string, error) {
	if strings.TrimSpace(genToken) == "" {
		return "", nil
	}
	body, err := v.get(ctx, origin+"/generate.php?api_token="+url.QueryEscape(genToken), origin+"/", "", 64<<10)
	if err != nil {
		return "", fmt.Errorf("stream token: %w", err)
	}
	token := strings.TrimSpace(string(body))
	if token == "" || strings.ContainsAny(token, " \t\r\n<>") {
		return "", errors.New("stream token: unexpected response")
	}
	return token, nil
}

func (v *vidSrcSH) get(ctx context.Context, rawURL, referer, origin string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", v.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// probePlayback checks that the local proxy can fetch a playlist before mpv
// opens a window.
func probePlayback(ctx context.Context, localURL string) error {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, localURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("stream did not start: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(string(body)), "#EXTM3U") {
		return fmt.Errorf("stream host returned no playlist (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// extractJSObject returns the balanced object literal assigned at marker, as
// in `window.CFG = {...};`.
func extractJSObject(html, marker string) (string, bool) {
	for offset := 0; ; {
		idx := strings.Index(html[offset:], marker)
		if idx < 0 {
			return "", false
		}
		idx += offset
		rest := strings.TrimLeft(html[idx+len(marker):], " \t\r\n")
		if strings.HasPrefix(rest, "=") {
			rest = strings.TrimLeft(rest[1:], " \t\r\n")
			if strings.HasPrefix(rest, "{") {
				if obj, ok := balancedObject(rest); ok {
					return obj, true
				}
			}
		}
		offset = idx + len(marker)
	}
}

func balancedObject(s string) (string, bool) {
	depth := 0
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1], true
			}
		}
	}
	return "", false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
