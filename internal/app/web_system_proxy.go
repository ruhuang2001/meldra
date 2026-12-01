package app

import (
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

type systemWebProxy struct {
	address string
	bypass  []string
}

func resolveWebProxy(configured string) (address, source string, bypass []string) {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		proxy, err := parseWebProxy(trimmed)
		if err != nil {
			return "", "", nil
		}
		return proxy, "configured", webEnvironmentBypasses()
	}
	detected := detectSystemWebProxy()
	if detected.address == "" {
		return "", "", nil
	}
	return detected.address, "system", detected.bypass
}

func webProxyBypasses(runtime webRuntime, host, port string) bool {
	return hostMatchesBypassPort(host, port, runtime.proxyBypass)
}

func webProxyFromEnvironment() systemWebProxy {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		raw := strings.TrimSpace(os.Getenv(name))
		if raw == "" {
			continue
		}
		proxy, err := parseWebProxy(raw)
		if err != nil {
			continue
		}
		return systemWebProxy{address: proxy, bypass: webEnvironmentBypasses()}
	}
	return systemWebProxy{}
}

func webEnvironmentBypasses() []string {
	raw := os.Getenv("NO_PROXY")
	if strings.TrimSpace(raw) == "" {
		raw = os.Getenv("no_proxy")
	}
	return splitWebProxyBypass(raw)
}

func splitWebProxyBypass(raw string) []string {
	var entries []string
	for _, entry := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			entries = append(entries, trimmed)
		}
	}
	return entries
}

func hostMatchesBypass(host string, bypass []string) bool {
	return hostMatchesBypassPort(host, "", bypass)
}

func hostMatchesBypassPort(host, port string, bypass []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		for _, entry := range bypass {
			if prefix, err := netip.ParsePrefix(entry); err == nil && prefix.Contains(ip.Unmap()) {
				return true
			}
		}
	}
	for _, entry := range bypass {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" || !hostMatchesPatternPort(host, port, entry) {
			continue
		}
		return true
	}
	return false
}

func hostMatchesPattern(host, pattern string) bool {
	return hostMatchesPatternPort(host, "", pattern)
}

func hostMatchesPatternPort(host, port, pattern string) bool {
	if _, err := netip.ParsePrefix(pattern); err == nil {
		return false
	}
	if index := strings.Index(pattern, ":"); index > 0 && !strings.Contains(pattern, "::") {
		if port != "" && pattern[index+1:] != port {
			return false
		}
		pattern = pattern[:index]
	}
	pattern = strings.TrimSuffix(pattern, ".")
	if pattern == "*" {
		return true
	}
	switch {
	case strings.HasPrefix(pattern, "*."):
		return strings.HasSuffix(host, pattern[1:]) || host == pattern[2:]
	case strings.HasPrefix(pattern, "."):
		return strings.HasSuffix(host, pattern)
	}
	return host == pattern || strings.HasSuffix(host, "."+pattern)
}

func parseScutilProxy(output string) systemWebProxy {
	values := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), " : ")
		if !found {
			if entry := strings.TrimSpace(line); strings.HasPrefix(entry, "ProxyAutoConfigURLString : ") {
				key, value = "ProxyAutoConfigURLString", strings.TrimPrefix(entry, "ProxyAutoConfigURLString : ")
				values[key] = value
			}
			continue
		}
		values[key] = value
	}
	for _, scheme := range []string{"HTTPS", "HTTP"} {
		if values[scheme+"Enable"] != "1" || values[scheme+"Proxy"] == "" || values[scheme+"Port"] == "" {
			continue
		}
		port, err := strconv.Atoi(values[scheme+"Port"])
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		host := values[scheme+"Proxy"]
		if strings.Contains(host, "://") {
			parsed, err := parseWebProxy(host)
			if err != nil {
				continue
			}
			return systemWebProxy{address: parsed, bypass: scutilExceptions(output)}
		}
		return systemWebProxy{address: net.JoinHostPort(host, strconv.Itoa(port)), bypass: scutilExceptions(output)}
	}
	return systemWebProxy{}
}

func scutilExceptions(output string) []string {
	var entries []string
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if _, value, found := strings.Cut(trimmed, " : "); found && strings.HasSuffix(value, ".dns") {
			entries = append(entries, strings.TrimSuffix(value, ".dns"))
			continue
		}
		index := strings.Index(trimmed, ": ")
		if index < 0 {
			continue
		}
		value := strings.TrimSpace(trimmed[index+2:])
		if _, err := strconv.Atoi(strings.TrimSpace(trimmed[:index])); err != nil {
			continue
		}
		if value != "" && !strings.ContainsAny(value, "{}") {
			entries = append(entries, value)
		}
	}
	return entries
}
