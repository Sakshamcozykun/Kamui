// Package selfupdate keeps the installed Kamui binary current by checking the
// latest GitHub release before a command runs.
//
// Every normal run asks for the release's version.txt and compares its commit
// with the revision embedded in this build. When they differ, the matching
// platform binary is downloaded, verified against sha256sums.txt, swapped into
// place, and started with the original arguments. Network or release problems
// never block the command; the current build simply runs as usual.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL points at the assets of the repository's latest release.
const DefaultBaseURL = "https://github.com/Sakshamcozykun/Kamui/releases/latest/download"

const (
	maxBinaryBytes = 160 << 20
	maxTextBytes   = 64 << 10
)

// BuildCommit returns the VCS revision Go embedded in the executable, if any.
func BuildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return ""
}

// BuildModified reports whether the executable was built from a dirty working
// tree. Development builds are left alone so local edits are not replaced.
func BuildModified() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.modified" {
			return setting.Value == "true"
		}
	}
	return false
}

// AssetName returns the release asset name for a platform.
func AssetName(goos, goarch string) (string, bool) {
	switch goos {
	case "windows", "linux", "darwin":
	default:
		return "", false
	}
	switch goarch {
	case "amd64", "arm64":
	default:
		return "", false
	}
	name := "kamui-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name, true
}

// AutoUpdate checks the latest release and, when it differs from commit,
// replaces the running executable and runs it with the same arguments. It
// returns restarted=true when the replacement process ran and exitCode is the
// code Kamui should exit with. Any failure keeps the current process going.
func AutoUpdate(args []string, commit string) (restarted bool, exitCode int) {
	if os.Getenv("KAMUI_NO_UPDATE") != "" || os.Getenv("KAMUI_UPDATED") != "" {
		return false, 0
	}
	if commit == "" || BuildModified() {
		return false, 0
	}
	exe, err := os.Executable()
	if err != nil {
		return false, 0
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	cleanupStale(exe)

	asset, ok := AssetName(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return false, 0
	}
	base := strings.TrimRight(os.Getenv("KAMUI_UPDATE_URL"), "/")
	if base == "" {
		base = DefaultBaseURL
	}

	metaClient := &http.Client{Timeout: 4 * time.Second}
	latest, err := fetchLatestCommit(context.Background(), metaClient, base)
	if err != nil || latest == "" || strings.EqualFold(latest, commit) {
		return false, 0
	}

	downloadClient := &http.Client{Timeout: 2 * time.Minute}
	sum, err := fetchChecksum(context.Background(), downloadClient, base, asset)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kamui: auto-update failed: %v\n", err)
		return false, 0
	}
	staged, err := downloadExecutable(context.Background(), downloadClient, base, asset, sum, filepath.Dir(exe))
	if err != nil {
		fmt.Fprintf(os.Stderr, "kamui: auto-update failed: %v\n", err)
		return false, 0
	}
	if err := replaceExecutable(exe, staged); err != nil {
		_ = os.Remove(staged)
		fmt.Fprintf(os.Stderr, "kamui: auto-update failed: %v\n", err)
		return false, 0
	}

	fmt.Fprintf(os.Stderr, "kamui: updated to %s, restarting...\n", shortCommit(latest))
	cmd := exec.Command(exe, args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = setEnv(os.Environ(), "KAMUI_UPDATED", "1")
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code := exitErr.ExitCode()
			if code < 0 {
				code = 1
			}
			return true, code
		}
		fmt.Fprintf(os.Stderr, "kamui: auto-update could not restart: %v\n", err)
		return false, 0
	}
	return true, 0
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func cacheBust(url string) string {
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	return url + sep + "kamui=" + strconv.FormatInt(time.Now().UnixNano(), 10)
}

func getText(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cacheBust(url), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kamui-selfupdate")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTextBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxTextBytes {
		return nil, fmt.Errorf("%s: response too large", url)
	}
	return data, nil
}

func fetchLatestCommit(ctx context.Context, client *http.Client, base string) (string, error) {
	data, err := getText(ctx, client, base+"/version.txt")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func fetchChecksum(ctx context.Context, client *http.Client, base, asset string) (string, error) {
	data, err := getText(ctx, client, base+"/sha256sums.txt")
	if err != nil {
		return "", err
	}
	return parseChecksum(data, asset)
}

func parseChecksum(data []byte, asset string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name != asset {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != sha256.Size*2 {
			return "", fmt.Errorf("invalid checksum for %s", asset)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return "", fmt.Errorf("invalid checksum for %s", asset)
		}
		return sum, nil
	}
	return "", fmt.Errorf("no checksum for %s", asset)
}

func downloadExecutable(ctx context.Context, client *http.Client, base, asset, wantSum, dir string) (path string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cacheBust(base+"/"+asset), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "kamui-selfupdate")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: HTTP %d", asset, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(asset)+".new-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxBinaryBytes+1))
	if err != nil {
		_ = tmp.Close()
		return "", err
	}
	if n > maxBinaryBytes {
		_ = tmp.Close()
		return "", fmt.Errorf("%s is too large", asset)
	}
	if n == 0 {
		_ = tmp.Close()
		return "", fmt.Errorf("%s is empty", asset)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(got, wantSum) {
		return "", fmt.Errorf("checksum mismatch for %s", asset)
	}
	if err := os.Chmod(tmpName, 0o755); err != nil && runtime.GOOS != "windows" {
		return "", err
	}
	return tmpName, nil
}

func replaceExecutable(exe, staged string) error {
	return replaceExecutableFor(exe, staged, runtime.GOOS)
}

// replaceExecutableFor swaps staged into exe. On Windows a running executable
// can be renamed (but not overwritten), so the old binary moves aside first and
// is removed on the next launch. Unix replaces the directory entry atomically.
func replaceExecutableFor(exe, staged, goos string) error {
	if goos != "windows" {
		return os.Rename(staged, exe)
	}
	old := fmt.Sprintf("%s.old-%d-%d", exe, os.Getpid(), time.Now().UnixNano())
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(staged, exe); err != nil {
		_ = os.Rename(old, exe)
		return err
	}
	return nil
}

func cleanupStale(exe string) {
	for _, pattern := range []string{exe + ".old-*", exe + ".new-*"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, match := range matches {
			_ = os.Remove(match)
		}
	}
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}
