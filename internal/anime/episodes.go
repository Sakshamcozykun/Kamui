package anime

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var epSpecRe = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?)\s*(?:(-)\s*(\d+(?:\.\d+)?)?)?\s*$`)

// IsEpisodeSpec reports whether s is a well-formed episode spec such as
// "12", "12-24", or "12-". It is used to tell a trailing episode argument
// from part of a title.
func IsEpisodeSpec(s string) bool {
	return epSpecRe.MatchString(strings.TrimSpace(s))
}

// SelectEpisodes resolves an episode spec ("12", "12-24", "12-") against
// eps and returns the selected indices plus whether a range was requested.
func SelectEpisodes(eps []Episode, spec string, lang Language) (picked []int, isRange bool, err error) {
	spec = strings.TrimSpace(spec)
	m := epSpecRe.FindStringSubmatch(spec)
	if m == nil {
		return nil, false, fmt.Errorf("bad episode %q: use 12, 12-24, or 12- (through the newest)", spec)
	}
	lo, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return nil, false, fmt.Errorf("bad episode %q: %w", spec, err)
	}
	hi := lo
	dashed := m[2] == "-"
	if dashed {
		if m[3] == "" {
			hi = math.Inf(1)
		} else if hi, err = strconv.ParseFloat(m[3], 64); err != nil {
			return nil, false, fmt.Errorf("bad episode %q: %w", spec, err)
		}
		if hi < lo {
			return nil, false, fmt.Errorf("bad episode range %q: %v comes after %v", spec, lo, hi)
		}
	}

	for i, ep := range eps {
		n := ep.Num()
		if n >= lo && n <= hi {
			picked = append(picked, i)
		}
	}
	if len(picked) == 0 {
		span := noneSpan(eps)
		return nil, dashed, fmt.Errorf("episode %s has no %s release; %s episodes available: %s", spec, lang, lang, span)
	}
	return picked, dashed, nil
}

func noneSpan(eps []Episode) string {
	if len(eps) == 0 {
		return "none"
	}
	return eps[0].NumLabel() + "-" + eps[len(eps)-1].NumLabel()
}
