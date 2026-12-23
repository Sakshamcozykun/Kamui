package picker

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFilterIndices(t *testing.T) {
	labels := []string{"One Piece", "Bone", "Stone", "Only", "ONE  PUNCH"}
	cases := []struct {
		q    string
		want []int
	}{
		{"", []int{0, 1, 2, 3, 4}},
		{"one", []int{0, 4, 1, 2}},
		{"one p", []int{0, 4}},
		{"piece", []int{0}},
		{"zzz", nil},
		{"  stone ", []int{2}},
	}
	for _, tc := range cases {
		got := filterIndices(labels, tc.q)
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("filterIndices(%q) = %v, want %v", tc.q, got, tc.want)
		}
	}
	// Prefix matches rank above substring matches.
	got := filterIndices([]string{"Bone", "One Piece", "Stone", "Only"}, "one")
	want := []int{1, 0, 2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ranking = %v, want %v", got, want)
	}
}

func TestKeySource(t *testing.T) {
	noWait := func(time.Duration) bool { return false }
	yesWait := func(time.Duration) bool { return true }
	cases := []struct {
		name string
		in   string
		wait func(time.Duration) bool
		want []key
	}{
		{"arrows and enter", "\x1b[A\x1b[B\x1b[C\x1b[D\x1bOA\x1bOB\r", nil, []key{
			{kind: keyUp}, {kind: keyDown}, {kind: keyRight}, {kind: keyLeft},
			{kind: keyUp}, {kind: keyDown}, {kind: keyEnter},
		}},
		{"editing keys", "a\x7f\x08\x1b[3~\x1b[H\x1b[F\n", nil, []key{
			{kind: keyChar, r: 'a'}, {kind: keyBack}, {kind: keyBack},
			{kind: keyDelete}, {kind: keyHome}, {kind: keyEnd}, {kind: keyEnter},
		}},
		{"ctrl c", "\x03", nil, []key{{kind: keyInterrupt}}},
		{"lone escape", "\x1b", noWait, []key{{kind: keyEsc}}},
		{"escape timeout", "\x1b", yesWait, []key{{kind: keyEsc}}},
		{"utf8", "é界", nil, []key{{kind: keyChar, r: 'é'}, {kind: keyChar, r: '界'}}},
		{"other control", "\x02", nil, []key{{kind: keyOther}}},
		{"unknown sequence", "\x1b[99~x", nil, []key{{kind: keyOther}, {kind: keyChar, r: 'x'}}},
		{"alt key is escape then char", "\x1bx", noWait, []key{{kind: keyEsc}, {kind: keyChar, r: 'x'}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ks := &keySource{br: bufioReader(tc.in), wait: tc.wait}
			var got []key
			for i := 0; i < len(tc.want); i++ {
				k, err := ks.next()
				if err != nil {
					t.Fatalf("key %d: %v", i, err)
				}
				got = append(got, k)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("keys = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestKeySourceEOF(t *testing.T) {
	ks := &keySource{br: bufioReader("")}
	if _, err := ks.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want EOF", err)
	}
	ks = &keySource{br: bufioReader("\x1b[")}
	k, err := ks.next()
	if err != nil || k.kind != keyOther {
		t.Fatalf("truncated sequence = %+v, %v", k, err)
	}
}

func bufioReader(s string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(s))
}

func scriptedUI(out *bytes.Buffer, keys ...key) *UI {
	u := New(strings.NewReader(""), out)
	u.interactive = true
	u.makeRaw = func() (func(), error) { return func() {}, nil }
	i := 0
	u.keys = func() (key, error) {
		if i >= len(keys) {
			return key{kind: keyEOF}, nil
		}
		k := keys[i]
		i++
		return k, nil
	}
	u.size = func() (int, int) { return 60, 16 }
	return u
}

func chars(s string) []key {
	out := make([]key, 0, len([]rune(s)))
	for _, r := range s {
		out = append(out, key{kind: keyChar, r: r})
	}
	return out
}

func TestPickInteractiveFilterAndMove(t *testing.T) {
	var out bytes.Buffer
	keys := append(chars("one"), key{kind: keyDown}, key{kind: keyEnter})
	u := scriptedUI(&out, keys...)
	labels := []string{"Bone", "One Piece", "Stone", "Naruto"}
	idx, err := u.Pick(labels, "select an anime:", "results", 3)
	if err != nil {
		t.Fatal(err)
	}
	// Query "one" matches prefix "One Piece" first, then substring "Bone" and
	// "Stone"; one Down selects the second match, "Bone".
	if idx != 0 {
		t.Fatalf("picked %d (%q), want 0 (Bone)", idx, labels[idx])
	}
	text := out.String()
	for _, want := range []string{"select an anime:", "\x1b[7m", "\x1b[J", "3/4 results"} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}

func TestPickInteractiveDownSelectsSubstring(t *testing.T) {
	var out bytes.Buffer
	keys := append(chars("one"), key{kind: keyDown}, key{kind: keyEnter})
	u := scriptedUI(&out, keys...)
	idx, err := u.Pick([]string{"Bone", "One Piece", "Stone"}, "", "results", 0)
	if err != nil {
		t.Fatal(err)
	}
	if idx != 0 {
		t.Fatalf("picked %d, want 0", idx)
	}
	// Without filter, initial selection is respected.
	out.Reset()
	u = scriptedUI(&out, key{kind: keyEnter})
	idx, err = u.Pick([]string{"a", "b", "c"}, "", "items", 2)
	if err != nil || idx != 2 {
		t.Fatalf("initial pick = %d, %v", idx, err)
	}
}

func TestPickInteractiveEditingAndWrapSelection(t *testing.T) {
	var out bytes.Buffer
	u := scriptedUI(&out,
		key{kind: keyDown}, key{kind: keyDown}, key{kind: keyDown}, // clamps at bottom
		key{kind: keyChar, r: 'x'}, key{kind: keyBack}, // no match then clear
		key{kind: keyUp}, key{kind: keyDown}, key{kind: keyEnter},
	)
	idx, err := u.Pick([]string{"a", "b"}, "", "items", 0)
	if err != nil || idx != 1 {
		t.Fatalf("pick = %d, %v; want 1", idx, err)
	}
	if !strings.Contains(out.String(), "(no match)") {
		t.Errorf("no-match state not drawn:\n%s", out.String())
	}
}

func TestPickInteractiveCancel(t *testing.T) {
	for _, k := range []key{{kind: keyEsc}, {kind: keyInterrupt}, {kind: keyEOF}} {
		var out bytes.Buffer
		u := scriptedUI(&out, k)
		if _, err := u.Pick([]string{"a"}, "", "items", 0); !errors.Is(err, ErrCancelled) {
			t.Errorf("key %+v: err = %v, want ErrCancelled", k, err)
		}
	}
	var out bytes.Buffer
	u := scriptedUI(&out)
	if _, err := u.Pick(nil, "", "items", 0); !errors.Is(err, ErrCancelled) {
		t.Errorf("empty labels err = %v", err)
	}
}

func TestPickInteractiveNoMatchesEnterIgnored(t *testing.T) {
	var out bytes.Buffer
	u := scriptedUI(&out,
		key{kind: keyChar, r: 'z'}, key{kind: keyEnter}, // ignored while empty
		key{kind: keyBack}, key{kind: keyEnter},
	)
	idx, err := u.Pick([]string{"a", "b"}, "", "items", 1)
	if err != nil || idx != 0 {
		t.Fatalf("pick = %d, %v; want 0", idx, err)
	}
}

func TestPickFallbackNumbered(t *testing.T) {
	var out bytes.Buffer
	u := New(strings.NewReader("2\n"), &out)
	idx, err := u.Pick([]string{"a", "b", "c"}, "header", "items", 0)
	if err != nil || idx != 1 {
		t.Fatalf("pick = %d, %v; want 1", idx, err)
	}
	if !strings.Contains(out.String(), "2. b") || !strings.Contains(out.String(), "default 1") {
		t.Errorf("fallback output:\n%s", out.String())
	}
	// Empty input takes the initial choice.
	out.Reset()
	u = New(strings.NewReader("\n"), &out)
	if idx, err := u.Pick([]string{"a", "b", "c"}, "", "items", 2); err != nil || idx != 2 {
		t.Fatalf("default pick = %d, %v", idx, err)
	}
	// Invalid input is an error, EOF is cancel.
	u = New(strings.NewReader("9\n"), &out)
	if _, err := u.Pick([]string{"a"}, "", "items", 0); err == nil {
		t.Error("out-of-range choice accepted")
	}
	u = New(strings.NewReader(""), &out)
	if _, err := u.Pick([]string{"a"}, "", "items", 0); !errors.Is(err, ErrCancelled) {
		t.Errorf("EOF err = %v, want ErrCancelled", err)
	}
}

func TestPickFallbackTruncatesLongLists(t *testing.T) {
	var out bytes.Buffer
	labels := make([]string, 40)
	for i := range labels {
		labels[i] = "item"
	}
	u := New(strings.NewReader("\n"), &out)
	if _, err := u.Pick(labels, "", "items", 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "and 15 more (items)") {
		t.Errorf("truncation note missing:\n%s", out.String())
	}
}

func TestMenuInteractiveSingleDigit(t *testing.T) {
	var out bytes.Buffer
	u := scriptedUI(&out, key{kind: keyChar, r: '2'})
	idx, err := u.Menu([]string{"first", "second", "third"}, 0, "pick:")
	if err != nil || idx != 1 {
		t.Fatalf("menu = %d, %v; want 1", idx, err)
	}
	if !strings.Contains(out.String(), "first (default)") {
		t.Errorf("menu output:\n%s", out.String())
	}
}

func TestMenuInteractiveMultiDigitAndEnter(t *testing.T) {
	var out bytes.Buffer
	labels := make([]string, 12)
	for i := range labels {
		labels[i] = "x"
	}
	u := scriptedUI(&out, key{kind: keyChar, r: '1'}, key{kind: keyChar, r: '2'}, key{kind: keyEnter})
	idx, err := u.Menu(labels, 0, "")
	if err != nil || idx != 11 {
		t.Fatalf("menu = %d, %v; want 11", idx, err)
	}
	out.Reset()
	u = scriptedUI(&out, key{kind: keyEnter})
	idx, err = u.Menu([]string{"a", "b"}, 1, "")
	if err != nil || idx != 1 {
		t.Fatalf("default = %d, %v; want 1", idx, err)
	}
	out.Reset()
	u = scriptedUI(&out, key{kind: keyChar, r: '1'}, key{kind: keyBack}, key{kind: keyChar, r: '2'}, key{kind: keyEnter})
	idx, err = u.Menu(labels, 0, "")
	if err != nil || idx != 1 {
		t.Fatalf("edited number = %d, %v; want 1", idx, err)
	}
	out.Reset()
	u = scriptedUI(&out, key{kind: keyChar, r: '0'}, key{kind: keyChar, r: '9'}, key{kind: keyChar, r: '9'}, key{kind: keyEnter}, key{kind: keyEnter})
	idx, err = u.Menu(labels, 1, "")
	if err != nil || idx != 1 {
		t.Fatalf("out-of-range entry then Enter = %d, %v; want default 1", idx, err)
	}
}

func TestMenuInteractiveCancelAndFallback(t *testing.T) {
	var out bytes.Buffer
	u := scriptedUI(&out, key{kind: keyEsc})
	if _, err := u.Menu([]string{"a"}, 0, ""); !errors.Is(err, ErrCancelled) {
		t.Errorf("esc err = %v", err)
	}
	u = scriptedUI(&out)
	if _, err := u.Menu(nil, 0, ""); !errors.Is(err, ErrCancelled) {
		t.Errorf("empty err = %v", err)
	}
	// Non-interactive menu reads a number from stdin.
	out.Reset()
	u = New(strings.NewReader("2\n"), &out)
	idx, err := u.Menu([]string{"a", "b"}, 0, "title")
	if err != nil || idx != 1 {
		t.Fatalf("fallback menu = %d, %v", idx, err)
	}
	if !strings.Contains(out.String(), "a (default)") || !strings.Contains(out.String(), "choice [1]:") {
		t.Errorf("menu fallback output:\n%s", out.String())
	}
	u = New(strings.NewReader("\n"), &out)
	if idx, err := u.Menu([]string{"a", "b"}, 1, ""); err != nil || idx != 1 {
		t.Fatalf("empty line default = %d, %v", idx, err)
	}
}

func TestPrompt(t *testing.T) {
	var out bytes.Buffer
	u := New(strings.NewReader("  one piece  \n"), &out)
	got, err := u.Prompt("search anime: ")
	if err != nil || got != "one piece" {
		t.Fatalf("Prompt = %q, %v", got, err)
	}
	if out.String() != "search anime: " {
		t.Errorf("prompt output = %q", out.String())
	}
	u = New(strings.NewReader(""), &out)
	if _, err := u.Prompt("x: "); !errors.Is(err, ErrCancelled) {
		t.Errorf("EOF prompt err = %v, want ErrCancelled", err)
	}
	u = New(strings.NewReader("last line without newline"), &out)
	if got, err := u.Prompt("x: "); err != nil || got != "last line without newline" {
		t.Errorf("line at EOF = %q, %v", got, err)
	}
}

func TestClipAndSingleLine(t *testing.T) {
	if got := singleLine("a\r\nb\nc"); got != "a b c" {
		t.Errorf("singleLine = %q", got)
	}
	if got := clip("abcdef", 3); got != "abc" {
		t.Errorf("clip = %q", got)
	}
	if got := tailClip("abcdef", 3); got != "def" {
		t.Errorf("tailClip = %q", got)
	}
	if clip("abc", 0) != "" || tailClip("abc", 0) != "" {
		t.Error("zero width clip should be empty")
	}
}

func TestNewNonTerminalFallsBack(t *testing.T) {
	var out bytes.Buffer
	u := New(strings.NewReader("1\n"), &out)
	if u.Interactive() {
		t.Fatal("non-terminal should not be interactive")
	}
	idx, err := u.Pick([]string{"only"}, "", "items", 0)
	if err != nil || idx != 0 {
		t.Fatalf("pick = %d, %v", idx, err)
	}
}
