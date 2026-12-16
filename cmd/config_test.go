package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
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
			"Video catalogue cache: cached 3h10m ago",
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
		"OMDb key: not configured", "Video catalogue cache: missing",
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

func TestConfigUnavailableCacheDirectory(t *testing.T) {
	var out bytes.Buffer
	printCacheStatus(&out, "", time.Unix(0, 0))
	want := "Cache directory: unavailable\nVideo catalogue cache: unavailable\nProbe cache: unavailable\n"
	if out.String() != want {
		t.Fatalf("unexpected cache diagnostics: %q", out.String())
	}
}

func TestConfigMalformedDiagnosticsDoNotLeak(t *testing.T) {
	configDir, cache := setConfigTestDirs(t)
	const marker = "SYNTHETIC-PRIVATE-CONTENTS"
	t.Setenv("OMDB_API_KEY", "")
	for _, file := range []string{filepath.Join(configDir, "library.json"), filepath.Join(cache, "probe.json")} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(`{"unexpected":"`+marker+`"`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := runConfigTest(t)
	for _, want := range []string{"Library: unavailable (invalid data)", "Probe cache: unavailable (invalid data)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, marker) {
		t.Fatal("diagnostics leaked fixture contents")
	}
}

func TestConfigDurationAndPermissionDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Minute, "<1m"}, {59 * time.Second, "<1m"}, {10 * time.Minute, "10m"},
		{time.Hour, "1h"}, {3*time.Hour + 10*time.Minute + 59*time.Second, "3h10m"},
	} {
		if got := cacheAge(tc.d); got != tc.want {
			t.Errorf("age %v: %q, want %q", tc.d, got, tc.want)
		}
	}
	err := fmt.Errorf("reading private fixture: %w", os.ErrPermission)
	if got := diagnosticError(err); got != "permission denied" {
		t.Errorf("permission diagnostic %q, want fixed message", got)
	}
}
