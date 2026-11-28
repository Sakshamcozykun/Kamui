package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/spf13/cobra"
)

var musicCmd = &cobra.Command{
	Use:   "music <search terms or URL>",
	Short: "Find and play music with yt-dlp and mpv",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		input := bufio.NewReader(os.Stdin)
		mpvPath, err := player.LookPathTool("mpv")
		if err != nil {
			return fmt.Errorf("mpv is required for music playback; install it and ensure it is on PATH (run 'kamui doctor')")
		}
		ytDLPPath, err := player.LookPathTool("yt-dlp")
		if err != nil {
			return fmt.Errorf("yt-dlp is required for music search; install it and ensure it is on PATH (run 'kamui doctor')")
		}

		playURL := query
		title := query
		radio := false
		var radioURLs []string
		if !isWebURL(query) {
			tracks, err := searchTracks(query, ytDLPPath)
			if err != nil {
				return err
			}
			if len(tracks) == 0 {
				return fmt.Errorf("no music results for %q", query)
			}
			if !tracksHaveArtist(tracks) {
				fmt.Fprint(os.Stderr, "Artist name (leave blank to keep searching): ")
				artist, _ := input.ReadString('\n')
				artist = strings.TrimSpace(artist)
				if artist != "" {
					tracks, err = searchTracks(artist+" "+query, ytDLPPath)
					if err != nil {
						return err
					}
				}
			}
			for i, t := range tracks {
				artist := t.Artist
				if artist == "" {
					artist = "Artist not identified"
				}
				fmt.Fprintf(os.Stderr, "%d. %s — %s\n", i+1, t.Title, artist)
			}
			fmt.Fprint(os.Stderr, "Choose track (1-5, or 0 to cancel): ")
			line, _ := input.ReadString('\n')
			choice, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil || choice < 1 || choice > len(tracks) {
				return fmt.Errorf("music selection cancelled or invalid")
			}
			track := tracks[choice-1]
			if track.ID == "" {
				playURL = track.URL
			} else {
				playURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(track.ID)
			}
			title = track.Title
			fmt.Fprint(os.Stderr, "Play track [p] or start similar-song radio [r]? ")
			mode, _ := input.ReadString('\n')
			radio = strings.EqualFold(strings.TrimSpace(mode), "r")
			if radio {
				if track.ID == "" {
					return fmt.Errorf("radio needs a YouTube track ID")
				}
				radioURLs, err = getRadioURLs(cmd.Context(), ytDLPPath, track)
				if err != nil {
					return err
				}
			}
		}
		label := "audio playback"
		if radio {
			label = fmt.Sprintf("radio (%d tracks queued)", len(radioURLs))
		}
		fmt.Fprintf(os.Stderr, "Starting %s...\n", label)

		if radio {
			// Resolve every queued track up front so mpv receives direct
			// stream URLs with the headers YouTube requires.
			streams := resolveRadioStreams(cmd.Context(), ytDLPPath, radioURLs)
			mpvArgs := append([]string{
				"--no-video",
				"--force-media-title=Kamui Radio",
				"--script-opts-append=ytdl_hook-exclude=googlevideo",
			}, mpvNetworkArgs()...)
			for _, stream := range streams {
				if stream != nil && stream.HeaderFields != "" {
					mpvArgs = append(mpvArgs, "--http-header-fields="+stream.HeaderFields)
					break
				}
			}
			for i, stream := range streams {
				if stream != nil && stream.URL != "" {
					mpvArgs = append(mpvArgs, stream.URL)
				} else {
					mpvArgs = append(mpvArgs, radioURLs[i])
				}
			}
			mpv := exec.CommandContext(cmd.Context(), mpvPath, mpvArgs...)
			mpv.Stdin, mpv.Stdout, mpv.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := mpv.Run(); err != nil {
				fmt.Fprintln(os.Stderr, "Direct radio streams were rejected; retrying with the alternate YouTube client...")
				if err := playRadioPiped(cmd.Context(), mpvPath, ytDLPPath, radioURLs, androidClientArgs()...); err != nil {
					fmt.Fprintln(os.Stderr, "Alternate client failed; retrying through yt-dlp...")
					return playRadioPiped(cmd.Context(), mpvPath, ytDLPPath, radioURLs)
				}
				return nil
			}
			return nil
		}

		// Single track: stream directly from YouTube. yt-dlp resolves the
		// stream URL and its required HTTP headers; mpv does the streaming.
		stream, err := extractAudioStream(cmd.Context(), ytDLPPath, playURL)
		if err != nil {
			return err
		}
		if err := playDirectAudio(cmd.Context(), mpvPath, title, stream); err != nil {
			// Some networks reject the URLs from YouTube's default player
			// client but accept the ones from its Android client. Let yt-dlp
			// download through that client and pipe the audio into mpv.
			fmt.Fprintln(os.Stderr, "Direct stream was rejected; retrying with the alternate YouTube client...")
			if err := playPipedAudio(cmd.Context(), mpvPath, ytDLPPath, playURL, title, androidClientArgs()...); err != nil {
				fmt.Fprintln(os.Stderr, "Alternate client failed; retrying through yt-dlp...")
				return playPipedAudio(cmd.Context(), mpvPath, ytDLPPath, playURL, title)
			}
			return nil
		}
		return nil
	},
}

// playDirectAudio hands a resolved URL and its headers to mpv. It is the
// preferred path because mpv can seek in the stream, but a signed Google URL
// is bound to the IP yt-dlp used. On dual-stack networks mpv may connect over
// the other address family, and Google replies 403.
func playDirectAudio(ctx context.Context, mpvPath, title string, stream *audioStream) error {
	mpvArgs := append([]string{
		"--no-video",
		"--force-media-title=" + title,
		// The URL is already resolved; don't let ytdl_hook fetch it again.
		"--script-opts-append=ytdl_hook-exclude=googlevideo",
	}, mpvNetworkArgs()...)
	if stream.HeaderFields != "" {
		mpvArgs = append(mpvArgs, "--http-header-fields="+stream.HeaderFields)
	}
	mpvArgs = append(mpvArgs, stream.URL)
	mpv := exec.CommandContext(ctx, mpvPath, mpvArgs...)
	mpv.Stdin, mpv.Stdout, mpv.Stderr = os.Stdin, os.Stdout, os.Stderr
	return mpv.Run()
}

// playPipedAudio lets yt-dlp download the audio itself and pipe it into mpv.
// yt-dlp then uses the same network path it used to sign the media URL, so an
// IPv4/IPv6 mismatch cannot invalidate the request. Seeking is unavailable on
// this path, but playback works on networks where ffmpeg cannot fetch the URL.
func playPipedAudio(ctx context.Context, mpvPath, ytDLPPath, pageURL, title string, ytDLPExtra ...string) error {
	args := append([]string{
		"--no-update", "--no-warnings", "--no-playlist",
	}, ytDLPNetworkArgs()...)
	args = append(args, ytDLPExtra...)
	args = append(args, "-f", "bestaudio/best", "-o", "-", "--", pageURL)
	ydl := exec.CommandContext(ctx, ytDLPPath, args...)
	stdout, err := ydl.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open yt-dlp output: %w", err)
	}
	var ydlErr bytes.Buffer
	ydl.Stderr = &ydlErr

	mpvArgs := append([]string{
		"--no-video",
		"--force-media-title=" + title,
	}, mpvNetworkArgs()...)
	mpvArgs = append(mpvArgs, "-")
	mpv := exec.CommandContext(ctx, mpvPath, mpvArgs...)
	mpv.Stdin = stdout
	mpv.Stdout, mpv.Stderr = os.Stdout, os.Stderr
	if err := mpv.Start(); err != nil {
		return fmt.Errorf("start mpv: %w", err)
	}
	downloadErr := ydl.Run()
	playErr := mpv.Wait()
	if downloadErr != nil {
		detail := strings.TrimSpace(ydlErr.String())
		if detail != "" {
			return fmt.Errorf("yt-dlp audio stream failed: %s", detail)
		}
		return fmt.Errorf("yt-dlp audio stream failed: %w", downloadErr)
	}
	return playErr
}

func playRadioPiped(ctx context.Context, mpvPath, ytDLPPath string, urls []string, ytDLPExtra ...string) error {
	for _, pageURL := range urls {
		if err := playPipedAudio(ctx, mpvPath, ytDLPPath, pageURL, "Kamui Radio", ytDLPExtra...); err != nil {
			return err
		}
	}
	return nil
}

// androidClientArgs asks yt-dlp to use YouTube's Android player client. It is
// only a fallback: that client exposes fewer audio-only formats, but its media
// URLs are accepted on networks where the default client's URLs get a 403.
func androidClientArgs() []string {
	return []string{"--extractor-args", "youtube:player_client=android"}
}

// ytDLPNetworkArgs and mpvNetworkArgs let users on restricted networks route
// both extraction and playback through a proxy (for example a VPN's HTTP
// proxy). Set KAMUI_PROXY to http://host:port or socks5://host:port.
func ytDLPNetworkArgs() []string {
	proxy := strings.TrimSpace(os.Getenv("KAMUI_PROXY"))
	if proxy == "" {
		return nil
	}
	return []string{"--proxy=" + proxy}
}

func mpvNetworkArgs() []string {
	proxy := strings.TrimSpace(os.Getenv("KAMUI_PROXY"))
	if proxy == "" {
		return nil
	}
	return []string{"--http-proxy=" + proxy}
}

// audioStream is a resolved media URL plus the headers mpv must send when
// streaming it. YouTube's googlevideo URLs are rejected without them.
type audioStream struct {
	URL          string
	HeaderFields string
}

// extractAudioStream asks yt-dlp for the best audio URL and its HTTP headers,
// then converts those headers into mpv's comma-separated --http-header-fields
// format. Comma-containing values are reduced to their first token because
// mpv splits the option on commas.
func extractAudioStream(ctx context.Context, ytDLPPath, pageURL string) (*audioStream, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	args := append([]string{"--no-update", "--no-warnings", "--no-playlist"}, ytDLPNetworkArgs()...)
	args = append(args, "-J", "-f", "bestaudio/best", pageURL)
	cmd := exec.CommandContext(ctx, ytDLPPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, fmt.Errorf("yt-dlp extraction failed: %s", detail)
		}
		return nil, fmt.Errorf("yt-dlp extraction failed: %w", err)
	}

	var info struct {
		URL         string            `json:"url"`
		HTTPHeaders map[string]string `json:"http_headers"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("parse yt-dlp info: %w", err)
	}
	if info.URL == "" {
		return nil, fmt.Errorf("yt-dlp returned no audio URL")
	}

	fields := make([]string, 0, len(info.HTTPHeaders))
	for _, key := range []string{"User-Agent", "Accept", "Accept-Language", "Sec-Fetch-Mode", "Referer", "Origin"} {
		value, ok := info.HTTPHeaders[key]
		if !ok || value == "" {
			continue
		}
		if strings.Contains(value, ",") {
			if key == "Accept" {
				value = "*/*"
			} else {
				value = strings.TrimSpace(strings.Split(value, ",")[0])
			}
		}
		fields = append(fields, key+": "+value)
	}
	return &audioStream{URL: info.URL, HeaderFields: strings.Join(fields, ",")}, nil
}

// resolveRadioStreams resolves radio queue entries in parallel, falling back
// to the original watch URL when extraction fails.
func resolveRadioStreams(ctx context.Context, ytDLPPath string, urls []string) []*audioStream {
	streams := make([]*audioStream, len(urls))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, pageURL := range urls {
		wg.Add(1)
		go func(i int, pageURL string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			stream, err := extractAudioStream(ctx, ytDLPPath, pageURL)
			if err == nil {
				streams[i] = stream
			}
		}(i, pageURL)
	}
	wg.Wait()
	return streams
}

type musicTrack struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Artist   string `json:"artist"`
	Uploader string `json:"uploader"`
	Channel  string `json:"channel"`
}

func searchTracks(query, ytDLPPath string) ([]musicTrack, error) {
	fmt.Fprintf(os.Stderr, "Searching YouTube for %q...\n", query)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	args := append([]string{"--no-warnings"}, ytDLPNetworkArgs()...)
	args = append(args, "--flat-playlist", "--dump-single-json", "ytsearch5:"+query)
	command := exec.CommandContext(ctx, ytDLPPath, args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return nil, fmt.Errorf("music search failed: %s", detail)
		}
		return nil, fmt.Errorf("music search failed: %w", err)
	}
	var found struct {
		Entries []musicTrack `json:"entries"`
	}
	if err := json.Unmarshal(out, &found); err != nil {
		return nil, fmt.Errorf("parse yt-dlp music results: %w", err)
	}
	if len(found.Entries) > 5 {
		found.Entries = found.Entries[:5]
	}
	for i := range found.Entries {
		if found.Entries[i].Artist == "" {
			found.Entries[i].Artist = found.Entries[i].Uploader
		}
		if found.Entries[i].Artist == "" {
			found.Entries[i].Artist = found.Entries[i].Channel
		}
	}
	return found.Entries, nil
}

func tracksHaveArtist(tracks []musicTrack) bool {
	if len(tracks) == 0 {
		return false
	}
	for _, t := range tracks {
		if strings.TrimSpace(t.Artist) == "" {
			return false
		}
	}
	return true
}

// getRadioURLs expands YouTube's song radio mix into a finite queue so mpv
// plays the recommended tracks one after another instead of treating the mix
// page as a single video.
func getRadioURLs(parent context.Context, ytDLPPath string, seed musicTrack) ([]string, error) {
	fmt.Fprintf(os.Stderr, "Loading similar-song radio for %q...\n", seed.Title)
	values := url.Values{}
	values.Set("v", seed.ID)
	values.Set("list", "RD"+seed.ID)
	mixURL := "https://www.youtube.com/watch?" + values.Encode()
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	args := append([]string{"--no-warnings", "--no-update"}, ytDLPNetworkArgs()...)
	args = append(args, "--flat-playlist", "--playlist-end", "20", "--dump-single-json", "--", mixURL)
	command := exec.CommandContext(ctx, ytDLPPath, args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	var parsed struct {
		Entries []musicTrack `json:"entries"`
	}
	if err == nil {
		err = json.Unmarshal(out, &parsed)
	}
	mixErr := err
	queued := make([]string, 0, 15)
	seen := make(map[string]struct{})
	if err == nil {
		for _, entry := range parsed.Entries {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				continue
			}
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			queued = append(queued, "https://www.youtube.com/watch?v="+url.QueryEscape(id))
			if len(queued) == cap(queued) {
				break
			}
		}
	}
	if len(queued) >= 2 {
		return queued, nil
	}

	// A generated mix is occasionally unavailable. Use a similar-song search
	// as a fallback and omit the selected seed so radio continues with others.
	query := "similar songs to " + seed.Title
	if seed.Artist != "" {
		query += " by " + seed.Artist
	}
	fallback, searchErr := searchTracks(query, ytDLPPath)
	for _, track := range fallback {
		if track.ID == "" || track.ID == seed.ID {
			continue
		}
		if _, exists := seen[track.ID]; exists {
			continue
		}
		seen[track.ID] = struct{}{}
		queued = append(queued, "https://www.youtube.com/watch?v="+url.QueryEscape(track.ID))
		if len(queued) == 10 {
			break
		}
	}
	if len(queued) > 0 {
		return queued, nil
	}
	if searchErr != nil {
		if mixErr != nil {
			return nil, fmt.Errorf("could not load YouTube radio mix (%v), and similar-song search failed: %w", mixErr, searchErr)
		}
		return nil, fmt.Errorf("YouTube radio returned too few tracks, and similar-song search failed: %w", searchErr)
	}
	if detail := strings.TrimSpace(stderr.String()); detail != "" {
		return nil, fmt.Errorf("could not load a radio queue: %s", detail)
	}
	return nil, fmt.Errorf("YouTube returned no similar tracks for %q", seed.Title)
}

func isWebURL(value string) bool {
	u, err := url.ParseRequestURI(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func init() { rootCmd.AddCommand(musicCmd) }
