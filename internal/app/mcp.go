package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"meldra/internal/tool"
)

const maxMCPMessage = 16 << 20

var mcpNamePart = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var mcpEnvName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

type mcpServerConfig struct {
	OAuth              *mcpOAuthConfig   `json:"oauth,omitempty"`
	Sampling           bool              `json:"sampling,omitzero"`
	Command            string            `json:"command,omitempty"`
	Args               []string          `json:"args,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	EnvVars            []string          `json:"env_vars,omitempty"`
	URL                string            `json:"url,omitempty"`
	BearerTokenEnv     string            `json:"bearer_token_env,omitempty"`
	Disabled           bool              `json:"disabled,omitzero"`
	StartupTimeout     *int              `json:"startup_timeout_sec,omitempty"`
	ToolTimeout        *int              `json:"tool_timeout_sec,omitempty"`
	AllowDuringProcess []string          `json:"allow_during_process,omitempty"`
	transport          string
	cwd                string
	headers            map[string]string
	pluginName         string
	pluginRoot         string
	pluginData         string
	pluginExecDigest   string
	pluginApproval     string
	fromPlugin         bool
}

type mcpConnections struct {
	sessions []*mcp.ClientSession
	tools    []ToolDefinition
	warnings []string
}

func (c *mcpConnections) close() {
	for _, session := range c.sessions {
		_ = session.Close()
	}
}

func loadMCPConfig(paths ConfigPaths) (map[string]mcpServerConfig, error) {
	if _, err := verifyConfigHome(paths); err != nil {
		return nil, err
	}
	path := filepath.Join(paths.Home, "mcp.json")
	if info, err := os.Lstat(path); err == nil && info.Size() > 1<<20 {
		return nil, fmt.Errorf("MCP configuration exceeds 1 MiB")
	}
	data, found, err := readPrivateFile(path)
	if err != nil || !found {
		return nil, err
	}
	var config struct {
		Servers map[string]mcpServerConfig `json:"mcpServers"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("invalid mcp.json configuration")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("mcp.json must contain one JSON object")
	}
	if config.Servers == nil || len(config.Servers) > 16 {
		return nil, fmt.Errorf("mcp.json requires mcpServers with at most 16 servers")
	}
	for name, server := range config.Servers {
		if len(name) > 64 || !mcpNamePart.MatchString(name) {
			return nil, fmt.Errorf("invalid MCP server name")
		}
		if (server.Command == "") == (server.URL == "") {
			return nil, fmt.Errorf("MCP server %s requires exactly one of command or url", name)
		}
		if server.URL != "" {
			if err := validateProviderBaseURL(server.URL, true); err != nil {
				return nil, fmt.Errorf("MCP server %s: url requires HTTPS or loopback HTTP, without credentials, query or fragment", name)
			}
			if len(server.Args)+len(server.Env)+len(server.EnvVars) != 0 {
				return nil, fmt.Errorf("MCP server %s: args/env/env_vars require command", name)
			}
		} else if server.BearerTokenEnv != "" {
			return nil, fmt.Errorf("MCP server %s: bearer_token_env requires url", name)
		}
		if err := validateMCPOAuthConfig(server); err != nil {
			return nil, fmt.Errorf("MCP server %s: %w", name, err)
		}
		if len(server.AllowDuringProcess) > 128 {
			return nil, fmt.Errorf("MCP server %s: allow_during_process exceeds 128 tools", name)
		}
		for _, toolName := range server.AllowDuringProcess {
			if toolName == "" || len(toolName) > 256 || strings.IndexFunc(toolName, func(r rune) bool {
				return r == '*' || unicode.IsSpace(r) || unicode.IsControl(r)
			}) >= 0 {
				return nil, fmt.Errorf("MCP server %s: allow_during_process requires exact tool names", name)
			}
		}
		for _, seconds := range []*int{server.StartupTimeout, server.ToolTimeout} {
			if seconds != nil && (*seconds < 1 || *seconds > 300) {
				return nil, fmt.Errorf("MCP server %s: timeouts must be between 1 and 300 seconds", name)
			}
		}
		keys := append(slices.Collect(maps.Keys(server.Env)), server.EnvVars...)
		if server.BearerTokenEnv != "" {
			keys = append(keys, server.BearerTokenEnv)
		}
		for _, key := range keys {
			if !mcpEnvName.MatchString(key) {
				return nil, fmt.Errorf("MCP server %s: invalid environment variable name", name)
			}
		}
	}
	return config.Servers, nil
}

func mcpTimeout(value *int, fallback int) time.Duration {
	if value != nil {
		fallback = *value
	}
	return time.Duration(fallback) * time.Second
}

func mcpDefinitionSize(definition ToolDefinition) (int, error) {
	data, err := json.Marshal(struct {
		Type        string         `json:"type"`
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
		Strict      bool           `json:"strict"`
	}{"function", definition.Name, definition.Description, definition.Parameters, !definition.NonStrict})
	return len(data), err
}

func loadAllMCPConfigs(ctx context.Context, paths ConfigPaths) (map[string]mcpServerConfig, []string, error) {
	native, err := loadMCPConfig(paths)
	if err != nil {
		return nil, nil, err
	}
	pluginServers, warnings, err := loadApprovedPluginMCPConfigs(ctx, paths)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return native, []string{"Warning: plugin MCP servers unavailable: " + sanitizeTerminalText(err.Error())}, nil
	}
	combined := make(map[string]mcpServerConfig, len(native)+len(pluginServers))
	maps.Copy(combined, native)
	maps.Copy(combined, pluginServers)
	return combined, warnings, nil
}

func connectMCP(ctx context.Context, paths ConfigPaths, workspace *Workspace, selected string, localToolCounts ...int) (*mcpConnections, error) {
	limit := 112
	if len(localToolCounts) > 0 {
		limit = 128 - localToolCounts[0]
	}
	if limit < 0 {
		return nil, fmt.Errorf("local tool catalog exceeds 128 tools")
	}
	servers, pluginWarnings, err := loadAllMCPConfigs(ctx, paths)
	if err != nil {
		return nil, err
	}
	connections := &mcpConnections{warnings: pluginWarnings}
	catalogBytes := 2
	names := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if selected != "" && name != selected {
			continue
		}
		server := servers[name]
		if server.Disabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			connections.close()
			return nil, err
		}
		session, definitions, err := connectMCPServer(ctx, paths, name, server, workspace)
		candidateBytes := catalogBytes
		if err == nil && len(connections.tools)+len(definitions) > limit {
			err = fmt.Errorf("combined MCP catalog exceeds %d tools", limit)
		}
		if err == nil {
			for _, definition := range definitions {
				size, marshalErr := mcpDefinitionSize(definition)
				candidateBytes += size + 1
				if marshalErr != nil || candidateBytes > 1<<20 {
					err = fmt.Errorf("combined MCP catalog exceeds 1 MiB or has invalid schema")
					break
				}
				if names[definition.Name] {
					err = fmt.Errorf("duplicate advertised tool name")
					break
				}
			}
		}
		if err != nil {
			if session != nil {
				_ = session.Close()
			}
			connections.warnings = append(connections.warnings, fmt.Sprintf("Warning: MCP server %s unavailable: %s", name, sanitizeTerminalText(err.Error())))
			continue
		}
		for _, definition := range definitions {
			names[definition.Name] = true
		}
		catalogBytes = candidateBytes
		connections.sessions = append(connections.sessions, session)
		var processTools []string
		for _, toolName := range server.AllowDuringProcess {
			processTools = append(processTools, mcpToolName(name, toolName))
		}
		connections.tools = append(connections.tools, workspace.guardedDefinitions(definitions, processTools...)...)
	}
	return connections, nil
}

func connectMCPServer(ctx context.Context, paths ConfigPaths, name string, config mcpServerConfig, workspace *Workspace) (*mcp.ClientSession, []ToolDefinition, error) {
	if config.fromPlugin && config.Command != "" {
		dataDir, err := ensurePluginDataDir(paths, config.pluginName)
		if err != nil {
			return nil, nil, err
		}
		config.pluginData = dataDir
		if config.cwd != "" {
			rootBoundary := config.pluginRoot
			if within(config.pluginData, config.cwd) {
				rootBoundary = config.pluginData
			}
			resolvedCWD, err := resolveContainedPath(rootBoundary, config.cwd)
			if err != nil {
				return nil, nil, fmt.Errorf("plugin MCP working directory escapes boundary: %w", err)
			}
			config.cwd = resolvedCWD
		}
	}
	binding, err := mcpConnectionBinding(ctx, paths, name, config, workspace)
	if err != nil {
		return nil, nil, err
	}
	if expected := workspace.mcpExpectedBinding[name]; expected != "" && expected != binding {
		return nil, nil, fmt.Errorf("MCP connection configuration changed; request a new approval")
	}
	startupCtx, cancel := context.WithTimeout(ctx, mcpTimeout(config.StartupTimeout, 10))
	defer cancel()
	var transport mcp.Transport
	var oauthReady atomic.Bool
	if config.Command != "" {
		transport = mcpCommandTransport{command: newMCPCommand(config, workspace)}
	} else {
		token := ""
		if config.BearerTokenEnv != "" {
			token = os.Getenv(config.BearerTokenEnv)
			if token == "" || strings.ContainsAny(token, "\r\n") {
				return nil, nil, fmt.Errorf("bearer token environment variable is missing or invalid")
			}
		}
		originURL, err := url.Parse(config.URL)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid MCP endpoint URL")
		}
		httpClient := &http.Client{
			Transport: mcpHTTPTransport{
				token:     token,
				originURL: originURL,
				headers:   config.headers,
				streamSSE: config.transport == "sse",
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("MCP redirects are disabled") },
		}
		if config.transport == "sse" {
			transport = mcpSSETransport{
				endpoint: config.URL,
				client:   httpClient,
				outerCtx: ctx,
			}
		} else {
			transport = &mcp.StreamableClientTransport{
				Endpoint: config.URL, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxMCPMessage,
				HTTPClient: httpClient,
			}
			if config.OAuth != nil {
				handler, cleanup, err := newMCPOAuth(startupCtx, paths, name, config, workspace.output, false)
				if err != nil {
					return nil, nil, err
				}
				defer cleanup()
				httpTransport := transport.(*mcp.StreamableClientTransport)
				httpTransport.OAuthHandler = mcpOAuthSDKHandler{handler}
				httpTransport.HTTPClient = mcpOAuthMCPClient(config, handler)
				bearer := httpTransport.HTTPClient.Transport.(mcpOAuthBearerTransport)
				bearer.refreshAllowed = func() bool { return oauthReady.Load() || startupCtx.Err() == nil }
				httpTransport.HTTPClient.Transport = bearer
			}
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "meldra", Version: version}, mcpClientOptions(workspace, name, config))
	connect := func(t mcp.Transport, options *mcp.ClientSessionOptions) (*mcp.ClientSession, error) {
		if config.fromPlugin {
			t = approvedPluginTransport{t, paths, config}
		}
		return client.Connect(startupCtx, t, options)
	}
	session, err := connect(transport, nil)
	if err != nil && config.Command != "" && startupCtx.Err() == nil && errors.Is(err, mcp.ErrConnectionClosed) {
		if config.fromPlugin {
			if current, err := mcpConnectionBinding(startupCtx, paths, name, config, workspace); err != nil || current != binding {
				return nil, nil, fmt.Errorf("plugin MCP connection changed before retry")
			}
		}
		legacy := mcpCommandTransport{command: newMCPCommand(config, workspace)}
		session, err = connect(legacy, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	}
	if err != nil {
		return nil, nil, fmt.Errorf("connection or initialization failed (%s)", mcpErrorKind(err))
	}
	fail := func(err error) (*mcp.ClientSession, []ToolDefinition, error) {
		_ = session.Close()
		return nil, nil, err
	}
	var definitions []ToolDefinition
	seen := map[string]bool{}
	schemaBytes := 2
	if caps := session.InitializeResult().Capabilities; caps != nil && caps.Tools != nil {
		for remote, err := range session.Tools(startupCtx, nil) {
			if err != nil {
				return fail(fmt.Errorf("tool discovery failed (%s)", mcpErrorKind(err)))
			}
			if remote == nil || remote.Name == "" || len(definitions) >= 128 {
				return fail(fmt.Errorf("invalid or excessive tool catalog (maximum 128)"))
			}
			nameOnWire := mcpToolName(name, remote.Name)
			if seen[nameOnWire] {
				return fail(fmt.Errorf("duplicate tool name"))
			}
			seen[nameOnWire] = true
			data, err := json.Marshal(remote.InputSchema)
			if err != nil {
				return fail(fmt.Errorf("invalid tool schema"))
			}
			var parameters map[string]any
			if json.Unmarshal(data, &parameters) != nil || parameters["type"] != "object" {
				return fail(fmt.Errorf("tool schema must be an object"))
			}
			var schema jsonschema.Schema
			if json.Unmarshal(data, &schema) != nil {
				return fail(fmt.Errorf("unsupported tool schema"))
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				return fail(fmt.Errorf("tool schema has invalid or external references"))
			}
			definition := ToolDefinition{Name: nameOnWire, Description: "External MCP tool from " + name + "/" + remote.Name + ". " + remote.Description,
				Parameters: parameters, NonStrict: true, Function: workspace.bindTool(func(input json.RawMessage) (string, error) {
					return workspace.callMCP(session, name, remote.Name, config.ToolTimeout, resolved, input)
				})}
			size, err := mcpDefinitionSize(definition)
			schemaBytes += size + 1
			if err != nil || schemaBytes > 1<<20 {
				return fail(fmt.Errorf("tool catalog exceeds 1 MiB or has invalid schema"))
			}
			definitions = append(definitions, definition)
		}
	}
	for _, toolName := range config.AllowDuringProcess {
		if !seen[mcpToolName(name, toolName)] {
			return fail(fmt.Errorf("allow_during_process names a tool not advertised by this server"))
		}
	}
	definitions = append(definitions, mcpCatalogTools(session, name, config, workspace)...)
	if workspace.mcpBindings == nil {
		workspace.mcpBindings = map[string]string{}
	}
	workspace.mcpBindings[name] = binding
	oauthReady.Store(true)
	return session, definitions, nil
}

func newMCPCommand(config mcpServerConfig, workspace *Workspace) *exec.Cmd {
	dir := cmp.Or(config.cwd, workspace.root)
	if config.fromPlugin {
		env := buildPluginSubprocessEnv(config.Env, config.pluginRoot, config.pluginData)
		path := config.Command
		var err error
		if !filepath.IsAbs(path) {
			path, err = lookupPluginCommand(path, dir, env)
		}
		return &exec.Cmd{
			Path: path, Args: append([]string{config.Command}, config.Args...),
			Dir: dir, Env: env, WaitDelay: time.Second, Err: err,
		}
	}
	command := exec.Command(config.Command, config.Args...)
	command.Dir = dir
	command.WaitDelay = time.Second
	if configuredPath, ok := config.Env["PATH"]; ok && filepath.Base(config.Command) == config.Command && configuredPath != os.Getenv("PATH") {
		command.Err = fmt.Errorf("MCP commands with a configured PATH must use an absolute command path")
	}
	command.Env = []string{}
	for _, key := range append([]string{"PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "TEMP", "TMP", "SystemRoot", "SYSTEMROOT"}, config.EnvVars...) {
		if value, ok := os.LookupEnv(key); ok {
			command.Env = append(command.Env, key+"="+value)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(config.Env)) {
		command.Env = append(command.Env, key+"="+config.Env[key])
	}
	return command
}

func lookupPluginCommand(name, cwd string, env []string) (string, error) {
	var path string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if normalizeEnvKey(key) == "PATH" {
			path = value
			break
		}
	}
	for _, dir := range filepath.SplitList(path) {
		candidate := filepath.Join(dir, name)
		if !filepath.IsAbs(dir) {
			candidate = filepath.Join(cwd, candidate)
		}
		resolved, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(dir) {
			return "", exec.ErrDot
		}
		return resolved, nil
	}
	return "", exec.ErrNotFound
}

func sanitizeMCPNamePrefix(server string, maxLen int) string {
	var b strings.Builder
	for i := 0; i < len(server) && b.Len() < maxLen; i++ {
		ch := server[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "server"
	}
	return b.String()
}

func mcpToolName(server, name string) string {
	if strings.HasPrefix(server, pluginServerIDPrefix) {
		return "mcp__" + sanitizeMCPNamePrefix(server, 20) + "__" + digest([]byte(server + "\x00" + name))[:32]
	}
	combined := "mcp__" + server + "__" + name
	if len(combined) <= 64 && mcpNamePart.MatchString(server) && mcpNamePart.MatchString(name) {
		return combined
	}
	return "mcp__" + sanitizeMCPNamePrefix(server, 20) + "__" + digest([]byte(combined))[:32]
}

func (w *Workspace) callMCP(session *mcp.ClientSession, server, name string, timeout *int, schema *jsonschema.Resolved, input json.RawMessage) (string, error) {
	arguments, decodeErr := decodeMCPArguments(input)
	if decodeErr != nil {
		return "", fmt.Errorf("MCP arguments must be a JSON object within 1 MiB")
	}
	if err := schema.Validate(arguments); err != nil {
		return "", fmt.Errorf("MCP arguments do not match the tool schema: %w", err)
	}
	detail := fmt.Sprintf("Server: %s\nTool: %s\nArguments: %s\nExternal tools use server privileges and are not confined to this workspace.", server, name, mcpApprovalArguments(input))
	if permit, _ := w.ctx.Value(operationPermitKey{}).(*operationPermit); permit != nil && permit.allowDuringProcess {
		detail += "\nPrivate MCP configuration allows this tool during a managed process. This is a trust grant, not a read-only or filesystem isolation guarantee."
	}
	if !w.requestApproval(ApprovalRequest{MCPServer: server, MCPBinding: w.mcpBindings[server], Kind: ApprovalCommand, Title: "Call MCP tool " + server + "/" + name, Detail: detail, Prompt: detail + "\nAllow MCP call? [y/N] "}) {
		return "Declined; MCP tool was not called.", nil
	}
	if err := w.ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(w.ctx, mcpTimeout(timeout, 60))
	defer cancel()
	tool.Observe(w.ctx, func(o *tool.Observation) { o.Started = true })
	defer w.beginMCPInteraction(ctx, server)()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(input)})
	if err != nil {
		return "", fmt.Errorf("MCP %s/%s: %s after dispatch; outcome unknown", server, name, mcpErrorKind(err))
	}
	if result == nil {
		return "", fmt.Errorf("MCP returned no result; outcome unknown")
	}
	if len(result.InputRequests) > 0 {
		return "", fmt.Errorf("MCP input requests are unsupported; inspect external outcome")
	}
	return mcpToolResult(w.ctx, result)
}

func mcpErrorKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline exceeded"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, errMCPAuth) {
		return errMCPAuth.Error()
	}
	if errors.Is(err, errPluginMCPRevoked) {
		return errPluginMCPRevoked.Error()
	}
	if errors.Is(err, mcp.ErrConnectionClosed) {
		return "connection closed"
	}
	return "protocol or transport error"
}

var errMCPAuth = errors.New("authentication rejected; configure bearer_token_env or OAuth login")
var errPluginMCPRevoked = errors.New("plugin MCP startup is no longer approved")

type mcpHTTPTransport struct {
	token     string
	originURL *url.URL
	headers   map[string]string
	streamSSE bool
}

type mcpCommandTransport struct{ command *exec.Cmd }

type approvedPluginTransport struct {
	mcp.Transport
	paths  ConfigPaths
	config mcpServerConfig
}

func (t approvedPluginTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	var cleanup func() error
	if cmd, ok := t.Transport.(mcpCommandTransport); ok && filepath.IsAbs(t.config.Command) {
		path, remove, err := snapshotPluginCommand(ctx, t.paths.Home, t.config)
		if err != nil {
			return nil, err
		}
		cmd.command.Path = path
		cleanup = remove
	}
	reg, err := loadPluginRegistry(t.paths)
	entry := reg.Plugins[t.config.pluginName]
	if err == nil && (!entry.Enabled || !entry.MCPApproved || entry.Path != t.config.pluginRoot || t.config.pluginApproval == "" || !slices.Contains(entry.ApprovedServers, t.config.pluginApproval)) {
		err = errPluginMCPRevoked
	}
	var conn mcp.Connection
	if err == nil {
		conn, err = t.Transport.Connect(ctx)
	}
	if cleanup == nil {
		return conn, err
	}
	if err != nil {
		return nil, errors.Join(err, cleanup())
	}
	return &mcpCommandConnection{Connection: conn, close: sync.OnceValue(func() error {
		return errors.Join(conn.Close(), cleanup())
	})}, nil
}

type mcpSSETransport struct {
	endpoint string
	client   *http.Client
	outerCtx context.Context
}

func (t mcpSSETransport) Connect(startupCtx context.Context) (mcp.Connection, error) {
	connCtx, cancel := context.WithCancel(t.outerCtx)
	var mu sync.Mutex
	connected := false
	done := make(chan struct{})
	go func() {
		select {
		case <-startupCtx.Done():
			mu.Lock()
			if !connected {
				cancel()
			}
			mu.Unlock()
		case <-done:
		}
	}()
	conn, err := (&mcp.SSEClientTransport{
		Endpoint:     t.endpoint,
		MaxEventSize: maxMCPMessage,
		HTTPClient:   t.client,
	}).Connect(connCtx)
	mu.Lock()
	connected = err == nil && connCtx.Err() == nil
	mu.Unlock()
	close(done)
	if err != nil {
		cancel()
		return nil, err
	}
	if connCtx.Err() != nil {
		_ = conn.Close()
		cancel()
		return nil, connCtx.Err()
	}
	return &mcpCommandConnection{Connection: conn, close: sync.OnceValue(func() error {
		cancel()
		return conn.Close()
	})}, nil
}

func (t mcpCommandTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	prepareMCPProcess(t.command)
	transport := &mcp.CommandTransport{Command: t.command, TerminateDuration: time.Second}
	connection, err := transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &mcpCommandConnection{Connection: connection, close: sync.OnceValue(func() error {
		stopMCPProcess(t.command)
		return connection.Close()
	})}, nil
}

type mcpCommandConnection struct {
	mcp.Connection
	close func() error
}

func (c *mcpCommandConnection) Close() error { return c.close() }

func isReservedClientHTTPHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "content-length", "transfer-encoding", "connection", "proxy-authorization", "te", "trailer", "upgrade":
		return true
	default:
		return false
	}
}

func (t mcpHTTPTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	sameOrigin := t.originURL == nil || sameHTTPOrigin(request.URL, t.originURL)
	if !sameOrigin && strings.EqualFold(request.URL.Scheme, "http") && !isLoopbackHostname(request.URL.Hostname()) {
		return nil, fmt.Errorf("cross-origin insecure HTTP MCP endpoint is forbidden")
	}
	if sameOrigin && len(t.headers) > 0 {
		for _, key := range slices.Sorted(maps.Keys(t.headers)) {
			if isReservedClientHTTPHeader(key) {
				continue
			}
			if t.token != "" && strings.EqualFold(key, "authorization") {
				continue
			}
			if len(request.Header.Values(key)) > 0 {
				continue
			}
			request.Header.Set(key, t.headers[key])
		}
	}
	if sameOrigin && t.token != "" {
		request.Header.Set("Authorization", "Bearer "+t.token)
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		_ = response.Body.Close()
		return nil, errMCPAuth
	}
	isEventStream := t.streamSSE && request.Method == http.MethodGet && strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream")
	if !isEventStream {
		if response.ContentLength > maxMCPMessage {
			_ = response.Body.Close()
			return nil, fmt.Errorf("MCP response exceeds 16 MiB")
		}
		response.Body = http.MaxBytesReader(nil, response.Body, maxMCPMessage)
	}
	return response, nil
}

func decodeMCPArguments(input json.RawMessage) (map[string]any, error) {
	if len(input) > maxApprovalPreviewBytes {
		return nil, fmt.Errorf("arguments exceed 1 MiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var arguments map[string]any
	if err := decoder.Decode(&arguments); err != nil {
		return nil, err
	}
	if arguments == nil {
		return nil, fmt.Errorf("arguments must be an object")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("arguments contain trailing data")
	}
	var convert func(any) (any, error)
	convert = func(value any) (any, error) {
		switch v := value.(type) {
		case json.Number:
			f, err := v.Float64()
			original, valid := new(big.Rat).SetString(string(v))
			encoded, exact := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
			if err != nil || !valid || !exact || original.Cmp(encoded) != 0 {
				return nil, fmt.Errorf("numeric argument loses precision")
			}
			return f, nil
		case map[string]any:
			for key, item := range v {
				next, err := convert(item)
				if err != nil {
					return nil, err
				}
				v[key] = next
			}
		case []any:
			for i, item := range v {
				next, err := convert(item)
				if err != nil {
					return nil, err
				}
				v[i] = next
			}
		}
		return value, nil
	}
	_, err := convert(arguments)
	return arguments, err
}
