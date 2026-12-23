//go:build !windows && !unix

package picker

import (
	"os"
	"time"
)

func waitReadable(*os.File, time.Duration) bool { return true }

func enableVT(*os.File) func() { return func() {} }
