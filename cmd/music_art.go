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

var (
	defaultMusicArtClient = newMusicArtHTTPClient()
	knownArtExtensions    = []string{".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".tiff"}
)

func newMusicArtHTTPClient() *http.Client {
	return &http.Client{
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
}

func applyArtRedirectPolicy(client *http.Client) *http.Client {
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

// isAllowedCoverURL restricts remote artwork downloads to HTTPS URLs with a host.
func isAllowedCoverURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

func isYouTubeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "youtu.be", "youtube.com", "youtube-nocookie.com":
		return true
	default:
		return strings.HasSuffix(host, ".youtube.com") || strings.HasSuffix(host, ".youtube-nocookie.com")
	}
}

// trackCoverURLs returns deduplicated HTTPS thumbnail URLs in priority order:
// track.Thumbnail first, then track.Thumbnails (largest dimensions first while
// preserving original order when dimensions are missing), and finally the
// default YouTube thumbnail only when yt-dlp supplied no thumbnail metadata.
func trackCoverURLs(t musicTrack) []string {
	seen := make(map[string]struct{}, 1+len(t.Thumbnails))
	out := make([]string, 0, 1+len(t.Thumbnails))
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if !isAllowedCoverURL(u) {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}

	add(t.Thumbnail)

	thumbs := make([]musicThumbnail, len(t.Thumbnails))
	copy(thumbs, t.Thumbnails)
	sort.SliceStable(thumbs, func(i, j int) bool {
		return thumbnailArea(thumbs[i]) > thumbnailArea(thumbs[j])
	})
	for _, thumb := range thumbs {
		add(thumb.URL)
	}

	// Only fall back to YouTube's static thumbnail URL when the track metadata
	// provided neither thumbnail nor thumbnails and refers to YouTube.
	if len(out) == 0 && strings.TrimSpace(t.Thumbnail) == "" && len(t.Thumbnails) == 0 {
		if trackURL := strings.TrimSpace(t.URL); trackURL == "" || isYouTubeURL(trackURL) {
			add(youtubeThumbnailURL(t.ID))
		}
	}
	return out
}

func thumbnailArea(thumb musicThumbnail) float64 {
	if thumb.Width <= 0 || thumb.Height <= 0 {
		return 0
	}
	return thumb.Width * thumb.Height
}

func trackPrimaryCoverURL(t musicTrack) string {
	urls := trackCoverURLs(t)
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

func musicArtCacheDir() string {
	dir := cacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "music-art")
}

func trackArtCacheKey(track musicTrack, candidates []string) string {
	if id := strings.TrimSpace(track.ID); id != "" {
		return sanitizeArtCacheKey(id)
	}
	if len(candidates) > 0 {
		sum := sha256.Sum256([]byte(candidates[0]))
		return "url-" + hex.EncodeToString(sum[:12])
	}
	return ""
}

func sanitizeArtCacheKey(id string) string {
	if isSafeArtID(id) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "id-" + hex.EncodeToString(sum[:12])
}

func isSafeArtID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	switch strings.ToUpper(id) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func extForImageFormat(format string) string {
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		return ".jpg"
	case "png":
		return ".png"
	case "webp":
		return ".webp"
	case "gif":
		return ".gif"
	case "bmp":
		return ".bmp"
	case "tiff":
		return ".tiff"
	default:
		return ""
	}
}

func decodeValidatedArt(data []byte) (image.Image, string, error) {
	if len(data) == 0 {
		return nil, "", errors.New("empty image payload")
	}
	if len(data) > maxArtBytes {
		return nil, "", fmt.Errorf("image exceeds %d byte limit", maxArtBytes)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxArtPixels {
		return nil, "", fmt.Errorf("unsupported image dimensions %dx%d", cfg.Width, cfg.Height)
	}
	img, decodedFmt, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("decode image: %w", err)
	}
	if ext := extForImageFormat(decodedFmt); ext != "" {
		return img, ext, nil
	}
	if ext := extForImageFormat(format); ext != "" {
		return img, ext, nil
	}
	return img, ".img", nil
}

func readCachedArt(dir, key string) (image.Image, bool) {
	if dir == "" || key == "" {
		return nil, false
	}
	for _, ext := range knownArtExtensions {
		path := filepath.Join(dir, key+ext)
		fi, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxArtBytes {
			_ = os.Remove(path)
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		img, _, err := decodeValidatedArt(data)
		if err != nil {
			// Remove corrupted cache files so a fresh download can repair them.
			_ = os.Remove(path)
			continue
		}
		return img, true
	}
	return nil, false
}

func writeCachedArt(dir, key, ext string, data []byte) error {
	if dir == "" || key == "" || ext == "" || len(data) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".art-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, key+ext)
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	for _, other := range knownArtExtensions {
		if other != ext {
			_ = os.Remove(filepath.Join(dir, key+other))
		}
	}
	return nil
}

func downloadArtCandidate(ctx context.Context, rawURL string, client *http.Client) (image.Image, string, []byte, error) {
	if !isAllowedCoverURL(rawURL) {
		return nil, "", nil, fmt.Errorf("cover URL must use https: %q", rawURL)
	}
	c := applyArtRedirectPolicy(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", nil, err
	}
	req.Header.Set("User-Agent", "kamui/1.0")
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/*;q=0.8")

	resp, err := c.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", nil, fmt.Errorf("http %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtBytes+1))
	if err != nil {
		return nil, "", nil, err
	}
	img, ext, err := decodeValidatedArt(data)
	if err != nil {
		return nil, "", nil, err
	}
	return img, ext, data, nil
}

// loadTrackArtWith returns a validated cover image from the disk cache or the
// track's HTTPS candidate list, caching newly fetched bytes by video ID.
func loadTrackArtWith(ctx context.Context, track musicTrack, cacheDir string, client *http.Client) (image.Image, error) {
	candidates := trackCoverURLs(track)
	key := trackArtCacheKey(track, candidates)
	if img, ok := readCachedArt(cacheDir, key); ok {
		return img, nil
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	var lastErr error
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		img, ext, data, err := downloadArtCandidate(ctx, candidate, client)
		if err != nil {
			lastErr = err
			continue
		}
		_ = writeCachedArt(cacheDir, key, ext, data)
		return img, nil
	}
	return nil, lastErr
}

// shouldRenderMusicArt evaluates --no-art, NO_COLOR, --poster-mode,
// KAMUI_POSTER_MODE, GOIMG_PROTOCOL, and TTY state without printing a skip note.
func shouldRenderMusicArt(out *os.File, noArt, warnOnce bool) (posterDecision, bool) {
	if noArt || out == nil || os.Getenv("NO_COLOR") != "" {
		return posterDecision{}, false
	}
	decision := resolvePosterMode(
		posterModeFlag,
		os.Getenv("KAMUI_POSTER_MODE"),
		os.Getenv("GOIMG_PROTOCOL"),
		term.IsTerminal(int(out.Fd())),
	)
	if warnOnce && decision.Warning != "" {
		warnPosterOnce(decision.Warning)
	}
	if !decision.Render {
		// Music art skips silently when output is not a terminal or mode is none.
		return decision, false
	}
	return decision, true
}

func renderTrackArt(ctx context.Context, track musicTrack, out *os.File) error {
	return renderTrackArtWith(ctx, track, out, musicNoArtFlag, musicArtCacheDir(), defaultMusicArtClient)
}

func renderTrackArtWith(ctx context.Context, track musicTrack, out *os.File, noArt bool, cacheDir string, client *http.Client) error {
	decision, ok := shouldRenderMusicArt(out, noArt, true)
	if !ok {
		return nil
	}
	img, err := loadTrackArtWith(ctx, track, cacheDir, client)
	if err != nil || img == nil {
		return err
	}
	restoreVT, _ := enableVT(out)
	defer restoreVT()

	cfg := posterConfigFor(decision, os.Getenv("GOIMG_PROTOCOL"))
	cfg.Output = out
	err = goimg.New(cfg).RenderImage(img)
	if isSyncError(err) {
		return nil
	}
	return err
}
