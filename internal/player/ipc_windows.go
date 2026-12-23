//go:build windows

package player

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"strconv"
)

// sessionIPCAddress returns a per-session named pipe path for mpv's IPC
// server. Named pipes need no filesystem cleanup.
func sessionIPCAddress() (string, func()) {
	var b [4]byte
	_, _ = rand.Read(b[:])
	path := `\\.\pipe\kamui-` + strconv.Itoa(os.Getpid()) + "-" + hex.EncodeToString(b[:])
	return path, func() {}
}

// openIPC opens the named pipe mpv created. Retries are handled by connectIPC.
func openIPC(path string) (io.ReadWriteCloser, error) {
	return os.OpenFile(path, os.O_RDWR, 0)
}
