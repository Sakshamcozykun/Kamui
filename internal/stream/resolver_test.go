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
