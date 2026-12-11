//go:build windows

package board

import "os/exec"

func isolateHook(cmd *exec.Cmd) {}
