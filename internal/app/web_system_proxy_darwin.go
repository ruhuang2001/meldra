//go:build darwin

package app

import (
	"context"
	"os/exec"
	"time"
)

func detectSystemWebProxy() systemWebProxy {
	if environment := webProxyFromEnvironment(); environment.address != "" {
		return environment
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "scutil", "--proxy").Output()
	if err != nil {
		return systemWebProxy{}
	}
	return parseScutilProxy(string(output))
}
