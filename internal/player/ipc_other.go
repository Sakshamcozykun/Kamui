//go:build !windows && !unix

package player

import (
	"errors"
	"io"
)

func sessionIPCAddress() (string, func()) { return "", func() {} }

func openIPC(string) (io.ReadWriteCloser, error) {
	return nil, errors.New("mpv IPC is not supported on this platform")
}
