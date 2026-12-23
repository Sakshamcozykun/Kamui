package anime

import (
	"strings"
	"unicode"
)

// NormalizeTitle lowercases s and drops everything that is not a letter or
// digit, so "Re:ZERO -Starting Life-", "rezero" and "Re ZERO" compare equal.
func NormalizeTitle(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ExactTitleMatch returns the first search hit whose title variants contain
// query after normalization. A query with no letters or digits never matches.
func ExactTitleMatch(results []SearchResult, query string) (SearchResult, bool) {
	want := NormalizeTitle(query)
	if want == "" {
		return SearchResult{}, false
	}
	for _, r := range results {
		for _, variant := range r.Title.Variants() {
			if NormalizeTitle(variant) == want {
				return r, true
			}
		}
	}
	return SearchResult{}, false
}
