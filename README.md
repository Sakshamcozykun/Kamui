# Kamui

**Movies and anime, right from your terminal.**

[![Go CI](https://github.com/sakshamcozykun/Kamui/actions/workflows/ci.yml/badge.svg)](https://github.com/sakshamcozykun/Kamui/actions/workflows/ci.yml)
[![Go version](https://img.shields.io/github/go-mod/go-version/sakshamcozykun/Kamui)](https://github.com/sakshamcozykun/Kamui/blob/main/go.mod)
[![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20Linux%20%7C%20macOS-4c8eda)](#install)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen)](https://github.com/sakshamcozykun/Kamui/issues)

Kamui is a cross-platform Go CLI for watching movies and anime from your
terminal. Look up a film with `kamui "Dune"` for ratings, plot, and a terminal
poster, then play it in `mpv` or open a browser source. For anime, run
`kamui anime "naruto"` to stream episodes natively in your terminal from
[miruro.cx](https://miruro.cx), with sub/dub choice, English subtitles,
automatic next-episode prefetch, and resume support. Its catalogue is adapted
from the community-maintained [FMHY directory](https://fmhy.net), plus a small
set of curated anime, manga, and book lists.

## Movie

`kamui "Dune"` resolves the right release and prints its ratings, runtime,
genres, plot, and poster right in the terminal. From there, play it with `mpv`
or pick a browser source; `kamui play "Dune"` tries playback directly.

<img src="docs/screenshots/movie.png" alt="Kamui showing Dune (2021) metadata and a terminal poster" width="660">

## Anime

`kamui anime "naruto"` plays anime natively in your terminal. Pick a show, sub
or dub, and an episode, and Kamui streams it in `mpv` with English subtitles,
prefetches the next episode, skips openings and endings, and remembers where
you left off.

<img src="docs/screenshots/anime.png" alt="Kamui picking Naruto episode 1 and starting playback in mpv" width="760">

Anime is a first-class command in Kamui:

```sh
kamui anime "naruto"                    # pick a show, audio, and episode; play in mpv
kamui anime "one piece" 1151 --dub      # English dub, one episode
kamui anime "frieren" 12-24 --sub       # a range in one mpv window
kamui anime "one piece" --list          # list episodes and audio options
kamui anime "one piece" 1151 --print    # print direct stream URLs
kamui anime "one piece" 1151- --m3u=op.m3u   # save a playlist instead of playing
kamui anime "one piece" --links         # skip miruro.cx, search anime links
kamui anime                             # continue watching from history
```

`kamui anime "frieren"` searches [miruro.cx](https://miruro.cx), lets you pick
the show, audio language, and episode, then plays it in `mpv`. While an episode
plays, the next one is prepared in the background. Openings and endings marked
as chapters are skipped automatically (press Tab to skip by hand), and chapters
are left alone with `--no-skip`. Your place, volume, and audio/subtitle tweaks
are saved in `watch.json` under Kamui's config folder. Run `kamui anime` with no
title to continue where you left off.

A title with a trailing episode (for example `kamui anime "one piece" 1151`) or
a pasted Miruro watch URL (for example `https://miruro.cx/watch/...?ep=12`)
skips the search picker. The older catalogue flags (`--refresh`, `--workers`,
`--timeout`, `--limit`, `--max`, `--debug`) apply to `--links`/`--json` and to
the fallback search. If miruro.cx is down, has no match, or no stream host will
serve the episode (every mirror is dead or the site rejects the request), Kamui
searches the anime link sources and prints browser links instead.

| Flag | Purpose |
| --- | --- |
| `--sub`, `--dub` | Choose Japanese audio with English subs, or English dub |
| `-e`, `--episode SPEC` | Episode or range: `12`, `12-24`, `12.5`, or `12-` through the newest |
| `--list` | List episodes and exit |
| `--print` | Print stream URLs instead of starting mpv |
| `--m3u[=PATH]` | Write an `.m3u` playlist; bare `--m3u` picks a name |
| `--no-skip` | Keep opening and ending chapters |
| `--links`, `--json` | Search FMHY anime link sources directly instead of streaming |

## Why Kamui

- **Anime streaming built in.** `kamui anime "naruto"` streams from
  `miruro.cx` natively in your terminal through `mpv`: choose sub or dub,
  download English subtitles, prefetch the next episode, skip openings and
  endings, and resume where you left off. If the site is unavailable or has no
  match, Kamui falls back to FMHY anime links.
- **One place for search and playback.** Go from a title to a browser link or a
  playing video without opening five tabs.
- **Know what actually works.** Sources are probed in parallel and cached, so
  dead or blocked sites drop out before you waste time on them.
- **Movie intelligence built in.** IMDb resolution, OMDb ratings, runtime,
  genre, plot, and a poster rendered in the terminal.
- **More than films.** Dedicated `anime`, `manga`, `book`, `pdf`, and `novel`
  commands search only the sources that fit what you are looking for, and
  `kamui anime` can stream episodes, remember your place, and queue the next
  episode for you.
- **Music without leaving the shell.** Search YouTube through `yt-dlp`, pick a
  track, or start a similar-song radio queue.
- **No accounts, no server.** Everything runs locally. The only optional key is
  a free OMDb key for richer metadata.
- **Updates itself.** Each run checks the latest release, verifies the new
  binary's SHA-256, swaps it in, and restarts the command. Set
  `KAMUI_NO_UPDATE=1` to skip the check.
- **Built to be extended.** Small Go packages for the catalogue, probing,
  search, metadata, resolvers, and playback.

## More screenshots

### Pick where to watch

Results are filtered to the selected title and year, then printed as one
browser link per source.

<img src="docs/screenshots/browse.png" alt="Kamui listing browser links for Dune" width="620">

### Play music

`kamui music "pink floyd"` searches YouTube, lists the best matches, and can
play the selected track or queue a similar-song radio mix.

<img src="docs/screenshots/music.png" alt="Kamui music search results for Pink Floyd" width="780">

### Inspect the catalogue

`kamui sources --starred` shows the hand-picked sites, grouped by section.

<img src="docs/screenshots/sources.png" alt="Kamui listing starred sources by section" width="420">

### Check your setup

`kamui doctor` reports which playback tools are available and offers to install
anything missing.

<img src="docs/screenshots/doctor.png" alt="kamui doctor reporting mpv, yt-dlp and ffmpeg as installed" width="640">

## Install

Kamui needs Go 1.26 or newer.

### Windows

Install Go from [go.dev/dl](https://go.dev/dl/), reopen PowerShell, then:

```powershell
git clone https://github.com/sakshamcozykun/Kamui
cd Kamui
Set-ExecutionPolicy -Scope Process Bypass
.\scripts\setup.ps1
```

The setup script installs Kamui and asks which features you want. Movie search
and browser links work without extra tools. Choosing terminal movie playback,
YouTube streaming, or music/radio installs `mpv`, `yt-dlp`, and `ffmpeg` with
`winget` only when needed. Open a new terminal afterwards. If `kamui` is not
found, add `%USERPROFILE%\go\bin` to your user `PATH`.

### Linux and macOS

Install Go 1.26+ and your platform's package manager, then:

```sh
git clone https://github.com/sakshamcozykun/Kamui
cd Kamui
sh scripts/setup.sh
```

The script shows the same feature menu as Windows. It uses `apt`, `dnf`,
`pacman`, or Homebrew to install playback tools only when you select a playback
feature, and package installation may ask for administrator approval. Press
Enter for movie search and browser links only, enter multiple choices such as
`2,4`, or type `all`.

From the repository root you can also run:

```sh
bash install.sh   # builds into $HOME/.local/bin and offers the same feature menu
```

Add `$HOME/.local/bin` to `PATH` if needed.

### Go install

```sh
go install github.com/sakshamcozykun/kamui@latest
```

This installs the CLI only. Add `mpv`, `yt-dlp`, and `ffmpeg` separately for
playback; `kamui doctor` can install them for you on Windows, macOS, and most
Linux distributions. The non-playback commands work either way.

## Quick start

```sh
kamui                          # show the command overview
kamui anime "naruto"           # stream anime in mpv from miruro.cx
kamui anime "naruto" 1 --sub   # start a specific episode
kamui anime                    # continue where you left off
kamui "Dune"                   # metadata and browser links
kamui play "Dune"              # try to play in mpv
kamui select "Dune"            # choose a source and print its link
kamui manga "berserk"          # manga and comic sources only
kamui book "dune"              # ebook sources
kamui music "pink floyd"       # search tracks, play, or start radio
kamui stream "https://..."     # play a direct or supported platform URL
kamui doctor                   # check or install playback tools
```

Flags belong to the command, and go before the title:

```sh
kamui play --pick "Dune"
kamui search --json --section "streaming" "Dune"
kamui sources --starred --section "anime"
```

Run `kamui help` for the command list, or `kamui <command> --help` for flags and
examples.

## Commands

| Command | What it does |
| --- | --- |
| `kamui <title>` | Look up metadata and print matching browser links |
| `kamui play <title>` | Try to play in `mpv`, falling back to browser links |
| `kamui select <title>` | Choose a result, set quality/language, print its link |
| `kamui search <title>` | Search reachable sources in parallel, no playback |
| `kamui anime [title] [episode]` | Stream anime from miruro.cx in mpv, falling back to anime links |
| `kamui manga <title>` | Search manga and comic reading sources only |
| `kamui book <title>` | Search ebook libraries and public-domain sources |
| `kamui pdf <title>` | Search PDF and full-text ebook catalogues |
| `kamui novel <title>` | Search light novel and web novel sources |
| `kamui music <query>` | Search music, play a track, or start a radio mix |
| `kamui stream <url>` | Resolve a direct media URL or YouTube/Vimeo/Twitch/Dailymotion page |
| `kamui sources` | List catalogue sources by section |
| `kamui probe` | Check source reachability and cache the results |
| `kamui library add/remove <title>` | Edit your watchlist |
| `kamui library watchlist/history` | Show your watchlist or recent searches |
| `kamui library play [title]` | Play a watchlist entry, or pick from the list when no title is given |
| `kamui doctor` | Check dependencies and offer to install missing tools |
| `kamui config` | Show config file location and OMDb key status |
| `kamui poster` | Save an OMDb API key for ratings and posters |

### Useful flags

| Flag | Commands | Purpose |
| --- | --- | --- |
| `--max N` | `play`, `search`, `sources`, `probe`, `anime`, `manga`, `book`, `pdf`, `novel` | Use only the first N catalogue sources |
| `--workers N` | `play`, `search`, `probe`, `anime`, `manga`, `book`, `pdf`, `novel` | Parallel workers |
| `--timeout 5s` | `play`, `search`, `probe`, `anime`, `manga`, `book`, `pdf`, `novel` | Per-site timeout |
| `--pick` | `play` | Show a list and choose a result |
| `--section <text>` | `search`, `sources`, `probe` | Filter by catalogue section |
| `--starred` | `sources` | Show hand-picked sources only |
| `--refresh` | `search`, `probe`, `anime`, `manga`, `book`, `pdf`, `novel` | Re-probe sites or ignore cached results |
| `--limit N` | `search`, `anime`, `manga`, `book`, `pdf`, `novel` | Maximum results to show |
| `--json` | `search`, `probe`, `anime`, `manga`, `book`, `pdf`, `novel` | Print raw JSON instead of a table |
| `--lang`, `--quality` | `select` | Filter sources by language or quality |
| `--debug` | `play`, `search`, `anime`, `manga`, `book`, `pdf`, `novel` | Show what each site did |

## Source lists

The main catalogue comes from the [FMHY wiki](https://github.com/fmhy/edit).
Kamui also bundles a small curated set from
[EverythingMoe](https://everythingmoe.com/),
[awesome-anime-sources](https://github.com/anshumanv/awesome-anime-sources),
[Awesome Piracy](https://github.com/Igglybuff/awesome-piracy), and
[Awesome Entertainment](https://github.com/OshekharO/awesome-entertainment).

Those extras appear under `OTHER LISTS` in `kamui sources`, and the `anime`,
`manga`, `book`, `pdf`, and `novel` commands always include them. Sites that
are unreachable from your network are skipped by the reachability probe.

`kamui book` and `kamui pdf` use book-specific search URLs and tolerate
punctuation variants in titles (for example `F*ck` matching `fuck`). `kamui pdf`
restricts results to catalogues that can actually serve a file; metadata sites
such as Open Library are filtered out because they often only offer a "buy"
link. Availability still depends on the site, and results are links rather than
guarantees that a particular file is downloadable.

## Music and radio

`kamui music` looks up tracks with `yt-dlp`, prints the top matches, and asks
whether to play the track or start a similar-song radio queue. Radio resolves a
set of related YouTube tracks and hands them to `mpv` in one playlist, so the
audio keeps going without another prompt.

```sh
kamui music "daft punk"
kamui music "https://www.youtube.com/watch?v=..."
```

Music playback needs `mpv` and `yt-dlp`; `ffmpeg` is recommended and is
installed by the setup scripts.

Music playback first hands yt-dlp's resolved audio URL to `mpv`. Some networks
reject those signed Google URLs with `403 Forbidden`. When direct playback
fails, Kamui retries with YouTube's Android player client, letting yt-dlp stream
the audio into `mpv` over stdin. That fallback is more compatible but does not
support seeking. If your network blocks Google entirely, set `KAMUI_PROXY` to
an HTTP or SOCKS proxy URL; it is passed to both yt-dlp and `mpv`.

## Streaming and resolvers

`kamui stream <url>` accepts direct MP4, WebM, Matroska, HLS (`.m3u8`), and DASH
(`.mpd`) URLs, plus supported pages from YouTube, Vimeo, Twitch, and Dailymotion.
Extraction runs locally through `yt-dlp`; `mpv` receives the resolved media URL.
No external decoding API is used.

Access controls and DRM are not bypassed. A site can still reject playback
because of login, region, age, or URL expiry requirements. Use the stream
command only with media you have permission to access.

Adding another platform means adding a `stream.Resolver` and registering it in
[`internal/stream`](internal/stream).

## Configuration

Movie ratings, details, and posters use [OMDb](https://www.omdbapi.com/). Get a
free key at [omdbapi.com/apikey.aspx](https://www.omdbapi.com/apikey.aspx), then
run:

```sh
kamui poster
```

Alternatively, set `OMDB_API_KEY` in your environment. The key is stored in the
per-user config file with owner-only permissions.

| Data | Location |
| --- | --- |
| Config and watchlist | User config directory: `%APPDATA%\kamui` (Windows), `~/.config/kamui` or `$XDG_CONFIG_HOME/kamui` (Linux), `~/Library/Application Support/kamui` (macOS) |
| Wiki and probe cache | User cache directory: `%LOCALAPPDATA%\kamui` (Windows), `~/.cache/kamui` (Linux), `~/Library/Caches/kamui` (macOS) |
| Probe cache lifetime | 12 hours, or until you pass `--refresh` |

`kamui config` prints the exact config path on your machine.

## How it works

```
title
  │
  ├─ IMDb suggestion API ──► pick the right release
  │        └─ OMDb ──► ratings, runtime, genre, plot, poster
  │
  ├─ FMHY wiki + curated lists ──► source catalogue (cached, ETag-aware)
  │        └─ probe ──► alive / blocked / dead (cached 12 h)
  │               └─ parallel HTML search ──► ranked, deduped links
  │
  └─ embed providers (VidSrc, 2Embed, VidLink)
           └─ yt-dlp resolution ──► mpv
```

Kamui first tries the common generic search URLs, then reads the site's own
search form or schema.org template, and extracts result links from embedded
JSON (Next.js, JSON-LD and plain result payloads) as well as ordinary anchors.
P-Stream sites are handled with their fast JSON APIs: `/api/search?q=` when it
exists, or the public TMDB key in `/config.js` plus TMDB's multi-search
endpoint. Everything stays on plain HTTP; no browser is launched. Sites that
still render results exclusively in the browser may return nothing, and
`kamui play` falls back to browser links when a direct stream cannot be
extracted.

### Repository layout

| Path | Responsibility |
| --- | --- |
| `cmd/` | Cobra commands, prompts, and terminal output |
| `internal/fmhy/` | Fetch, parse, and cache the FMHY wiki |
| `internal/extras/` | Curated sources from lists outside FMHY |
| `internal/probe/` | Source reachability checks and cache |
| `internal/search/` | Parallel HTTP search, embedded JSON/form discovery, P-Stream adapters, ranking, dedupe |
| `internal/imdb/` | IMDb suggestions, OMDb details, poster rendering |
| `internal/adapter/` | Embed-provider adapters |
| `internal/anime/` | Anime search, watch-page data, and stream/subtitle resolution |
| `internal/stream/` | URL resolvers (direct media, YouTube, Vimeo, Twitch, Dailymotion) |
| `internal/player/` | `yt-dlp` extraction and `mpv` playback |
| `internal/library/` | Watchlist and search history |
| `internal/browser/` | Open links in the default browser |

## Troubleshooting

**`kamui` is not recognized**

Ensure `%USERPROFILE%\go\bin` (Windows) or `$HOME/.local/bin` / `$HOME/go/bin`
(Linux, macOS) is on `PATH`, then open a new terminal.

**No results**

Many sites render results with JavaScript, and sites change often. Try
`kamui probe --refresh`, a different `--section`, or more sources with
`kamui search --max 150 "title"`. Category commands such as `kamui manga` skip
sites that are unreachable from your network.

**Playback fails**

Run `kamui doctor` and install anything missing. Some sources require a login,
a specific region, or are DRM-protected; Kamui does not bypass those. Try
`kamui select` to open the source in your browser instead.

**Music stops with a 403 error**

Your network is rejecting the signed YouTube URL. Kamui already retries with a
more compatible player client; if that also fails, set `KAMUI_PROXY` to a proxy
you are allowed to use.

**The poster looks wrong**

Poster rendering depends on terminal color and character support. Kamui uses
sixel, kitty, iTerm2, or a half-block fallback through
[goimg](https://github.com/Sakshamcozykun/goimg). A truecolor terminal gives the
best result.

Windows Terminal uses the half-block renderer because it does not display sixel
by default. If your terminal supports a native image protocol, set
`GOIMG_PROTOCOL` to `sixel`, `kitty`, `iterm2`, or `halfblock` to override the
choice. `NO_COLOR=1` disables the poster.

**The first run is slow**

Kamui probes sources before searching. Results are cached for 12 hours, so later
runs are much faster. Use `--max` to search fewer sources.

## Development

```sh
go test ./...
go build ./...
```

GitHub Actions runs tests and builds on Linux and Windows. Pushing to `main`
publishes a rolling `latest` release, and installed copies update themselves on
their next run. Pushing a `v*` tag publishes a versioned release. Both build
Windows, Linux, and macOS binaries (amd64 and arm64) with `version.txt` and
`sha256sums.txt` for the updater.

Contributions are welcome. For a new source list, resolver, or output feature,
open an issue first with the command you ran and the output you expected. Keep
changes small, add tests for parsing or ranking logic, and run `go test ./...`
before opening a pull request.

## Acknowledgements

- [FMHY](https://fmhy.net) for the community-maintained source catalogue
- [EverythingMoe](https://everythingmoe.com/) and the awesome-list maintainers
  behind the curated extras
- [mpv](https://mpv.io), [yt-dlp](https://github.com/yt-dlp/yt-dlp), and
  [FFmpeg](https://ffmpeg.org) for playback and extraction
- [goimg](https://github.com/Sakshamcozykun/goimg) for terminal image rendering
- [Cobra](https://github.com/spf13/cobra) for the CLI

## Disclaimer

Kamui is a search and playback front end. It does not host media, and the
catalogue points at third-party sites that can change or disappear. Use it only
with media you are allowed to access, and follow the laws and terms that apply
to you.

## License

MIT — see [LICENSE](LICENSE).
