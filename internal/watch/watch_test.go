package watch

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sakshamcozykun/kamui/internal/anime"
)

func floatPtr(v float64) *float64 { return &v }

func TestLoadMissingAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	h := Load(filepath.Join(dir, "nope.json"))
	if len(h.Shows) != 0 || len(h.Tweaks) != 0 || h.Last != "" || h.Volume != nil {
		t.Fatalf("Load(missing) = %+v", h)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h := Load(bad); len(h.Shows) != 0 {
		t.Fatalf("Load(corrupt) = %+v", h)
	}
	if h := Load(""); len(h.Shows) != 0 {
		t.Fatalf("Load(empty path) = %+v", h)
	}
}

func TestSaveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "watch.json")
	h := empty()
	now := time.Unix(1_800_000_000, 0)
	h.Remember("one-piece-xamk74", "ONE PIECE", anime.Sub, 1151, "Her and Her Father's Dream!", floatPtr(123.46), now)
	h.SetVolume(84.6)
	h.MergeTweaks("one-piece-xamk74", anime.Sub, map[string]float64{
		"audio-delay": 0.25,
		"sub-scale":   1.4,
		"bogus":       3,
	})
	if err := h.Save(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("history file mode = %o, want 600", perm)
		}
	}
	got := Load(path)
	rec, ok := got.Shows["one-piece-xamk74"]
	if !ok {
		t.Fatalf("show not saved: %+v", got)
	}
	if rec.Title != "ONE PIECE" || rec.Lang != anime.Sub || rec.Episode != 1151 || rec.EpisodeTitle == "" {
		t.Errorf("show record = %+v", rec)
	}
	if rec.Position == nil || *rec.Position != 123.5 {
		t.Errorf("position = %v, want 123.5 (rounded to a tenth)", rec.Position)
	}
	if rec.Time != now.Unix() {
		t.Errorf("time = %d", rec.Time)
	}
	if got.Last != "one-piece-xamk74" {
		t.Errorf("last = %q", got.Last)
	}
	if got.Volume == nil || *got.Volume != 85 {
		t.Errorf("volume = %v, want 85", got.Volume)
	}
	tw := got.TweaksFor("one-piece-xamk74", anime.Sub)
	if len(tw) != 2 || tw["audio-delay"] != 0.25 || tw["sub-scale"] != 1.4 {
		t.Errorf("tweaks = %v", tw)
	}
	if other := got.TweaksFor("one-piece-xamk74", anime.Dub); other != nil {
		t.Errorf("dub tweaks should be separate, got %v", other)
	}
	// The saved JSON must spell a nil position as null so an episode marked
	// watched is distinguishable from a missing field.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	shows := doc["shows"].(map[string]any)
	if _, present := shows["one-piece-xamk74"].(map[string]any)["position"]; !present {
		t.Errorf("position field missing from JSON: %s", raw)
	}
}

func TestWatchedRecordAdvancesAndCaughtUp(t *testing.T) {
	h := empty()
	now := time.Unix(100, 0)
	h.Remember("show", "Show", anime.Dub, 11, "", nil, now)
	avail := []anime.Episode{
		{Number: floatPtr(10)},
		{Number: floatPtr(11)},
		{Number: floatPtr(12)},
	}
	pt, ok := h.Resume("show", avail, anime.Dub)
	if !ok || pt.Index != 2 || pt.Start != 0 || pt.CaughtUp {
		t.Fatalf("Resume after watched 11 = %+v %v, want index 2", pt, ok)
	}
	h.Remember("show", "Show", anime.Dub, 12, "", nil, now)
	pt, ok = h.Resume("show", avail, anime.Dub)
	if !ok || pt.Index != 2 || pt.CaughtUp != true {
		t.Fatalf("Resume caught up = %+v %v", pt, ok)
	}
}

func TestResumeMidEpisode(t *testing.T) {
	h := empty()
	h.Remember("show", "Show", anime.Sub, 3.5, "half", floatPtr(42.2), time.Unix(1, 0))
	avail := []anime.Episode{
		{Number: floatPtr(1)},
		{Number: floatPtr(3.5)},
		{Number: floatPtr(4)},
	}
	pt, ok := h.Resume("show", avail, anime.Sub)
	if !ok || pt.Index != 1 || pt.Start != 42.2 || pt.CaughtUp {
		t.Fatalf("Resume = %+v %v", pt, ok)
	}
	if _, ok := h.Resume("show", avail, anime.Dub); ok {
		t.Error("Resume for another language should not match")
	}
	if _, ok := h.Resume("other", avail, anime.Sub); ok {
		t.Error("Resume for unknown show should not match")
	}
	pt, ok = h.Resume("show", avail[:1], anime.Sub)
	if ok {
		t.Errorf("Resume with missing episode = %+v %v", pt, ok)
	}
}

func TestRememberValidationAndZeroPosition(t *testing.T) {
	h := empty()
	now := time.Unix(5, 0)
	h.Remember("", "x", anime.Sub, 1, "", nil, now)
	h.Remember("s", "x", anime.Language("nope"), 1, "", nil, now)
	h.Remember("s", "x", anime.Sub, math.NaN(), "", nil, now)
	if len(h.Shows) != 0 || h.Last != "" {
		t.Fatalf("invalid records were stored: %+v", h)
	}
	// A zero position is still a spot in this episode (the viewer quit at
	// the very start), not permission to skip to the next one.
	h.Remember("s", "x", anime.Sub, 1, "", floatPtr(0), now)
	if rec := h.Shows["s"]; rec.Position == nil || *rec.Position != 0 {
		t.Errorf("zero position stored as %v, want 0", rec.Position)
	}
	if pt, ok := h.Resume("s", []anime.Episode{{Number: floatPtr(1)}, {Number: floatPtr(2)}}, anime.Sub); !ok || pt.Index != 0 || pt.Start != 0 {
		t.Errorf("Resume(zero position) = %+v, %v; want index 0 from start", pt, ok)
	}
	// NaN position falls back to watched.
	h.Remember("s", "x", anime.Sub, 1, "", floatPtr(math.NaN()), now)
	if rec := h.Shows["s"]; rec.Position != nil {
		t.Errorf("NaN position stored as %v, want nil", *rec.Position)
	}
}

func TestTweaksMergeAndFilter(t *testing.T) {
	h := empty()
	h.MergeTweaks("s", anime.Sub, map[string]float64{"audio-delay": -0.5})
	h.MergeTweaks("s", anime.Sub, map[string]float64{"sub-pos": 95, "audio-delay": math.NaN()})
	got := h.TweaksFor("s", anime.Sub)
	if len(got) != 2 || got["audio-delay"] != -0.5 || got["sub-pos"] != 95 {
		t.Fatalf("merged tweaks = %v", got)
	}
	h.MergeTweaks("s", anime.Sub, nil)
	h.MergeTweaks("", anime.Sub, map[string]float64{"sub-scale": 2})
	if len(h.Tweaks) != 1 {
		t.Errorf("unexpected tweak keys: %v", h.Tweaks)
	}
	// Hand-edited garbage in the file is ignored.
	h.Tweaks["s/sub"] = map[string]float64{"audio-delay": 9999, "unknown": 1}
	got = h.TweaksFor("s", anime.Sub)
	if _, ok := got["unknown"]; ok || got["audio-delay"] != 9999 {
		t.Errorf("unexpected tweaks %v", got)
	}
	// NaN entries loaded from JSON are not possible (JSON has no NaN), but
	// invalid keys must never reach mpv.
	h.Tweaks["s/sub"] = map[string]float64{"evil": 1}
	if got := h.TweaksFor("s", anime.Sub); got != nil {
		t.Errorf("unknown-only tweaks = %v, want nil", got)
	}
}

func TestSetVolumeValidation(t *testing.T) {
	h := empty()
	h.SetVolume(-1)
	if h.Volume != nil {
		t.Errorf("negative volume stored: %v", *h.Volume)
	}
	h.SetVolume(math.Inf(1))
	if h.Volume != nil {
		t.Errorf("infinite volume stored: %v", *h.Volume)
	}
	h.SetVolume(0)
	if h.Volume == nil || *h.Volume != 0 {
		t.Errorf("zero volume not stored: %v", h.Volume)
	}
}

func TestSaveEmptyPath(t *testing.T) {
	h := empty()
	if err := h.Save(""); err == nil {
		t.Error("Save(\"\") should fail")
	}
}

func TestClock(t *testing.T) {
	cases := map[float64]string{0: "0:00", 61.9: "1:01", 3600: "1:00:00", 3725: "1:02:05", -5: "0:00"}
	for sec, want := range cases {
		if got := Clock(sec); got != want {
			t.Errorf("Clock(%v) = %q, want %q", sec, got, want)
		}
	}
}

func TestPathEnvOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom.json")
	t.Setenv(FileEnv, want)
	got, err := Path()
	if err != nil || got != want {
		t.Fatalf("Path() = %q, %v; want %q", got, err, want)
	}
}
