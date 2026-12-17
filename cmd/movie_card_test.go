package cmd

import (
	"os"
	"testing"

	"github.com/cozykun/goimg"
)

func clearTerminalEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GOIMG_PROTOCOL", "WT_SESSION", "TERM", "TERM_PROGRAM",
		"KITTY_WINDOW_ID", "LC_TERMINAL", "WEZTERM_EXECUTABLE",
		"GHOSTTY_RESOURCES_DIR",
	} {
		t.Setenv(key, "")
	}
}

func TestPosterProtocolWindowsTerminalUsesHalfblock(t *testing.T) {
	clearTerminalEnv(t)
	t.Setenv("WT_SESSION", "session-id")
	t.Setenv("TERM", "xterm-256color")

	if got := posterProtocol(); got != goimg.ProtocolHalfblock {
		t.Errorf("protocol = %q, want halfblock", got)
	}
	cfg := posterConfig()
	if cfg.MaxWidth != 32 || cfg.MaxHeight != 72 {
		t.Errorf("halfblock bounds = %dx%d, want 32x72", cfg.MaxWidth, cfg.MaxHeight)
	}
	if cfg.Output != os.Stderr {
		t.Error("poster output should be stderr so it stays with the movie card")
	}
}

func TestPosterProtocolPrefersNativeGraphicsTerminal(t *testing.T) {
	clearTerminalEnv(t)
	t.Setenv("WT_SESSION", "session-id")
	t.Setenv("WEZTERM_EXECUTABLE", "/usr/bin/wezterm")

	if got := posterProtocol(); got != goimg.ProtocolAuto {
		t.Errorf("protocol = %q, want auto", got)
	}
	cfg := posterConfig()
	if cfg.MaxWidth != 0 || cfg.MaxHeight != 0 {
		t.Errorf("native protocol bounds should stay unset, got %dx%d", cfg.MaxWidth, cfg.MaxHeight)
	}
}

func TestPosterProtocolExplicitOverrideWins(t *testing.T) {
	clearTerminalEnv(t)
	t.Setenv("WT_SESSION", "session-id")
	t.Setenv("GOIMG_PROTOCOL", "SIXEL")

	if got := posterProtocol(); got != goimg.ProtocolSixel {
		t.Errorf("protocol = %q, want sixel", got)
	}
	if cfg := posterConfig(); cfg.MaxWidth != 0 || cfg.MaxHeight != 0 {
		t.Errorf("sixel bounds should stay unset, got %dx%d", cfg.MaxWidth, cfg.MaxHeight)
	}
}

func TestPosterProtocolOutsideWindowsTerminalUsesAuto(t *testing.T) {
	clearTerminalEnv(t)
	t.Setenv("TERM", "xterm-256color")

	if got := posterProtocol(); got != goimg.ProtocolAuto {
		t.Errorf("protocol = %q, want auto", got)
	}
}
