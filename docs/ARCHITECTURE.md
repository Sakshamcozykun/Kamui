# Architecture

Kamui is a Go CLI. `main.go` runs the self-update check and then `cmd.Execute`. The `cmd/` package holds the Cobra commands and connects the packages under `internal/`.

With no arguments, `kamui` prints a welcome screen. A bare argument that is neither a subcommand nor a near-miss typo of one is treated as a title and goes to `selectQuery`.

## Pipelines

```mermaid
flowchart TD
    subgraph META["1. Metadata"]
        TITLE["title"] --> ISEARCH["imdb.Client.Search<br/>IMDb suggestion API"]
        ISEARCH --> DETAILS["imdb.Client.Details<br/>OMDb"]
    end

    subgraph CAT["2. Catalogue search"]
        WIKI["fmhy.Client.Fetch<br/>FMHY wiki"] --> PARSE["fmhy.Parse and fmhy.Dedupe<br/>plus extras.Sources"]
        PARSE --> PROBE["aliveSources<br/>probe.Load / probe.Run"]
        PROBE --> SEARCH["search.Run<br/>parallel HTTP search"]
    end

    subgraph PLAYBACK["3. Playback"]
        NATIVE["movie.Resolve<br/>vidsrc.sh + local HLS proxy"] -->|"local URL"| PLAY["player.Play"]
        EXTRACT["player.Extract<br/>yt-dlp -g"] -->|"stream URL"| PLAY
        INPUT["kamui stream URL"] --> REGISTRY["stream.Registry.Resolve"]
        REGISTRY -->|"direct media"| PLAY
        REGISTRY -->|"supported platform"| PAGE["player.PlayPage<br/>mpv yt-dlp hook"]
        PLAY --> MPV["mpv"]
        PAGE --> MPV
    end

    DETAILS -->|"kamui play: IMDb ID"| NATIVE
    DETAILS -->|"bare title: movie title"| SEARCH
    SEARCH -->|"link-printing commands"| LINKS["printed links"]
    NATIVE -->|"play: resolve or playback failed"| WIKI
    SEARCH -->|"play fallback results"| EXTRACT 
```

`internal/adapter` (VidSrc, 2Embed, VidLink) is not part of any runtime path. `kamui play` uses `internal/movie`, and only `kamui stream` uses `stream.Registry`.

### Metadata

1. `imdb.Client.Search` calls IMDb's suggestion API, which needs no key. It keeps `tt` IDs and moves exact and prefix title matches to the front.
2. `imdb.Client.Details` calls OMDb for the rating, runtime, genre, plot and poster. The key comes from `OMDB_API_KEY`, then `config.json`. A failure here is reported and the command continues.
3. `printMovieCard` prints the result. Posters are rendered with `goimg`.

`kamui "title"`, `kamui play` and `kamui library play` use this pipeline. `kamui search` and `kamui select` send the typed title straight to site search. An IMDb search failure stops `play`, while a bare title carries on with the typed text.

### Catalogue search

1. `loadDoc` (`cmd/common.go`) fetches a wiki page with `fmhy.Client.Fetch`, runs `fmhy.Parse` and `fmhy.Dedupe` (by host), then appends the `extras.Sources()` entries whose hosts are not already listed.
2. `loadSources` loads `video.md` and drops non-media hosts such as `github.com` and `imdb.com`. `loadReadingSources` loads `reading.md`.
3. `aliveSources` (`cmd/search.go`) keeps only sources whose probe status is `alive`. The other statuses are `blocked`, `dead` and `unknown`.
4. `search.Run` searches the sites concurrently. For each site it tries common search URL shapes, then homepage links and embedded JSON, discovered search forms or templates, and P-Stream APIs. It keeps same-host links whose titles match, sorts them by score, deduplicates by host (unless `NoDedupe`) and applies `Limit`. It returns results and per-site `Attempt` records for `--debug`.

The callers configure the search differently:

| Caller | Sources and cap | Workers | Per-request timeout | Result limit |
| --- | --- | --- | --- | --- |
| `kamui "title"` | video, `--max` (`0` = all), starred then waves of 100 | 24 | 3 s, retry 15 s | top 5 shown after movie filter |
| `kamui play` fallback | video, `--max` (`0` = all), starred then waves of 100 | 32 | 3 s, retry 15 s | 10 |
| `kamui search` | video, `--section` and `--max` (`0` = all), starred then waves of 100 | `--workers` (32) | `--timeout` (8 s), retry 15 s | `--limit` (25) |
| `kamui select` | video, `--max` (`0` = all), starred then waves of 100 | 12 | 8 s, retry 15 s | 20 |
| `kamui anime --links` and anime fallback | anime sections, `--max` (60) | `--workers` (16) | `--timeout` (8 s) | `--limit` (25) |
| `kamui book` | book sections, `--max` (80) | `--workers` (16) | `--timeout` (8 s) | `--limit` (25) |
| `kamui manga --links` | manga and comic sections, `--max` (80) | `--workers` (16) | `--timeout` (15 s) | `--limit` (15) |

- Rows marked with a retry run it only when the first pass finds nothing. It searches the whole capped set, including sites that are not `alive`.
- For `anime`, `book` and `manga`, `--max` limits wiki entries only. Matching extras are always kept.
- The bare-title path filters results by title and year (`filterByMovie`), when a movie was identified, before `search.DedupeByHost`.
- `book` uses its own search paths, a browser user agent and loose matching. `book` and `manga --links` also filter out non-content and metadata hosts.

### Playback

`kamui play`:

1. `movie.Resolve` runs the providers in `providerFactories`. The only one is vidsrc.sh. It follows the embed and player pages to a stream API, decrypts protected URLs with a WebAssembly module (through `wazero`), and serves the HLS stream through a proxy on `127.0.0.1`.
2. `player.Play` runs `mpv` on the proxy URL.
3. If resolving or playback fails, the catalogue search runs. Results are tried in order with `player.Extract` (`yt-dlp -g`) and `player.Play` until one plays. Each failure prints a browser link.

Of the play flags, `--max` and `--subtitle` take effect. `--workers`, `--timeout`, `--pick` and `--debug` are registered, but `playQuery` does not read them.

`kamui stream <url>`:

1. `stream.Registry.Resolve` takes the first matching resolver: direct media (by file extension), then YouTube, Vimeo, Twitch and Dailymotion (by host).
2. Direct media goes to `player.Play`. Everything else goes to `player.PlayPage`, which lets `mpv`'s yt-dlp hook resolve the page.

### Other native paths

- **Anime:** `anime.Client` searches and resolves episodes from miruro.cx, and `player.Binge` plays them in one `mpv` window over JSON IPC, preparing the next episode in the background. `watch.History` stores progress. When the site cannot serve the request, `cmd` falls back to the anime link search. `--print` and `--m3u` output stream URLs instead of playing.
- **Manga:** `manga.Search` queries MangaDex, MangaPill and MangaKatana. Chapters open in a browser reader served on `127.0.0.1`, or in the terminal with `--terminal`.
- **Music:** `yt-dlp` finds tracks and `player.PlayAudio` plays them, with `internal/visualizer` drawing the display. Radio queues and the saved position persist under `music.queue` in `library.json` via `library.Store` for `kamui music --resume`.

## Package map

| Package | Key types and functions | Responsibility |
| --- | --- | --- |
| `cmd` | `Execute`, `playQuery`, `selectQuery`, `aliveSources` | Commands, routing, prompts, output, manga reader, opening the default browser |
| `internal/fmhy` | `fmhy.Client`, `Source`, `Parse`, `Dedupe` | Fetch, cache and parse the wiki |
| `internal/extras` | `Sources`, `IsExtra` | Curated sources from outside FMHY |
| `internal/probe` | `probe.Run`, `probe.Load`, `probe.Save`, `Result`, `Snapshot` | Reachability checks and their cache |
| `internal/search` | `search.Run`, `Config`, `Result`, `Attempt`, `TitleMatches` | Site search, matching, ranking, dedupe |
| `internal/imdb` | `imdb.Client`, `Movie`, `SetAPIKey` | IMDb suggestions, OMDb details, OMDb key |
| `internal/movie` | `movie.Resolve`, `Target`, `Playback`, `Provider` | Native movie streams for `play` |
| `internal/stream` | `stream.Registry`, `Resolver`, `DirectMedia`, `YtDlpPlatform` | URL resolvers for `stream` |
| `internal/player` | `Play`, `player.PlayPage`, `Extract`, `Binge`, `PlayAudio`, `LookPathTool` | `mpv` and `yt-dlp` control |
| `internal/library` | `library.Open`, `library.Store` (`Add`, `Remove`, `List`, `MusicQueue`, `SaveMusicQueue`, `SetMusicQueuePosition`) | Watchlist, title history, and `music.queue` |
| `internal/watch` | `History`, `Load`, `Path` | Anime progress, player tweaks, volume |
| `internal/anime` | `anime.Client` (`Search`, `Load`, `Resolve`) | miruro.cx client |
| `internal/manga` | `Provider`, `Search`, `DefaultProviders` | Manga providers |
| `internal/picker` | `UI`, `New` | Interactive prompts |
| `internal/visualizer` | `Renderer`, `State` | Terminal music visualizer |
| `internal/selfupdate` | `AutoUpdate`, `BuildCommit` | Replaces the executable when a newer release exists |
| `internal/adapter` | `Adapter`, `NewVidSrc`, `NewTwoEmbed`, `NewVidLink` | Embed-page scrapers with no callers outside the package |
| `internal/browser` | `ExtractStream` | Headless Chromium stream capture with no callers outside the package |

## Where data lives

Kamui uses a `kamui` folder inside Go's `os.UserConfigDir()` and `os.UserCacheDir()`.

| OS | Config directory | Cache directory |
| --- | --- | --- |
| Linux | `$XDG_CONFIG_HOME/kamui` or `~/.config/kamui` | `$XDG_CACHE_HOME/kamui` or `~/.cache/kamui` |
| macOS | `~/Library/Application Support/kamui` | `~/Library/Caches/kamui` |
| Windows | `%APPDATA%\kamui` | `%LOCALAPPDATA%\kamui` |

Config directory:

- `config.json`: the OMDb key, written by `kamui poster`.
- `library.json`: the watchlist, title history, and `music.queue` (saved radio queue and position).
- `watch.json`: anime progress, tweaks and volume. `KAMUI_WATCH_FILE` overrides its path.

Cache directory:

| File | Lifetime |
| --- | --- |
| `fmhy/video.md`, `fmhy/reading.md`, plus `.etag` files | No TTL. Each load revalidates with `If-None-Match`. The cached copy is used on `304`, a network error or any other non-`200` status. |
| `probe.json` | 12 hours (`probeTTL`), measured from the snapshot's `Taken` time |
| `manga/*.img` | Manga pages, no expiry. The OS temp directory is the base if there is no user cache directory. |
| `pick-subs.lua`, `skip-chapters.lua` | `mpv` helper scripts, rewritten when their content changes |

How `probe.json` behaves:

- With no fresh snapshot, or with `--refresh`, both `aliveSources` and `kamui probe` probe only the selected sources and replace the file with those results.
- With a fresh snapshot, `aliveSources` probes only the missing hosts, appends them and saves. This resets `Taken` for the whole file.
- `kamui probe` with a fresh snapshot reports missing hosts as `unknown` without probing them.

Other environment variables:

| Variable | Effect |
| --- | --- |
| `KAMUI_MIRURO_URL` | Overrides the anime site's base URL |
| `KAMUI_PROXY` | Proxy passed to `yt-dlp` and `mpv` for music |
| `KAMUI_NO_UPDATE` | Disables self-update |
| `KAMUI_UPDATE_URL` | Overrides the self-update download base |
| `GOIMG_PROTOCOL` | Forces the poster protocol: `sixel`, `kitty`, `iterm2` or `halfblock` |
| `NO_COLOR` | Disables posters, cover art and the music visualizer |

## Extending Kamui

A **catalogue source** is a website that `search.Run` searches. A **stream resolver** turns a URL given to `kamui stream` into something `mpv` can play.

### Add a catalogue source

Add one entry to `categories` in `internal/extras/extras.go`:

```diff
 	{
 		section: "Anime Streaming",
 		entries: []entry{
+			{"Example", "https://anime.example.org/", false},
 			{"9anime", "https://www2.9anime.to/", false},
```

- The last field marks the source as starred, which raises its search score.
- The section decides which category commands see it: `Anime Streaming` for `anime`, `Manga` for `manga --links`, `Light Novels` and `Ebooks` for `book`.
- Extras are appended to both wiki pages, after the wiki entries. The caps on `search`, `select`, `play` and bare titles can therefore cut them off.
- The host must be unique among extras. A host already in the wiki page is skipped.
- Search uses only the URL's scheme and host. No site-specific code is needed, but sites that render results only in the browser may return nothing.

Check it with `go test ./internal/extras` and `kamui search --section "other lists" --debug "<title>"`.

### Add a stream resolver

For a site that `mpv`'s yt-dlp hook already handles, register one line in `NewRegistry` (`internal/stream/resolver.go`):

```diff
 	r.Register(YtDlpPlatform{Label: "Dailymotion", Hosts: []string{"dailymotion.com", "dai.ly"}, YtDLPPath: ytDLPPath})
+	r.Register(YtDlpPlatform{Label: "Example", Hosts: []string{"video.example.com"}, YtDLPPath: ytDLPPath})
 	return r
```

- For other behavior, implement `stream.Resolver` (`Name`, `Match`, `Resolve`) and register it. The first match wins.
- `cmd/stream.go` sends every resolver not named `direct media` to `player.PlayPage`, which requires `yt-dlp`.
- Update the platform names in the unsupported-host error and in `streamCmd`'s help, and add a case to `internal/stream/resolver_test.go`.

A resolver does not affect `kamui play`. A new movie stream source for `play` implements `movie.Provider` and is added to `providerFactories` in `internal/movie/movie.go`.

## Testing

```sh
go test ./...
go vet ./...
go build ./...
```

CI runs `go test ./...` and `go build ./...` on Ubuntu and Windows. It has no step that installs `mpv` or `ffmpeg`.

| Kind | What it covers | What it needs |
| --- | --- | --- |
| Unit tests | Wiki parsing and dedupe, extras, resolver matching, title matching, movie filtering, section selectors, routing, prompts, visualizer, watch history, library store, music queue resume | No network or external program |
| `httptest` servers | Probe, search and P-Stream, IMDb search, movie resolver, anime client, manga providers, manga reader and page cache, self-update, adapter | A local server only |
| Fake `mpv` IPC | `fakeMpv` answers JSON IPC over `net.Pipe` | No `mpv` |
| Fake `mpv` binary | `TestPlayAudioLeavesTerminalToMpvWithoutIPC` re-runs the test binary as an `mpv` without IPC | No `mpv` |
| Dummy executable | `cmd/config_test.go` puts an `mpv` file on `PATH` to test tool detection; it is never run | No `mpv` |
| `mpv` integration | Helper scripts and `Binge` sessions (`session_test.go`), `TestPlayAudioWithMpv` | `mpv`, plus `ffmpeg` for `session_test.go`. Skipped if missing or with `-short`. |
| Live providers | Movie resolver, manga providers, manga browser reader | Network and `KAMUI_LIVE_TEST=1` |
| Live browser | `internal/browser` | Network, Chromium and `KAMUI_BROWSER_LIVE_TEST=1` |

Tests point code at local servers through fields or package variables, such as `imdb`'s `endpoint`, `vidSrcSH.base`, `anime.Client.BaseURL` and a manga provider's `baseURL`. In `cmd`, function variables such as `runTitle`, `animeCatalogue`, `animeBinge` and `browserStart` replace side effects.

There are no direct tests for `fmhy.Client.Fetch`.

New parsing or ranking logic should come with a test.
