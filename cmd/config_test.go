package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/fmhy"
	"github.com/sakshamcozykun/kamui/internal/probe"
	"github.com/spf13/cobra"
)

func setConfigTestDirs(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AppData", filepath.Join(home, "appdata"))
	t.Setenv("LocalAppData", filepath.Join(home, "localappdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("PATH", t.TempDir())
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(configDir, "kamui"), filepath.Join(cacheDir, "kamui")
}

func runConfigTest(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	command := &cobra.Command{}
	command.SetOut(&out)
	if err := configCmd.RunE(command, nil); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestConfigReportsOfflineDiagnostics(t *testing.T) {
	configDir, cache := setConfigTestDirs(t)
	const envKey = "TEST-ONLY-OMDB-KEY"
	const fileKey = "TEST-ONLY-FILE-KEY"
	const privateTitle = "TEST-ONLY-PRIVATE-TITLE"
	t.Setenv("OMDB_API_KEY", envKey)
	paths := map[string]string{
		filepath.Join(configDir, "config.json"):     `{"omdb_api_key":"` + fileKey + `"}`,
		filepath.Join(configDir, "library.json"):    `{"watchlist":[{"title":"` + privateTitle + `"}],"history":[{},{}]}`,
		filepath.Join(cache, "fmhy", fmhy.DocVideo): "fixture only",
	}
	for name, contents := range paths {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fileTime := time.Now().Add(-3*time.Hour - 10*time.Minute)
	catalogue := filepath.Join(cache, "fmhy", fmhy.DocVideo)
	if err := os.Chtimes(catalogue, fileTime, fileTime); err != nil {
		t.Fatal(err)
	}
	executable := "mpv"
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), executable), []byte("not executed"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, state := range []struct {
		name string
		age  time.Duration
	}{
		{"fresh", 11 * time.Hour},
		{"stale", 13 * time.Hour},
	} {
		snapshot := probe.Snapshot{Taken: time.Now().Add(-state.age), Results: make([]probe.Result, 2)}
		data, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, "probe.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		output := runConfigTest(t)
		for _, want := range []string{
			"Config file: " + filepath.Join(configDir, "config.json"),
			"OMDb key: configured",
			"Cache directory: " + cache,
			"Catalogue cache: 3h10m0s old",
			"Probe cache: 2 entries (" + state.name + ")",
			"Library: 1 watchlist, 2 history",
			"Tools: mpv found, yt-dlp missing, ffmpeg missing",
		} {
			if !strings.Contains(output, want) {
				t.Errorf("missing %q in %q", want, output)
			}
		}
		for _, private := range []string{envKey, fileKey, privateTitle} {
			if strings.Contains(output, private) {
				t.Error("config output leaked fixture contents")
			}
		}
	}
}

func TestConfigDoesNotCreateDirectories(t *testing.T) {
	configDir, cache := setConfigTestDirs(t)
	t.Setenv("OMDB_API_KEY", "")
	output := runConfigTest(t)
	for _, want := range []string{
		"OMDb key: not configured", "Catalogue cache: missing",
		"Probe cache: missing", "Library: 0 watchlist, 0 history",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in %q", want, output)
		}
	}
	for _, dir := range []string{configDir, cache} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("status must not create %s: %v", dir, err)
		}
	}
}
