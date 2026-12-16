//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package tunnel

import "os/exec"

func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
