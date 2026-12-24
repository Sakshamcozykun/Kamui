package movie

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveResolve(t *testing.T) {
	if os.Getenv("KAMUI_LIVE_TEST") == "" {
		t.Skip("set KAMUI_LIVE_TEST=1 to hit live providers")
	}
	get := func(client *http.Client, u string) (*http.Response, []byte) {
		t.Helper()
		resp, err := client.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", u, err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s: HTTP %d: %.200s", u, resp.StatusCode, body)
		}
		return resp, body
	}

	targets := []Target{
		{IMDBID: "tt1160419", Title: "Dune", Year: 2021},
		{IMDBID: "tt0133093", Title: "The Matrix", Year: 1999},
	}
	for _, target := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		start := time.Now()
		pb, err := Resolve(ctx, target)
		cancel()
		if err != nil {
			t.Fatalf("%s: Resolve: %v", target.Title, err)
		}
		t.Logf("%s resolved in %s: %s", target.Title, time.Since(start), pb.URL)

		client := localClient()
		client.Timeout = 30 * time.Second
		_, masterBytes := get(client, pb.URL)
		master := string(masterBytes)
		if !strings.Contains(master, "#EXTM3U") {
			t.Fatalf("master is not a playlist: %q", master)
		}
		base := pb.URL[:strings.Index(pb.URL[8:], "/plp/")+8]
		var variantPath string
		for _, line := range strings.Split(master, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				variantPath = line
				break
			}
		}
		if variantPath == "" {
			t.Fatalf("no variant in master: %s", master)
		}
		if !strings.HasPrefix(variantPath, "http") {
			variantPath = base + variantPath
		}
		_, variantBytes := get(client, variantPath)
		variant := string(variantBytes)
		if !strings.Contains(variant, "#EXTINF") {
			t.Fatalf("variant is not a media playlist: %.200s", variant)
		}
		var segmentURL string
		for _, line := range strings.Split(variant, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				segmentURL = line
				break
			}
		}
		if segmentURL == "" {
			t.Fatal("no segment in variant")
		}
		if !strings.HasPrefix(segmentURL, "http") {
			segmentURL = base + segmentURL
		}
		segResp, body := get(client, segmentURL)
		ts := 0
		for i := 0; i+188 < len(body); i++ {
			if body[i] == 0x47 && body[i+188] == 0x47 {
				ts = i
				break
			}
		}
		t.Logf("  segment: %d bytes, content-type=%s, ts sync offset=%d", len(body), segResp.Header.Get("Content-Type"), ts)
		if segResp.Header.Get("Content-Type") != "video/mp2t" || len(body) < 1000 || ts != 0 {
			t.Fatalf("segment does not look like stripped MPEG-TS")
		}
		client.CloseIdleConnections()
		pb.Close()
	}
}
