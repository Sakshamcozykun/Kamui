package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cozykun/goimg"
	"github.com/sakshamcozykun/kamui/internal/imdb"
)

func printMovieCard(movie imdb.Movie) {
	fmt.Fprintf(os.Stderr, "\n%s (%d)\n", movie.Title, movie.Year)
	if movie.Rating > 0 {
		fmt.Fprintf(os.Stderr, "IMDb rating: %.1f/10\n", movie.Rating)
	} else {
		fmt.Fprintln(os.Stderr, "IMDb rating: unavailable")
	}
	if movie.Runtime != "" {
		fmt.Fprintf(os.Stderr, "Runtime: %s\n", movie.Runtime)
	}
	if movie.Genre != "" {
		fmt.Fprintf(os.Stderr, "Genre: %s\n", movie.Genre)
	}
	if movie.Plot != "" {
		fmt.Fprintf(os.Stderr, "Plot: %s\n", movie.Plot)
	}
	if movie.Poster == "" {
		return
	}
	if err := printPoster(movie.Poster); err != nil {
		fmt.Fprintf(os.Stderr, "Could not render poster: %v\n", err)
	}
}

// printPoster renders a poster image using goimg, which supports sixel,
// kitty, iTerm2 and a portable half-block renderer. The image goes to stderr
// so it stays with the movie card and out of piped search results.
func printPoster(posterURL string) error {
	if os.Getenv("NO_COLOR") != "" {
		return nil
	}
	fmt.Fprintln(os.Stderr, "Poster:")
	player := goimg.New(posterConfig())
	err := player.ViewImage(posterURL)
	if isSyncError(err) {
		// The poster bytes were already written; flushing a terminal buffer is
		// best-effort and can fail on Windows handles.
		return nil
	}
	return err
}

// isSyncError reports whether err is only a failed os.File.Sync after output
// was written. Some terminals reject FlushFileBuffers on Windows shells.
func isSyncError(err error) bool {
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && pathErr.Op == "sync"
}

func posterConfig() goimg.Config {
	cfg := goimg.Config{
		Output:   os.Stderr,
		Protocol: posterProtocol(),
	}
	if cfg.Protocol == goimg.ProtocolHalfblock {
		// For half-block output the bounds are in character cells/pixels.
		// Keep the poster compact instead of filling the whole terminal.
		cfg.MaxWidth, cfg.MaxHeight = 32, 72
	}
	return cfg
}

// posterProtocol resolves the terminal graphics protocol to use.
//
// goimg treats WT_SESSION as a sixel hint, but Windows Terminal does not draw
// sixel by default, which leaves raw escape sequences on screen. Use the
// portable half-block renderer in that case unless the environment clearly
// belongs to a terminal with its own graphics protocol. GOIMG_PROTOCOL
// (sixel, kitty, iterm2, halfblock) always wins when set.
func posterProtocol() goimg.Protocol {
	if forced := goimg.Protocol(strings.ToLower(strings.TrimSpace(os.Getenv("GOIMG_PROTOCOL")))); forced != "" {
		switch forced {
		case goimg.ProtocolSixel, goimg.ProtocolKitty, goimg.ProtocolITerm2, goimg.ProtocolHalfblock:
			return forced
		}
	}
	if os.Getenv("WT_SESSION") != "" && !terminalGraphicsHint() {
		return goimg.ProtocolHalfblock
	}
	return goimg.ProtocolAuto
}

// terminalGraphicsHint reports whether the environment names a terminal that
// speaks a native image protocol other than sixel.
func terminalGraphicsHint() bool {
	term := strings.ToLower(os.Getenv("TERM"))
	program := os.Getenv("TERM_PROGRAM")
	return os.Getenv("KITTY_WINDOW_ID") != "" ||
		strings.Contains(term, "kitty") ||
		program == "iTerm.app" ||
		os.Getenv("LC_TERMINAL") == "iTerm2" ||
		os.Getenv("WEZTERM_EXECUTABLE") != "" ||
		program == "WezTerm" ||
		program == "ghostty" ||
		os.Getenv("GHOSTTY_RESOURCES_DIR") != "" ||
		strings.Contains(term, "mlterm") ||
		strings.Contains(term, "foot") ||
		strings.Contains(term, "contour")
}
