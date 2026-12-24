// Package movie resolves movies to streams mpv can play.
package movie

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Target identifies the movie to resolve.
type Target struct {
	IMDBID string
	Title  string
	Year   int
}

// Playback is a resolved stream ready for mpv. Close releases resources such
// as the local stream proxy after mpv exits. Close is safe on a nil Playback.
type Playback struct {
	URL      string
	Title    string
	Provider string
	close    func()
}

// Close releases the resources held for this playback.
func (p *Playback) Close() {
	if p != nil && p.close != nil {
		p.close()
		p.close = nil
	}
}

// Provider turns a movie into a playable stream.
type Provider interface {
	Name() string
	Resolve(ctx context.Context, target Target) (*Playback, error)
}

const defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var providerFactories = []func(*http.Client) Provider{
	func(c *http.Client) Provider { return newVidSrcSH(c) },
}

// Resolve tries the native movie providers in order and returns the first
// playable stream.
func Resolve(ctx context.Context, target Target) (*Playback, error) {
	if target.IMDBID == "" {
		return nil, errors.New("movie resolver needs an IMDb ID")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	var errs []error
	for _, factory := range providerFactories {
		p := factory(client)
		pb, err := p.Resolve(ctx, target)
		if err == nil && pb != nil && pb.URL != "" {
			return pb, nil
		}
		if err == nil {
			err = errors.New("no stream")
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
	}
	return nil, errors.Join(errs...)
}
