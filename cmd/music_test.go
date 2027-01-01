package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestTrackLabel(t *testing.T) {
	tests := []struct {
		name  string
		track musicTrack
		want  string
	}{
		{"artist and title", musicTrack{Title: "Time", Artist: "Pink Floyd"}, "Pink Floyd - Time"},
		{"title names the artist", musicTrack{Title: "PINK FLOYD - Time (Live)", Artist: "Pink Floyd"}, "PINK FLOYD - Time (Live)"},
		{"uploaded by somebody else", musicTrack{Title: "Pink Floyd - Time", Artist: "Music Archive"}, "Pink Floyd - Time"},
		{"uploader as artist", musicTrack{Title: "Time", Uploader: "Pink Floyd - Topic"}, "Pink Floyd - Time"},
		{"channel as artist", musicTrack{Title: "Time", Channel: "Pink Floyd"}, "Pink Floyd - Time"},
		{"title only", musicTrack{Title: " Time "}, "Time"},
		{"nothing known", musicTrack{ID: "abc"}, "Kamui Radio"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trackLabel(tc.track); got != tc.want {
				t.Fatalf("trackLabel = %q, want %q", got, tc.want)
			}
		})
	}
}

func loadMusicSearch(t *testing.T) []musicTrack {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "music_search.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracks, err := parseMusicSearch(data)
	if err != nil {
		t.Fatal(err)
	}
	return tracks
}

func TestParseMusicSearch(t *testing.T) {
	tracks := loadMusicSearch(t)
	want := []struct {
		duration, views float64
		thumbnails      int
		artist          string
	}{
		{213, 1500000, 2, "Example Band"},
		{3725, 98765, 1, "Mix Channel"},
		{0, 0, 0, "Example Band - Topic"},
		{0, 0, 0, ""},
		{0, 0, 0, "Demo Tapes"},
	}
	if len(tracks) != len(want) {
		t.Fatalf("got %d tracks, want %d", len(tracks), len(want))
	}
	for i, w := range want {
		got := tracks[i]
		if got.Duration != w.duration || got.ViewCount != w.views || len(got.Thumbnails) != w.thumbnails || got.Artist != w.artist {
			t.Errorf("track %d = %+v, want %+v", i+1, got, w)
		}
	}
	thumb := musicThumbnail{URL: "https://i.ytimg.com/vi/trackAAAAA1/hq720.jpg", Width: 720, Height: 404}
	if got := tracks[0].Thumbnails[1]; got != thumb {
		t.Errorf("thumbnail = %+v, want %+v", got, thumb)
	}
}

func TestPrintTrackTable(t *testing.T) {
	var out bytes.Buffer
	printTrackTable(&out, loadMusicSearch(t))

	const want = "" +
		"#  DURATION  TITLE                     CHANNEL\n" +
		"1  3:33      Night Drive               Example Band\n" +
		"2  1:02:05   Night Drive (1 Hour Mix)  Mix Channel\n" +
		"3  —         Night Drive (Live)        Example Band\n" +
		"4  —         Night Drive (Cover)       —\n" +
		"5  —         Night Drive (Demo)        Demo Tapes\n"
	if got := out.String(); got != want {
		t.Errorf("table =\n%s\nwant\n%s", got, want)
	}
}

func TestTrackDuration(t *testing.T) {
	for seconds, want := range map[float64]string{
		-1:     "—",
		0:      "—",
		0.5:    "—",
		1:      "0:01",
		213:    "3:33",
		3599.9: "59:59",
		3600:   "1:00:00",
	} {
		if got := trackDuration(seconds); got != want {
			t.Errorf("trackDuration(%v) = %q, want %q", seconds, got, want)
		}
	}
}
