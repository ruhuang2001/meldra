package app

import (
	"cmp"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

type systemWebProxy struct {
	http, https string
	bypass      []string
}

func (p systemWebProxy) display() string {
	if p.http == p.https {
		return p.http
	}
	return "http=" + cmp.Or(p.http, "direct") + ", https=" + cmp.Or(p.https, "direct")
}

func resolveWebProxy(configured string) (systemWebProxy, string) {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		proxy, err := parseWebProxy(trimmed)
		if err != nil {
			return systemWebProxy{}, ""
		}
		return systemWebProxy{http: proxy, https: proxy, bypass: webEnvironmentBypasses()}, "configured"
	}
	detected := detectSystemWebProxy()
	if detected.http == "" && detected.https == "" {
		return detected, ""
	}
	return detected, "system"
}

func webProxyFromEnvironment() systemWebProxy {
	address := func(name string) string {
		for _, key := range []string{name, strings.ToLower(name)} {
			if proxy, err := parseWebProxy(os.Getenv(key)); err == nil && proxy != "" {
				return proxy
			}
		}
		return ""
	}
	all := address("ALL_PROXY")
	return systemWebProxy{http: cmp.Or(address("HTTP_PROXY"), all), https: cmp.Or(address("HTTPS_PROXY"), all), bypass: webEnvironmentBypasses()}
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
	for line := range strings.SplitSeq(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), " : ")
		if found {
			values[key] = value
		}
	}
	address := func(scheme string) string {
		if values[scheme+"Enable"] != "1" || values[scheme+"Proxy"] == "" || values[scheme+"Port"] == "" {
			return ""
		}
		port, err := strconv.Atoi(values[scheme+"Port"])
		if err != nil || port <= 0 || port > 65535 {
			return ""
		}
		host := values[scheme+"Proxy"]
		if !strings.Contains(host, "://") {
			host = net.JoinHostPort(host, strconv.Itoa(port))
		}
		proxy, _ := parseWebProxy(host)
		return proxy
	}
	return systemWebProxy{http: address("HTTP"), https: address("HTTPS"), bypass: scutilExceptions(output)}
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
