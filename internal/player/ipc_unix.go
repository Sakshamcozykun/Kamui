//go:build unix

package player

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// sessionIPCAddress returns a Unix socket path inside a private temporary
// folder. The folder is removed by the returned cleanup function.
func sessionIPCAddress() (string, func()) {
	dir, err := os.MkdirTemp("", "kamui-ipc-")
	if err != nil {
		// Fall back to a unique path in the temp dir; connectIPC will just
		// fail and playback runs without IPC instead of crashing.
		var b [4]byte
		_, _ = rand.Read(b[:])
		dir = os.TempDir()
		path := filepath.Join(dir, "kamui-ipc-"+strconv.Itoa(os.Getpid())+"-"+hex.EncodeToString(b[:])+".sock")
		return path, func() { _ = os.Remove(path) }
	}
	sock := filepath.Join(dir, "mpv.sock")
	return sock, func() { _ = os.RemoveAll(dir) }
}

// openIPC connects to mpv's Unix socket.
func openIPC(path string) (io.ReadWriteCloser, error) {
	conn, err := net.DialTimeout("unix", path, 10*time.Second)
	if err != nil {
		return nil, err
	}
	return conn, nil
}
