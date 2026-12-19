package search

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// rawLink is one candidate link found outside the page's normal anchors.
type rawLink struct {
	Title string
	Href  string
}

var (
	// JSON-LD, Next.js/Nuxt data and plain application/json payloads often
	// contain the same result list the JavaScript UI renders. Reading them
	// costs nothing extra because the page has already been downloaded.
	jsonScriptRe = regexp.MustCompile(`(?is)<script\b[^>]*(?:type\s*=\s*["']application/(?:ld\+json|json)[^"']*["']|id\s*=\s*["']__NEXT_DATA__["'])[^>]*>(.*?)</script>`)

	formRe           = regexp.MustCompile(`(?is)<form\b([^>]*)>(.*?)</form>`)
	actionAttrRe     = regexp.MustCompile(`(?i)\baction\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	methodAttrRe     = regexp.MustCompile(`(?i)\bmethod\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	inputRe          = regexp.MustCompile(`(?is)<input\b([^>]*)>`)
	nameAttrRe       = regexp.MustCompile(`(?i)\bname\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	typeAttrRe       = regexp.MustCompile(`(?i)\btype\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	searchTemplateRe = regexp.MustCompile(`(?i)"(?:urlTemplate|target)"\s*:\s*"([^"]*(?:\{search_term_string\}|\{searchTerms\}|\{query\})[^"]*)"`)
)

var titleJSONKeys = []string{"title", "name", "original_title", "original_name", "originaltitle", "originalname"}
var hrefJSONKeys = []string{"href", "url", "path", "link", "permalink", "weburl", "@id"}

// jsonLinks walks every embedded JSON block and returns objects that carry
// both a title-like field and a page-like URL field. It is intentionally
// schema-agnostic: the same walker handles JSON-LD ItemLists, __NEXT_DATA__
// props and plain result arrays.
func jsonLinks(body string) []rawLink {
	var out []rawLink
	for _, m := range jsonScriptRe.FindAllStringSubmatch(body, -1) {
		raw := strings.TrimSpace(m[1])
		raw = strings.TrimPrefix(raw, "<!--")
		raw = strings.TrimSuffix(raw, "-->")
		if raw == "" {
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			continue
		}
		walkJSON(value, &out, 0)
	}
	return out
}

func walkJSON(value any, out *[]rawLink, depth int) {
	if depth > 24 {
		return
	}
	switch node := value.(type) {
	case map[string]any:
		title := firstFoldString(node, titleJSONKeys)
		href := firstFoldURL(node, hrefJSONKeys)
		if title != "" && href != "" {
			*out = append(*out, rawLink{Title: title, Href: href})
		}
		for _, child := range node {
			walkJSON(child, out, depth+1)
		}
	case []any:
		for _, child := range node {
			walkJSON(child, out, depth+1)
		}
	}
}

func firstFoldString(node map[string]any, keys []string) string {
	for _, key := range keys {
		for actual, value := range node {
			if !strings.EqualFold(actual, key) {
				continue
			}
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

func firstFoldURL(node map[string]any, keys []string) string {
	for _, key := range keys {
		for actual, value := range node {
			if !strings.EqualFold(actual, key) {
				continue
			}
			if text, ok := value.(string); ok && urlLike(text) {
				return text
			}
		}
	}
	return ""
}

// urlLike keeps page links and drops assets, scripts and template fragments.
func urlLike(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") {
		return false
	}
	if !strings.HasPrefix(raw, "/") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	path := strings.SplitN(lower, "?", 2)[0]
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp", ".gif", ".svg", ".css", ".js", ".ico", ".woff", ".woff2"} {
		if strings.HasSuffix(path, ext) {
			return false
		}
	}
	return true
}

// discoverSearchURLs looks for the site's real search endpoint in its own
// markup: schema.org SearchAction templates and GET search forms. This covers
// sites that use something other than the generic /search?q= shapes.
func discoverSearchURLs(home, base, query string) []string {
	root, err := url.Parse(base)
	if err != nil {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		encoded := url.QueryEscape(query)
		raw = strings.NewReplacer(
			"{search_term_string}", encoded,
			"{searchTerms}", encoded,
			"{query}", encoded,
		).Replace(raw)

		u, err := url.Parse(raw)
		if err != nil {
			return
		}
		absolute := root.ResolveReference(u)
		if absolute.Host != root.Host {
			return
		}
		if seen[absolute.String()] {
			return
		}
		seen[absolute.String()] = true
		out = append(out, absolute.String())
	}

	for _, m := range searchTemplateRe.FindAllStringSubmatch(home, -1) {
		add(m[1])
	}

	for _, m := range formRe.FindAllStringSubmatch(home, -1) {
		attrs, inner := m[1], m[2]
		if method := strings.ToLower(attrValue(methodAttrRe, attrs)); method != "" && method != "get" {
			continue
		}
		name := searchInputName(inner)
		if name == "" {
			continue
		}
		action := attrValue(actionAttrRe, attrs)
		if action == "" {
			action = "/"
		}
		u, err := url.Parse(action)
		if err != nil {
			continue
		}
		absolute := root.ResolveReference(u)
		if absolute.Host != root.Host {
			continue
		}
		values := absolute.Query()
		values.Set(name, query)
		absolute.RawQuery = values.Encode()
		add(absolute.String())
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// searchInputName chooses the text field that owns a GET search form.
func searchInputName(formHTML string) string {
	fallback := ""
	for _, m := range inputRe.FindAllStringSubmatch(formHTML, -1) {
		attrs := m[1]
		switch strings.ToLower(attrValue(typeAttrRe, attrs)) {
		case "submit", "hidden", "checkbox", "radio", "button", "reset", "file", "image":
			continue
		}
		name := attrValue(nameAttrRe, attrs)
		if name == "" {
			continue
		}
		if strings.EqualFold(attrValue(typeAttrRe, attrs), "search") {
			return name
		}
		if fallback == "" && isSearchParam(name) {
			fallback = name
		}
	}
	return fallback
}

func isSearchParam(name string) bool {
	switch strings.ToLower(name) {
	case "q", "s", "query", "search", "keyword", "term", "title", "req":
		return true
	}
	return false
}

func attrValue(re *regexp.Regexp, attrs string) string {
	m := re.FindStringSubmatch(attrs)
	if m == nil {
		return ""
	}
	for _, group := range m[1:] {
		if group != "" {
			return group
		}
	}
	return ""
}
