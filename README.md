# Kamui

**Movies, anime, manga and books from your terminal.**

[![Go CI](https://github.com/sakshamcozykun/Kamui/actions/workflows/ci.yml/badge.svg)](https://github.com/sakshamcozykun/Kamui/actions/workflows/ci.yml)
[![Go version](https://img.shields.io/github/go-mod/go-version/sakshamcozykun/Kamui)](https://github.com/sakshamcozykun/Kamui/blob/main/go.mod)
[![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20Linux%20%7C%20macOS-4c8eda)](#install)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen)](https://github.com/sakshamcozykun/Kamui/issues)

<p align="center">
  <a href="https://github.com/Sakshamcozykun/Kamui/releases/latest/download/kamui-windows-amd64-setup.exe">
    <img src="https://img.shields.io/badge/Download_for_Windows-Installer-2f81f7?style=for-the-badge&logo=windows&logoColor=white" alt="Download Kamui installer for Windows">
  </a>
  <a href="https://github.com/Sakshamcozykun/Kamui/releases/latest/download/kamui-linux-amd64.deb">
    <img src="https://img.shields.io/badge/Download_for_Linux-.deb-2f81f7?style=for-the-badge&logo=linux&logoColor=white" alt="Download Kamui .deb package for Linux">
  </a>
</p>

## Screenshots

### Command overview

<img src="docs/screenshots/welcome.png" alt="Kamui showing its command overview in a Windows terminal" width="720">

### Look up a movie

`kamui "Dune"` resolves the title, lets you pick the right release, and prints
metadata with a terminal poster.

<img src="docs/screenshots/movie.png" alt="Kamui showing Dune (2021) metadata and a terminal poster" width="660">

### Play directly in your terminal

`kamui play "howls moving castle"` looks up the film, resolves a stream, and
plays it directly in `mpv`. If a direct stream cannot be prepared, Kamui falls
back to browser links so you can pick another source yourself.

<p align="center">
  <img src="docs/screenshots/movie-terminal.png" alt="kamui play howls moving castle showing film details and a terminal poster in PowerShell" width="490">
  <img src="docs/screenshots/movie-playing.png" alt="Howl's Moving Castle playing in mpv" width="410">
</p>

### Play music

`kamui music "pink floyd"` searches YouTube, lists the best matches, and can
play the selected track or queue a similar-song radio mix. While music plays,
an inline visualizer shows the track, the time, and the position in the queue.
Press `n` for the next track, `p` to pause, and `q` to quit.

<img src="docs/screenshots/music.png" alt="Kamui music search results for Pink Floyd" width="780">

### Stream anime

`kamui anime "naruto"` picks a show, sub or dub, and episode, then streams it
natively in your terminal with English subtitles, auto-next, and resume.

<p align="center">
  <img src="docs/screenshots/anime-search.png" alt="Searching for Naruto in kamui anime in a Windows terminal" width="460">
  <img src="docs/screenshots/anime-play.png" alt="Naruto episode 1 playing in mpv with English subtitles" width="460">
</p>

### Inspect the catalogue

`kamui sources --starred` shows the hand-picked sites, grouped by section.

<img src="docs/screenshots/sources.png" alt="Kamui listing starred sources by section" width="420">

### Check your setup

`kamui doctor` reports which playback tools are available and offers to install
anything missing.

<img src="docs/screenshots/doctor.png" alt="kamui doctor reporting mpv, yt-dlp and ffmpeg as installed" width="640">

Kamui is a cross-platform Go CLI for finding things to watch and read, checking
which sources still respond, looking up movie details and posters, and playing
what it finds with `mpv` and `yt-dlp`. Its catalogue is adapted from the
community-maintained [FMHY directory](https://fmhy.net), plus a small set of
curated anime, manga, and book lists.

## Install

No Go required. Pick your platform.

### Windows

[Download the Windows installer](https://github.com/Sakshamcozykun/Kamui/releases/latest/download/kamui-windows-amd64-setup.exe)

Open the downloaded `kamui-windows-amd64-setup.exe` and click through the
installer. It adds Kamui to your Start Menu, adds `kamui` to your PATH, and
opens Kamui in a terminal when finished.

If Windows shows a SmartScreen warning, choose **More info**, then **Run
anyway**. The app is new and not code-signed yet.

### Linux

- [Download for Ubuntu, Debian, and Mint (.deb)](https://github.com/Sakshamcozykun/Kamui/releases/latest/download/kamui-linux-amd64.deb)
- [Download for Fedora, RHEL, and openSUSE (.rpm)](https://github.com/Sakshamcozykun/Kamui/releases/latest/download/kamui-linux-amd64.rpm)

Open the downloaded package to install it, then type `kamui` in a terminal.
ARM64 packages and other files are on the [releases page](https://github.com/Sakshamcozykun/Kamui/releases/latest).

### macOS and other Linux setups

Copy this one line into Terminal:

```sh
curl -fsSL https://raw.githubusercontent.com/Sakshamcozykun/Kamui/main/scripts/install.sh | sh
```

It installs Kamui to `~/.local/bin`. Add that folder to `PATH` if the terminal
cannot find `kamui`.

<details>
<summary>Other ways to install (advanced)</summary>

#### Windows PowerShell one-liner

```powershell
irm https://raw.githubusercontent.com/Sakshamcozykun/Kamui/main/scripts/install.ps1 | iex
```

#### Scoop

```powershell
scoop bucket add kamui https://github.com/Sakshamcozykun/scoop-kamui
scoop install kamui
```

#### Homebrew

```sh
brew install Sakshamcozykun/kamui/kamui
```

#### From source

Kamui needs Go 1.26 or newer.

On Windows, install Go from [go.dev/dl](https://go.dev/dl/), reopen PowerShell,
then:

```powershell
git clone https://github.com/sakshamcozykun/Kamui
cd Kamui
Set-ExecutionPolicy -Scope Process Bypass
.\scripts\setup.ps1
```

On Linux and macOS, install Go 1.26+ and your platform's package manager, then:

```sh
git clone https://github.com/sakshamcozykun/Kamui
cd Kamui
sh scripts/setup.sh
```

The setup scripts offer to install playback tools only when you choose a
feature that needs them. From the repository root you can also run:

```sh
bash install.sh   # builds into $HOME/.local/bin and offers the same feature menu
```

</details>

## How to use

After installing, open **Kamui** from your Start Menu or app launcher, or type
`kamui` in a terminal. With no arguments it shows the commands below.

```sh
kamui play "Dune"           # play a movie in mpv
kamui "Dune"                # metadata and browser links
kamui anime "frieren"       # stream anime in mpv
kamui manga "berserk"       # read manga in your browser
kamui book "dune"           # find ebooks, PDFs, and novels
kamui music "pink floyd"    # play a track or start a radio mix
kamui doctor                # add or check mpv, yt-dlp, and ffmpeg
```

Searching, manga, and books work without extra tools. Run `kamui doctor` to
install playback tools when you need movie, anime, or music playback.

## Features

- **Movies.** `kamui play "Dune"` looks up the film, resolves a stream, and
  plays it natively in `mpv`. `kamui "Dune"` prints metadata, ratings, runtime,
  a terminal poster, and browser links.
- **Anime.** `kamui anime "frieren"` picks a show, sub or dub, and episode, then
  streams it in `mpv` with next-episode prefetch, chapter skipping, and resume.
- **Manga.** `kamui manga "berserk"` searches MangaDex, MangaPill, and
  MangaKatana, lets you pick a title and chapter, and opens a local browser
  reader with full-resolution pages and arrow-key navigation. It works from any
  terminal on Windows, Linux, and macOS.
- **Books.** `kamui book "dune"` searches ebooks, public-domain and PDF
  catalogues, and light/web novel sources in one command, then lets you pick a
  result to open in your browser.
- **Music and radio.** `kamui music "pink floyd"` searches YouTube, plays a
  track, or queues a similar-song radio mix.
- **Catalogue tools.** `kamui sources`, `kamui probe`, and `kamui search` list,
  check, and search the live sources in parallel.
- **No accounts, no server.** Everything runs locally. The only optional key is
  a free OMDb key for richer movie metadata.
- **Built to be extended.** Small Go packages for the catalogue, probing,
  search, manga providers, metadata, resolvers, and playback.

## Commands

| Command | What it does |
| --- | --- |
| `kamui <title>` | Look up metadata and print matching browser links |
| `kamui play <title>` | Resolve the movie and play it in `mpv`, falling back to browser links |
| `kamui select <title>` | Choose a result, set quality/language, print its link |
| `kamui search <title>` | Search reachable sources in parallel, no playback |
| `kamui anime <title>` | Stream anime natively in `mpv` |
| `kamui manga <title>` | Find manga and read it in a local browser reader |
| `kamui book <title>` | Search ebooks, PDFs, and light/web novels, then open a result |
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
| `--max N` | `kamui <title>`, `play`, `select`, `search`, `sources`, `probe`, `anime`, `manga`, `book` | Search at most N sources (`0` = all) |
| `--workers N` | `play`, `search`, `probe`, `anime`, `manga`, `book` | Parallel workers |
| `--timeout 5s` | `play`, `search`, `probe`, `anime`, `manga`, `book` | Per-site timeout |
| `--pick` | `play` | Show a list and choose a result |
| `--poster-mode <mode>` | `kamui <title>`, `play`, `library play`, `music` | Poster / art mode (`auto`, `blocks`, `sixel`, `kitty`, `iterm`, `none`) |
| `--no-art` | `music` | Disable album cover art download and display |
| `--subtitle PATH` | `play`, `library play`, `stream` | Load a local subtitle file in `mpv` |
| `--section <text>` | `search`, `sources`, `probe` | Filter by catalogue section |
| `--starred` | `sources` | Show hand-picked sources only |
| `--refresh` | `play`, `search`, `probe`, `anime`, `manga`, `book` | Re-probe sites or ignore cached results |
| `--limit N` | `search`, `anime`, `manga`, `book` | Maximum results to show |
| `--json` | `search`, `sources`, `probe`, `anime`, `manga`, `book`, `library watchlist`, `library history` | Print raw JSON instead of a table or list |
| `--lang`, `--quality` | `select` | Filter sources by language or quality |
| `--debug` | `play`, `search`, `anime`, `manga`, `book` | Show what each site did |

### Movies

`kamui play "Dune"` looks up the film on IMDb, resolves a stream natively, and
plays it in `mpv`. If the resolver cannot prepare a stream, Kamui searches the
live catalogue sites, tries `yt-dlp`, and prints browser links when no direct
stream can be extracted. The catalogue flags (`--max`, `--workers`, `--timeout`,
`--pick`, `--debug`) apply to that fallback search.

```sh
kamui play "Dune"
kamui play --pick "toy story"
kamui play --subtitle "Dune.srt" "Dune"
```

Pass `--subtitle PATH` to load a local `.srt`, `.vtt`, `.ass`, or other
subtitle file in `mpv`.

#### Posters

Movie posters are rendered to `stderr` so `stdout` stays clean for piping and
browser links. Choose the renderer with `--poster-mode` (or `KAMUI_POSTER_MODE`
/ `GOIMG_PROTOCOL`):

- `auto` (default): picks the terminal graphics protocol on interactive
  terminals (using half-blocks in Windows Terminal unless another native hint
  is set) and skips rendering with a note when `stderr` is not a terminal.
- `blocks` (alias `halfblock`): compact Unicode half-block rendering.
- `sixel`, `kitty`, `iterm` (alias `iterm2`): force that terminal image
  protocol.
- `none`: skip poster output completely (also skipped when `NO_COLOR` is set).

Precedence is `--poster-mode` > `KAMUI_POSTER_MODE` > `GOIMG_PROTOCOL` > `auto`.
Unknown values print a warning on `stderr` and fall back to `auto`.

### Anime

`kamui anime "frieren"` searches miruro.cx, lets you pick the show, audio
language, and episode, then plays it in `mpv`. While an episode plays, the next
one is prepared in the background. Openings and endings marked as chapters are
skipped automatically (press Tab to skip by hand), and chapters are left alone
with `--no-skip`. Your place, volume, and audio/subtitle tweaks are saved in
`watch.json` under Kamui's config folder. Run `kamui anime` with no title to
continue where you left off.

```sh
kamui anime "one piece" 1151 --dub       # English dub, one episode
kamui anime "frieren" 12-24 --sub        # a range in one mpv window
kamui anime "one piece" --list           # list episodes and audio options
kamui anime "one piece" 1151 --print     # print direct stream URLs
kamui anime "one piece" 1151- --m3u=op.m3u   # save a playlist instead of playing
kamui anime "one piece" --links          # skip miruro.cx, search anime links
```

| Flag | Purpose |
| --- | --- |
| `--sub`, `--dub` | Choose Japanese audio with English subs, or English dub |
| `-e`, `--episode SPEC` | Episode or range: `12`, `12-24`, `12.5`, or `12-` through the newest |
| `--list` | List episodes and exit |
| `--print` | Print stream URLs instead of starting mpv |
| `--m3u[=PATH]` | Write an `.m3u` playlist; bare `--m3u` picks a name |
| `--no-skip` | Keep opening and ending chapters |
| `--links`, `--json` | Search FMHY anime link sources directly instead of streaming |

A title with a trailing episode (for example `kamui anime "one piece" 1151`) or
a pasted Miruro watch URL (for example `https://miruro.cx/watch/...?ep=12`)
skips the search picker. The older catalogue flags (`--refresh`, `--workers`,
`--timeout`, `--limit`, `--max`, `--debug`) apply to `--links`/`--json` and to
the fallback search. If miruro.cx is down, has no match, or no stream host will
serve the episode (every mirror is dead or the site rejects the request), Kamui
searches the anime link sources and prints browser links instead.

### Manga

`kamui manga "berserk"` searches the native providers (MangaDex, MangaPill,
and MangaKatana) at the same time, ranks the matches, and lets you choose a
title and chapter. It then starts a small local server on `127.0.0.1` and opens
a browser reader with the full-resolution page images. The reader shows every
chapter in a menu and lets you move through the whole manga with the arrow
keys. Pages are cached under Kamui's cache folder, so going back is instant.

The browser reader works in any terminal on Windows, Linux, and macOS. In the
reader:

| Key | Action |
| --- | --- |
| Left / Right, `h` / `l`, Space | Previous / next page, across chapters |
| Up / Down, `n` / `p` | Previous / next chapter |
| Home / End, `g` / `G` | First / last page of the chapter |
| `m` | Toggle fit page and fit width |
| `f` | Toggle fullscreen |
| `q` or the Quit button | Stop the reader and return to the terminal |

When output is piped or stdin is not a terminal, Kamui prints the search
results as a table and exits without opening the reader. `--chapter 1` opens a
chapter directly, `--provider mangapill` limits providers, and `--lang` sets the
MangaDex chapter language (English by default, falling back to all languages
when no English chapters exist). `--links` searches FMHY's manga and comic link
sources and opens your chosen link in the browser.

Add `--terminal` to draw pages inside the terminal instead of opening a browser.
That is sharpest in Kitty, WezTerm, Ghostty, iTerm2, or a Sixel terminal;
Windows Terminal and other basic terminals fall back to coarse half-block
characters.

```sh
kamui manga "berserk"                       # open the browser reader
kamui manga "one punch man" --provider mangapill
kamui manga "vinland saga" --chapter 1      # open chapter 1 directly
kamui manga "berserk" --lang ja             # MangaDex Japanese chapters
kamui manga "berserk" --terminal            # draw pages inside the terminal
kamui manga "berserk" --json                # print search results as JSON
kamui manga "berserk" --links               # FMHY manga link sources
```

| Flag | Purpose |
| --- | --- |
| `--provider NAME` | `all`, `mangadex`, `mangapill`, or `katana` (aliases accepted) |
| `--lang CODE` | Chapter language for MangaDex (default `en`) |
| `--chapter SPEC` | Open a chapter directly by number, or `first` / `last` |
| `--terminal` | Draw pages inside the terminal instead of the browser |
| `--links` | Search FMHY manga/comic link sources instead |
| `--limit N`, `--timeout 15s` | Result limit and per-provider search timeout |
| `--json`, `--debug` | Print JSON results, or show provider timing and errors |

### Books

`kamui book "dune"` searches ebook libraries, public-domain and PDF book
catalogues, and light/web novel sources together in one command. It uses the
wiki's Ebooks, Public Domain, PDF Search, Light Novels and Web Novels sections
(plus curated extras), skips readers, tools and tracking databases, and filters
out metadata catalogues that only offer a buy link. It tolerates punctuation
variants in titles (for example `F*ck` matching `fuck`).

After printing the results, an interactive run lets you pick one and opens it
in your default browser on Windows, Linux, or macOS. Piped runs and `--json`
just print the results.

```sh
kamui book "dune"
kamui book "the hobbit" --limit 10
kamui book "overlord"
kamui book "1984" --refresh
```

## Source lists

The main catalogue comes from the [FMHY wiki](https://github.com/fmhy/edit).
Kamui also bundles a small curated set from
[EverythingMoe](https://everythingmoe.com/),
[awesome-anime-sources](https://github.com/anshumanv/awesome-anime-sources),
[Awesome Piracy](https://github.com/Igglybuff/awesome-piracy), and
[Awesome Entertainment](https://github.com/OshekharO/awesome-entertainment).

Those extras appear under `OTHER LISTS` in `kamui sources`, and the `anime`,
`manga`, and `book` commands always include them. Sites that are unreachable
from your network are skipped by the reachability probe.

`kamui book` uses book-specific search URLs and restricts nothing by format:
ebooks, public-domain libraries, PDF/full-text catalogues, and light/web novel
sources are all searched. Availability still depends on the site, and results
are links rather than guarantees that a particular file is downloadable.

The native manga providers are separate from the FMHY catalogue and do not
require probing. Each provider is a small Go HTTP client adapted from
[Tanko](https://github.com/Alexandro521/Tanko)'s provider behaviour.

## Music and radio

`kamui music` looks up tracks with `yt-dlp`, prints the top matches, and asks
whether to play the track or start a similar-song radio queue. Radio resolves a
set of related YouTube tracks and hands them to `mpv` in one playlist, so the
audio keeps going without another prompt.

```sh
kamui music "daft punk"
kamui music --viz=false "daft punk"   # plain now-playing line, no visualizer
kamui music --no-art "daft punk"      # skip downloading or rendering album art
kamui music "https://www.youtube.com/watch?v=..."
```

After picking a track or passing a track URL, Kamui downloads its HTTPS
cover thumbnail and caches it under Kamui's cache directory. With the
visualizer active, the cover is shown once inside the visualizer frame; with
`--viz=false` (or non-TTY `stdout`), it renders once to `stderr` before
playback starts (`--poster-mode` picks the renderer, `--no-art` or non-TTY
`stderr` skips quietly).

Playback shows an inline terminal music visualizer with audio-reactive
spectrum bars, the current track title, elapsed/total time, radio queue
position, and optional album art via `goimg` (respecting `--poster-mode`,
`--no-art`, `NO_COLOR`, and `GOIMG_PROTOCOL`). Pass `--viz=false` (or
`--visualize=false`) for the plain now-playing line instead. Keys during
playback:

| Key | Action |
| --- | --- |
| `space` / `p` | Pause or resume |
| `n` | Next track (radio queue) |
| `q` / `Ctrl+C` | Quit |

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
No external decoding API is used. Use `--subtitle PATH` to load a local subtitle
file with the stream.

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
| Manga page cache | `manga/` inside the user cache directory |
| Probe cache lifetime | 12 hours, or until you pass `--refresh` |
| Search cache lifetime | 10 minutes per normalized query, or until `--refresh` or catalogue refresh |

`kamui config` prints the exact config path on your machine.

## How it works

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the pipelines, package map, data locations and testing strategy.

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
  ├─ manga providers (MangaDex API, MangaPill, MangaKatana)
  │        └─ cached page images ──► local browser reader (or --terminal goimg)
  │
  └─ movie resolver (vidsrc.sh + local HLS proxy) & stream resolvers
           └─ mpv (falling back to yt-dlp and browser links)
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
| `cmd/` | Cobra commands, prompts, manga reader, and terminal output |
| `internal/fmhy/` | Fetch, parse, and cache the FMHY wiki |
| `internal/extras/` | Curated sources from lists outside FMHY |
| `internal/probe/` | Source reachability checks and cache |
| `internal/search/` | Parallel HTTP search, embedded JSON/form discovery, P-Stream adapters, ranking, dedupe |
| `internal/anime/` | Native anime provider and episode playback helpers |
| `internal/manga/` | Native manga providers (MangaDex, MangaPill, MangaKatana) |
| `internal/imdb/` | IMDb suggestions, OMDb details, poster rendering |
| `internal/adapter/` | Embed-provider adapters |
| `internal/stream/` | URL resolvers (direct media, YouTube, Vimeo, Twitch, Dailymotion) |
| `internal/player/` | `yt-dlp` extraction and `mpv` playback |
| `internal/library/` | Watchlist and search history |
| `internal/browser/` | Open links in the default browser |

## Troubleshooting

**`kamui` is not recognized**

Ensure `%USERPROFILE%\go\bin` (Windows) or `$HOME/.local/bin` / `$HOME/go/bin`
(Linux, macOS) is on `PATH`, then open a new terminal.

**No results**

Many sites render results with JavaScript, and sites change often. Try `kamui probe --refresh`, a different `--section`, or more time with
`kamui search --timeout 15s "title"` (all sources are searched in waves by default when `--max 0`). Category commands such as `kamui manga --links`
and `kamui book` skip sites that are unreachable from your network. For native
manga search, try another title, `--provider`, or `--links`.

**Manga pages fail to load**

Some providers or image hosts can be blocked on your network. Try
`--provider mangapill` or `--provider katana`, or use `--links` to open a
reader site in your browser instead. If Kamui could not open your browser
automatically, copy the `manga reader:` URL from the terminal into any browser
on the same machine while the command is running.

**Playback fails**

Run `kamui doctor` and install anything missing. Some sources require a login,
a specific region, or are DRM-protected; Kamui does not bypass those. Try
`kamui select` to open the source in your browser instead.

**Music stops with a 403 error**

Your network is rejecting the signed YouTube URL. Kamui already retries with a
more compatible player client; if that also fails, set `KAMUI_PROXY` to a proxy
you are allowed to use.

**The poster or terminal manga page looks wrong**

Image rendering depends on terminal color and character support. The default
manga reader opens in your browser, so it does not depend on terminal graphics.
The optional `--terminal` reader and movie posters use sixel, kitty, iTerm2, or
a half-block fallback through [goimg](https://github.com/Sakshamcozykun/goimg).
A truecolor terminal gives the best result.

Windows Terminal uses the half-block renderer because it does not display sixel
by default. For readable `--terminal` manga pages, use a native graphics
terminal such as WezTerm, Kitty, Ghostty, or iTerm2. You can override the mode
with `--poster-mode`, `KAMUI_POSTER_MODE`, or `GOIMG_PROTOCOL` (`auto`,
`blocks`/`halfblock`, `sixel`, `kitty`, `iterm`/`iterm2`, `none`), and
`NO_COLOR=1` disables posters.

**The first run is slow**

Kamui probes sources before searching. Results are cached for 12 hours, so later
runs are much faster. Use `--max` to search fewer sources.

## Development

```sh
go test ./...
go build ./...
```

GitHub Actions runs tests and builds on Linux and Windows. Pushing a `v*` tag
builds release binaries for Windows, Linux, and macOS (amd64 and arm64).

Contributions are welcome. For a new source list, manga provider, resolver, or
output feature, open an issue first with the command you ran and the output you
expected. Keep changes small, add tests for parsing or ranking logic, and run
`go test ./...` before opening a pull request.

## Acknowledgements

- [FMHY](https://fmhy.net) for the community-maintained source catalogue
- [Tanko](https://github.com/Alexandro521/Tanko) for the manga provider design
  and endpoints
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

MIT, see [LICENSE](LICENSE).
