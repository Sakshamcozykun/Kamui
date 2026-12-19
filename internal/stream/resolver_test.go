package stream

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestYtDlpPlatformMatch(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"dailymotion long", "https://www.dailymotion.com/video/x8abc", true},
		{"dailymotion short", "https://dai.ly/x8abc", true},
		{"dailymotion lookalike", "https://dailymotion.com.evil.example/x8abc", false},
	}

	p := YtDlpPlatform{Label: "Dailymotion", Hosts: []string{"dailymotion.com", "dai.ly"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Match(u); got != tc.want {
				t.Errorf("Match(%s) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

	yt := YtDlpPlatform{Label: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}}

	cases = []struct {
		name string
		raw  string
		want bool
	}{
		{"exact", "https://youtube.com/watch?v=abc", true},
		{"www", "https://www.youtube.com/watch?v=abc", true},
		{"subdomain", "https://clips.youtube.com/abc", true},
		{"trailing dot", "https://youtube.com./watch?v=abc", true},
		{"not valid domain", "https://notyoutube.com/watch?v=abc", false},
		{"not valid subdomain", "https://youtube.com.evil.example/watch?v=abc", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := yt.Match(u); got != tc.want {
				t.Errorf("Match(%s) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestRegistryDailymotion(t *testing.T) {
	r := NewRegistry("/nonexistent/yt-dlp")

	for _, raw := range []string{
		"https://www.dailymotion.com/video/x8abc",
		"https://dai.ly/x8abc",
	} {
		_, name, err := r.Resolve(context.Background(), raw)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", raw, err)
		}
		if name != "Dailymotion" {
			t.Errorf("Resolve(%q) used %q, want Dailymotion", raw, name)
		}
	}
	lookalike := "https://dailymotion.com.evil.example/x8abc"
	_, _, err := r.Resolve(context.Background(), lookalike)
	if err == nil {
		t.Fatalf("lookalike %q was accepted; want an error", lookalike)
	}
	if !strings.Contains(err.Error(), "Dailymotion") {
		t.Errorf("error %q does not name Dailymotion", err)
	}
}

func TestDirectMediaMatch(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"mp4 test", "https://example.com/file.mp4", true},
		{"m4v test", "https://example.com/file.m4v", true},
		{"mkv test", "https://example.com/file.mkv", true},
		{"mov test", "https://example.com/file.mov", true},
		{"webm test", "https://example.com/file.webm", true},
		{"m3u8 test", "https://example.com/file.m3u8", true},
		{"mpd test", "https://example.com/file.mpd", true},
		{"ts test", "https://example.com/file.ts", true},
		{"upper case test", "https://example.com/file.MP4", true},
		{"query test", "https://example.com/file.ts?search=abc", true},
		{"unknown extension", "https://example.com/file.txt", false},
	}
	dm := DirectMedia{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := dm.Match(u); got != tc.want {
				t.Errorf("Match(%s) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

}

func TestRegistryResolve(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"invalid scheme", "ftp://example.com/video.mp4", "valid http or https media URL"},
		{"not a url", "not-a-url", "valid http or https media URL"},
		{"missing host", "https://", "valid http or https media URL"},
		{"missing host path", "http:///path", "valid http or https media URL"},
		{"unsupported host", "https://unsupported.example.com/page", "unsupported URL host"},
		{"unsupported hostname", "https://unsupported.example.com/page", "unsupported.example.com"},
	}

	r := NewRegistry("/nonexistent/yt-dlp")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := r.Resolve(context.Background(), tc.raw)
			if err == nil {
				t.Fatalf("Resolve(%q) = nil error, want %q", tc.raw, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Resolve(%q) error = %q, want it to contain %q", tc.raw, err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("empty yt-dlp path", func(t *testing.T) {
		r := NewRegistry("")
		_, name, err := r.Resolve(context.Background(), "https://youtube.com/watch?v=abc")
		if err == nil {
			t.Fatal("Resolve with empty yt-dlp path = nil error, want install error")
		}
		if !strings.Contains(err.Error(), "yt-dlp is required") {
			t.Errorf("error = %q, want it to mention yt-dlp is required", err.Error())
		}
		if name != "YouTube" {
			t.Errorf("resolver name = %q, want YouTube", name)
		}
	})
}

func TestRegistryRegisterNil(t *testing.T) {
	r := &Registry{}
	r.Register(nil)
	if len(r.resolvers) != 0 {
		t.Errorf("Register(nil) added a resolver: got %d, want 0", len(r.resolvers))
	}
	r.Register(DirectMedia{})
	if len(r.resolvers) != 1 {
		t.Errorf("Register(DirectMedia{}) added %d resolvers, want 1", len(r.resolvers))
	}
}
