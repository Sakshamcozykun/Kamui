package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cozykun/goimg"
	"golang.org/x/term"
)

const (
	maxArtBytes    = 10 << 20 // 10 MiB cap per downloaded or cached cover image
	maxArtPixels   = 4096 * 4096
	artHTTPTimeout = 10 * time.Second
)

// musicNoArtFlag disables album cover art download and display in kamui music.
var musicNoArtFlag bool

var defaultMusicArtClient = &http.Client{
	Timeout: artHTTPTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if !isAllowedCoverURL(req.URL.String()) {
			return fmt.Errorf("blocked non-HTTPS redirect %q", req.URL.String())
		}
		return nil
	},
}

func artHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		return defaultMusicArtClient
	}
	if client.CheckRedirect != nil {
		return client
	}
	clone := *client
	if clone.Timeout == 0 {
		clone.Timeout = artHTTPTimeout
	}
	clone.CheckRedirect = defaultMusicArtClient.CheckRedirect
	return &clone
}

func isAllowedCoverURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

func isYouTubeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "youtu.be" || h == "youtube.com" || h == "youtube-nocookie.com" ||
		strings.HasSuffix(h, ".youtube.com") || strings.HasSuffix(h, ".youtube-nocookie.com")
}

// trackCoverURLs returns deduplicated HTTPS cover URLs: track.Thumbnail, then
// track.Thumbnails (largest area first), then YouTube fallback when metadata is empty.
func trackCoverURLs(t musicTrack) []string {
	seen := make(map[string]struct{}, 1+len(t.Thumbnails))
	out := make([]string, 0, 1+len(t.Thumbnails))
	add := func(raw string) {
		if u := strings.TrimSpace(raw); isAllowedCoverURL(u) {
			if _, dup := seen[u]; !dup {
				seen[u] = struct{}{}
				out = append(out, u)
			}
		}
	}
	add(t.Thumbnail)
	thumbs := append([]musicThumbnail(nil), t.Thumbnails...)
	sort.SliceStable(thumbs, func(i, j int) bool {
		area := func(th musicThumbnail) float64 {
			if th.Width <= 0 || th.Height <= 0 {
				return 0
			}
			return th.Width * th.Height
		}
		return area(thumbs[i]) > area(thumbs[j])
	})
	for _, th := range thumbs {
		add(th.URL)
	}
	if len(out) == 0 && strings.TrimSpace(t.Thumbnail) == "" && len(t.Thumbnails) == 0 {
		if u := strings.TrimSpace(t.URL); u == "" || isYouTubeURL(u) {
			add(youtubeThumbnailURL(t.ID))
		}
	}
	return out
}

func musicArtCacheDir() string {
	if dir := cacheDir(); dir != "" {
		return filepath.Join(dir, "music-art")
	}
	return ""
}

func artCacheFilename(prefix, value string) string {
	sum := sha256.Sum256([]byte(value))
	return prefix + "-" + hex.EncodeToString(sum[:16]) + ".img"
}

func musicArtCachePath(dir string, track musicTrack, candidates []string) string {
	if dir == "" {
		return ""
	}
	if id := strings.TrimSpace(track.ID); id != "" {
		return filepath.Join(dir, artCacheFilename("id", id))
	}
	if len(candidates) > 0 {
		return filepath.Join(dir, artCacheFilename("url", candidates[0]))
	}
	return ""
}

func decodeValidatedArt(data []byte) (image.Image, error) {
	if len(data) == 0 || len(data) > maxArtBytes {
		return nil, fmt.Errorf("invalid image payload size %d", len(data))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxArtPixels {
		return nil, fmt.Errorf("unsupported image dimensions %dx%d", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}

func readCachedArt(path string) (image.Image, bool) {
	if path == "" {
		return nil, false
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, false
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxArtBytes {
		_ = os.Remove(path)
		return nil, false
	}
	if data, err := os.ReadFile(path); err == nil {
		if img, err := decodeValidatedArt(data); err == nil {
			return img, true
		}
		_ = os.Remove(path)
	}
	return nil, false
}

func writeCachedArt(path string, data []byte) error {
	if path == "" || len(data) == 0 {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".art-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err = tmp.Write(data); err == nil {
		if err = tmp.Close(); err == nil {
			if err = os.Rename(tmpPath, path); err == nil {
				return nil
			}
		}
	} else {
		_ = tmp.Close()
	}
	_ = os.Remove(tmpPath)
	return err
}

func downloadArtCandidate(ctx context.Context, rawURL string, client *http.Client) (image.Image, []byte, error) {
	if !isAllowedCoverURL(rawURL) {
		return nil, nil, fmt.Errorf("cover URL must use https: %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "kamui/1.0")
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/*;q=0.8")
	resp, err := artHTTPClient(client).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("http %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtBytes+1))
	if err != nil {
		return nil, nil, err
	}
	img, err := decodeValidatedArt(data)
	return img, data, err
}

// loadTrackArtWith returns a validated cover image from disk cache or HTTPS
// candidates, saving newly fetched artwork under music-art/ by video ID.
func loadTrackArtWith(ctx context.Context, track musicTrack, cacheDir string, client *http.Client) (image.Image, string, error) {
	candidates := trackCoverURLs(track)
	path := musicArtCachePath(cacheDir, track, candidates)
	if img, ok := readCachedArt(path); ok {
		return img, path, nil
	}
	if len(candidates) == 0 {
		return nil, "", nil
	}
	var lastErr error
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		img, data, err := downloadArtCandidate(ctx, candidate, client)
		if err != nil {
			lastErr = err
			continue
		}
		if writeCachedArt(path, data) != nil {
			return img, "", nil
		}
		return img, path, nil
	}
	return nil, "", lastErr
}

func trackVizCoverRef(track musicTrack) string {
	return trackVizCoverRefWith(track, musicArtCacheDir())
}

func trackVizCoverRefWith(track musicTrack, cacheDir string) string {
	candidates := trackCoverURLs(track)
	if path := musicArtCachePath(cacheDir, track, candidates); path != "" {
		if _, ok := readCachedArt(path); ok {
			return path
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// prepareTrackArt ensures track artwork is cached and, when the inline
// visualizer is inactive, renders it once to stderr before playback starts.
func prepareTrackArt(ctx context.Context, track musicTrack, visualize bool) (string, error) {
	return prepareTrackArtWith(ctx, track, os.Stderr, musicNoArtFlag, visualize, musicArtCacheDir(), defaultMusicArtClient)
}

func prepareTrackArtWith(ctx context.Context, track musicTrack, out *os.File, noArt, visualize bool, cacheDir string, client *http.Client) (string, error) {
	if noArt || os.Getenv("NO_COLOR") != "" {
		return "", nil
	}
	if visualize {
		decision := resolvePosterMode(posterModeFlag, os.Getenv("KAMUI_POSTER_MODE"), os.Getenv("GOIMG_PROTOCOL"), true)
		if decision.Warning != "" {
			warnPosterOnce(decision.Warning)
		}
		if !decision.Render {
			return "", nil
		}
		img, cachedPath, err := loadTrackArtWith(ctx, track, cacheDir, client)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			if out != nil {
				fmt.Fprintf(out, "Could not render album art: %v\n", err)
			}
			return "", nil
		}
		if cachedPath != "" {
			return cachedPath, nil
		}
		if img != nil {
			return trackVizCoverRefWith(track, cacheDir), nil
		}
		return "", nil
	}

	artPath, err := renderTrackArtWith(ctx, track, out, noArt, cacheDir, client)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil && out != nil {
		fmt.Fprintf(out, "Could not render album art: %v\n", err)
	}
	if artPath != "" {
		return artPath, nil
	}
	return "", nil
}

func renderTrackArtWith(ctx context.Context, track musicTrack, out *os.File, noArt bool, cacheDir string, client *http.Client) (string, error) {
	if noArt || out == nil || os.Getenv("NO_COLOR") != "" {
		return "", nil
	}
	decision := resolvePosterMode(posterModeFlag, os.Getenv("KAMUI_POSTER_MODE"), os.Getenv("GOIMG_PROTOCOL"), term.IsTerminal(int(out.Fd())))
	if decision.Warning != "" {
		warnPosterOnce(decision.Warning)
	}
	if !decision.Render {
		return "", nil
	}
	img, cachedPath, err := loadTrackArtWith(ctx, track, cacheDir, client)
	if err != nil || img == nil {
		return "", err
	}
	restoreVT, _ := enableVT(out)
	defer restoreVT()

	cfg := posterConfigFor(decision, os.Getenv("GOIMG_PROTOCOL"))
	cfg.Output = out
	if err = goimg.New(cfg).RenderImage(img); isSyncError(err) {
		return cachedPath, nil
	}
	return cachedPath, err
}
