package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeQuerySharesPunctuationVariants(t *testing.T) {
	variants := []string{
		"Dune: Part Two",
		"dune part 2",
		"Dune, Part Two!",
		"  DUNE   Part   Two  ",
		"Dune: Part II",
	}
	want := NormalizeQuery(variants[0])
	if want != "dune 2" {
		t.Fatalf("NormalizeQuery(%q) = %q, want %q", variants[0], want, "dune 2")
	}
	for _, v := range variants[1:] {
		if got := NormalizeQuery(v); got != want {
			t.Errorf("NormalizeQuery(%q) = %q, want %q", v, got, want)
		}
	}
	if got := NormalizeQuery("   "); got != "" {
		t.Errorf("NormalizeQuery(whitespace) = %q, want empty", got)
	}
}

func TestCacheHitTTLAndInjectableClock(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	cache := &Cache{
		Dir: t.TempDir(),
		TTL: DefaultCacheTTL,
		Now: func() time.Time { return now },
	}
	scope := CacheScope{Command: "search", Limit: 25}
	want := []Result{{Site: "FakeSite", Title: "Dune: Part Two (2024)", URL: "https://site.example/dune-2", Score: 2.5}}

	if err := cache.Save(scope, "Dune: Part Two", want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	now = now.Add(3 * time.Minute)
	got, age, ok := cache.Load(scope, "dune part 2!")
	if !ok {
		t.Fatal("expected cache hit for normalized query variant")
	}
	if age != 3*time.Minute {
		t.Fatalf("age = %v, want 3m", age)
	}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Mutating the loaded slice must not corrupt subsequent loads.
	got[0].Title = "mutated"
	got2, _, ok := cache.Load(scope, "Dune: Part Two")
	if !ok || got2[0].Title != want[0].Title {
		t.Fatalf("cache entry mutated across loads: %+v", got2)
	}

	// Still valid right before TTL.
	now = now.Add(6*time.Minute + 59*time.Second)
	if _, _, ok := cache.Load(scope, "dune part 2"); !ok {
		t.Fatal("expected cache hit just before TTL")
	}

	// Expired at TTL (10 minutes).
	now = now.Add(time.Second)
	if _, _, ok := cache.Load(scope, "dune part 2"); ok {
		t.Fatal("expected cache miss at TTL")
	}
}

func TestCacheScopeCatalogueAndCorruptEntries(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	cache := &Cache{
		Dir: dir,
		TTL: DefaultCacheTTL,
		Now: func() time.Time { return now },
	}
	results := []Result{{Site: "SiteA", Title: "Dune (2021)", URL: "https://a.example/dune"}}

	scope := CacheScope{Command: "search", Section: "Streaming", Limit: 25, Catalogue: "v1"}
	if err := cache.Save(scope, "Dune", results); err != nil {
		t.Fatal(err)
	}

	// Section matching is case/whitespace-insensitive.
	sameSection := CacheScope{Command: "search", Section: " streaming ", Limit: 25, Catalogue: "v1"}
	if _, _, ok := cache.Load(sameSection, "dune!"); !ok {
		t.Fatal("expected hit when section casing differs")
	}

	// Different scope does not collide.
	otherMax := CacheScope{Command: "search", Section: "streaming", Max: 10, Limit: 25, Catalogue: "v1"}
	if _, _, ok := cache.Load(otherMax, "dune"); ok {
		t.Fatal("unexpected hit across different --max scope")
	}

	// Movie filter state and year isolate select cache entries.
	year1984 := CacheScope{Command: "select", NoDedupe: true, MovieFilter: true, MovieYear: 1984, Catalogue: "v1"}
	if err := cache.Save(year1984, "Dune", results); err != nil {
		t.Fatal(err)
	}
	year2021 := CacheScope{Command: "select", NoDedupe: true, MovieFilter: true, MovieYear: 2021, Catalogue: "v1"}
	if _, _, ok := cache.Load(year2021, "Dune"); ok {
		t.Fatal("unexpected cache hit across different movie years")
	}
	unfiltered := CacheScope{Command: "select", NoDedupe: true, MovieFilter: false, MovieYear: 0, Catalogue: "v1"}
	if _, _, ok := cache.Load(unfiltered, "Dune"); ok {
		t.Fatal("unexpected cache hit between filtered and unfiltered select")
	}
	zeroYear := CacheScope{Command: "select", NoDedupe: true, MovieFilter: true, MovieYear: 0, Catalogue: "v1"}
	if _, _, ok := cache.Load(zeroYear, "Dune"); ok {
		t.Fatal("unexpected cache hit between 1984 and zero movie year")
	}

	// Catalogue refresh stamp invalidates the entry.
	updatedCatalogue := CacheScope{Command: "search", Section: "streaming", Limit: 25, Catalogue: "v2"}
	if _, _, ok := cache.Load(updatedCatalogue, "dune"); ok {
		t.Fatal("expected miss after catalogue stamp change")
	}

	// Corrupt JSON fails closed and cleans up.
	corruptScope := CacheScope{Command: "search", Limit: 10}
	corruptPath := filepath.Join(dir, Key(corruptScope, "dune")+".json")
	if err := os.WriteFile(corruptPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := cache.Load(corruptScope, "dune"); ok {
		t.Fatal("corrupt cache entry should miss")
	}
	if _, err := os.Stat(corruptPath); !os.IsNotExist(err) {
		t.Fatalf("expected corrupt file to be removed, stat err = %v", err)
	}

	// Future timestamp (negative age) is rejected.
	if err := cache.Save(corruptScope, "dune", results); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-time.Minute)
	if _, _, ok := cache.Load(corruptScope, "dune"); ok {
		t.Fatal("entry from the future should miss")
	}
}

func TestCacheDeleteInvalidateAndDisabled(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	cache := &Cache{
		Dir: dir,
		TTL: DefaultCacheTTL,
		Now: func() time.Time { return now },
	}
	scope := CacheScope{Command: "search"}
	sample := []Result{{Site: "Site", Title: "Dune", URL: "https://site.example/dune"}}

	if err := cache.Save(scope, "dune", sample); err != nil {
		t.Fatal(err)
	}
	if err := cache.Save(scope, "matrix", sample); err != nil {
		t.Fatal(err)
	}
	// Non-json files in dir should survive Invalidate.
	keep := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(keep, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := cache.Delete(scope, "dune"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, ok := cache.Load(scope, "dune"); ok {
		t.Fatal("deleted entry should miss")
	}
	if _, _, ok := cache.Load(scope, "matrix"); !ok {
		t.Fatal("unrelated entry should still hit after Delete")
	}

	if err := cache.Invalidate(); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if _, _, ok := cache.Load(scope, "matrix"); ok {
		t.Fatal("entry should miss after Invalidate")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("non-cache file removed by Invalidate: %v", err)
	}

	// Empty cache dir disables caching without errors or side effects.
	disabled := NewCache("")
	if err := disabled.Save(scope, "dune", sample); err != nil {
		t.Fatalf("disabled Save: %v", err)
	}
	if _, _, ok := disabled.Load(scope, "dune"); ok {
		t.Fatal("disabled cache should always miss")
	}
	if err := disabled.Delete(scope, "dune"); err != nil {
		t.Fatalf("disabled Delete: %v", err)
	}
	if err := disabled.Invalidate(); err != nil {
		t.Fatalf("disabled Invalidate: %v", err)
	}

	// No temp files left behind.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".search-") {
			t.Errorf("leftover temp file %q", e.Name())
		}
	}
}

func TestFormatAge(t *testing.T) {
	tests := []struct {
		age  time.Duration
		want string
	}{
		{0, "less than a minute ago"},
		{45 * time.Second, "less than a minute ago"},
		{time.Minute, "1 minute ago"},
		{119 * time.Second, "1 minute ago"},
		{3 * time.Minute, "3 minutes ago"},
		{9*time.Minute + 30*time.Second, "9 minutes ago"},
	}
	for _, tc := range tests {
		if got := FormatAge(tc.age); got != tc.want {
			t.Errorf("FormatAge(%v) = %q, want %q", tc.age, got, tc.want)
		}
	}
}
