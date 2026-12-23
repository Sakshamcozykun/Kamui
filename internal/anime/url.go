package anime

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	pageURLRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9.-])(?:https?://)?(?:www\.)?miruro\.[a-z]+/watch/([A-Za-z0-9_-]+)`)
	slugRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{20,64}$`)
)

// ParseURL extracts the show id, episode spec, and language (when present)
// from a pasted Miruro watch URL. Anything that is not a Miruro URL yields
// zero values.
func ParseURL(raw string) (id, ep string, lang Language) {
	raw = strings.TrimSpace(raw)
	loc := pageURLRe.FindStringSubmatchIndex(raw)
	if loc == nil {
		return "", "", ""
	}
	id = raw[loc[2]:loc[3]]
	rest := raw[loc[1]:]
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	q := strings.IndexByte(rest, '?')
	if q < 0 {
		return id, "", ""
	}
	values, err := url.ParseQuery(rest[q+1:])
	if err != nil {
		return id, "", ""
	}
	ep = strings.TrimSpace(values.Get("ep"))
	if l, ok := ParseLanguage(values.Get("lang")); ok {
		lang = l
	}
	return id, ep, lang
}

// IsSlug reports whether s looks like a Miruro show id (a long base64url
// token with mixed case and digits), so a pasted id loads directly instead of
// being searched as a title.
func IsSlug(s string) bool {
	s = strings.TrimSpace(s)
	if !slugRe.MatchString(s) {
		return false
	}
	var upper, lower, digit bool
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}
