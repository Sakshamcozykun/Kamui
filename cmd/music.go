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
	musicResumeFlag bool
	musicJSONFlag   bool

	// Package hooks replaced in tests for deterministic offline execution.
	musicLookPath       = player.LookPathTool
	musicSearchTracks   = searchTracks
	musicGetRadioTracks = getRadioTracks
	musicPlayQueue      = playRadioQueue
	musicOpenStore      = library.New
)

var musicCmd = &cobra.Command{
	Use:   "music <search terms or URL>",
	Short: "Find and play music with yt-dlp and mpv",
	Long: `Find and play music or similar-song radio with yt-dlp and mpv.

Radio queues and their position are saved in the library store so you can
pick up where you left off with --resume (or inspect it with --resume --json).

Playback shows an inline terminal visualizer with live track title,
progress bar, queue position, and optional album art. Pass --viz=false
(or --visualize=false) for the plain now-playing line instead.

Keys during playback:
  space / p   Pause or resume
  n           Next track (radio queue)
  q / Ctrl+C  Quit`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		query := strings.TrimSpace(strings.Join(args, " "))
		if musicResumeFlag && query != "" {
			return fmt.Errorf("cannot combine --resume with a search query or URL")
		}
		if musicJSONFlag && !musicResumeFlag {
			return fmt.Errorf("--json requires --resume")
		}
		if musicResumeFlag {
			return resumeMusicQueue(cmd.Context(), musicJSONFlag)
		}
		if query == "" {
			return fmt.Errorf("usage: kamui music <search terms or URL> (or --resume)")
		}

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
			tracks, err := musicSearchTracks(cmd.Context(), query, ytDLPPath)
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
					tracks, err = musicSearchTracks(cmd.Context(), artist+" "+query, ytDLPPath)
					if err != nil {
						return err
					}
					if len(tracks) == 0 {
						return fmt.Errorf("no music results for %q", artist+" "+query)
					}
				}
			}
			printTrackTable(os.Stderr, tracks)
			fmt.Fprintf(os.Stderr, "Choose track (1-%d, or 0 to cancel): ", len(tracks))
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
				radioTracks, err = musicGetRadioTracks(radioCtx, ytDLPPath, track)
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
		makeRenderer := func(fallback string, covers []string) player.AudioRenderer {
			if !visualize {
				return nil
			}
			return newVizRenderer(os.Stdout, fallback, covers, cs)
		}

		if radio {
			store, storeErr := saveNewMusicQueue(radioTracks)
			if storeErr != nil {
				fmt.Fprintf(os.Stderr, "kamui: could not save radio queue: %v\n", storeErr)
			}
			return playPersistedQueue(ctx, store, mpvPath, ytDLPPath, radioTracks, 0, title, console, visualize, cs)
		}

		// Single track: stream directly from YouTube. yt-dlp resolves the
		// stream URL and its required HTTP headers; mpv does the streaming.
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
		if outcome, err := playDirectAudio(ctx, mpvPath, title, stream, console, makeRenderer(title, []string{coverURL})); outcome == player.AudioQuit || ctx.Err() != nil {
			return nil
		} else if err != nil {
			// Some networks reject the URLs from YouTube's default player
			// client but accept the ones from its Android client. Let yt-dlp
			// download through that client and pipe the audio into mpv.
			fmt.Fprintln(os.Stderr, "Direct stream was rejected; retrying with the alternate YouTube client...")
			opt := player.AudioOptions{
				MpvPath:  mpvPath,
				Console:  console,
				Renderer: makeRenderer(title, []string{coverURL}),
			}
			if outcome, err := playPipedAudio(ctx, ytDLPPath, playURL, title, opt, androidClientArgs()...); outcome == player.AudioQuit || ctx.Err() != nil {
				return nil
			} else if err != nil {
				fmt.Fprintln(os.Stderr, "Alternate client failed; retrying through yt-dlp...")
				opt.Renderer = makeRenderer(title, []string{coverURL})
				_, err = playPipedAudio(ctx, ytDLPPath, playURL, title, opt)
				if ctx.Err() != nil {
					return nil
				}
				return err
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
	_, err := playRadioPipedFrom(ctx, mpvPath, ytDLPPath, tracks, 0, console, visualize, cs, nil, ytDLPExtra...)
	return err
}

func playRadioPipedFrom(ctx context.Context, mpvPath, ytDLPPath string, tracks []musicTrack, startPos int, console *player.Console, visualize bool, cs *coverState, onPos func(int), ytDLPExtra ...string) (player.Outcome, error) {
	if startPos < 0 || startPos >= len(tracks) {
		startPos = 0
	}
	for i := startPos; i < len(tracks); i++ {
		if onPos != nil {
			onPos(i)
		}
		track := tracks[i]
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
			return outcome, err
		}
		if outcome == player.AudioQuit {
			return player.AudioQuit, nil
		}
		if renderer != nil && (outcome == player.AudioNext || i < len(tracks)-1) {
			renderer.Clear()
		}
	}
	return player.AudioEnded, nil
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
			entry.ID = id
			entry.URL = "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
			if entry.Artist == "" {
				entry.Artist = entry.Uploader
			}
			if entry.Artist == "" {
				entry.Artist = entry.Channel
			}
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

func saveNewMusicQueue(tracks []musicTrack) (*library.Store, error) {
	store, err := musicOpenStore()
	if err != nil {
		return nil, err
	}
	out := make([]library.MusicTrack, 0, len(tracks))
	for _, t := range tracks {
		ch := strings.TrimSpace(t.Channel)
		if ch == "" {
			ch = strings.TrimSpace(t.Uploader)
		}
		out = append(out, library.MusicTrack{
			ID: t.ID, Title: t.Title, URL: t.URL,
			Artist: t.Artist, Channel: ch, Duration: t.Duration,
		})
	}
	return store, store.SaveMusicQueue(library.MusicQueue{Tracks: out, Position: 0})
}

func playPersistedQueue(ctx context.Context, store *library.Store, mpvPath, ytDLPPath string, tracks []musicTrack, startPos int, fallbackTitle string, console *player.Console, visualize bool, cs *coverState) error {
	updatePos := func(pos int) {
		if store == nil {
			return
		}
		if err := store.SetMusicQueuePosition(pos); err != nil {
			fmt.Fprintf(os.Stderr, "kamui: could not update radio queue position: %v\n", err)
		}
	}
	return musicPlayQueue(ctx, mpvPath, ytDLPPath, tracks, startPos, fallbackTitle, console, visualize, cs, updatePos, func() { updatePos(0) })
}

func playRadioQueue(ctx context.Context, mpvPath, ytDLPPath string, tracks []musicTrack, startPos int, fallbackTitle string, console *player.Console, visualize bool, cs *coverState, onPos func(int), onComplete func()) error {
	if len(tracks) == 0 {
		return nil
	}
	if startPos < 0 || startPos >= len(tracks) {
		startPos = 0
	}
	// Resolve only from startPos onward so --resume skips already-played tracks.
	streams := resolveRadioStreams(ctx, ytDLPPath, tracks[startPos:])
	if ctx.Err() != nil {
		return nil
	}
	mpvArgs := append([]string{
		"--no-video",
		"--script-opts-append=ytdl_hook-exclude=googlevideo",
	}, mpvNetworkArgs()...)
	if startPos > 0 {
		mpvArgs = append(mpvArgs, "--playlist-start="+strconv.Itoa(startPos))
	}
	for _, stream := range streams {
		if stream != nil && stream.HeaderFields != "" {
			mpvArgs = append(mpvArgs, "--http-header-fields="+stream.HeaderFields)
			break
		}
	}
	radioCovers := make([]string, len(tracks))
	for i, track := range tracks {
		radioCovers[i] = youtubeThumbnailURL(track.ID)
		media := track.URL
		if i >= startPos {
			if stream := streams[i-startPos]; stream != nil && stream.URL != "" {
				media = stream.URL
			}
		}
		mpvArgs = append(mpvArgs, player.TitledMedia(trackLabel(track), media)...)
	}

	currentPos := startPos
	var renderer player.AudioRenderer
	if visualize {
		renderer = newVizRenderer(os.Stdout, fallbackTitle, radioCovers, cs)
	}
	outcome, err := player.PlayAudio(ctx, player.AudioOptions{
		MpvPath:  mpvPath,
		Args:     mpvArgs,
		Console:  console,
		Renderer: renderer,
		OnTrackChange: func(track int) {
			pos := track - 1
			if pos >= 0 && pos < len(tracks) && pos != currentPos {
				currentPos = pos
				if onPos != nil {
					onPos(pos)
				}
			}
		},
	})
	if outcome == player.AudioQuit || ctx.Err() != nil {
		if onPos != nil {
			onPos(currentPos)
		}
		return nil
	}
	if err == nil {
		if onComplete != nil {
			onComplete()
		}
		return nil
	}

	trackPos := func(pos int) {
		currentPos = pos
		if onPos != nil {
			onPos(pos)
		}
	}
	for _, fb := range []struct {
		notice string
		extra  []string
	}{
		{"Direct radio streams were rejected; retrying with the alternate YouTube client...", androidClientArgs()},
		{"Alternate client failed; retrying through yt-dlp...", nil},
	} {
		fmt.Fprintln(os.Stderr, fb.notice)
		outcome, err = playRadioPipedFrom(ctx, mpvPath, ytDLPPath, tracks, currentPos, console, visualize, cs, trackPos, fb.extra...)
		if outcome == player.AudioQuit || ctx.Err() != nil {
			return nil
		}
		if err == nil {
			if onComplete != nil {
				onComplete()
			}
			return nil
		}
	}
	return err
}

func resumeMusicQueue(parent context.Context, asJSON bool) error {
	store, err := musicOpenStore()
	if err != nil {
		return err
	}
	q, ok, err := store.MusicQueue()
	if err != nil {
		return err
	}
	if asJSON {
		return printMusicQueueJSON(q, ok)
	}
	if !ok || len(q.Tracks) == 0 {
		return fmt.Errorf("no saved radio queue to resume; start one with 'kamui music <query>'")
	}

	mpvPath, ytDLPPath, err := requireMusicTools()
	if err != nil {
		return err
	}
	tracks := make([]musicTrack, 0, len(q.Tracks))
	for _, t := range q.Tracks {
		tracks = append(tracks, musicTrack{
			ID: t.ID, Title: t.Title, URL: t.URL,
			Artist: t.Artist, Uploader: t.Channel, Channel: t.Channel, Duration: t.Duration,
		})
	}
	startPos := q.Position
	if startPos < 0 || startPos >= len(tracks) {
		startPos = 0
	}
	fmt.Fprintf(os.Stderr, "Resuming radio at track %d/%d: %s\n", startPos+1, len(tracks), trackLabel(tracks[startPos]))

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return playPersistedQueue(ctx, store, mpvPath, ytDLPPath, tracks, startPos, trackLabel(tracks[startPos]), player.OpenConsole(), shouldVisualize(musicVizFlag, os.Stdout), &coverState{})
}

func printMusicQueueJSON(q library.MusicQueue, ok bool) error {
	type queueJSON struct {
		Position int                  `json:"position"`
		Tracks   []library.MusicTrack `json:"tracks"`
		Updated  string               `json:"updated"`
	}
	out := queueJSON{Tracks: []library.MusicTrack{}}
	if ok {
		out.Position = q.Position
		out.Tracks = q.Tracks
		if !q.Updated.IsZero() {
			out.Updated = q.Updated.UTC().Format(time.RFC3339)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func init() {
	musicCmd.Flags().BoolVar(&musicVizFlag, "visualize", true, "Show an inline audio-reactive terminal visualizer and now-playing bar")
	musicCmd.Flags().BoolVar(&musicVizFlag, "viz", true, "Alias for --visualize")
	musicCmd.Flags().BoolVar(&musicResumeFlag, "resume", false, "Continue the last saved radio queue")
	musicCmd.Flags().BoolVar(&musicJSONFlag, "json", false, "Print the saved radio queue as JSON (with --resume)")
	rootCmd.AddCommand(musicCmd)
}
