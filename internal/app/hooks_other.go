//go:build !darwin && !linux

package app

import "os/exec"

func hookShellCommand(command string) *exec.Cmd {
	return exec.Command("cmd", "/C", command)
}
