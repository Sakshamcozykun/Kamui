package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Seams for tests.
var (
	browserLookPath = exec.LookPath
	browserStart    = startDetached
)

func startDetached(name string, args ...string) error {
	c := exec.Command(name, args...)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

// openBrowser opens a URL in the user's default browser. Tests replace it to
// observe what the reader or book picker would launch.
var openBrowser = openBrowserURL

// openBrowserURL opens rawURL in the user's default browser. It works on
// Windows, macOS, and Linux without extra dependencies and never waits for
// the browser to exit.
func openBrowserURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("empty URL")
	}
	switch runtime.GOOS {
	case "windows":
		return browserStart("rundll32", "url.dll,FileProtocolHandler", rawURL)
	case "darwin":
		return browserStart("open", rawURL)
	}
	if env := strings.TrimSpace(os.Getenv("BROWSER")); env != "" {
		if _, err := browserLookPath(env); err == nil {
			if err := browserStart(env, rawURL); err == nil {
				return nil
			}
		}
	}
	candidates := [][]string{
		{"xdg-open", rawURL},
		{"gio", "open", rawURL},
		{"sensible-browser", rawURL},
		{"x-www-browser", rawURL},
		{"firefox", rawURL},
		{"chromium", rawURL},
		{"google-chrome", rawURL},
	}
	var failures []string
	for _, candidate := range candidates {
		if _, err := browserLookPath(candidate[0]); err != nil {
			continue
		}
		if err := browserStart(candidate[0], candidate[1:]...); err == nil {
			return nil
		} else {
			failures = append(failures, candidate[0]+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("could not launch a browser (%s)", strings.Join(failures, "; "))
	}
	return fmt.Errorf("no browser opener found (tried xdg-open, gio, sensible-browser)")
}
