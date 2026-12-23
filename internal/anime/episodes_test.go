package anime

import "testing"

func floatPtr(v float64) *float64 { return &v }

func TestEpisodeNumbers(t *testing.T) {
	cases := []struct {
		name string
		ep   Episode
		want string
	}{
		{"integer", Episode{Number: floatPtr(1151)}, "1151"},
		{"fraction", Episode{Number: floatPtr(12.5)}, "12.5"},
		{"zero", Episode{Number: floatPtr(0)}, "0"},
		{"missing", Episode{}, "0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ep.NumLabel(); got != tc.want {
				t.Errorf("NumLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEpisodeLabelAndFiller(t *testing.T) {
	ep := Episode{Number: floatPtr(1152), Title: "Egghead C", Filler: true}
	if got, want := ep.Label(), " 1152  Egghead C  [filler]"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}
	ep = Episode{Number: floatPtr(3), Title: "  "}
	if got, want := ep.Label(), "    3"; got != want {
		t.Errorf("empty title Label() = %q, want %q", got, want)
	}
	ep = Episode{Number: floatPtr(4), Title: "Intro"}
	if ep.IsFiller() || ep.Label() != "    4  Intro" {
		t.Errorf("IsFiller/label = %v %q", ep.IsFiller(), ep.Label())
	}
}

func TestEpisodeHasAndAvailable(t *testing.T) {
	eps := []Episode{
		{Number: floatPtr(1), Subbed: true, Dubbed: true},
		{Number: floatPtr(2), Subbed: true, Dubbed: false},
		{Number: floatPtr(3), Subbed: true, Dubbed: true},
		{Number: floatPtr(4), Subbed: false, Dubbed: true},
	}
	if got := Available(eps, Sub); len(got) != 3 || got[0].NumLabel() != "1" || got[1].NumLabel() != "2" || got[2].NumLabel() != "3" {
		t.Errorf("Available(sub) = %v", epNums(got))
	}
	if got := Available(eps, Dub); len(got) != 3 || got[0].NumLabel() != "1" || got[1].NumLabel() != "3" || got[2].NumLabel() != "4" {
		t.Errorf("Available(dub) = %v", epNums(got))
	}
	if got := Available(eps, Language("other")); len(got) != 0 {
		t.Errorf("Available(other) = %v", epNums(got))
	}
}

func epNums(eps []Episode) []string {
	out := make([]string, len(eps))
	for i, ep := range eps {
		out[i] = ep.NumLabel()
	}
	return out
}

func TestSelectEpisodes(t *testing.T) {
	eps := []Episode{
		{Number: floatPtr(1), Subbed: true},
		{Number: floatPtr(2), Subbed: true},
		{Number: floatPtr(3), Subbed: true},
		{Number: floatPtr(3.5), Subbed: true},
		{Number: floatPtr(5), Subbed: true},
	}
	cases := []struct {
		name        string
		spec        string
		want        []int
		wantRange   bool
		wantErrPart string
	}{
		{"single", "2", []int{1}, false, ""},
		{"single float", "3.5", []int{3}, false, ""},
		{"range", "2-3", []int{1, 2}, true, ""},
		{"range skips missing numbers", "1-4", []int{0, 1, 2, 3}, true, ""},
		{"open ended", "3-", []int{2, 3, 4}, true, ""},
		{"spaces", " 2 - 5 ", []int{1, 2, 3, 4}, true, ""},
		{"out of span", "9", nil, false, "has no sub release"},
		{"reversed", "5-2", nil, false, "comes after"},
		{"bad", "abc", nil, false, "bad episode"},
		{"bad dash", "-3", nil, false, "bad episode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, isRange, err := SelectEpisodes(eps, tc.spec, Sub)
			if tc.wantErrPart != "" {
				if err == nil || !contains(err.Error(), tc.wantErrPart) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErrPart)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if isRange != tc.wantRange {
				t.Errorf("isRange = %v, want %v", isRange, tc.wantRange)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("picked = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("picked = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestSelectEpisodesEmptySpanMessage(t *testing.T) {
	_, _, err := SelectEpisodes(nil, "1", Dub)
	if err == nil || !contains(err.Error(), "none") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseURL(t *testing.T) {
	cases := []struct {
		in   string
		slug string
		ep   string
		lang Language
	}{
		{"https://miruro.cx/watch/wHWR9m4VQ8GLW4GP9_ZTblQXn9f0phB8?ep=12&lang=dub", "wHWR9m4VQ8GLW4GP9_ZTblQXn9f0phB8", "12", Dub},
		{"https://www.miruro.cx/watch/abcDEF1234567890abcd/frieren-beyond-journeys-end?ep=5&lang=sub", "abcDEF1234567890abcd", "5", Sub},
		{"watch this: https://miruro.to/watch/abcDEF1234567890abcd?ep=5#top", "abcDEF1234567890abcd", "5", ""},
		{"https://miruro.cx/watch/abcDEF1234567890abcd?ep=5&lang=spanish", "abcDEF1234567890abcd", "5", ""},
		{"https://miruro.cx/watch/abcDEF1234567890abcd", "abcDEF1234567890abcd", "", ""},
		{"https://reanime.cz/watch/one-piece-xamk74?ep=1", "", "", ""},
		{"https://example.com/watch/abc?ep=1", "", "", ""},
		{"one piece", "", "", ""},
	}
	for _, tc := range cases {
		slug, ep, lang := ParseURL(tc.in)
		if slug != tc.slug || ep != tc.ep || lang != tc.lang {
			t.Errorf("ParseURL(%q) = (%q, %q, %q), want (%q, %q, %q)", tc.in, slug, ep, lang, tc.slug, tc.ep, tc.lang)
		}
	}
}

func TestIsSlugAndLanguages(t *testing.T) {
	if !IsSlug("wHWR9m4VQ8GLW4GP9_ZTblQXn9f0phB8") || !IsSlug("Abcdefghij1234567890") {
		t.Errorf("IsSlug rejected Miruro ids")
	}
	for _, s := range []string{"one-piece-xamk74", "One Piece", "-bad", "", "frieren", "Abcdefghij12345", "abcdefghijklmnopqrstuvwxyz12", "ABCDEFGHIJKLMN12345678"} {
		if IsSlug(s) {
			t.Errorf("IsSlug(%q) = true, want false", s)
		}
	}
	if l, ok := ParseLanguage(" DUB "); !ok || l != Dub || l.Label() != "English Dub" {
		t.Errorf("ParseLanguage dub = %q %v", l, ok)
	}
	if l, ok := ParseLanguage("sub"); !ok || l != Sub || l.Label() != "Japanese audio, English subs" {
		t.Errorf("ParseLanguage sub = %q %v", l, ok)
	}
	if _, ok := ParseLanguage("klingon"); ok {
		t.Error("ParseLanguage accepted invalid language")
	}
	if !Sub.Valid() || !Dub.Valid() || Language("").Valid() || Language("Sub").Valid() {
		t.Error("Valid() wrong")
	}
	if got := Language("other").Label(); got != "other" {
		t.Errorf("unknown language label = %q", got)
	}
}

func TestEpisodeTitle(t *testing.T) {
	ep := Episode{Number: floatPtr(1151), Title: " Her and Her Father's Dream! "}
	if got, want := EpisodeTitle("ONE PIECE", ep), "ONE PIECE - 1151 - Her and Her Father's Dream!"; got != want {
		t.Errorf("EpisodeTitle() = %q, want %q", got, want)
	}
	ep = Episode{Number: floatPtr(3), Title: "  "}
	if got, want := EpisodeTitle(" Frieren ", ep), "Frieren - 3"; got != want {
		t.Errorf("EpisodeTitle(no title) = %q, want %q", got, want)
	}
}

func TestTitleAndSearchLabel(t *testing.T) {
	if got := (Title{}).Display(); got != "?" {
		t.Errorf("empty title Display() = %q", got)
	}
	title := Title{English: "", Romaji: "Sousou no Frieren", Native: "葬送のフリーレン"}
	if got := title.Display(); got != "Sousou no Frieren" {
		t.Errorf("Display() = %q", got)
	}
	if got := title.Variants(); len(got) != 2 || got[0] != "Sousou no Frieren" || got[1] != "葬送のフリーレン" {
		t.Errorf("Variants() = %v", got)
	}
	r := SearchResult{Title: Title{English: "ONE PIECE"}}
	if got := r.Label(); got != "ONE PIECE" {
		t.Errorf("Label() with no extras = %q", got)
	}
}

func TestNormalizeTitleAndExactMatch(t *testing.T) {
	if NormalizeTitle("Re:ZERO -Starting Life-") != "rezerostartinglife" {
		t.Errorf("NormalizeTitle = %q", NormalizeTitle("Re:ZERO -Starting Life-"))
	}
	results := []SearchResult{
		{AnimeID: "a", Title: Title{English: "Frieren: Beyond Journey's End"}},
		{AnimeID: "b", Title: Title{Romaji: "Sousou no Frieren", English: "Frieren"}},
	}
	if got, ok := ExactTitleMatch(results, "  frieren "); !ok || got.AnimeID != "b" {
		t.Errorf("ExactTitleMatch(frieren) = %+v, %v", got, ok)
	}
	if got, ok := ExactTitleMatch(results, "Sousou no Frieren"); !ok || got.AnimeID != "b" {
		t.Errorf("ExactTitleMatch(romaji) = %+v, %v", got, ok)
	}
	if _, ok := ExactTitleMatch(results, "one piece"); ok {
		t.Errorf("ExactTitleMatch(one piece) matched")
	}
	if _, ok := ExactTitleMatch(results, "!!!"); ok {
		t.Errorf("ExactTitleMatch(punctuation) matched")
	}
}
