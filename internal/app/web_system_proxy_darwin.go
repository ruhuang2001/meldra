//go:build darwin

package app

import (
	"context"
	"os/exec"
	"time"
)

func detectSystemWebProxy() systemWebProxy {
	environment := webProxyFromEnvironment()
	if environment.http != "" || environment.https != "" {
		return environment
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "scutil", "--proxy").Output()
	if err != nil {
		return environment
	}
	proxy := parseScutilProxy(string(output))
	proxy.bypass = append(proxy.bypass, environment.bypass...)
	return proxy
}
