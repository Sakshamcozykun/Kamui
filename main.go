// Command kamui searches media sources and provides terminal playback tools.
//
// Kamui was created by Saksham Gupta (github.com/sakshamcozykun).
// Upstream source: https://github.com/sakshamcozykun/Kamui
package main

import (
	"fmt"
	"os"

	"github.com/sakshamcozykun/kamui/cmd"
	"github.com/sakshamcozykun/kamui/internal/selfupdate"
)

// buildCommit is stamped into release and installed builds with -ldflags.
var buildCommit string

func main() {
	commit := buildCommit
	if commit == "" {
		commit = selfupdate.BuildCommit()
	}
	if restarted, code := selfupdate.AutoUpdate(os.Args, commit); restarted {
		os.Exit(code)
	}
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "kamui:", err)
		os.Exit(1)
	}
}
