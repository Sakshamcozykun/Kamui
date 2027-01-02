package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/sakshamcozykun/kamui/internal/library"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/watch"
	"github.com/spf13/cobra"
)

var (
	musicFavJSONFlag bool
	musicFavAllFlag  bool

	// Package hooks replaced in tests for deterministic offline execution.
	musicLookPath     = player.LookPathTool
	musicSearchTracks = searchTracks
	musicResolveTrack = extractTrackMetadata
	musicPlaySingle   = playSingleTrack
	musicPlayPlaylist = playTrackPlaylist
	musicOpenStore    = library.New
)

var musicCmd = &cobra.Command{
	Use:   "music <search terms or URL>",
	Short: "Find and play music with yt-dlp and mpv",
	Long: `Find and play music or similar-song radio with yt-dlp and mpv.

Playback shows an inline terminal visualizer with live track title,
progress bar, queue position, and optional album art. Pass --viz=false
(or --visualize=false) for the plain now-playing line instead.

Keys during playback:
  space / p   Pause or resume
  n           Next track (radio queue)
  q / Ctrl+C  Quit`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		input := bufio.NewReader(os.Stdin)
		mpvPath, ytDLPPath, err := requireMusicTools()
		if err != nil {
			return err
		}

		playURL := query
		title := query
		coverURL := ""
		radio := false
		var radioTracks []musicTrack
		if !isWebURL(query) {
			tracks, err := searchTracks(cmd.Context(), query, ytDLPPath)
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
					tracks, err = searchTracks(cmd.Context(), artist+" "+query, ytDLPPath)
					if err != nil {
						return err
					}
				}
			}
			printTrackTable(os.Stderr, tracks)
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
				coverURL = youtubeThumbnailURL(track.ID)
			}
			title = trackLabel(track)
			fmt.Fprint(os.Stderr, "Play track [p] or start similar-song radio [r]? ")
			mode, _ := input.ReadString('\n')
			radio = strings.EqualFold(strings.TrimSpace(mode), "r")
			if radio {
				if track.ID == "" {
					return fmt.Errorf("radio needs a YouTube track ID")
				}
				radioCtx, stopRadio := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				radioTracks, err = getRadioTracks(radioCtx, ytDLPPath, track)
				interrupted := radioCtx.Err() != nil
				stopRadio()
				if interrupted {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		label := "audio playback"
		if radio {
			label = fmt.Sprintf("radio (%d tracks queued)", len(radioTracks))
		}
		fmt.Fprintf(os.Stderr, "Starting %s...\n", label)
		console := player.OpenConsole()
		visualize := shouldVisualize(musicVizFlag, os.Stdout)
		cs := &coverState{}
		if radio {
			return playTrackPlaylist(ctx, mpvPath, ytDLPPath, radioTracks, title, console, visualize, cs)
		}
		return playSingleTrack(ctx, mpvPath, ytDLPPath, playURL, title, coverURL, console, visualize, cs)
	},
}

func requireMusicTools() (mpvPath, ytDLPPath string, err error) {
	mpvPath, err = musicLookPath("mpv")
	if err != nil {
		return "", "", fmt.Errorf("mpv is required for music playback; install it and ensure it is on PATH (run 'kamui doctor')")
	}
	ytDLPPath, err = musicLookPath("yt-dlp")
	if err != nil {
		return "", "", fmt.Errorf("yt-dlp is required for music playback; install it and ensure it is on PATH (run 'kamui doctor')")
	}
	return mpvPath, ytDLPPath, nil
}

func playTrackPlaylist(ctx context.Context, mpvPath, ytDLPPath string, tracks []musicTrack, fallbackTitle string, console *player.Console, visualize bool, cs *coverState) error {
	// Resolve every queued track up front so mpv receives direct stream URLs
	// with the headers YouTube requires.
	streams := resolveRadioStreams(ctx, ytDLPPath, tracks)
	if ctx.Err() != nil {
		return nil
	}
	mpvArgs := append([]string{
		"--no-video",
		"--script-opts-append=ytdl_hook-exclude=googlevideo",
	}, mpvNetworkArgs()...)
	for _, stream := range streams {
		if stream != nil && stream.HeaderFields != "" {
			mpvArgs = append(mpvArgs, "--http-header-fields="+stream.HeaderFields)
			break
		}
	}
	covers := make([]string, len(tracks))
	for i, stream := range streams {
		covers[i] = youtubeThumbnailURL(tracks[i].ID)
		media := tracks[i].URL
		if stream != nil && stream.URL != "" {
			media = stream.URL
		}
		mpvArgs = append(mpvArgs, player.TitledMedia(trackLabel(tracks[i]), media)...)
	}
	var renderer player.AudioRenderer
	if visualize {
		renderer = newVizRenderer(os.Stdout, fallbackTitle, covers, cs)
	}
	outcome, err := player.PlayAudio(ctx, player.AudioOptions{
		MpvPath:  mpvPath,
		Args:     mpvArgs,
		Console:  console,
		Renderer: renderer,
	})
	if outcome == player.AudioQuit || ctx.Err() != nil {
		return nil
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Direct radio streams were rejected; retrying with the alternate YouTube client...")
		if err := playRadioPiped(ctx, mpvPath, ytDLPPath, tracks, console, visualize, cs, androidClientArgs()...); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			fmt.Fprintln(os.Stderr, "Alternate client failed; retrying through yt-dlp...")
			err = playRadioPiped(ctx, mpvPath, ytDLPPath, tracks, console, visualize, cs)
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
	return nil
}

func playSingleTrack(ctx context.Context, mpvPath, ytDLPPath, playURL, title, coverURL string, console *player.Console, visualize bool, cs *coverState) error {
	makeRenderer := func(fallback string) player.AudioRenderer {
		if !visualize {
			return nil
		}
		return newVizRenderer(os.Stdout, fallback, []string{coverURL}, cs)
	}
	// Single track: stream directly from YouTube. yt-dlp resolves the stream
	// URL and its required HTTP headers; mpv does the streaming.
	stream, err := extractAudioStream(ctx, ytDLPPath, playURL)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if title == playURL && stream.Title != "" {
		title = stream.Title // a pasted link has no search result to name it
	}
	if outcome, err := playDirectAudio(ctx, mpvPath, title, stream, console, makeRenderer(title)); outcome == player.AudioQuit || ctx.Err() != nil {
		return nil
	} else if err != nil {
		// Some networks reject the URLs from YouTube's default player client
		// but accept the ones from its Android client. Let yt-dlp download
		// through that client and pipe the audio into mpv.
		fmt.Fprintln(os.Stderr, "Direct stream was rejected; retrying with the alternate YouTube client...")
		opt := player.AudioOptions{
			MpvPath:  mpvPath,
			Console:  console,
			Renderer: makeRenderer(title),
		}
		if outcome, err := playPipedAudio(ctx, ytDLPPath, playURL, title, opt, androidClientArgs()...); outcome == player.AudioQuit || ctx.Err() != nil {
			return nil
		} else if err != nil {
			fmt.Fprintln(os.Stderr, "Alternate client failed; retrying through yt-dlp...")
			opt.Renderer = makeRenderer(title)
			_, err = playPipedAudio(ctx, ytDLPPath, playURL, title, opt)
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
	return nil
}

// playDirectAudio hands a resolved URL and its headers to mpv. It is the
// preferred path because mpv can seek in the stream, but a signed Google URL
// is bound to the IP yt-dlp used. On dual-stack networks mpv may connect over
// the other address family, and Google replies 403.
func playDirectAudio(ctx context.Context, mpvPath, title string, stream *audioStream, console *player.Console, renderer player.AudioRenderer) (player.Outcome, error) {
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
	return player.PlayAudio(ctx, player.AudioOptions{MpvPath: mpvPath, Args: mpvArgs, Console: console, Renderer: renderer})
}

// playPipedAudio lets yt-dlp download the audio itself and pipe it into mpv.
// yt-dlp then uses the same network path it used to sign the media URL, so an
// IPv4/IPv6 mismatch cannot invalidate the request. Seeking is unavailable on
// this path, but playback works on networks where ffmpeg cannot fetch the URL.
// opt carries the player, console and queue position.
func playPipedAudio(ctx context.Context, ytDLPPath, pageURL, title string, opt player.AudioOptions, ytDLPExtra ...string) (player.Outcome, error) {
	ctx, stopDownload := context.WithCancel(ctx)
	defer stopDownload()
	args := append([]string{
		"--no-update", "--no-warnings", "--no-playlist",
	}, ytDLPNetworkArgs()...)
	args = append(args, ytDLPExtra...)
	args = append(args, "-f", "bestaudio/best", "-o", "-", "--", pageURL)
	ydl := exec.CommandContext(ctx, ytDLPPath, args...)
	audio, download, err := os.Pipe()
	if err != nil {
		return player.AudioEnded, fmt.Errorf("open yt-dlp output: %w", err)
	}
	var ydlErr bytes.Buffer
	ydl.Stdout, ydl.Stderr = download, &ydlErr
	err = ydl.Start()
	_ = download.Close()
	if err != nil {
		_ = audio.Close()
		return player.AudioEnded, fmt.Errorf("start yt-dlp: %w", err)
	}

	opt.Args = append([]string{
		"--no-video",
		"--force-media-title=" + title,
	}, mpvNetworkArgs()...)
	opt.Args = append(opt.Args, "-")
	opt.Stdin = audio
	outcome, playErr := player.PlayAudio(ctx, opt)
	_ = audio.Close()
	if outcome != player.AudioEnded {
		// Skipped or stopped by the listener: the rest of the download is not
		// needed, and cutting it short is not an error.
		stopDownload()
		_ = ydl.Wait()
		return outcome, nil
	}
	if err := ydl.Wait(); err != nil {
		detail := strings.TrimSpace(ydlErr.String())
		if detail != "" {
			return outcome, fmt.Errorf("yt-dlp audio stream failed: %s", detail)
		}
		return outcome, fmt.Errorf("yt-dlp audio stream failed: %w", err)
	}
	return outcome, playErr
}

func playRadioPiped(ctx context.Context, mpvPath, ytDLPPath string, tracks []musicTrack, console *player.Console, visualize bool, cs *coverState, ytDLPExtra ...string) error {
	for i, track := range tracks {
		label := trackLabel(track)
		var renderer player.AudioRenderer
		if visualize {
			renderer = newVizRenderer(os.Stdout, label, []string{youtubeThumbnailURL(track.ID)}, cs)
		}
		outcome, err := playPipedAudio(ctx, ytDLPPath, track.URL, label, player.AudioOptions{
			MpvPath:  mpvPath,
			Console:  console,
			Renderer: renderer,
			Track:    i + 1,
			Tracks:   len(tracks),
		}, ytDLPExtra...)
		if err != nil {
			return err
		}
		if outcome == player.AudioQuit {
			return nil
		}
		if renderer != nil && (outcome == player.AudioNext || i < len(tracks)-1) {
			renderer.Clear()
		}
	}
	return nil
}

// trackLabel names a track in the player: "Artist - Title", or only the title
// when it already names the artist. Many uploads are titled "Artist - Title"
// while the uploader is somebody else.
func trackLabel(t musicTrack) string {
	title := strings.TrimSpace(t.Title)
	artist := strings.TrimSpace(t.Artist)
	for _, fallback := range []string{t.Uploader, t.Channel} {
		if artist == "" {
			artist = strings.TrimSpace(fallback)
		}
	}
	artist = strings.TrimSuffix(artist, " - Topic")
	switch {
	case title == "":
		return "Kamui Radio"
	case artist == "" || strings.Contains(title, " - ") || strings.Contains(strings.ToLower(title), strings.ToLower(artist)):
		return title
	}
	return artist + " - " + title
}

// unknownTrackField marks a table value that yt-dlp did not report.
const unknownTrackField = "—"

// printTrackTable writes the numbered track chooser.
func printTrackTable(out io.Writer, tracks []musicTrack) {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "#\tDURATION\tTITLE\tCHANNEL")
	for i, t := range tracks {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", i+1, trackDuration(t.Duration), trackCell(t.Title, 64), trackCell(trackChannel(t), 32))
	}
	_ = w.Flush()
}

// trackDuration formats a length in seconds as m:ss or h:mm:ss. A missing or
// zero length is unknown.
func trackDuration(seconds float64) string {
	if seconds < 1 {
		return unknownTrackField
	}
	return watch.Clock(seconds)
}

// trackChannel names who published a track, without YouTube's " - Topic"
// suffix. It is empty when yt-dlp named nobody.
func trackChannel(t musicTrack) string {
	for _, name := range []string{t.Channel, t.Uploader, t.Artist} {
		if name = strings.TrimSpace(name); name != "" {
			return strings.TrimSuffix(name, " - Topic")
		}
	}
	return ""
}

// trackCell fits a value into a table cell and marks an empty one as unknown.
func trackCell(value string, width int) string {
	if value = clipText(value, width); value == "" {
		return unknownTrackField
	}
	return value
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
	Title        string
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
		Title       string            `json:"title"`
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
	return &audioStream{URL: info.URL, Title: info.Title, HeaderFields: strings.Join(fields, ",")}, nil
}

// resolveRadioStreams resolves radio queue entries in parallel, falling back
// to the original watch URL when extraction fails.
func resolveRadioStreams(ctx context.Context, ytDLPPath string, tracks []musicTrack) []*audioStream {
	streams := make([]*audioStream, len(tracks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, track := range tracks {
		wg.Add(1)
		go func(i int, pageURL string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			stream, err := extractAudioStream(ctx, ytDLPPath, pageURL)
			if err == nil {
				streams[i] = stream
			}
		}(i, track.URL)
	}
	wg.Wait()
	return streams
}

type musicTrack struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	URL        string           `json:"url"`
	Artist     string           `json:"artist"`
	Uploader   string           `json:"uploader"`
	Channel    string           `json:"channel"`
	Duration   float64          `json:"duration"`   // seconds; zero when unknown
	ViewCount  float64          `json:"view_count"` // zero when unknown
	Thumbnails []musicThumbnail `json:"thumbnails"`
}

type musicThumbnail struct {
	URL    string  `json:"url"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func searchTracks(parent context.Context, query, ytDLPPath string) ([]musicTrack, error) {
	if parent == nil {
		parent = context.Background()
	}
	fmt.Fprintf(os.Stderr, "Searching YouTube for %q...\n", query)
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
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
	return parseMusicSearch(out)
}

// parseMusicSearch decodes yt-dlp's flat search JSON, keeping the first five
// entries and filling in a missing artist from the uploader or channel.
func parseMusicSearch(data []byte) ([]musicTrack, error) {
	var found struct {
		Entries []musicTrack `json:"entries"`
	}
	if err := json.Unmarshal(data, &found); err != nil {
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

// getRadioTracks expands YouTube's song radio mix into a finite queue so mpv
// plays the recommended tracks one after another instead of treating the mix
// page as a single video.
func getRadioTracks(parent context.Context, ytDLPPath string, seed musicTrack) ([]musicTrack, error) {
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
	queued := make([]musicTrack, 0, 15)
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
			entry.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
			queued = append(queued, entry)
			if len(queued) == cap(queued) {
				break
			}
		}
	}
	if len(queued) >= 2 {
		return queued, nil
	}

	if parent.Err() != nil {
		return nil, parent.Err()
	}
	// A generated mix is occasionally unavailable. Use a similar-song search
	// as a fallback and omit the selected seed so radio continues with others.
	query := "similar songs to " + seed.Title
	if seed.Artist != "" {
		query += " by " + seed.Artist
	}
	fallback, searchErr := searchTracks(parent, query, ytDLPPath)
	for _, track := range fallback {
		if track.ID == "" || track.ID == seed.ID {
			continue
		}
		if _, exists := seen[track.ID]; exists {
			continue
		}
		seen[track.ID] = struct{}{}
		track.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(track.ID)
		queued = append(queued, track)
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

func extractTrackMetadata(ctx context.Context, ytDLPPath, pageURL string) (musicTrack, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	args := append([]string{"--no-update", "--no-warnings", "--no-playlist"}, ytDLPNetworkArgs()...)
	args = append(args, "--dump-single-json", "--", pageURL)
	cmd := exec.CommandContext(ctx, ytDLPPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return musicTrack{}, fmt.Errorf("yt-dlp metadata lookup failed: %s", detail)
		}
		return musicTrack{}, fmt.Errorf("yt-dlp metadata lookup failed: %w", err)
	}
	return parseTrackMetadata(out, pageURL)
}

func parseTrackMetadata(data []byte, fallbackURL string) (musicTrack, error) {
	var raw struct {
		ID         string  `json:"id"`
		Title      string  `json:"title"`
		WebpageURL string  `json:"webpage_url"`
		URL        string  `json:"url"`
		Artist     string  `json:"artist"`
		Uploader   string  `json:"uploader"`
		Channel    string  `json:"channel"`
		Duration   float64 `json:"duration"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return musicTrack{}, fmt.Errorf("parse yt-dlp track metadata: %w", err)
	}
	track := musicTrack{
		ID: strings.TrimSpace(raw.ID), Title: strings.TrimSpace(raw.Title),
		Artist: strings.TrimSpace(raw.Artist), Uploader: strings.TrimSpace(raw.Uploader),
		Channel: strings.TrimSpace(raw.Channel), Duration: raw.Duration,
	}
	if track.Artist == "" {
		track.Artist = track.Uploader
	}
	if track.Artist == "" {
		track.Artist = track.Channel
	}
	switch {
	case strings.TrimSpace(raw.WebpageURL) != "":
		track.URL = strings.TrimSpace(raw.WebpageURL)
	case strings.TrimSpace(fallbackURL) != "":
		track.URL = strings.TrimSpace(fallbackURL)
	case track.ID != "":
		track.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(track.ID)
	default:
		track.URL = strings.TrimSpace(raw.URL)
	}
	if track.ID == "" {
		track.ID = library.YoutubeIDFromURL(track.URL)
	}
	return track, nil
}

var musicFavoritesCmd = &cobra.Command{
	Use:     "favorites",
	Aliases: []string{"favourites"},
	Short:   "Manage your favourite music tracks",
}

var musicFavoritesAddCmd = &cobra.Command{
	Use:   "add <search terms or URL>",
	Short: "Save a music track to your favourites",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runMusicFavoritesAdd,
}

var musicFavoritesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List your favourite music tracks",
	Args:  cobra.NoArgs,
	RunE:  runMusicFavoritesList,
}

var musicFavoritesPlayCmd = &cobra.Command{
	Use:   "play [index or title]",
	Short: "Play a saved favourite track or queue all favourites",
	Args:  cobra.ArbitraryArgs,
	RunE:  runMusicFavoritesPlay,
}

func runMusicFavoritesAdd(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return fmt.Errorf("usage: kamui music favorites add <search terms or URL>")
	}
	store, err := musicOpenStore()
	if err != nil {
		return err
	}
	if _, err := store.MusicFavorites(); err != nil {
		return err
	}
	ytDLPPath, err := musicLookPath("yt-dlp")
	if err != nil {
		return fmt.Errorf("yt-dlp is required to look up music tracks; install it and ensure it is on PATH (run 'kamui doctor')")
	}

	var chosen musicTrack
	if isWebURL(query) {
		chosen, err = musicResolveTrack(cmd.Context(), ytDLPPath, query)
		if err != nil {
			return err
		}
	} else {
		tracks, err := musicSearchTracks(cmd.Context(), query, ytDLPPath)
		if err != nil {
			return err
		}
		if len(tracks) == 0 {
			return fmt.Errorf("no music results for %q", query)
		}
		printTrackTable(os.Stderr, tracks)
		fmt.Fprintf(os.Stderr, "Choose track (1-%d, or 0 to cancel): ", len(tracks))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		choice, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || choice < 1 || choice > len(tracks) {
			return fmt.Errorf("music selection cancelled or invalid")
		}
		chosen = tracks[choice-1]
	}

	added, err := store.AddMusicFavorite(toLibraryTrack(chosen))
	if err != nil {
		return err
	}
	if !added {
		fmt.Fprintf(os.Stderr, "Already in favorites: %s\n", trackLabel(chosen))
		return nil
	}
	fmt.Fprintf(os.Stderr, "Added to favorites: %s\n", trackLabel(chosen))
	return nil
}

func runMusicFavoritesList(_ *cobra.Command, _ []string) error {
	store, err := musicOpenStore()
	if err != nil {
		return err
	}
	favs, err := store.MusicFavorites()
	if err != nil {
		return err
	}
	if musicFavJSONFlag {
		return printMusicFavoritesJSON(favs)
	}
	if len(favs) == 0 {
		fmt.Fprintln(os.Stderr, "No saved music favorites.")
		return nil
	}
	tracks := make([]musicTrack, 0, len(favs))
	for _, f := range favs {
		tracks = append(tracks, fromLibraryTrack(f.MusicTrack))
	}
	printTrackTable(os.Stdout, tracks)
	return nil
}

func printMusicFavoritesJSON(favs []library.MusicFavorite) error {
	type favoriteJSON struct {
		ID       string  `json:"id"`
		Title    string  `json:"title"`
		URL      string  `json:"url"`
		Artist   string  `json:"artist"`
		Channel  string  `json:"channel"`
		Duration float64 `json:"duration"`
		Added    string  `json:"added"`
	}
	out := make([]favoriteJSON, 0, len(favs))
	for _, f := range favs {
		added := ""
		if !f.Added.IsZero() {
			added = f.Added.UTC().Format(time.RFC3339)
		}
		out = append(out, favoriteJSON{
			ID: f.ID, Title: f.Title, URL: f.URL,
			Artist: f.Artist, Channel: f.Channel, Duration: f.Duration,
			Added: added,
		})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func runMusicFavoritesPlay(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if musicFavAllFlag && query != "" {
		return fmt.Errorf("cannot combine --all with a track query")
	}
	store, err := musicOpenStore()
	if err != nil {
		return err
	}
	favs, err := store.MusicFavorites()
	if err != nil {
		return err
	}
	if len(favs) == 0 {
		return fmt.Errorf("no saved music favorites; add one with 'kamui music favorites add'")
	}

	mpvPath, ytDLPPath, err := requireMusicTools()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	console := player.OpenConsole()
	visualize := shouldVisualize(musicVizFlag, os.Stdout)
	cs := &coverState{}

	playAll := func() error {
		playable := make([]musicTrack, 0, len(favs))
		for _, f := range favs {
			t := fromLibraryTrack(f.MusicTrack)
			if trackPageURL(t) != "" {
				t.URL = trackPageURL(t)
				playable = append(playable, t)
			}
		}
		if len(playable) == 0 {
			return fmt.Errorf("no playable URLs or track IDs in music favorites")
		}
		fmt.Fprintf(os.Stderr, "Playing %d favourites...\n", len(playable))
		return musicPlayPlaylist(ctx, mpvPath, ytDLPPath, playable, trackLabel(playable[0]), console, visualize, cs)
	}
	if musicFavAllFlag {
		return playAll()
	}

	var chosen musicTrack
	if query == "" {
		tracks := make([]musicTrack, 0, len(favs))
		for _, f := range favs {
			tracks = append(tracks, fromLibraryTrack(f.MusicTrack))
		}
		printTrackTable(os.Stderr, tracks)
		fmt.Fprintf(os.Stderr, "Choose track (1-%d, 'a' for all, or 0 to cancel): ", len(tracks))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if strings.EqualFold(trimmed, "a") || strings.EqualFold(trimmed, "all") {
			return playAll()
		}
		choice, err := strconv.Atoi(trimmed)
		if err != nil || choice < 1 || choice > len(tracks) {
			return fmt.Errorf("music selection cancelled or invalid")
		}
		chosen = tracks[choice-1]
	} else {
		idx, err := resolveFavoriteMatch(favs, query)
		if err != nil {
			return err
		}
		chosen = fromLibraryTrack(favs[idx].MusicTrack)
	}

	playURL := trackPageURL(chosen)
	if playURL == "" {
		return fmt.Errorf("favorite %q has no URL or track ID", trackLabel(chosen))
	}
	fmt.Fprintf(os.Stderr, "Playing %s...\n", trackLabel(chosen))
	return musicPlaySingle(ctx, mpvPath, ytDLPPath, playURL, trackLabel(chosen), youtubeThumbnailURL(chosen.ID), console, visualize, cs)
}

func resolveFavoriteMatch(favs []library.MusicFavorite, query string) (int, error) {
	query = strings.TrimSpace(query)
	queryID := library.YoutubeIDFromURL(query)
	var matches []int
	for i, f := range favs {
		label := trackLabel(fromLibraryTrack(f.MusicTrack))
		if (f.ID != "" && (f.ID == query || (queryID != "" && f.ID == queryID))) ||
			(f.URL != "" && f.URL == query) ||
			(f.Title != "" && strings.EqualFold(f.Title, query)) ||
			(label != "" && strings.EqualFold(label, query)) {
			matches = append(matches, i)
		}
	}
	if len(matches) == 0 {
		if n, err := strconv.Atoi(query); err == nil && n >= 1 && n <= len(favs) {
			return n - 1, nil
		}
		low := strings.ToLower(query)
		for i, f := range favs {
			label := trackLabel(fromLibraryTrack(f.MusicTrack))
			if strings.Contains(strings.ToLower(f.Title), low) ||
				strings.Contains(strings.ToLower(label), low) ||
				strings.Contains(strings.ToLower(f.Artist), low) ||
				strings.Contains(strings.ToLower(f.Channel), low) {
				matches = append(matches, i)
			}
		}
	}
	if len(matches) == 0 {
		return -1, fmt.Errorf("%q: no matching favorite", query)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	fmt.Fprintf(os.Stderr, "%q matches multiple favorites:\n", query)
	matched := make([]musicTrack, 0, len(matches))
	for _, idx := range matches {
		matched = append(matched, fromLibraryTrack(favs[idx].MusicTrack))
	}
	printTrackTable(os.Stderr, matched)
	return -1, fmt.Errorf("%q matches multiple favorites; be more specific", query)
}

func trackPageURL(t musicTrack) string {
	if id := strings.TrimSpace(t.ID); id != "" {
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
	}
	return strings.TrimSpace(t.URL)
}

func toLibraryTrack(t musicTrack) library.MusicTrack {
	artist := strings.TrimSpace(t.Artist)
	if artist == "" {
		artist = strings.TrimSpace(t.Uploader)
	}
	if artist == "" {
		artist = strings.TrimSpace(t.Channel)
	}
	channel := strings.TrimSpace(t.Channel)
	if channel == "" {
		channel = strings.TrimSpace(t.Uploader)
	}
	pageURL := strings.TrimSpace(t.URL)
	if id := strings.TrimSpace(t.ID); id != "" && (pageURL == "" || strings.Contains(pageURL, "googlevideo.com")) {
		pageURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
	}
	return library.MusicTrack{
		ID: strings.TrimSpace(t.ID), Title: strings.TrimSpace(t.Title),
		URL: pageURL, Artist: artist, Channel: channel, Duration: t.Duration,
	}
}

func fromLibraryTrack(t library.MusicTrack) musicTrack {
	pageURL := t.URL
	if pageURL == "" && t.ID != "" {
		pageURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(t.ID)
	}
	return musicTrack{
		ID: t.ID, Title: t.Title, URL: pageURL,
		Artist: t.Artist, Uploader: t.Channel, Channel: t.Channel, Duration: t.Duration,
	}
}

func init() {
	musicCmd.Flags().BoolVar(&musicVizFlag, "visualize", true, "Show an inline audio-reactive terminal visualizer and now-playing bar")
	musicCmd.Flags().BoolVar(&musicVizFlag, "viz", true, "Alias for --visualize")
	musicFavoritesListCmd.Flags().BoolVar(&musicFavJSONFlag, "json", false, "Print raw JSON instead of a table")
	musicFavoritesPlayCmd.Flags().BoolVar(&musicFavAllFlag, "all", false, "Play all saved favourites as a queue")
	musicFavoritesPlayCmd.Flags().BoolVar(&musicVizFlag, "visualize", true, "Show an inline audio-reactive terminal visualizer and now-playing bar")
	musicFavoritesPlayCmd.Flags().BoolVar(&musicVizFlag, "viz", true, "Alias for --visualize")
	musicFavoritesCmd.AddCommand(musicFavoritesAddCmd, musicFavoritesListCmd, musicFavoritesPlayCmd)
	musicCmd.AddCommand(musicFavoritesCmd)
	rootCmd.AddCommand(musicCmd)
}
