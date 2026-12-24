package movie

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// miniWasm builds a tiny WebAssembly module with the same exports as the
// provider's decryptor: alloc(n) returns memory from a bump allocator, and
// decrypt(ptr, len) copies the input to ptr+12 and returns len.
func miniWasm() []byte {
	var b []byte
	b = append(b, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	// Types: 0 = (i32) -> i32, 1 = (i32, i32) -> i32.
	b = append(b, wasmSection(1, wasmVec(
		[]byte{0x60, 1, 0x7f, 1, 0x7f},
		[]byte{0x60, 2, 0x7f, 0x7f, 1, 0x7f},
	))...)
	// Functions: alloc uses type 0, decrypt uses type 1.
	b = append(b, wasmSection(3, wasmVec([]byte{0}, []byte{1}))...)
	// One memory with one page.
	b = append(b, wasmSection(5, wasmVec([]byte{0x00, 0x01}))...)
	// One mutable global (bump pointer) starting at 1024.
	global := append([]byte{0x7f, 0x01, 0x41}, wasmSLEB(1024)...)
	global = append(global, 0x0b)
	b = append(b, wasmSection(6, wasmVec(global))...)
	// Exports: memory, alloc, decrypt.
	b = append(b, wasmSection(7, wasmVec(
		append(wasmName("memory"), 0x02, 0x00),
		append(wasmName("alloc"), 0x00, 0x00),
		append(wasmName("decrypt"), 0x00, 0x01),
	))...)
	// Code: alloc returns the old bump pointer and advances it by n.
	allocCode := []byte{0x00, 0x23, 0x00, 0x23, 0x00, 0x20, 0x00, 0x6a, 0x24, 0x00, 0x0b}
	// memory.copy(dst=ptr+12, src=ptr, len), then return len.
	decryptCode := []byte{0x00, 0x41, 0x0c, 0x20, 0x00, 0x6a, 0x20, 0x00, 0x20, 0x01, 0xfc, 0x0a, 0x00, 0x00, 0x20, 0x01, 0x0b}
	b = append(b, wasmSection(10, wasmVec(
		append(wasmULEB(uint32(len(allocCode))), allocCode...),
		append(wasmULEB(uint32(len(decryptCode))), decryptCode...),
	))...)
	return b
}

func wasmSection(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, wasmULEB(uint32(len(payload)))...)
	return append(out, payload...)
}

func wasmVec(items ...[]byte) []byte {
	out := wasmULEB(uint32(len(items)))
	for _, item := range items {
		out = append(out, item...)
	}
	return out
}

func wasmName(s string) []byte {
	return append(wasmULEB(uint32(len(s))), []byte(s)...)
}

func wasmULEB(n uint32) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func wasmSLEB(n int32) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if (n == 0 && b&0x40 == 0) || (n == -1 && b&0x40 != 0) {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func TestDecryptStreamURLs(t *testing.T) {
	want := []string{"https://stream.example/plp/one", "https://stream.example/plp/two"}
	enc := base64.StdEncoding.EncodeToString([]byte(strings.Join(want, "\n") + "\n"))
	got, err := decryptStreamURLs(context.Background(), enc, miniWasm())
	if err != nil {
		t.Fatalf("decryptStreamURLs: %v", err)
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("decryptStreamURLs = %v, want %v", got, want)
	}
}

func TestDecryptStreamURLsRejectsBadInput(t *testing.T) {
	if _, err := decryptStreamURLs(context.Background(), "%%%", miniWasm()); err == nil {
		t.Fatal("expected error for invalid base64")
	}
	if _, err := decryptStreamURLs(context.Background(), base64.StdEncoding.EncodeToString([]byte("x")), []byte("not wasm")); err == nil {
		t.Fatal("expected error for invalid wasm")
	}
}

func TestExtractJSObject(t *testing.T) {
	html := `<script>window.FOO = {"a": "}"}; window.CONFIG = {"api":"https://x.example/a?b=1","nested":{"k":"v"}};</script>`
	got, ok := extractJSObject(html, "window.CONFIG")
	if !ok {
		t.Fatal("extractJSObject did not find the object")
	}
	want := `{"api":"https://x.example/a?b=1","nested":{"k":"v"}}`
	if got != want {
		t.Fatalf("extractJSObject = %q, want %q", got, want)
	}
	if _, ok := extractJSObject(html, "window.MISSING"); ok {
		t.Fatal("extractJSObject found a missing marker")
	}
}

func TestPhotoBytes(t *testing.T) {
	if got := photoBytes("ac02f7ccd53dbff20050f783b34a10f6", "ac24f16"); got != 139162 {
		t.Fatalf("photoBytes = %d, want 139162", got)
	}
	if got := photoBytes("00001000000000000000000000000000", "105"); got != 5 {
		t.Fatalf("photoBytes = %d, want 5", got)
	}
	if got := photoBytes("00001000000000000000000000000000", "100"); got != 0 {
		t.Fatalf("photoBytes = %d, want 0", got)
	}
}

// testMovieServer is a fake vidsrc.sh + stream host. The playlist and segment
// routes require the stream token minted by /generate.php.
type testMovieServer struct {
	srv        *httptest.Server
	plainURLs  bool
	tokenCalls atomic.Int32
	segmentGet atomic.Int32
	segBody    []byte
}

func newTestMovieServer(t *testing.T, plainURLs bool) *testMovieServer {
	t.Helper()
	ms := &testMovieServer{plainURLs: plainURLs}
	segTS := bytes.Repeat([]byte{0x47, 0x11, 0x22, 0x33}, 188)
	ms.segBody = append([]byte("PHOTO"), segTS...)

	mux := http.NewServeMux()
	mux.HandleFunc("/vs_src.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") != "movie" || r.URL.Query().Get("id") != "tt0133093" {
			http.Error(w, "bad lookup", http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"src":%q}`, ms.srv.URL+"/embed/movie/tt0133093")
	})
	mux.HandleFunc("/embed/movie/tt0133093", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><script>window.CFG = {"tvIndex":false,"playerUrl":"/embed/player/movie/tt0133093?vs=abc"};</script></html>`)
	})
	mux.HandleFunc("/embed/player/movie/tt0133093", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html><script>window.CONFIG = {"mediaType":"movie","api":%q,"apiToken":"page-secret"};</script></html>`,
			ms.srv.URL+"/api.php?type=movie&imdb=tt0133093&stream_urls")
	})
	mux.HandleFunc("/api.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_token") != "page-secret" {
			http.Error(w, `{"status_code":"403","error":"invalid api token"}`, http.StatusForbidden)
			return
		}
		urls := []string{ms.srv.URL + "/plp/PLAYLIST", ms.srv.URL + "/plp/SECOND"}
		resp := map[string]any{"status_code": "200", "gen_token": "gen-secret"}
		data := map[string]any{"title": "The Matrix"}
		if ms.plainURLs {
			data["stream_urls"] = urls
		} else {
			enc := base64.StdEncoding.EncodeToString([]byte(strings.Join(urls, "\n")))
			data["stream_urls"] = enc
			resp["vs"] = map[string]any{"w": 42, "wasm_url": ms.srv.URL + "/wasm/42.wasm"}
		}
		resp["data"] = data
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/wasm/42.wasm", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(miniWasm())
	})
	mux.HandleFunc("/generate.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_token") != "gen-secret" {
			http.Error(w, "bad gen token", http.StatusForbidden)
			return
		}
		ms.tokenCalls.Add(1)
		fmt.Fprint(w, "stream-jwt\n")
	})
	requireToken := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("token") != "stream-jwt" {
			http.Error(w, "missing stream token", http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("/plp/PLAYLIST", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\n/plp/PLAYLIST/v1\n#EXT-X-STREAM-INF:BANDWIDTH=2000\n%s/plp/PLAYLIST/v2\n", ms.srv.URL)
	})
	mux.HandleFunc("/plp/PLAYLIST/v1", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:5.0,\n/staticp/00001000000000000000000000000000/0123456789abcdef0123456789abcdef/abcdefghijklmnopqrstuv-105.jpg\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/staticp/00001000000000000000000000000000/0123456789abcdef0123456789abcdef/abcdefghijklmnopqrstuv-105.jpg", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		ms.segmentGet.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(ms.segBody)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
	})

	ms.srv = httptest.NewServer(mux)
	t.Cleanup(ms.srv.Close)
	return ms
}

func localClient() *http.Client {
	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
}

func fetchTest(t *testing.T, client *http.Client, rawURL string) *http.Response {
	t.Helper()
	resp, err := client.Get(rawURL)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	return resp
}

func readTest(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d: %s", resp.Request.URL, resp.StatusCode, body)
	}
	return string(body)
}

func TestVidSrcSHResolve(t *testing.T) {
	for _, plain := range []bool{false, true} {
		name := "encrypted-wasm"
		if plain {
			name = "plain-urls"
		}
		t.Run(name, func(t *testing.T) {
			ms := newTestMovieServer(t, plain)
			provider := newVidSrcSH(&http.Client{Timeout: 5 * time.Second})
			provider.base = ms.srv.URL

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			pb, err := provider.Resolve(ctx, Target{IMDBID: "tt0133093", Title: "The Matrix", Year: 1999})
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			defer pb.Close()
			if pb.Provider != "vidsrc" || pb.Title != "The Matrix" {
				t.Fatalf("unexpected playback metadata: %+v", pb)
			}
			if !strings.HasPrefix(pb.URL, "http://127.0.0.1:") || !strings.HasSuffix(pb.URL, "/plp/PLAYLIST") {
				t.Fatalf("playback URL = %q, want local proxy playlist", pb.URL)
			}
			if got := ms.tokenCalls.Load(); got != 1 {
				t.Fatalf("generate.php calls = %d, want 1", got)
			}
			proxyBase := strings.TrimSuffix(pb.URL, "/plp/PLAYLIST")

			client := localClient()
			defer client.CloseIdleConnections()

			master := readTest(t, fetchTest(t, client, pb.URL))
			if !strings.Contains(master, "/plp/PLAYLIST/v1") {
				t.Fatalf("master playlist missing relative variant: %s", master)
			}
			if strings.Contains(master, ms.srv.URL) {
				t.Fatalf("master playlist still names upstream host: %s", master)
			}
			if !strings.Contains(master, "/plp/PLAYLIST/v2") {
				t.Fatalf("master playlist missing rewritten variant: %s", master)
			}

			variant := readTest(t, fetchTest(t, client, proxyBase+"/plp/PLAYLIST/v1"))
			segmentPath := "/staticp/00001000000000000000000000000000/0123456789abcdef0123456789abcdef/abcdefghijklmnopqrstuv-105.jpg"
			if !strings.Contains(variant, segmentPath) {
				t.Fatalf("variant playlist missing segment: %s", variant)
			}

			segResp := fetchTest(t, client, proxyBase+segmentPath)
			seg := readTest(t, segResp)
			if ct := segResp.Header.Get("Content-Type"); ct != "video/mp2t" {
				t.Fatalf("segment Content-Type = %q, want video/mp2t", ct)
			}
			wantSeg := string(ms.segBody[5:])
			if seg != wantSeg {
				t.Fatalf("segment body length = %d, want %d (photo prefix should be stripped)", len(seg), len(wantSeg))
			}
			if got := ms.segmentGet.Load(); got != 1 {
				t.Fatalf("upstream segment requests = %d, want 1", got)
			}

			pb.Close()
			if resp, err := client.Get(pb.URL); err == nil {
				resp.Body.Close()
				t.Fatalf("proxy still answered after Close: HTTP %d", resp.StatusCode)
			}
		})
	}
}

func TestVidSrcSHResolveErrors(t *testing.T) {
	t.Run("embed lookup missing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		provider := newVidSrcSH(srv.Client())
		provider.base = srv.URL
		if _, err := provider.Resolve(context.Background(), Target{IMDBID: "tt1"}); err == nil {
			t.Fatal("expected error when embed lookup fails")
		}
	})

	t.Run("api rejects token", func(t *testing.T) {
		mux := http.NewServeMux()
		var srv *httptest.Server
		mux.HandleFunc("/vs_src.php", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"src":%q}`, srv.URL+"/embed")
		})
		mux.HandleFunc("/embed", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `<script>window.CFG = {"playerUrl":"/player"};</script>`)
		})
		mux.HandleFunc("/player", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<script>window.CONFIG = {"api":%q,"apiToken":"bad"};</script>`, srv.URL+"/api?stream_urls")
		})
		mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"status_code":"403","error":"invalid api token"}`, http.StatusForbidden)
		})
		srv = httptest.NewServer(mux)
		defer srv.Close()
		provider := newVidSrcSH(srv.Client())
		provider.base = srv.URL
		_, err := provider.Resolve(context.Background(), Target{IMDBID: "tt1"})
		if err == nil || !strings.Contains(err.Error(), "invalid api token") && !strings.Contains(err.Error(), "stream API") {
			t.Fatalf("Resolve error = %v, want stream API token error", err)
		}
	})
}
