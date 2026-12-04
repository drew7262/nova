//go:build !windows

package update

import "os/exec"

func detach(cmd *exec.Cmd) {}
