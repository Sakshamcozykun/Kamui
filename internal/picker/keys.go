package picker

import (
	"bufio"
	"io"
	"time"
	"unicode/utf8"
)

type keyKind int

const (
	keyChar keyKind = iota
	keyEnter
	keyBack
	keyEsc
	keyUp
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyDelete
	keyInterrupt
	keyEOF
	keyOther
)

type key struct {
	kind keyKind
	r    rune
}

// keySource turns terminal bytes into keys. In raw mode arrows arrive as
// escape sequences such as ESC [ A (or ESC O A in application cursor mode).
type keySource struct {
	br   *bufio.Reader
	wait func(time.Duration) bool
}

func (ks *keySource) next() (key, error) {
	b, err := ks.br.ReadByte()
	if err != nil {
		return key{kind: keyEOF}, err
	}
	switch {
	case b == 0x03: // Ctrl+C
		return key{kind: keyInterrupt}, nil
	case b == '\r' || b == '\n':
		return key{kind: keyEnter}, nil
	case b == 0x7f || b == 0x08:
		return key{kind: keyBack}, nil
	case b == 0x1b:
		return ks.escape()
	case b < 0x20:
		return key{kind: keyOther}, nil
	case b < 0x80:
		return key{kind: keyChar, r: rune(b)}, nil
	default:
		return ks.utf8(b)
	}
}

func (ks *keySource) utf8(first byte) (key, error) {
	var buf [4]byte
	buf[0] = first
	n := 1
	switch {
	case first&0xE0 == 0xC0:
		n = 2
	case first&0xF0 == 0xE0:
		n = 3
	case first&0xF8 == 0xF0:
		n = 4
	default:
		return key{kind: keyOther}, nil
	}
	for i := 1; i < n; i++ {
		b, err := ks.br.ReadByte()
		if err != nil {
			return key{kind: keyEOF}, err
		}
		buf[i] = b
	}
	r, _ := utf8.DecodeRune(buf[:n])
	if r == utf8.RuneError {
		return key{kind: keyOther}, nil
	}
	return key{kind: keyChar, r: r}, nil
}

func (ks *keySource) escape() (key, error) {
	// A lone Esc is not followed by another byte. Give the terminal a short
	// moment to deliver the rest of an arrow sequence before treating it as
	// Esc on its own.
	if ks.br.Buffered() == 0 && ks.wait != nil && !ks.wait(35*time.Millisecond) {
		return key{kind: keyEsc}, nil
	}
	b, err := ks.br.ReadByte()
	if err != nil {
		return key{kind: keyEsc}, nil
	}
	if b != '[' && b != 'O' {
		_ = ks.br.UnreadByte()
		return key{kind: keyEsc}, nil
	}
	var params []byte
	for i := 0; i < 16; i++ {
		c, readErr := ks.br.ReadByte()
		if readErr != nil {
			// Truncated sequence: swallow it rather than leaving stray bytes.
			return key{kind: keyOther}, nil
		}
		if c >= 0x40 && c <= 0x7e {
			seq := string(append(params, c))
			return key{kind: sequenceKind(seq)}, nil
		}
		params = append(params, c)
	}
	return key{kind: keyOther}, nil
}

func sequenceKind(seq string) keyKind {
	switch seq {
	case "A":
		return keyUp
	case "B":
		return keyDown
	case "C":
		return keyRight
	case "D":
		return keyLeft
	case "H", "1~", "7~":
		return keyHome
	case "F", "4~", "8~":
		return keyEnd
	case "3~":
		return keyDelete
	default:
		return keyOther
	}
}

var _ io.Reader // keep io available when adding scripted sources in tests
