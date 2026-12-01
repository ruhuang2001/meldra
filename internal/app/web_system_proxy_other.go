//go:build !darwin

package app

func detectSystemWebProxy() systemWebProxy {
	return webProxyFromEnvironment()
}
