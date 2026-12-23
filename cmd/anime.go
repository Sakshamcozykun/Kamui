package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/sakshamcozykun/kamui/internal/anime"
	"github.com/sakshamcozykun/kamui/internal/picker"
	"github.com/sakshamcozykun/kamui/internal/player"
	"github.com/sakshamcozykun/kamui/internal/search"
	"github.com/sakshamcozykun/kamui/internal/watch"
)

var (
	animeRefresh bool
	animeWorkers int
	animeTimeout time.Duration
	animeLimit   int
	animeMax     int
	animeDebug   bool
	animeJSON    bool

	animeEpisode string
	animeSub     bool
	animeDub     bool
	animeList    bool
	animePrint   bool
	animeM3U     string
	animeNoSkip  bool
	animeLinks   bool
)

const (
	animeBrowseTimeout  = 20 * time.Second
	animePrepareTimeout = 10 * time.Minute
)

// errAnimeCancelled means the viewer backed out of a prompt. The command
// reports "cancelled" and exits cleanly.
var errAnimeCancelled = errors.New("cancelled")

// animeCatalogue is the FMHY link search used as the fallback. It is a
// variable so tests can stand in for the network search.
var animeCatalogue = runAnimeCatalogue

// animeBinge starts one mpv listening session. Tests replace it to drive the
// post-playback menu without launching mpv.
var animeBinge = player.Binge

var animeCmd = &cobra.Command{
	Use:   "anime [flags] <title> [episode]",
	Short: "Watch anime in mpv, or search anime streaming links",
	Long: `kamui anime plays anime from miruro.cx in mpv and remembers where you left off.

Give it a title and it searches the site, lets you choose the show, audio
language and episode, then plays in one mpv window. Following episodes are
queued automatically while the current one plays, and openings and endings
marked as chapters are skipped (press Tab to skip by hand). Run "kamui anime"
with no title to continue watching what you watched last.

If miruro.cx is unreachable, has no match, or no stream host will serve the
episode, Kamui falls back to searching FMHY's anime link sources and prints
browser links. Pass --links (or --json) to search those catalogue links
directly.

Examples:
  kamui anime "one piece"
  kamui anime "one piece" 1151 --dub
  kamui anime "frieren" 12-24 --sub
  kamui anime "one piece" --list
  kamui anime "one piece" 1151 --print
  kamui anime "one piece" 1151- --m3u=one-piece.m3u
  kamui anime "frieren" --links
  kamui anime "frieren" --json`,
	Args: cobra.ArbitraryArgs,
	RunE: runAnimeCommand,
}

func init() {
	rootCmd.AddCommand(animeCmd)
	animeCmd.Flags().BoolVar(&animeRefresh, "refresh", false, "re-probe anime sites before catalogue searching")
	animeCmd.Flags().IntVar(&animeWorkers, "workers", 16, "how many anime sites to search at once (catalogue fallback)")
	animeCmd.Flags().DurationVar(&animeTimeout, "timeout", 8*time.Second, "per-request timeout (catalogue fallback)")
	animeCmd.Flags().IntVar(&animeLimit, "limit", 25, "maximum results to show (catalogue fallback)")
	animeCmd.Flags().IntVar(&animeMax, "max", 60, "only use the first N wiki anime sources (other lists are always included; 0 = all)")
	animeCmd.Flags().BoolVar(&animeDebug, "debug", false, "show what each anime site did (catalogue fallback)")
	animeCmd.Flags().BoolVar(&animeJSON, "json", false, "print raw JSON from the catalogue search instead of playing")
	animeCmd.Flags().BoolVar(&animeLinks, "links", false, "search FMHY anime link sources instead of playing from miruro.cx")

	animeCmd.Flags().StringVarP(&animeEpisode, "episode", "e", "", "episode to play: 12, 12-24, or 12- (through the newest)")
	animeCmd.Flags().BoolVar(&animeSub, "sub", false, "Japanese audio with English subtitles")
	animeCmd.Flags().BoolVar(&animeDub, "dub", false, "English dub")
	animeCmd.Flags().BoolVar(&animeList, "list", false, "list episodes with sub/dub availability and exit")
	animeCmd.Flags().BoolVar(&animePrint, "print", false, "print direct stream URLs instead of starting mpv")
	animeCmd.Flags().StringVar(&animeM3U, "m3u", "", "write an .m3u playlist instead of starting mpv (bare --m3u picks a file name; or --m3u=PATH)")
	animeCmd.Flags().Lookup("m3u").NoOptDefVal = "auto"
	animeCmd.Flags().BoolVar(&animeNoSkip, "no-skip", false, "don't skip opening and ending chapters in mpv")
}

// animeQueryAndSpec splits positional arguments into a title and an optional
// trailing episode spec, so both `kamui anime "one piece" 1151` and
// `kamui anime one piece` work.
func animeQueryAndSpec(args []string) (string, string) {
	if len(args) >= 2 {
		last := strings.TrimSpace(args[len(args)-1])
		if anime.IsEpisodeSpec(last) {
			return strings.TrimSpace(strings.Join(args[:len(args)-1], " ")), last
		}
	}
	return strings.TrimSpace(strings.Join(args, " ")), ""
}

func runAnimeCommand(cmd *cobra.Command, args []string) error {
	query, spec := animeQueryAndSpec(args)
	if strings.TrimSpace(animeEpisode) != "" {
		if spec != "" {
			return fmt.Errorf("give the episode either after the title or with --episode, not both")
		}
		spec = strings.TrimSpace(animeEpisode)
	}
	if animeSub && animeDub {
		return fmt.Errorf("choose one of --sub or --dub, not both")
	}
	if animeJSON || animeLinks {
		if query == "" {
			return fmt.Errorf("usage: kamui anime [flags] <title>")
		}
		return runAnimeCatalogue(query)
	}

	ui := picker.New(os.Stdin, os.Stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := runAnimeWatch(ctx, ui, query, spec)
	if errors.Is(err, errAnimeCancelled) {
		fmt.Fprintln(os.Stderr, "cancelled")
		return nil
	}
	return err
}

// runAnimeWatch is the interactive path: miruro.cx first, FMHY anime links
// as fallback.
func runAnimeWatch(ctx context.Context, ui *picker.UI, query, spec string) error {
	client := anime.NewClient()
	histPath, pathErr := watch.Path()
	if pathErr != nil {
		fmt.Fprintf(os.Stderr, "kamui: watch history unavailable: %v\n", pathErr)
		histPath = ""
	}
	history := watch.Load(histPath)

	// With no title, offer to carry on with the show watched last.
	if query == "" && spec == "" && !animeDub && !animeSub && !animeList && ui.Interactive() {
		out, err := animeContinuePrompt(ctx, ui, client, &history)
		if err != nil {
			return err
		}
		if out.chosen {
			play := animePlay{
				show: out.show, avail: out.avail, lang: out.lang,
				picked: []int{out.idx}, start: out.start,
			}
			return animeDeliver(ctx, ui, client, play, histPath, &history)
		}
	}

	// Ask for a title when none was given (no usable history, or the viewer
	// chose to search instead of continuing).
	if query == "" {
		q, err := ui.Prompt("search anime: ")
		if err != nil {
			return errAnimeCancelled
		}
		query = strings.TrimSpace(q)
		if query == "" {
			return errAnimeCancelled
		}
	}

	auto := spec != ""
	urlLang := anime.Language("")
	slug := ""
	if s, ep, l := anime.ParseURL(query); s != "" {
		slug = s
		urlLang = l
		if spec == "" {
			spec = ep
		}
		auto = spec != ""
	}

	var show anime.Show
	var eps []anime.Episode
	loaded := false

	if slug != "" {
		lctx, cancel := context.WithTimeout(ctx, animeBrowseTimeout)
		s, e, err := client.Load(lctx, slug)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return errAnimeCancelled
			}
			if errors.Is(err, anime.ErrNotFound) {
				return fmt.Errorf("miruro.cx has no watch page for %q; try searching the title instead", slug)
			}
			return animeFallback(query, err)
		}
		show, eps, loaded = s, e, true
	} else if anime.IsSlug(query) {
		// A slug such as one-piece-xamk74 loads directly; anything else is
		// searched as a title.
		lctx, cancel := context.WithTimeout(ctx, animeBrowseTimeout)
		s, e, err := client.Load(lctx, query)
		cancel()
		if err == nil {
			show, eps, loaded = s, e, true
		} else if ctx.Err() != nil {
			return errAnimeCancelled
		} else if !errors.Is(err, anime.ErrNotFound) {
			return animeFallback(query, err)
		}
	}

	if !loaded {
		sctx, cancel := context.WithTimeout(ctx, animeBrowseTimeout)
		results, err := client.Search(sctx, query)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return errAnimeCancelled
			}
			return animeFallback(query, err)
		}
		if len(results) == 0 {
			return animeFallback(query, fmt.Errorf("miruro.cx has no match for %q", query))
		}

		var pick anime.SearchResult
		if auto || len(results) == 1 || !ui.Interactive() {
			if exact, ok := anime.ExactTitleMatch(results, query); ok {
				pick = exact
			} else {
				pick = results[0]
			}
			fmt.Fprintf(os.Stderr, "using %s  (%s)\n", pick.Title.Display(), pick.AnimeID)
		} else {
			labels := make([]string, len(results))
			for i, r := range results {
				labels[i] = r.Label()
			}
			chosen, perr := ui.Pick(labels, "select an anime:", "results", 0)
			if perr != nil {
				return errAnimeCancelled
			}
			pick = results[chosen]
		}

		lctx, cancel := context.WithTimeout(ctx, animeBrowseTimeout)
		s, e, err := client.Load(lctx, pick.AnimeID)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return errAnimeCancelled
			}
			if errors.Is(err, anime.ErrNotFound) {
				return animeFallback(query, fmt.Errorf("miruro.cx has no watch page for %s: %w", pick.AnimeID, err))
			}
			return animeFallback(query, err)
		}
		show, eps = s, e
	}

	name := show.Title.Display()

	if animeList {
		for _, ep := range eps {
			flags := "-"
			if ep.Subbed {
				flags = "S"
			}
			if ep.Dubbed {
				flags += "D"
			} else {
				flags += "-"
			}
			fmt.Printf("%s  %s\n", flags, ep.Label())
		}
		return nil
	}

	// Pick the audio language. An explicit flag wins, then a language from a
	// pasted URL, then (when there is a choice) the viewer's saved preference.
	subCount := len(anime.Available(eps, anime.Sub))
	dubCount := len(anime.Available(eps, anime.Dub))
	if subCount == 0 && dubCount == 0 {
		return fmt.Errorf("%s has no playable episodes yet", name)
	}

	var lang anime.Language
	switch {
	case animeDub:
		lang = anime.Dub
	case animeSub:
		lang = anime.Sub
	case urlLang != "":
		lang = urlLang
	case spec != "" || (subCount > 0) != (dubCount > 0) || !ui.Interactive():
		if subCount > 0 {
			lang = anime.Sub
		} else {
			lang = anime.Dub
		}
	default:
		type langOption struct {
			lang  anime.Language
			count int
		}
		var options []langOption
		if dubCount > 0 {
			options = append(options, langOption{anime.Dub, dubCount})
		}
		if subCount > 0 {
			options = append(options, langOption{anime.Sub, subCount})
		}
		labels := make([]string, len(options))
		for i, o := range options {
			labels[i] = fmt.Sprintf("%s  (%d episodes)", o.lang.Label(), o.count)
		}
		defaultIdx := 0
		if rec, ok := history.Shows[show.Slug]; ok {
			for i, o := range options {
				if o.lang == rec.Lang {
					defaultIdx = i
				}
			}
		}
		chosen, perr := ui.Menu(labels, defaultIdx, "\n"+name)
		if perr != nil {
			return errAnimeCancelled
		}
		lang = options[chosen].lang
	}

	avail := anime.Available(eps, lang)
	if len(avail) == 0 {
		return fmt.Errorf("%s has no %s episodes", name, lang)
	}

	play := animePlay{show: show, avail: avail, lang: lang}
	if spec != "" {
		picked, isRange, err := anime.SelectEpisodes(avail, spec, lang)
		if err != nil {
			return err
		}
		play.picked = picked
		play.isRange = isRange
	} else {
		point, hasPoint := history.Resume(show.Slug, avail, lang)
		initial := len(avail) - 1 // newest, like the site's episode list
		if hasPoint {
			initial = point.Index
		}
		chosen, perr := ui.Pick(episodeLabels(avail), fmt.Sprintf("\n%s (%s):", name, lang), "episodes", initial)
		if perr != nil {
			return errAnimeCancelled
		}
		play.picked = []int{chosen}
		if hasPoint && point.Index == chosen && point.Start > 0 {
			play.start = point.Start
			fmt.Fprintf(os.Stderr, "resuming at %s\n", watch.Clock(play.start))
		}
	}
	return animeDeliver(ctx, ui, client, play, histPath, &history)
}

// animePlay is a validated selection ready to print, list or play.
type animePlay struct {
	show    anime.Show
	avail   []anime.Episode // playable episodes in lang
	lang    anime.Language
	picked  []int // selected indices into avail, in episode order
	start   float64
	isRange bool // a dashed range was requested, so stop after its last episode
}

func episodeLabels(eps []anime.Episode) []string {
	labels := make([]string, len(eps))
	for i, ep := range eps {
		labels[i] = ep.Label()
	}
	return labels
}

type animeContinueOutcome struct {
	chosen bool
	show   anime.Show
	avail  []anime.Episode
	lang   anime.Language
	idx    int
	start  float64
}

// animeContinuePrompt offers to carry on with the show watched last. It
// reports chosen=false when there is nothing to continue or the viewer chose
// to search instead. Load failures quietly fall through to search.
func animeContinuePrompt(ctx context.Context, ui *picker.UI, client *anime.Client, history *watch.History) (animeContinueOutcome, error) {
	var out animeContinueOutcome
	slug, rec, ok := history.LastShow()
	if !ok || !rec.Lang.Valid() {
		return out, nil
	}
	lctx, cancel := context.WithTimeout(ctx, animeBrowseTimeout)
	show, eps, err := client.Load(lctx, slug)
	cancel()
	if err != nil {
		return out, nil
	}
	avail := anime.Available(eps, rec.Lang)
	if len(avail) == 0 {
		return out, nil
	}
	pt, ok := history.Resume(slug, avail, rec.Lang)
	if !ok {
		return out, nil
	}
	name := show.Title.Display()
	ep := avail[pt.Index]
	var label string
	switch {
	case pt.CaughtUp:
		label = fmt.Sprintf("%s (%s), caught up at %s: pick an episode", name, rec.Lang, ep.NumLabel())
	case pt.Start > 0:
		label = fmt.Sprintf("%s %s (%s) at %s", name, ep.NumLabel(), rec.Lang, watch.Clock(pt.Start))
	default:
		label = fmt.Sprintf("%s %s (%s)", name, strings.TrimSpace(ep.Label()), rec.Lang)
	}
	choice, merr := ui.Menu([]string{label, "search for something else"}, 0, "\ncontinue watching?")
	if merr != nil {
		return out, errAnimeCancelled
	}
	if choice != 0 {
		return out, nil
	}
	if pt.CaughtUp {
		chosen, perr := ui.Pick(episodeLabels(avail), fmt.Sprintf("\n%s (%s):", name, rec.Lang), "episodes", pt.Index)
		if perr != nil {
			return out, errAnimeCancelled
		}
		pt.Index, pt.Start = chosen, 0
	}
	out.chosen = true
	out.show, out.avail, out.lang, out.idx, out.start = show, avail, rec.Lang, pt.Index, pt.Start
	return out, nil
}

// animeFallback runs the catalogue link search after the playback site
// could not be reached or had no match.
func animeFallback(query string, cause error) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return fmt.Errorf("miruro.cx failed: %w", cause)
	}
	fmt.Fprintf(os.Stderr, "miruro.cx failed (%v)\n", cause)
	fmt.Fprintln(os.Stderr, "falling back to FMHY anime links...")
	if err := animeCatalogue(query); err != nil {
		return fmt.Errorf("miruro.cx failed (%v); FMHY anime links fallback also failed: %w", cause, err)
	}
	return nil
}

// animeProviderDown reports whether err looks like the playback site failing
// (network trouble, server errors) rather than simply not having a source.
func animeProviderDown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, anime.ErrNoSource) || errors.Is(err, anime.ErrNotFound) {
		return false
	}
	return true
}

// animeDeliver prints streams, writes a playlist, or plays in mpv.
func animeDeliver(ctx context.Context, ui *picker.UI, client *anime.Client, play animePlay, histPath string, history *watch.History) error {
	if animePrint || animeM3U != "" {
		epsToResolve := make([]anime.Episode, len(play.picked))
		for i, idx := range play.picked {
			epsToResolve[i] = play.avail[idx]
		}
		entries, providerErr := animeResolveMany(ctx, client, play.show, epsToResolve, play.lang, len(epsToResolve) == 1)
		defer func() {
			for _, e := range entries {
				if e.stream.SubFile != "" {
					_ = os.Remove(e.stream.SubFile)
				}
			}
		}()
		if len(entries) == 0 {
			if providerErr != nil {
				name := play.show.Title.Display()
				fmt.Fprintln(os.Stderr, "miruro.cx could not prepare this episode; falling back to FMHY anime links...")
				if err := animeCatalogue(name); err != nil {
					return fmt.Errorf("miruro.cx could not play %s (%v); FMHY anime links fallback also failed: %w", name, providerErr, err)
				}
				return nil
			}
			return errors.New("nothing to play")
		}
		if animePrint {
			for _, e := range entries {
				fmt.Println(e.stream.URL)
			}
			return nil
		}
		name := play.show.Title.Display()
		first := entries[0].ep.NumLabel()
		last := entries[len(entries)-1].ep.NumLabel()
		span := first
		if first != last {
			span = first + "-" + last
		}
		target := animeM3U
		if target == "auto" || strings.TrimSpace(target) == "" {
			id := play.show.AnimeID
			if id == "" {
				id = play.show.Slug
			}
			if id == "" {
				id = "kamui-anime"
			}
			target = fmt.Sprintf("%s-%s-%s.m3u", id, span, play.lang)
		}
		m3u := make([]m3uEntry, len(entries))
		for i, e := range entries {
			m3u[i] = m3uEntry{Name: anime.EpisodeTitle(name, e.ep), URL: e.stream.URL}
		}
		if err := writeM3U(target, m3u, fmt.Sprintf("%s %s (%s)", name, span, play.lang)); err != nil {
			return err
		}
		if abs, err := filepath.Abs(target); err == nil {
			fmt.Println(abs)
		} else {
			fmt.Println(target)
		}
		return nil
	}

	mpvPath, err := player.LookPathTool("mpv")
	if err != nil {
		return fmt.Errorf("mpv not found; install it and ensure it is on PATH (run 'kamui doctor')")
	}
	var stop *int
	if play.isRange {
		last := play.picked[len(play.picked)-1]
		stop = &last
	}
	return bingeLoop(ctx, ui, client, play.show, play.avail, play.lang, play.picked[0], play.start, stop, mpvPath, histPath, history)
}

type resolvedEpisode struct {
	ep     anime.Episode
	stream anime.Stream
	err    error
}

// animeResolveMany resolves episodes in parallel (up to four at a time),
// keeping order. Failures are reported to stderr and skipped. It also returns
// the first failure that looks like the provider being down, so the caller
// can fall back to FMHY links.
func animeResolveMany(ctx context.Context, client *anime.Client, show anime.Show, eps []anime.Episode, lang anime.Language, withSubtitle bool) ([]resolvedEpisode, error) {
	if len(eps) > 1 {
		fmt.Fprintf(os.Stderr, "resolving %d episodes...\n", len(eps))
	}
	results := make([]resolvedEpisode, len(eps))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, ep := range eps {
		wg.Add(1)
		go func(i int, ep anime.Episode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i].ep = ep
			pctx, cancel := context.WithTimeout(ctx, animePrepareTimeout)
			defer cancel()
			results[i].stream, results[i].err = client.Resolve(pctx, show, ep, lang, withSubtitle)
		}(i, ep)
	}
	wg.Wait()
	out := make([]resolvedEpisode, 0, len(eps))
	var providerErr error
	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(os.Stderr, "  skipping episode %s: %v\n", r.ep.NumLabel(), r.err)
			if providerErr == nil && animeProviderDown(r.err) {
				providerErr = r.err
			}
			continue
		}
		out = append(out, r)
	}
	return out, providerErr
}

// makeResolver adapts the anime client into the player's episode resolver.
// Subtitles are downloaded for sub playback only; the player owns the
// subtitle file and removes it when the session ends.
func makeResolver(client *anime.Client, _ *picker.UI, show anime.Show, avail []anime.Episode, lang anime.Language) player.ResolveFunc {
	return func(rctx context.Context, idx int, _ func(string, float64)) (player.StreamInfo, error) {
		if idx < 0 || idx >= len(avail) {
			return player.StreamInfo{}, fmt.Errorf("episode index %d out of range", idx)
		}
		ep := avail[idx]
		pctx, cancel := context.WithTimeout(rctx, animePrepareTimeout)
		defer cancel()
		stream, err := client.Resolve(pctx, show, ep, lang, lang == anime.Sub)
		if err != nil {
			return player.StreamInfo{}, err
		}
		return player.StreamInfo{
			URL:      stream.URL,
			Title:    anime.EpisodeTitle(show.Title.Display(), ep),
			Provider: stream.Provider,
			Referer:  stream.Referer,
			Origin:   stream.Origin,
			SubFile:  stream.SubFile,
		}, nil
	}
}

// bingeLoop plays one mpv session and then shows the post-playback menu
// (resume, next, replay, pick episode, quit) until the viewer leaves.
func bingeLoop(ctx context.Context, ui *picker.UI, client *anime.Client, show anime.Show, avail []anime.Episode, lang anime.Language, idx int, start float64, stop *int, mpvPath, histPath string, history *watch.History) error {
	name := show.Title.Display()
	resolve := makeResolver(client, ui, show, avail, lang)

	persist := func(res player.Result) {
		if histPath == "" || res.Status == player.StatusFailed {
			return
		}
		if res.HasVolume {
			history.SetVolume(res.Volume)
		}
		if len(res.Changed) > 0 {
			history.MergeTweaks(show.Slug, lang, res.Changed)
		}
		if res.Index >= 0 && res.Index < len(avail) {
			ep := avail[res.Index]
			now := time.Now()
			switch {
			case res.Watched:
				// Finished: a nil position means "watched", so next time
				// resumes at the following episode.
				history.Remember(show.Slug, name, lang, ep.Num(), ep.Title, nil, now)
			case res.Position != nil:
				history.Remember(show.Slug, name, lang, ep.Num(), ep.Title, res.Position, now)
			}
		}
		if err := history.Save(histPath); err != nil {
			fmt.Fprintf(os.Stderr, "kamui: could not save watch history: %v\n", err)
		}
	}

	for {
		opts := player.BingeOptions{
			MpvPath: mpvPath,
			Lang:    lang,
			Start:   idx,
			Last:    len(avail) - 1,
			StartAt: start,
			Volume:  history.Volume,
			Tweaks:  history.TweaksFor(show.Slug, lang),
			NoSkip:  animeNoSkip,
			Resolve: resolve,
			Label:   func(i int) string { return "episode " + avail[i].NumLabel() },
			OnStart: func(info player.StreamInfo) {
				source := info.Provider
				if source == "" {
					source = "miruro"
				}
				fmt.Fprintf(os.Stderr, "%s  (%s, %s)\n", info.Title, lang, source)
			},
		}
		if stop != nil && *stop >= 0 && *stop < len(avail) {
			opts.Last = *stop
		}
		if len(opts.Tweaks) > 0 {
			fmt.Fprintf(os.Stderr, "your settings for %s (%s): %s\n", name, lang, formatTweaks(opts.Tweaks))
		}

		res := animeBinge(ctx, opts)
		persist(res)

		if res.Status == player.StatusQuit {
			return nil
		}
		if res.Status == player.StatusFailed {
			if ctx.Err() != nil {
				return nil
			}
			failedEp := avail[idx]
			fmt.Fprintf(os.Stderr, "episode %s: %v\n", failedEp.NumLabel(), res.Err)
			if animeProviderDown(res.Err) {
				fmt.Fprintln(os.Stderr, "miruro.cx could not prepare this episode; falling back to FMHY anime links...")
				if err := animeCatalogue(name); err != nil {
					return fmt.Errorf("miruro.cx could not play %s (%v); FMHY anime links fallback also failed: %w", name, res.Err, err)
				}
				return nil
			}
		}
		if res.Index >= 0 && res.Index < len(avail) {
			idx = res.Index
		}
		if res.Status == player.StatusDone && stop != nil && idx >= *stop {
			fmt.Fprintf(os.Stderr, "\n%s %s: end of the range\n", name, avail[*stop].NumLabel())
			return nil
		}

		// Post-playback menu, with the useful action first and quit last.
		var labels, actions []string
		add := func(label, action string) {
			labels = append(labels, label)
			actions = append(actions, action)
		}
		if res.Status == player.StatusStopped && res.Position != nil {
			add(fmt.Sprintf("resume    %s at %s", avail[idx].NumLabel(), watch.Clock(*res.Position)), "resume")
		}
		if idx+1 < len(avail) {
			add(fmt.Sprintf("next      %s", strings.TrimSpace(avail[idx+1].Label())), "next")
		}
		if res.Status != player.StatusFailed {
			if res.Status == player.StatusDone {
				add("replay", "replay")
			} else {
				add(fmt.Sprintf("restart   %s", avail[idx].NumLabel()), "replay")
			}
		}
		add("pick episode", "pick")
		add("quit", "quit")

		defaultIdx := len(actions) - 1
		if len(actions) > 1 && res.Status != player.StatusFailed && (actions[0] == "resume" || actions[0] == "next") {
			defaultIdx = 0
		}
		head := "done"
		switch res.Status {
		case player.StatusStopped:
			pos := 0.0
			if res.Position != nil {
				pos = *res.Position
			}
			head = "stopped at " + watch.Clock(pos)
		case player.StatusFailed:
			head = "unavailable"
		}
		choice, err := ui.Menu(labels, defaultIdx, fmt.Sprintf("\n%s %s %s:", name, avail[idx].NumLabel(), head))
		if err != nil {
			return nil
		}
		switch actions[choice] {
		case "quit":
			return nil
		case "resume":
			if res.Position != nil {
				start = *res.Position
			} else {
				start = 0
			}
		case "next":
			idx++
			start = 0
		case "replay":
			start = 0
		case "pick":
			chosen, perr := ui.Pick(episodeLabels(avail), fmt.Sprintf("%s (%s):", name, lang), "episodes", idx)
			if perr != nil {
				return nil
			}
			idx, start, stop = chosen, 0, nil
		}
	}
}

func formatTweaks(t map[string]float64) string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %g", k, t[k]))
	}
	return strings.Join(parts, "  ")
}

type m3uEntry struct {
	Name string
	URL  string
}

// writeM3U writes a standard EXTM3U playlist.
func writeM3U(path string, entries []m3uEntry, title string) error {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#PLAYLIST:" + title + "\n")
	for _, e := range entries {
		name := strings.ReplaceAll(strings.ReplaceAll(e.Name, "\r", " "), "\n", " ")
		b.WriteString("#EXTINF:-1," + name + "\n")
		b.WriteString(e.URL + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("write playlist %s: %w", path, err)
	}
	return nil
}

// runAnimeCatalogue is the original catalogue search: it searches FMHY anime
// streaming sources in parallel and prints browser links (or JSON).
func runAnimeCatalogue(query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return fmt.Errorf("usage: kamui anime [flags] <title>")
	}

	fmt.Fprintf(os.Stderr, "loading anime sources for %q...\n", query)
	all, err := loadSources()
	if err != nil {
		return err
	}
	sources := animeSources(all)
	if len(sources) == 0 {
		return fmt.Errorf("no anime sources found in the catalogue")
	}
	sources = limitSources(sources, animeMax)

	fmt.Fprintf(os.Stderr, "checking %d anime sources for availability...\n", len(sources))
	alive, err := aliveSources(sources, animeRefresh)
	if err != nil {
		return err
	}
	if len(alive) == 0 {
		return fmt.Errorf("no reachable anime sources; try 'kamui anime %q --refresh'", query)
	}

	cfg := search.DefaultConfig()
	cfg.Workers = animeWorkers
	cfg.Timeout = animeTimeout
	cfg.Limit = animeLimit
	cfg.OnProgress = func(done, total int) {
		if done == total || done%5 == 0 {
			fmt.Fprintf(os.Stderr, "search progress: %d/%d anime sites checked\n", done, total)
		}
	}

	fmt.Fprintf(os.Stderr, "searching %d live anime sites for %q...\n", len(alive), query)
	searchCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	results, attempts := search.Run(searchCtx, alive, query, cfg)

	if animeDebug {
		for _, a := range attempts {
			fmt.Fprintf(os.Stderr, "  %-28s code=%-4s anchors=%-4s matched=%-3s via=%-10s %s\n",
				a.Host, itoa(a.Code), itoa(a.Anchors), itoa(a.Matched), a.Via, a.Err)
		}
	}

	if animeJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if len(results) == 0 {
		return fmt.Errorf("no anime results for %q; try the full title or '--refresh'", query)
	}

	printSearch(results)
	return nil
}
