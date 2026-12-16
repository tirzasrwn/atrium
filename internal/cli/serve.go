package cli

import (
	"fmt"
	"io"
)

// ServeHook lets the integrated build replace the serve stub without changing
// command dispatch. args excludes the "serve" verb.
var ServeHook func(args []string, stdout, stderr io.Writer) int

func runServe(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "atr serve: not wired yet in this build")
	return 1
}
