package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func dialWebProxy(ctx context.Context, network, proxy, host, port string) (net.Conn, error) {
	target := net.JoinHostPort(host, port)
	conn, err := webProxyDial(ctx, network, proxy)
	if err != nil {
		return nil, fmt.Errorf("web proxy connection failed to %s: %w", proxy, err)
	}
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: make(http.Header),
	}
	if err := request.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("web proxy connection failed: %w", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}
	_ = conn.SetReadDeadline(deadline)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("web proxy did not answer the CONNECT tunnel: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		_ = conn.Close()
		return nil, fmt.Errorf("web proxy refused the CONNECT tunnel: %s", response.Status)
	}
	_ = conn.SetReadDeadline(time.Time{})
	return &proxyTunnel{Conn: conn, reader: reader}, nil
}

type proxyTunnel struct {
	net.Conn
	reader io.Reader
}

func (t *proxyTunnel) Read(p []byte) (int, error) { return t.reader.Read(p) }

func (t *proxyTunnel) CloseWrite() error {
	if closer, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return nil
}

func parseWebProxy(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("web.proxy is not a valid address: %w", err)
	}
	if parsed.Scheme != "http" {
		return "", fmt.Errorf("web.proxy must be an HTTP proxy such as 127.0.0.1:7890")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("web.proxy must be a bare HTTP proxy address such as 127.0.0.1:7890")
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil || host == "" {
		return "", fmt.Errorf("web.proxy must include a host and port, such as 127.0.0.1:7890")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("web.proxy must include a port between 1 and 65535, such as 127.0.0.1:7890")
	}
	return net.JoinHostPort(host, strconv.Itoa(number)), nil
}
