//go:build windows

package picker

import (
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// waitReadable reports whether the console input has an event ready within d.
func waitReadable(f *os.File, d time.Duration) bool {
	ev, err := windows.WaitForSingleObject(windows.Handle(f.Fd()), uint32(d/time.Millisecond))
	return err == nil && ev == windows.WAIT_OBJECT_0
}

// enableVT turns on ANSI escape processing for the console output and returns
// a function that restores the previous mode.
func enableVT(f *os.File) func() {
	if f == nil {
		return func() {}
	}
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return func() {}
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return func() {}
	}
	if err := windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return func() {}
	}
	return func() { _ = windows.SetConsoleMode(h, mode) }
}
