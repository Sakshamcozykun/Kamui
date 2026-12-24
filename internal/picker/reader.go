package picker

// KeyKind identifies a decoded terminal key.
type KeyKind int

const (
	KeyChar KeyKind = iota
	KeyEnter
	KeyBack
	KeyEsc
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyDelete
	KeyInterrupt
	KeyEOF
	KeyOther
)

// Key is one key press from RawMode.
type Key struct {
	Kind KeyKind
	Rune rune
}

func publicKey(k key) Key {
	kind := KeyOther
	switch k.kind {
	case keyChar:
		kind = KeyChar
	case keyEnter:
		kind = KeyEnter
	case keyBack:
		kind = KeyBack
	case keyEsc:
		kind = KeyEsc
	case keyUp:
		kind = KeyUp
	case keyDown:
		kind = KeyDown
	case keyLeft:
		kind = KeyLeft
	case keyRight:
		kind = KeyRight
	case keyHome:
		kind = KeyHome
	case keyEnd:
		kind = KeyEnd
	case keyDelete:
		kind = KeyDelete
	case keyInterrupt:
		kind = KeyInterrupt
	case keyEOF:
		kind = KeyEOF
	}
	return Key{Kind: kind, Rune: k.r}
}

// RawMode puts the terminal into raw key mode and returns a restore function.
func (u *UI) RawMode() (func(), error) {
	return u.startRaw()
}

// NextKey waits for and decodes the next terminal key. RawMode must be active
// for a real terminal.
func (u *UI) NextKey() (Key, error) {
	k, err := u.readKey()
	if err != nil {
		return Key{Kind: KeyEOF}, err
	}
	return publicKey(k), nil
}

// TerminalSize returns the width and height of the output terminal in cells,
// falling back to 80x24.
func (u *UI) TerminalSize() (int, int) {
	return u.terminalSize()
}
