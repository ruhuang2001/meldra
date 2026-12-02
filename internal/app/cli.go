package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"meldra/internal/provider"
	"meldra/internal/task"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var version = "dev"

func Main(buildVersion string) {
	version = buildVersion
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if !shouldUseTUI(os.Stdin, os.Stdout) {
		go func() {
			<-ctx.Done()
			_ = os.Stdin.Close()
		}()
	}
	if err := runCLIContext(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		printCLIError(os.Stderr, err)
		os.Exit(cliExitCode(err))
	}
}

func runCLI(args []string, stdin io.Reader, stdout io.Writer) error {
	return runCLIContext(context.Background(), args, stdin, stdout)
}

func printCLIError(stderr io.Writer, err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(stderr, "Error: %s\n", sanitizeTerminalText(err.Error()))
}

func runCLIContext(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) > 0 {
		switch args[0] {
		case "context":
			return runContextCommand(ctx, args[1:], stdout)
		case "commands":
			return runCommandsCommand(ctx, args[1:], stdout)
		case "skills":
			return runSkillsCommand(ctx, args[1:], stdout)
		case "plugins":
			return runPluginsCommand(ctx, args[1:], stdout)
		case "hooks":
			return runHooksCommand(ctx, args[1:], stdout)
		case "mcp":
			if len(args) >= 2 {
				switch args[1] {
				case "resources", "templates", "read", "prompts", "prompt":
					return runMCPCatalogCLI(ctx, args[1:], stdin, stdout)
				}
			}
			if len(args) == 3 && (args[1] == "login" || args[1] == "logout") {
				paths, err := ResolveConfigPaths()
				if err != nil {
					return err
				}
				if args[1] == "login" {
					return runMCPLogin(ctx, paths, args[2], stdout)
				}
				return runMCPLogout(ctx, paths, args[2])
			}
			if len(args) >= 2 && args[1] == "serve" {
				return runMCPServe(ctx, args[2:], stdin, stdout)
			}
			return fmt.Errorf("usage: meldra mcp login|logout|resources|templates|prompts <server>; read <server> <uri>; prompt <server> <name> [KEY=VALUE] [--run]; serve --workspace <path>")
		case "tasks":
			return runTasksCommand(ctx, args[1:], stdout)
		case "task":
			return runTaskCommand(ctx, args[1:], stdin, stdout)
		case "observe":
			return runObserveCommand(ctx, args[1:], stdout)
		case "config":
			return runConfigCommand(args[1:], stdout)
		case "update":
			return runUpdateCommand(ctx, args[1:], stdout)
		case "version", "--version", "-v":
			if len(args) != 1 {
				return fmt.Errorf("version does not accept arguments")
			}
			_, err := fmt.Fprintln(stdout, version)
			return err
		case "help", "--help", "-h":
			_, err := fmt.Fprint(stdout, usageText)
			return err
		case "sessions":
			if len(args) != 1 {
				return fmt.Errorf("sessions does not accept arguments")
			}
			return runSessionsCommand(stdout)
		case "resume":
			options, err := parseResumeOptions(args[1:])
			if err != nil {
				return err
			}
			chatInput := stdin
			if options.selectResume {
				resumeWorkspace, err := resumeWorkspacePath(options)
				if err != nil {
					return err
				}
				if shouldUseTUI(stdin, stdout) {
					selected, err := runSessionPicker(stdin.(*os.File), stdout.(*os.File), resumeWorkspace)
					if err != nil {
						return err
					}
					if selected == "" {
						return nil
					}
					options.Resume = selected
				} else {
					input, cleanup, err := newMCPCLIInput(stdin)
					if err != nil {
						return err
					}
					defer cleanup()
					chatInput = input
					paths, err := ResolveConfigPaths()
					if err != nil {
						return err
					}
					options.Resume, err = selectResumeSession(chatInput, stdout, NewSessionStore(paths), resumeWorkspace)
					if err != nil {
						return err
					}
				}
			}
			if options.Resume == "latest" {
				resumeWorkspace, err := resumeWorkspacePath(options)
				if err != nil {
					return err
				}
				paths, err := ResolveConfigPaths()
				if err != nil {
					return err
				}
				sessions, diagnostics, err := NewSessionStore(paths).ListWorkspaceWithDiagnostics(resumeWorkspace)
				if err != nil {
					return err
				}
				if diagnostics.SkippedFiles > 0 {
					warnings := stdout
					if options.OutputFormat == "stream-json" {
						warnings = os.Stderr
					}
					if _, err := fmt.Fprintln(warnings, sessionListDiagnosticsWarning(diagnostics)); err != nil {
						return err
					}
				}
				if len(sessions) == 0 {
					return fmt.Errorf("no saved sessions for workspace %s", resumeWorkspace)
				}
				options.Resume = sessions[0].ID
			}
			return runChat(ctx, chatInput, stdout, options)
		default:
			if !strings.HasPrefix(args[0], "-") {
				return &usageError{fmt.Errorf("unknown command %q\n\n%s", args[0], usageText)}
			}
			options, err := parseChatOptions(args)
			if err != nil {
				return err
			}
			return runChat(ctx, stdin, stdout, options)
		}
	}

	return runChat(ctx, stdin, stdout, ChatOptions{})
}

func runConfigCommand(args []string, stdout io.Writer) error {
	paths, err := ResolveConfigPaths()
	if err != nil {
		return err
	}
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprint(stdout, configUsageText)
		return err
	}

	if len(args) == 0 || args[0] == "show" {
		if len(args) > 1 {
			return fmt.Errorf("config show does not accept arguments")
		}

		settings, err := LoadSettings(paths)
		if err != nil {
			return err
		}
		settings, err = effectiveSettings(settings)
		if err != nil {
			return err
		}
		proxy, source := resolveWebProxy(settings.WebProxy)
		settings.WebProxy, settings.WebProxySource = proxy.display(), source
		_, err = fmt.Fprint(stdout, FormatConfigShow(ConfigShowData(paths, settings)))
		return err
	}

	switch args[0] {
	case "init":
		if len(args) != 1 {
			return fmt.Errorf("config init does not accept arguments")
		}
		if err := InitializeConfig(paths); err != nil {
			return err
		}
		_, err := fmt.Fprintf(stdout, "Initialized Meldra configuration in %s\nEdit %s to add your OPENAI_API_KEY.\n", paths.Home, paths.CredentialsFile)
		return err
	default:
		return fmt.Errorf("unknown config command %q\n\n%s", args[0], configUsageText)
	}
}

type ChatOptions struct {
	Mode               ExecutionMode
	Permissions        PermissionProfile
	CommandTimeout     int
	AllowedExecutables []string
	RemotePrompt       bool
	MCPServer          string
	Workspace          string
	Resume             string
	Prompt             string
	OutputFormat       string
	ApproveDetailHash  string
	AutoApprove        bool
	workspaceExplicit  bool
	selectResume       bool
}

func parseChatOptions(args []string) (result ChatOptions, err error) {
	defer func() {
		if err != nil {
			err = &usageError{err}
		}
	}()
	var options ChatOptions
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--output-format":
			index++
			if index >= len(args) {
				return ChatOptions{}, fmt.Errorf("--output-format requires text or stream-json")
			}
			options.OutputFormat = args[index]
		case strings.HasPrefix(argument, "--output-format="):
			options.OutputFormat = strings.TrimPrefix(argument, "--output-format=")
			if options.OutputFormat == "" {
				return ChatOptions{}, fmt.Errorf("--output-format requires text or stream-json")
			}
		case argument == "--mode" || argument == "--permissions" || argument == "--command-timeout" || argument == "--allow-executable":
			index++
			if index >= len(args) {
				return ChatOptions{}, fmt.Errorf("%s requires a value", argument)
			}
			switch argument {
			case "--mode":
				options.Mode = ExecutionMode(args[index])
			case "--permissions":
				options.Permissions = PermissionProfile(args[index])
			case "--command-timeout":
				value, err := strconv.Atoi(args[index])
				if err != nil || value < 1 || value > 86400 {
					return ChatOptions{}, fmt.Errorf("command timeout must be 1..86400 seconds")
				}
				options.CommandTimeout = value
			case "--allow-executable":
				options.AllowedExecutables = append(options.AllowedExecutables, args[index])
			}
		case strings.HasPrefix(argument, "--mode="):
			options.Mode = ExecutionMode(strings.TrimPrefix(argument, "--mode="))
			if options.Mode == "" {
				return ChatOptions{}, fmt.Errorf("--mode requires plan or build")
			}
		case strings.HasPrefix(argument, "--permissions="):
			options.Permissions = PermissionProfile(strings.TrimPrefix(argument, "--permissions="))
			if options.Permissions == "" {
				return ChatOptions{}, fmt.Errorf("--permissions requires a profile")
			}
		case argument == "--auto-approve":
			options.AutoApprove = true
		case argument == "--workspace":
			index++
			if index >= len(args) || args[index] == "" || strings.HasPrefix(args[index], "-") {
				return ChatOptions{}, fmt.Errorf("--workspace requires a path")
			}
			options.Workspace = args[index]
			options.workspaceExplicit = true
		case strings.HasPrefix(argument, "--workspace="):
			options.Workspace = strings.TrimPrefix(argument, "--workspace=")
			if options.Workspace == "" {
				return ChatOptions{}, fmt.Errorf("--workspace requires a path")
			}
			options.workspaceExplicit = true
		case argument == "--resume":
			index++
			if index >= len(args) || args[index] == "" || strings.HasPrefix(args[index], "-") {
				return ChatOptions{}, fmt.Errorf("--resume requires a session ID or latest")
			}
			options.Resume = args[index]
		case strings.HasPrefix(argument, "--resume="):
			options.Resume = strings.TrimPrefix(argument, "--resume=")
			if options.Resume == "" {
				return ChatOptions{}, fmt.Errorf("--resume requires a session ID or latest")
			}
		case argument == "--prompt":
			index++
			if index >= len(args) || args[index] == "" || strings.HasPrefix(args[index], "-") {
				return ChatOptions{}, fmt.Errorf("--prompt requires a non-empty message")
			}
			options.Prompt = args[index]
		case strings.HasPrefix(argument, "--prompt="):
			options.Prompt = strings.TrimPrefix(argument, "--prompt=")
			if options.Prompt == "" {
				return ChatOptions{}, fmt.Errorf("--prompt requires a non-empty message")
			}
		default:
			return ChatOptions{}, fmt.Errorf("unknown command or option %q\n\n%s", argument, usageText)
		}
	}
	if _, err := newRuntimePolicy(options.Mode, options.Permissions); err != nil {
		return ChatOptions{}, err
	}
	if options.OutputFormat != "" && options.OutputFormat != "text" && options.OutputFormat != "stream-json" {
		return ChatOptions{}, fmt.Errorf("--output-format requires text or stream-json")
	}
	return options, nil
}

func parseResumeOptions(args []string) (result ChatOptions, err error) {
	defer func() {
		if err != nil {
			if _, ok := errors.AsType[*usageError](err); !ok {
				err = &usageError{err}
			}
		}
	}()
	optionArgs := make([]string, 0, len(args))
	var sessionID string
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--output-format" || argument == "--workspace" || argument == "--resume" || argument == "--prompt" || argument == "--mode" || argument == "--permissions" || argument == "--command-timeout" || argument == "--allow-executable" {
			optionArgs = append(optionArgs, argument)
			if index+1 < len(args) {
				index++
				optionArgs = append(optionArgs, args[index])
			}
			continue
		}
		if strings.HasPrefix(argument, "-") {
			optionArgs = append(optionArgs, argument)
			continue
		}
		if sessionID != "" {
			return ChatOptions{}, fmt.Errorf("resume accepts at most one session ID")
		}
		sessionID = argument
	}

	options, err := parseChatOptions(optionArgs)
	if err != nil {
		return ChatOptions{}, err
	}
	if options.Resume != "" && sessionID != "" {
		return ChatOptions{}, fmt.Errorf("resume accepts at most one session ID")
	}
	if options.Resume == "" && sessionID == "" {
		options.selectResume = true
	} else if options.Resume == "" {
		options.Resume = sessionID
	}
	if options.OutputFormat == "stream-json" && options.selectResume {
		return ChatOptions{}, &usageError{fmt.Errorf("stream-json requires an explicit session ID")}
	}
	return options, nil
}

func resumeWorkspacePath(options ChatOptions) (string, error) {
	workspace := options.Workspace
	if workspace == "" {
		var err error
		workspace, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve current workspace: %w", err)
		}
	}
	return canonicalWorkspacePath(workspace)
}

func bufferedInput(input io.Reader) *bufio.Reader {
	if reader, ok := input.(*mcpCLIInput); ok {
		return reader.Reader
	}
	if reader, ok := input.(*bufio.Reader); ok {
		return reader
	}
	return bufio.NewReader(input)
}

func selectResumeSession(input io.Reader, output io.Writer, store *SessionStore, workspace string) (string, error) {
	sessions, diagnostics, err := store.ListWorkspaceWithDiagnostics(workspace)
	if err != nil {
		return "", err
	}
	if diagnostics.SkippedFiles > 0 {
		if _, err := fmt.Fprintln(output, sessionListDiagnosticsWarning(diagnostics)); err != nil {
			return "", err
		}
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no saved sessions")
	}

	if _, err := fmt.Fprintln(output, "Saved sessions:"); err != nil {
		return "", err
	}
	for index, session := range sessions {
		id := strings.ReplaceAll(sanitizeTerminalText(session.ID), "\n", " ")
		workspace := sessionWorkspaceLabel(session)
		summary := sessionListPreview(session)
		if _, err := fmt.Fprintf(output, "%d. %s  %s  %s\n   %s\n", index+1, id, session.UpdatedAt.Format(time.RFC3339), workspace, summary); err != nil {
			return "", err
		}
	}

	reader := bufferedInput(input)
	for {
		if _, err := fmt.Fprintf(output, "Select a session [1-%d] (or q to cancel): ", len(sessions)); err != nil {
			return "", err
		}
		line, readErr := reader.ReadString('\n')
		choice := strings.TrimSpace(line)
		if choice == "" && readErr == io.EOF {
			return "", fmt.Errorf("session selection cancelled")
		}
		if strings.EqualFold(choice, "q") {
			return "", fmt.Errorf("session selection cancelled")
		}
		selection, err := strconv.Atoi(choice)
		if err == nil && selection >= 1 && selection <= len(sessions) {
			return sessions[selection-1].ID, nil
		}
		if _, err := fmt.Fprintf(output, "Invalid session selection. Enter a number from 1 to %d, or q to cancel.\n", len(sessions)); err != nil {
			return "", err
		}
		if readErr != nil {
			if readErr == io.EOF {
				return "", fmt.Errorf("session selection cancelled")
			}
			return "", fmt.Errorf("read session selection: %w", readErr)
		}
	}
}

func runSessionsCommand(stdout io.Writer) error {
	paths, err := ResolveConfigPaths()
	if err != nil {
		return err
	}
	sessions, diagnostics, err := NewSessionStore(paths).ListWithDiagnostics()
	if err != nil {
		return err
	}
	if diagnostics.SkippedFiles > 0 {
		if _, err := fmt.Fprintln(stdout, sessionListDiagnosticsWarning(diagnostics)); err != nil {
			return err
		}
	}
	if len(sessions) == 0 {
		_, err = fmt.Fprintln(stdout, "No saved sessions.")
		return err
	}
	for _, session := range sessions {
		summary := sessionListPreview(session)
		if _, err := fmt.Fprintf(stdout, "%s  %s  %s  %s\n", session.ID, session.UpdatedAt.Format(time.RFC3339), sessionWorkspaceLabel(session), summary); err != nil {
			return err
		}
	}
	return nil
}

func sessionListDiagnosticsWarning(diagnostics SessionListDiagnostics) string {
	if diagnostics.SkippedFiles == 1 {
		return "Warning: skipped 1 unreadable or invalid saved session file."
	}
	return fmt.Sprintf("Warning: skipped %d unreadable or invalid saved session files.", diagnostics.SkippedFiles)
}

func sessionWorkspaceLabel(session Session) string {
	workspace := strings.ReplaceAll(sanitizeTerminalText(session.Workspace), "\n", " ")
	if session.WorkspaceUnavailable {
		return workspace + " [unavailable]"
	}
	return workspace
}

func sessionListPreview(session Session) string {
	preview := session.Title
	if preview == "" {
		preview = session.Summary
	}
	if preview == "" {
		for index := len(session.Messages) - 1; index >= 0; index-- {
			if session.Messages[index].Role == "user" {
				preview = session.Messages[index].Content
				break
			}
		}
	}
	preview = strings.ReplaceAll(sanitizeTerminalText(preview), "\n", " ")
	if preview == "" {
		preview = "(untitled session)"
	}
	if runes := []rune(preview); len(runes) > 80 {
		preview = string(runes[:80]) + "..."
	}
	return preview
}

type sessionPickerModel struct {
	sessions []Session
	warning  string
	cursor   int
	offset   int
	width    int
	height   int
	selected string
}

func runSessionPicker(input, output *os.File, workspace string) (string, error) {
	paths, err := ResolveConfigPaths()
	if err != nil {
		return "", err
	}
	sessions, diagnostics, err := NewSessionStore(paths).ListWorkspaceWithDiagnostics(workspace)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		if diagnostics.SkippedFiles > 0 {
			if _, err := fmt.Fprintln(output, sessionListDiagnosticsWarning(diagnostics)); err != nil {
				return "", err
			}
		}
		_, err := fmt.Fprintln(output, "No saved sessions.")
		return "", err
	}

	model := &sessionPickerModel{sessions: sessions}
	if diagnostics.SkippedFiles > 0 {
		model.warning = sessionListDiagnosticsWarning(diagnostics)
	}
	program := tea.NewProgram(model, tea.WithInput(input), tea.WithOutput(output), tea.WithoutSignalHandler())
	final, err := program.Run()
	if err != nil {
		return "", err
	}
	return final.(*sessionPickerModel).selected, nil
}

func (m *sessionPickerModel) Init() tea.Cmd { return nil }

func (m *sessionPickerModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.keepCursorVisible()
	case tea.KeyPressMsg:
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor+1 < len(m.sessions) {
				m.cursor++
			}
		case "pgup":
			m.cursor -= m.visibleRows()
			if m.cursor < 0 {
				m.cursor = 0
			}
		case "pgdown":
			m.cursor += m.visibleRows()
			if m.cursor >= len(m.sessions) {
				m.cursor = len(m.sessions) - 1
			}
		case "enter":
			m.selected = m.sessions[m.cursor].ID
			return m, tea.Quit
		case "esc", "q", "ctrl+c":
			return m, tea.Quit
		}
		m.keepCursorVisible()
	}
	return m, nil
}

func (m *sessionPickerModel) visibleRows() int {
	reservedRows := 6
	if m.warning != "" {
		reservedRows += 2
	}
	return max(1, m.height-reservedRows)
}

func (m *sessionPickerModel) keepCursorVisible() {
	rows := m.visibleRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
}

func (m *sessionPickerModel) View() tea.View {
	var content strings.Builder
	content.WriteString(lipgloss.NewStyle().Bold(true).Render("Select a session to resume"))
	content.WriteString("\n")
	content.WriteString(tuiDimStyle.Render("↑/↓ Move  PgUp/PgDn Page  Enter Select  Esc Cancel"))
	content.WriteString("\n\n")
	if m.warning != "" {
		content.WriteString(tuiWarnStyle.Render(m.warning))
		content.WriteString("\n\n")
	}
	rows := m.visibleRows()
	end := min(len(m.sessions), m.offset+rows)
	for index := m.offset; index < end; index++ {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		session := m.sessions[index]
		preview := sessionListPreview(session)
		if session.WorkspaceUnavailable {
			preview += "  [unavailable]"
		}
		line := fmt.Sprintf("%s%s  %s  %s", prefix, session.ID, session.UpdatedAt.Format("2006-01-02 15:04"), preview)
		if index == m.cursor {
			line = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true).Render(line)
		}
		content.WriteString(line)
		content.WriteString("\n")
	}
	content.WriteString(tuiDimStyle.Render(fmt.Sprintf("%d/%d", m.cursor+1, len(m.sessions))))
	view := tea.NewView(content.String())
	view.AltScreen = true
	return view
}

type chatRuntime struct {
	store      *SessionStore
	session    *Session
	workspace  *Workspace
	agent      *Agent
	newSession bool
	mcp        *mcpConnections
}

func newChatRuntime(
	ctx context.Context,
	paths ConfigPaths,
	settings Settings,
	options ChatOptions,
	newWorkspace func(string, bool) (*Workspace, error),
	getUserMessage func() (string, bool),
	output io.Writer,
) (*chatRuntime, error) {
	store := NewSessionStore(paths)
	var session *Session
	var err error
	if options.Resume != "" {
		session, err = loadSessionForResume(paths, options.Resume)
		if err != nil {
			return nil, err
		}
		if !options.workspaceExplicit {
			options.Workspace = session.Workspace
		}
	}
	if options.Workspace == "" {
		options.Workspace, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve current workspace: %w", err)
		}
	}
	workspace, err := newWorkspace(options.Workspace, options.AutoApprove)
	if err != nil {
		return nil, err
	}
	if err := protectRuntimePaths(workspace, paths); err != nil {
		return nil, err
	}
	workspace.SetContext(ctx)
	if err := workspace.configureWeb(settings); err != nil {
		return nil, err
	}
	if session != nil {
		canonical, err := canonicalWorkspacePath(session.Workspace)
		if err != nil {
			return nil, err
		}
		if canonical != workspace.root {
			return nil, fmt.Errorf("session %s belongs to workspace %s, not %s", session.ID, session.Workspace, workspace.root)
		}
		session.Workspace = canonical
	}
	if session == nil {
		session, err = store.New(workspace.root)
		if err != nil {
			return nil, err
		}
	}
	mode, permissions := options.Mode, options.Permissions
	if mode == "" {
		mode = session.Mode
	}
	if permissions == "" {
		permissions = session.Permissions
	}
	policy, err := newRuntimePolicy(mode, permissions)
	if err != nil {
		return nil, err
	}
	policy.generation = session.PolicyGeneration
	if options.Mode != "" && options.Mode != session.Mode {
		policy.generation++
	}
	workspace.policy = policy
	if options.CommandTimeout != 0 {
		if err := workspace.SetCommandTimeout(options.CommandTimeout); err != nil {
			return nil, err
		}
	}
	if err := workspace.SetCommandExecutables(options.AllowedExecutables); err != nil {
		return nil, err
	}
	session.Mode, session.Permissions, session.PolicyGeneration = policy.snapshot()
	if options.Mode == ModeBuild && len(session.Plan) > 0 {
		raw, _ := json.Marshal(session.Plan)
		session.ApprovedPlanDigest = digest(raw)
	}
	workspace.projectContext = NewProjectContext(workspace)
	if !session.taskSnapshot {
		session.hasSavedRevision = false
	}
	store = newTaskSessionStore(paths)
	backend, err := provider.Connect(provider.Connection{APIKey: settings.APIKey, BaseURL: settings.BaseURL, Protocol: provider.Protocol(settings.ProviderAPI)})
	if err != nil {
		return nil, err
	}
	tools := workspace.ToolDefinitions()
	tools = append(tools, workspace.projectContext.ContextTool())
	tools = append(tools, workspace.ProcessToolDefinitions()...)
	tools = append(tools, NewSessionTools(session, store).ToolDefinitions()...)
	skills, err := discoverSkills(ctx, workspace, paths)
	if err != nil {
		return nil, err
	}
	if len(skills.Skills) > 0 {
		tools = append(tools, skills.definition())
	}
	commands, err := discoverCommands(ctx, workspace, paths)
	if err != nil {
		return nil, err
	}
	hooks, err := loadHooks(paths)
	if err != nil {
		return nil, err
	}
	external := &mcpConnections{}
	if err := checkApprovalConnections(ctx, paths, options, workspace); err != nil {
		return nil, err
	}
	if session.Mode != ModePlan {
		external, err = connectMCP(ctx, paths, workspace, options.MCPServer, len(tools))
		if err != nil {
			return nil, err
		}
	}
	tools = append(tools, external.tools...)
	agent := NewAgent(backend, getUserMessage, tools)
	connected := session.Mode != ModePlan
	agent.connectExternal = func() error {
		if connected {
			return nil
		}
		remote, err := connectMCP(ctx, paths, workspace, options.MCPServer, len(agent.tools))
		if err != nil {
			return err
		}
		*external = *remote
		agent.tools = append(agent.tools, remote.tools...)
		agent.registry = nil
		connected = true
		for _, warning := range remote.warnings {
			agent.emitNotice(warning)
		}
		return nil
	}
	agent.commands = commands
	agent.skills = skills
	agent.hooks = hooks
	if options.Resume != "" {
		agent.sessionStartSource = "resume"
	} else {
		agent.sessionStartSource = "startup"
	}
	agent.policy = policy
	agent.workspace = workspace
	agent.projectContext = workspace.projectContext
	agent.suppressNextReferences = options.RemotePrompt
	if session.Model != "" {
		settings.Model = session.Model
		settings.ContextWindowTokens = session.ModelContextWindow
	}
	agent.model = settings.Model
	agent.maxProviderResponseBytes = settings.MaxProviderResponseBytes
	agent.maxCustomTurnInputBytes = int(settings.MaxCustomTurnInputBytes)
	agent.compactKeepMessages = settings.CompactKeepMessages
	agent.compactThresholdPercent = settings.CompactThresholdPercent
	agent.maxTurnContextBytes = settings.MaxTurnContextBytes
	agent.contextWindowTokens = settings.ContextWindowTokens
	agent.compactionSecrets = []string{settings.APIKey, settings.DeepSeekAPIKey}
	agent.output = output
	agent.session = session
	agent.store = store
	agent.execution = &taskExecution{
		paths:      paths,
		workspace:  workspace,
		session:    session,
		resume:     options.Resume != "",
		config:     task.Config{Model: settings.Model, Provider: providerIdentity(settings.BaseURL), ProviderAPI: string(backend.Protocol()), Workspace: workspace.root},
		hooks:      hooks,
		hookStatus: func(text string) { agent.emit(UIEvent{Kind: UIEventStatus, Text: text}) },
		hookNotify: func(text string) { agent.emitNotice(text) },
	}
	agent.execution.approveDetailHash = options.ApproveDetailHash
	if options.Resume != "" && session.taskSnapshot {
		if err := agent.loadPendingControls(); err != nil {
			return nil, err
		}
	}
	workspace.hooks = hooks
	workspace.hookNotify = func(text string) { agent.emitNotice(text) }
	workspace.approvalRecord = agent.execution.approval
	workspace.approvalPending = agent.execution.pendingApproval
	workspace.approvalGrant = func() bool { return agent.execution.approvalMatched }
	return &chatRuntime{
		store:      store,
		session:    session,
		workspace:  workspace,
		agent:      agent,
		newSession: !session.resumed,
		mcp:        external,
	}, nil
}

func (runtime *chatRuntime) deleteEmptyNewSession() {
	if runtime.newSession && len(runtime.session.Messages) == 0 {
		_ = runtime.store.Delete(runtime.session.ID)
	}
}

func (runtime *chatRuntime) preserveSession() {
	runtime.newSession = false
}

func (runtime *chatRuntime) setHookSurface(surface string) {
	runtime.agent.hookSurface = surface
	runtime.workspace.hookSurface = surface
	if runtime.agent.execution != nil {
		runtime.agent.execution.hookSurface = surface
	}
}

func runChat(ctx context.Context, stdin io.Reader, stdout io.Writer, options ChatOptions) error {
	if options.OutputFormat == "stream-json" {
		if strings.TrimSpace(options.Prompt) == "" {
			return &usageError{fmt.Errorf("stream-json requires --prompt; stdin is never read")}
		}
		return runJSONChat(ctx, stdout, options)
	}
	ctx, cancelUpdateCheck := context.WithCancel(ctx)
	defer cancelUpdateCheck()
	interactiveUpdates := options.Prompt == "" && interactiveTerminal(stdin, stdout)
	paths, err := ResolveConfigPaths()
	if err != nil {
		return err
	}
	settings, err := LoadSettings(paths)
	if err != nil {
		return err
	}
	settings, err = effectiveSettings(settings)
	if err != nil {
		return err
	}
	if settings.APIKey == "" {
		return fmt.Errorf("OPENAI_API_KEY is not configured; run \"meldra config init\" and add it to %s, or set OPENAI_API_KEY", paths.CredentialsFile)
	}
	if shouldUseTUI(stdin, stdout) {
		return runTUIChat(ctx, stdin.(*os.File), stdout.(*os.File), paths, settings, options)
	}

	boundedOutput, closeOutput, err := newSynchronizedWriter(ctx, stdout)
	if err != nil {
		return err
	}
	defer closeOutput()
	stdout = boundedOutput
	input, cleanup, err := newMCPCLIInput(stdin)
	if err != nil {
		return err
	}
	defer cleanup()
	reader := input.Reader
	var readErr error
	initialPrompt := options.Prompt
	getUserMessage := func() (string, bool) {
		if initialPrompt != "" {
			prompt := initialPrompt
			initialPrompt = ""
			return prompt, true
		}
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			readErr = err
			return "", false
		}
		if err == io.EOF && line == "" {
			return "", false
		}
		return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), true
	}
	runtime, err := newChatRuntime(ctx, paths, settings, options, func(root string, autoApprove bool) (*Workspace, error) {
		workspace, err := NewWorkspace(root, reader, stdout, autoApprove)
		if err == nil {
			workspace.mcpInput = input.humanInput(stdout)
		}
		return workspace, err
	}, getUserMessage, stdout)
	if err != nil {
		return err
	}
	runtime.setHookSurface("line")
	controller := newLineController(ctx, input, runtime.agent, stdout)
	defer controller.close()
	runtime.workspace.mcpInput = controller.humanInput
	runtime.workspace.SetApprovalFunc(controller.approve)
	runtime.agent.getUserMessage = func() (string, bool) {
		if initialPrompt != "" {
			prompt := initialPrompt
			initialPrompt = ""
			return prompt, true
		}
		return controller.next(ctx)
	}
	defer runtime.deleteEmptyNewSession()
	defer runtime.mcp.close()
	for _, warning := range runtime.mcp.warnings {
		fmt.Fprintln(stdout, warning)
	}

	fmt.Fprintf(stdout, "Session: %s\nWorkspace: %s\n", runtime.session.ID, sanitizeTerminalText(runtime.workspace.root))
	if interactiveUpdates {
		newReleaseUpdater().startUpdateCheck(ctx, paths, version, UIEventSinkFunc(func(event UIEvent) {
			fmt.Fprintln(stdout, event.Text)
		}))
	}
	if err := runtime.agent.Run(ctx); err != nil {
		return err
	}
	if readErr != nil {
		return readErr
	}
	return errors.Join(controller.inputError(), boundedOutput.Close())
}

func effectiveSettings(settings Settings) (Settings, error) {
	if settings.WebFetchBackend == "" {
		settings.WebFetchBackend = "builtin"
	}
	if settings.Model == "" {
		settings.Model = defaultModel
	}
	if settings.BaseURL == "" {
		settings.BaseURL = defaultBaseURL
	}
	if settings.MaxProviderResponseBytes == 0 {
		settings.MaxProviderResponseBytes = defaultProviderResponseBytes
	}
	if settings.MaxCustomTurnInputBytes == 0 {
		settings.MaxCustomTurnInputBytes = defaultMaxCustomTurnInputBytes
	}
	if settings.CompactKeepMessages == 0 {
		settings.CompactKeepMessages = defaultCompactKeepMessages
	}
	if settings.MaxTurnContextBytes == 0 {
		settings.MaxTurnContextBytes = defaultMaxTurnContextBytes
	}
	settings, err := overlayEnvironment(settings)
	if err != nil {
		return Settings{}, err
	}
	if err := validateProviderBaseURL(settings.BaseURL, settings.AllowInsecureBaseURL); err != nil {
		return Settings{}, err
	}
	protocol, err := provider.ParseProtocol(settings.ProviderAPI)
	if err != nil {
		return Settings{}, err
	}
	settings.ProviderAPI = string(protocol)
	if err := validateCompactionConfig(settings.CompactKeepMessages, settings.CompactThresholdPercent, settings.MaxTurnContextBytes); err != nil {
		return Settings{}, err
	}
	if err := validateContextWindowTokens(settings.ContextWindowTokens); err != nil {
		return Settings{}, err
	}
	return settings, nil
}

func overlayEnvironment(settings Settings) (Settings, error) {
	if value := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")); value != "" {
		settings.DeepSeekAPIKey = value
	}
	if value := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); value != "" {
		settings.APIKey = value
	}
	if value := strings.TrimSpace(os.Getenv("OPENAI_MODEL")); value != "" {
		settings.Model = value
	}
	if value := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); value != "" {
		settings.BaseURL = value
	}
	if value := strings.TrimSpace(os.Getenv(ProviderAPIEnv)); value != "" {
		settings.ProviderAPI = value
	}
	if value := strings.TrimSpace(os.Getenv(ProviderResponseLimitEnv)); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Settings{}, fmt.Errorf("%s must be an integer: %w", ProviderResponseLimitEnv, err)
		}
		if err := validateProviderResponseLimit(limit); err != nil || limit == 0 {
			if err == nil {
				err = fmt.Errorf("must be positive")
			}
			return Settings{}, fmt.Errorf("%s: %w", ProviderResponseLimitEnv, err)
		}
		settings.MaxProviderResponseBytes = limit
	}
	if value := strings.TrimSpace(os.Getenv(CustomTurnInputLimitEnv)); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Settings{}, fmt.Errorf("%s must be an integer: %w", CustomTurnInputLimitEnv, err)
		}
		if err := validateCustomTurnInputLimit(limit); err != nil || limit == 0 {
			if err == nil {
				err = fmt.Errorf("must be positive")
			}
			return Settings{}, fmt.Errorf("%s: %w", CustomTurnInputLimitEnv, err)
		}
		settings.MaxCustomTurnInputBytes = limit
	}
	for _, setting := range []struct {
		environment string
		value       *int
		minimum     int
		maximum     int
	}{
		{CompactKeepMessagesEnv, &settings.CompactKeepMessages, 2, 64},
		{CompactThresholdEnv, &settings.CompactThresholdPercent, 0, 100},
		{TurnContextLimitEnv, &settings.MaxTurnContextBytes, 1, maximumTurnContextBytes},
		{ContextWindowTokensEnv, &settings.ContextWindowTokens, 0, maximumContextWindowTokens},
	} {
		if value := strings.TrimSpace(os.Getenv(setting.environment)); value != "" {
			number, err := strconv.Atoi(value)
			if err != nil {
				return Settings{}, fmt.Errorf("%s must be an integer: %w", setting.environment, err)
			}
			if number < setting.minimum || number > setting.maximum {
				return Settings{}, fmt.Errorf("%s must be between %d and %d", setting.environment, setting.minimum, setting.maximum)
			}
			*setting.value = number
		}
	}
	return settings, nil
}

const usageText = `Usage:
  meldra mcp serve --workspace <path> [--mode plan|build]
                   [--permissions interactive|workspace-edit] [--auto-approve]
  meldra mcp login <server>
  meldra mcp logout <server>
  meldra mcp resources|templates|prompts <server> [cursor]
  meldra mcp read <server> <uri>
  meldra mcp prompt <server> <name> [KEY=VALUE ...] [--run]
  meldra context [--workspace <path>] [--path <file>] [--json]
  meldra [--mode plan|build] [--permissions interactive|workspace-edit]
         [--command-timeout <seconds>] [--allow-executable <absolute-path>]
  meldra [options]               Start a chat in a bounded workspace.
  meldra resume [session-id]     Select a saved session, or resume the specified session.
  meldra sessions                List saved sessions.
  meldra commands [--json]       List custom slash commands; accepts --workspace PATH.
  meldra skills [--json]         List skills; accepts --workspace PATH.
  meldra plugins [list|inspect|enable|disable|allow-mcp|revoke-mcp]
                                 Manage local Agent Plugins (v1.0.0).
  meldra hooks [--json]          Validate and list configured lifecycle hooks.
  meldra tasks [--json]           List recorded tasks.
  meldra observe [summary]        Review requests in this workspace by Meldra version.
  meldra observe show RUN [--json]  Inspect one request. See observe --help for feedback, export and comparison.
  meldra task show ID [--json]    Inspect task runs, tools, processes, and approvals.
  meldra task events ID --json    Read up to 1000 events; use --after SEQUENCE.
  meldra task resume ID           Explicitly continue an interrupted task.
  meldra task resolve ID CALL_ID --outcome succeeded|failed --reason TEXT
                                 Record an inspected unknown outcome; runs no tools.
  meldra task resolve-process ID PROCESS_ID --reason TEXT
                                 Record inspected process effects; runs no tools.
  meldra config init             Create ~/.meldra configuration files.
  meldra config [show]           Show effective configuration without secrets.
  meldra update                  Check for and install the latest stable release.
  meldra version                 Print the installed version.

Interactive commands (while idle):
  /model [model]                 Show or switch model on the current provider.
  /init                          Draft AGENTS.md using normal edit approvals.
  /fork                          Branch conversation; workspace files stay shared.
  /compact [focus]               Summarize older context.

Options:
  --workspace PATH               Restrict all file and command tools to PATH.
  --resume ID                    Resume ID (or "latest") in its saved workspace.
  --prompt TEXT                  Start with a non-interactive prompt; stdin is still read for follow-ups.
  --output-format text|stream-json  Output text (default) or noninteractive JSONL; stream-json requires --prompt.
  task resume ID --approve-detail-hash HASH
                                 Approve exactly one recorded operation; defaults to stream-json.
  --auto-approve                 Skip operation approvals; use only in an isolated container or VM.

Configuration:
  Meldra reads ~/.meldra/config.toml and ~/.meldra/credentials.env by default.
  Set MELDRA_HOME to use another configuration directory. OPENAI_* environment
  variables override file values. Meldra never automatically loads a project's .env.
  Set provider_api in config.toml or MELDRA_PROVIDER_API to responses (default)
  or chat-completions. The base URL is the API root, not the endpoint path.
  A resumed session's /model choice and saved token window override global settings;
  config show reports global configuration, not a saved session's effective model.
`

const configUsageText = `Usage:
  meldra config init
  meldra config [show]
`
