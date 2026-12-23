package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssetName(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
		ok           bool
	}{
		{"windows", "amd64", "kamui-windows-amd64.exe", true},
		{"windows", "arm64", "kamui-windows-arm64.exe", true},
		{"linux", "amd64", "kamui-linux-amd64", true},
		{"linux", "arm64", "kamui-linux-arm64", true},
		{"darwin", "amd64", "kamui-darwin-amd64", true},
		{"darwin", "arm64", "kamui-darwin-arm64", true},
		{"freebsd", "amd64", "", false},
		{"linux", "386", "", false},
	}
	for _, tc := range cases {
		got, ok := AssetName(tc.goos, tc.goarch)
		if got != tc.want || ok != tc.ok {
			t.Errorf("AssetName(%s, %s) = %q, %v; want %q, %v", tc.goos, tc.goarch, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseChecksum(t *testing.T) {
	sum := strings.Repeat("ab", sha256.Size)
	data := []byte("deadbeef  other-file\n" + strings.ToUpper(sum) + " *kamui-linux-amd64\n")
	got, err := parseChecksum(data, "kamui-linux-amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got != sum {
		t.Errorf("checksum = %q, want %q", got, sum)
	}
	if _, err := parseChecksum(data, "missing"); err == nil {
		t.Error("missing asset checksum should fail")
	}
	if _, err := parseChecksum([]byte("short  kamui-linux-amd64\n"), "kamui-linux-amd64"); err == nil {
		t.Error("short checksum should fail")
	}
	if _, err := parseChecksum([]byte(strings.Repeat("zz", sha256.Size)+"  kamui-linux-amd64\n"), "kamui-linux-amd64"); err == nil {
		t.Error("non-hex checksum should fail")
	}
}

func TestFetchLatestCommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version.txt" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("kamui") == "" {
			t.Error("version request should bypass caches")
		}
		if r.Header.Get("Cache-Control") != "no-cache" {
			t.Errorf("Cache-Control = %q", r.Header.Get("Cache-Control"))
		}
		fmt.Fprint(w, " abc123def456\n")
	}))
	defer srv.Close()

	got, err := fetchLatestCommit(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got != "abc123def456" {
		t.Errorf("commit = %q", got)
	}

	srv.Close()
	if _, err := fetchLatestCommit(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Error("closed server should fail")
	}
}

func TestFetchLatestCommitStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no release", http.StatusNotFound)
	}))
	defer srv.Close()
	if _, err := fetchLatestCommit(context.Background(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want 404", err)
	}
}

func TestFetchChecksumAndDownload(t *testing.T) {
	payload := []byte("new kamui executable bytes\x00\x01")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	asset, _ := AssetName("linux", "amd64")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sha256sums.txt":
			fmt.Fprintf(w, "%s  %s\n", hexSum, asset)
		case "/" + asset:
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := srv.Client()
	gotSum, err := fetchChecksum(context.Background(), client, srv.URL, asset)
	if err != nil {
		t.Fatal(err)
	}
	if gotSum != hexSum {
		t.Errorf("checksum = %q, want %q", gotSum, hexSum)
	}

	dir := t.TempDir()
	path, err := downloadExecutable(context.Background(), client, srv.URL, asset, gotSum, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if filepath.Dir(path) != dir {
		t.Errorf("staged file %q is not in %q", path, dir)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(payload) {
		t.Errorf("downloaded bytes = %q, want %q", data, payload)
	}

	// A bad checksum keeps the target directory clean.
	_, err = downloadExecutable(context.Background(), client, srv.URL, asset, strings.Repeat("00", sha256.Size), dir)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("mismatch error = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("leftover files after failed download: %v", entries)
	}

	// Missing asset and empty asset both fail cleanly.
	if _, err := downloadExecutable(context.Background(), client, srv.URL, "missing", gotSum, dir); err == nil {
		t.Error("missing asset should fail")
	}
}

func TestDownloadEmptyBody(t *testing.T) {
	asset, _ := AssetName("linux", "amd64")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	dir := t.TempDir()
	_, err := downloadExecutable(context.Background(), srv.Client(), srv.URL, asset, strings.Repeat("00", sha256.Size), dir)
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("error = %v, want empty", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("temporary file left after empty response: %v", entries)
	}
}

func TestReplaceExecutableForWindows(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "kamui.exe")
	staged := filepath.Join(dir, "kamui.exe.new-1")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceExecutableFor(exe, staged, "windows"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" {
		t.Errorf("exe = %q, want new", data)
	}
	olds, err := filepath.Glob(exe + ".old-*")
	if err != nil || len(olds) != 1 {
		t.Fatalf("old binaries = %v, %v", olds, err)
	}
	if oldData, err := os.ReadFile(olds[0]); err != nil || string(oldData) != "old" {
		t.Errorf("old data = %q, %v", oldData, err)
	}
	cleanupStale(exe)
	if left, _ := filepath.Glob(exe + ".old-*"); len(left) != 0 {
		t.Errorf("stale old binaries not cleaned: %v", left)
	}
}

func TestReplaceExecutableForUnix(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "kamui")
	staged := filepath.Join(dir, "kamui.new-1")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceExecutableFor(exe, staged, "linux"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil || string(data) != "new" {
		t.Fatalf("exe = %q, %v", data, err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Errorf("staged file still exists: %v", err)
	}
}

func TestReplaceExecutableRestoresOnFailure(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "kamui.exe")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "does-not-exist")
	if err := replaceExecutableFor(exe, missing, "windows"); err == nil {
		t.Fatal("replace with missing staged file should fail")
	}
	data, err := os.ReadFile(exe)
	if err != nil || string(data) != "old" {
		t.Fatalf("exe after failed replace = %q, %v", data, err)
	}
}

func TestAutoUpdateSkips(t *testing.T) {
	t.Setenv("KAMUI_NO_UPDATE", "1")
	if restarted, _ := AutoUpdate([]string{"kamui"}, "abc"); restarted {
		t.Error("KAMUI_NO_UPDATE should skip updating")
	}
	t.Setenv("KAMUI_NO_UPDATE", "")
	t.Setenv("KAMUI_UPDATED", "1")
	if restarted, _ := AutoUpdate([]string{"kamui"}, "abc"); restarted {
		t.Error("KAMUI_UPDATED should skip updating")
	}
	t.Setenv("KAMUI_UPDATED", "")
	if restarted, _ := AutoUpdate([]string{"kamui"}, ""); restarted {
		t.Error("empty commit should skip updating")
	}
}

func TestSetEnv(t *testing.T) {
	env := []string{"A=1", "KAMUI_UPDATED=old", "B=2"}
	got := setEnv(env, "KAMUI_UPDATED", "1")
	want := []string{"A=1", "B=2", "KAMUI_UPDATED=1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("env = %v, want %v", got, want)
	}
}
