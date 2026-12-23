package player

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMpv replies to JSON IPC requests like mpv does. It records every
// command it receives.
type fakeMpv struct {
	t        *testing.T
	stop     chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	commands []any
	// onCommand may override the default reply. Return handled=false to use
	// the standard switch.
	onCommand func(cmd any) (data any, errMsg string, handled bool)
}

func startFakeMpv(t *testing.T, conn io.ReadWriteCloser, fm *fakeMpv) *fakeMpv {
	t.Helper()
	if fm == nil {
		fm = &fakeMpv{}
	}
	fm.t = t
	fm.stop = make(chan struct{})
	fm.done = make(chan struct{})
	go func() {
		defer close(fm.done)
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				Command   json.RawMessage `json:"command"`
				RequestID int             `json:"request_id"`
			}
			if err := json.Unmarshal(line, &req); err != nil {
				continue
			}
			var cmd any
			if err := json.Unmarshal(req.Command, &cmd); err != nil {
				continue
			}
			fm.mu.Lock()
			fm.commands = append(fm.commands, cmd)
			hook := fm.onCommand
			fm.mu.Unlock()

			var data any
			errMsg := "success"
			handled := false
			if hook != nil {
				data, errMsg, handled = hook(cmd)
			}
			if !handled {
				args, isList := cmd.([]any)
				if !isList {
					if m, ok := cmd.(map[string]any); ok && m["name"] == "loadfile" {
						data, errMsg, handled = map[string]any{"playlist_entry_id": 2}, "success", true
					}
				}
				name := ""
				if len(args) > 0 {
					name, _ = args[0].(string)
				}
				if !handled {
					switch name {
					case "disable_event":
						errMsg = "success"
					case "get_property":
						prop, _ := args[1].(string)
						switch prop {
						case "ok":
							data = 42.5
						case "count":
							data = 3
						case "playlist-pos":
							data = -1
						default:
							errMsg = "property unavailable"
						}
					case "print-text":
						data = nil
					case "set_property":
						data = nil
					default:
						errMsg = "invalid parameter"
					}
				}
			}
			reply := map[string]any{"request_id": req.RequestID, "error": errMsg}
			if data != nil {
				reply["data"] = data
			}
			b, _ := json.Marshal(reply)
			if _, err := conn.Write(append(b, '\n')); err != nil {
				return
			}
		}
	}()
	return fm
}

func (f *fakeMpv) recorded() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]any(nil), f.commands...)
}

func TestIPCGetAndUnavailable(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	startFakeMpv(t, server, nil)
	ipc := newIPC(client)

	v, err := ipc.get("ok")
	if err != nil || v != 42.5 {
		t.Fatalf("get(ok) = %v, %v; want 42.5", v, err)
	}
	v, err = ipc.get("missing")
	if err != nil || v != nil {
		t.Fatalf("get(missing) = %v, %v; want nil, nil", v, err)
	}
	v, err = ipc.get("count")
	if err != nil || v != float64(3) {
		t.Fatalf("get(count) = %v, %v", v, err)
	}
}

func TestIPCCommandShapes(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	fm := startFakeMpv(t, server, nil)
	ipc := newIPC(client)

	if err := ipc.printText("kamui: hello"); err != nil {
		t.Fatal(err)
	}
	if err := ipc.printText("kamui: hello"); err != nil {
		t.Fatal(err)
	}
	data, err := ipc.command(map[string]any{
		"name":    "loadfile",
		"url":     "https://example.test/ep.mkv",
		"flags":   "append",
		"options": TitleOption(`Show, "Ep" 2`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := data.(map[string]any); !ok || m["playlist_entry_id"] != float64(2) {
		t.Errorf("named command data = %#v", data)
	}
	cmds := fm.recorded()
	if len(cmds) != 3 {
		t.Fatalf("recorded %d commands: %#v", len(cmds), cmds)
	}
	first, ok := cmds[0].([]any)
	if !ok || len(first) != 2 || first[0] != "print-text" || first[1] != "kamui: hello" {
		t.Errorf("print-text command = %#v", cmds[0])
	}
	named, ok := cmds[2].(map[string]any)
	if !ok {
		t.Fatalf("named command = %#v", cmds[2])
	}
	if named["name"] != "loadfile" || named["url"] != "https://example.test/ep.mkv" || named["flags"] != "append" {
		t.Errorf("named command = %#v", named)
	}
	wantOpts := fmt.Sprintf("force-media-title=%%%d%%Show, \"Ep\" 2", len(`Show, "Ep" 2`))
	if named["options"] != wantOpts {
		t.Errorf("options = %q, want %q", named["options"], wantOpts)
	}
}

func TestIPCNamedLoadfileSuccess(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	fm := startFakeMpv(t, server, &fakeMpv{onCommand: func(cmd any) (any, string, bool) {
		if m, ok := cmd.(map[string]any); ok && m["name"] == "loadfile" {
			return map[string]any{"playlist_entry_id": 2}, "success", true
		}
		return nil, "", false
	}})
	ipc := newIPC(client)
	data, err := ipc.command(map[string]any{"name": "loadfile", "url": "x", "flags": "append", "options": "force-media-title=%1%T"})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := data.(map[string]any)
	if !ok || m["playlist_entry_id"] != float64(2) {
		t.Errorf("loadfile data = %#v", data)
	}
	if len(fm.recorded()) != 1 {
		t.Errorf("commands = %#v", fm.recorded())
	}
}

func TestIPCSkipsEventsAndNoise(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReader(server)
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		var req struct {
			RequestID int `json:"request_id"`
		}
		_ = json.Unmarshal([]byte(line), &req)
		fmt.Fprint(server, "{\"event\":\"log-message\",\"log-message\":\"hi\"}\n")
		fmt.Fprint(server, "garbage not json\n")
		fmt.Fprintf(server, "{\"request_id\":%d,\"error\":\"success\",\"data\":7}\n", req.RequestID)
	}()
	ipc := newIPC(client)
	// Reading the reply needs the fake server to finish writing; net.Pipe is
	// synchronous and ReadBytes consumes each line before the next write.
	v, err := ipc.command([]any{"get_property", "x"})
	if err != nil || v != float64(7) {
		t.Fatalf("command = %v, %v", v, err)
	}
	<-done
	_ = server.Close()
}

func TestIPCTransportErrors(t *testing.T) {
	client, server := net.Pipe()
	ipc := newIPC(client)
	_ = server.Close()
	_, err := ipc.command([]any{"get_property", "x"})
	if err == nil {
		t.Fatal("expected an error after the peer closed")
	}
	var me *mpvError
	if errors.As(err, &me) {
		t.Fatalf("transport failure surfaced as mpv error: %v", err)
	}
	// Reads on a closed connection keep failing, get returns the error.
	if _, err := ipc.get("x"); err == nil {
		t.Fatal("expected transport error from get")
	}
}

func TestConnectIPCRetriesUntilAlive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket listener for connect retry test")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "ipc.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						_ = c.Close()
						return
					}
					var req struct {
						RequestID int `json:"request_id"`
					}
					_ = json.Unmarshal(line, &req)
					fmt.Fprintf(c, "{\"request_id\":%d,\"error\":\"success\"}\n", req.RequestID)
				}
			}(conn)
		}
	}()
	ipc := connectIPC(sock, 2*time.Second, func() bool { return true })
	if ipc == nil {
		t.Fatal("connectIPC returned nil for a live socket")
	}
	_ = ipc.Close()
	if got := connectIPC(filepath.Join(dir, "missing.sock"), 250*time.Millisecond, func() bool { return true }); got != nil {
		t.Fatalf("connectIPC(missing) = %v, want nil", got)
	}
	deadline := time.Now().Add(400 * time.Millisecond)
	if got := connectIPC(filepath.Join(dir, "missing.sock"), 2*time.Second, func() bool { return time.Now().After(deadline) }); got != nil {
		t.Fatalf("connectIPC(dead) = %v, want nil", got)
	}
}

func TestConnectIPCStopsWhenPlayerDies(t *testing.T) {
	calls := 0
	got := connectIPC(filepath.Join(t.TempDir(), "never.sock"), 5*time.Second, func() bool {
		calls++
		return false
	})
	if got != nil || calls != 1 {
		t.Fatalf("connectIPC = %v after %d alive checks; want nil after 1", got, calls)
	}
}

func TestTitleOption(t *testing.T) {
	cases := []string{"ONE PIECE", `A, B "C"`, "日本語 - 12", ""}
	for _, title := range cases {
		got := TitleOption(title)
		want := fmt.Sprintf("force-media-title=%%%d%%%s", len(title), title)
		if got != want {
			t.Errorf("TitleOption(%q) = %q, want %q", title, got, want)
		}
	}
	if !strings.HasPrefix(TitleOption("日本語"), "force-media-title=%9%") {
		t.Errorf("byte length not used: %q", TitleOption("日本語"))
	}
}

func TestLoadfileOptions(t *testing.T) {
	option := func(v string) string { return fmt.Sprintf("%%%d%%%s", len(v), v) }
	cases := []struct {
		name string
		info StreamInfo
		want string
	}{
		{
			name: "title only",
			info: StreamInfo{Title: "Ep 1"},
			want: "force-media-title=" + option("Ep 1"),
		},
		{
			name: "default title",
			info: StreamInfo{},
			want: "force-media-title=" + option("Kamui"),
		},
		{
			name: "title with commas and quotes",
			info: StreamInfo{Title: `Show, "Ep" 2`},
			want: "force-media-title=" + option(`Show, "Ep" 2`),
		},
		{
			name: "referer and subtitle",
			info: StreamInfo{Title: "Ep 2", Referer: "https://megaplay.buzz/", SubFile: `C:\Temp\kamui-sub-1.eng.vtt`},
			want: "force-media-title=" + option("Ep 2") +
				",referrer=" + option("https://megaplay.buzz/") +
				",sub-file=" + option(`C:\Temp\kamui-sub-1.eng.vtt`),
		},
		{
			name: "all options",
			info: StreamInfo{
				Title:   "ONE PIECE - 1151 - Her and Her Father's Dream!",
				Referer: "https://ultracloud.cc/",
				Origin:  "https://origin.example",
				SubFile: "/tmp/kamui-sub-2.eng.ass",
			},
			want: "force-media-title=" + option("ONE PIECE - 1151 - Her and Her Father's Dream!") +
				",referrer=" + option("https://ultracloud.cc/") +
				",http-header-fields=" + option("Origin: https://origin.example") +
				",sub-file=" + option("/tmp/kamui-sub-2.eng.ass"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadfileOptions(tc.info); got != tc.want {
				t.Errorf("loadfileOptions() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStreamArgs(t *testing.T) {
	if got := streamArgs(StreamInfo{URL: "https://example.test/ep.m3u8"}); len(got) != 0 {
		t.Errorf("streamArgs(minimal) = %v, want none", got)
	}
	got := streamArgs(StreamInfo{
		URL:     "https://example.test/ep.m3u8",
		Referer: "https://megaplay.buzz/",
		Origin:  "https://origin.example",
		SubFile: `C:\Temp\kamui-sub-1.eng.vtt`,
	})
	want := []string{
		"--referrer=https://megaplay.buzz/",
		"--http-header-fields=Origin: https://origin.example",
		"--sub-file=C:\\Temp\\kamui-sub-1.eng.vtt",
	}
	if len(got) != len(want) {
		t.Fatalf("streamArgs() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("streamArgs()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRemoveFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.vtt")
	b := filepath.Join(dir, "b.vtt")
	keep := filepath.Join(dir, "keep.vtt")
	for _, p := range []string{a, b, keep} {
		if err := os.WriteFile(p, []byte("WEBVTT\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeFiles([]string{"", a, b})
	for _, p := range []string{a, b} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists after removeFiles", p)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("unrelated file removed: %v", err)
	}
	// Missing and empty paths are ignored.
	removeFiles([]string{"", filepath.Join(dir, "missing.vtt")})
}

func TestFinished(t *testing.T) {
	cases := []struct {
		name             string
		pos, dur, ending float64
		want             bool
	}{
		{"near end", 590, 600, 0, true},
		{"exactly at slack boundary", 480, 600, 0, false},
		{"long before end", 400, 600, 0, false},
		{"past ending marker", 400, 600, 390, true},
		{"at ending marker", 390, 600, 390, true},
		{"before ending marker", 380, 600, 390, false},
		{"no duration or ending", 300, 0, 0, false},
		{"ended past duration", 600, 600, 0, true},
		{"ending marker without duration", 50, 0, 45, true},
	}
	for _, tc := range cases {
		if got := Finished(tc.pos, tc.dur, tc.ending); got != tc.want {
			t.Errorf("%s: Finished(%v,%v,%v) = %v, want %v", tc.name, tc.pos, tc.dur, tc.ending, got, tc.want)
		}
	}
	if finishedWithin(10, 20, 0, 2) || !finishedWithin(19, 20, 0, 2) {
		t.Error("finishedWithin does not use the custom window")
	}
}

func TestEnsureScript(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	p := EnsureScript(dir, "skip-chapters.lua", ChapterSkipperScript)
	if p == "" {
		t.Fatal("EnsureScript returned empty path")
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != ChapterSkipperScript {
		t.Error("script content was not written verbatim")
	}
	if !strings.Contains(ChapterSkipperScript, "user-data/kamui/ending") || !strings.Contains(ChapterSkipperScript, `"TAB"`) {
		t.Error("chapter skipper missing expected property or key")
	}
	if !strings.Contains(SubPickerScript, "on_preloaded") || !strings.Contains(SubPickerScript, "file-local-options/sid") {
		t.Error("sub picker missing expected hook")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("script mode = %o, want 600", perm)
		}
	}
	// Same content: same path, no rewrite needed.
	if again := EnsureScript(dir, "skip-chapters.lua", ChapterSkipperScript); again != p {
		t.Errorf("second path = %q, want %q", again, p)
	}
	// Changed content rewrites the file.
	newSource := ChapterSkipperScript + "\n-- updated\n"
	if again := EnsureScript(dir, "skip-chapters.lua", newSource); again != p {
		t.Fatalf("rewrite path = %q", again)
	}
	got, _ = os.ReadFile(p)
	if string(got) != newSource {
		t.Error("changed script was not rewritten")
	}
	if EnsureScript(dir, "pick-subs.lua", SubPickerScript) == "" {
		t.Error("second script was not written")
	}
	if EnsureScript("", "x.lua", "src") != "" || EnsureScript(dir, "../x.lua", "src") != "" || EnsureScript(dir, "", "src") != "" {
		t.Error("invalid EnsureScript arguments should return empty")
	}
}

func TestNumberHelpers(t *testing.T) {
	if n, ok := number(float64(2.5)); !ok || n != 2.5 {
		t.Errorf("number(float64) = %v, %v", n, ok)
	}
	if n, ok := number(json.Number("3")); !ok || n != 3 {
		t.Errorf("number(json.Number) = %v, %v", n, ok)
	}
	if _, ok := number("3"); ok {
		t.Error("number(string) should not convert")
	}
	if iv, ok := intValue(float64(2)); !ok || iv != 2 {
		t.Errorf("intValue(2) = %v, %v", iv, ok)
	}
	if _, ok := intValue(2.5); ok {
		t.Error("intValue(2.5) should fail")
	}
	if _, ok := intValue(-1.0); !ok {
		t.Error("intValue(-1) should parse; caller filters negative")
	}
}
