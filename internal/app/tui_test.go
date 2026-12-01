package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"meldra/internal/provider"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/openai/openai-go/v3/responses"
)

type observingTUIModel struct {
	model     *tuiModel
	events    chan UIEvent
	approvals chan tuiApprovalMsg
}

func (m *observingTUIModel) Init() tea.Cmd {
	return m.model.Init()
}

func (m *observingTUIModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	_, command := m.model.Update(message)
	if event, ok := message.(tuiEventMsg); ok {
		select {
		case m.events <- event.event:
		default:
		}
	}
	if approval, ok := message.(tuiApprovalMsg); ok && m.approvals != nil {
		select {
		case m.approvals <- approval:
		default:
		}
	}
	return m, command
}

func (m *observingTUIModel) View() tea.View {
	return m.model.View()
}

func TestTUIModelAccumulatesAndCompletesAssistantDeltas(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{
		workspace: "/tmp/project",
		model:     "gpt-test",
	})
	model.width = 80
	model.height = 24
	model.resize()

	model.applyEvent(UIEvent{Kind: UIEventUserMessage, Text: "show progress"})
	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: "first "})
	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: "second"})
	if model.status != "Streaming" || !model.busy {
		t.Fatalf("streaming state = status %q, busy %v", model.status, model.busy)
	}

	if model.activeAssistant != 1 {
		t.Fatalf("active assistant index = %d, want 1", model.activeAssistant)
	}
	entry := model.entries[model.activeAssistant]
	if entry.content() != "first second" || !entry.active {
		t.Fatalf("active assistant entry = %#v", entry)
	}

	model.applyEvent(UIEvent{Kind: UIEventAssistantDone})
	if model.activeAssistant != -1 {
		t.Fatalf("active assistant index = %d after completion", model.activeAssistant)
	}
	if model.entries[1].active {
		t.Fatalf("assistant entry remains active: %#v", model.entries[1])
	}
	if timeline := model.renderTimeline(); !strings.Contains(timeline, "first second") {
		t.Fatalf("timeline does not include streamed reply: %q", timeline)
	}
}

func TestTUIModelCachesCompletedEntriesAndBoundsHistory(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.resize()
	for index := 0; index < tuiMaxVisibleEntries+5; index++ {
		model.addEntry(tuiEntry{kind: tuiEntryNotice, text: fmt.Sprintf("entry %d", index)})
	}
	if len(model.entries) != tuiMaxVisibleEntries || model.hiddenEntries != 5 {
		t.Fatalf("visible entries = %d, hidden = %d", len(model.entries), model.hiddenEntries)
	}
	view := model.renderViewportTimeline()
	if !strings.Contains(view, "5 older UI entries hidden") || strings.Contains(view, "entry 0") || !strings.Contains(view, "entry 204") {
		t.Fatalf("bounded timeline = %q", view)
	}
	if model.entries[0].cached == "" || model.entries[0].cachedWidth != model.viewport.Width() {
		t.Fatalf("completed entry was not cached: %#v", model.entries[0])
	}
}

func TestTUIModelReusesCompletedPrefixDuringAssistantDeltas(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 44
	model.height = 24
	model.entries = []tuiEntry{
		{kind: tuiEntryUser, text: "a completed question that wraps across lines"},
		{kind: tuiEntryNotice, text: "completed notice"},
	}
	model.resize()
	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: "first"})
	builds := model.completedPrefixBuilds
	first := model.renderViewportTimeline()

	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: " second"})
	got := model.renderViewportTimeline()
	if model.completedPrefixBuilds != builds {
		t.Fatalf("completed prefix builds = %d, want unchanged %d", model.completedPrefixBuilds, builds)
	}
	if !strings.Contains(first, "first") || !strings.Contains(got, "first second") {
		t.Fatalf("streamed timelines = %q then %q", first, got)
	}
	if want := renderViewportTimelineWithoutPrefixCache(model); got != want {
		t.Fatalf("cached timeline differs from full render\ngot:  %q\nwant: %q", got, want)
	}

	model.width = 30
	model.resize()
	if model.completedPrefixBuilds != builds+1 {
		t.Fatalf("prefix was not rebuilt after resize: builds = %d, want %d", model.completedPrefixBuilds, builds+1)
	}
	model.applyEvent(UIEvent{Kind: UIEventNotice, Text: "history changed"})
	if model.completedPrefixBuilds != builds+2 {
		t.Fatalf("prefix was not rebuilt after history mutation: builds = %d, want %d", model.completedPrefixBuilds, builds+2)
	}
	if got, want := model.renderViewportTimeline(), renderViewportTimelineWithoutPrefixCache(model); got != want {
		t.Fatalf("mutated cached timeline differs from full render\ngot:  %q\nwant: %q", got, want)
	}
}

func renderViewportTimelineWithoutPrefixCache(model *tuiModel) string {
	width := model.viewport.Width()
	var output strings.Builder
	if model.hiddenEntries > 0 {
		output.WriteString(ansi.Hardwrap(tuiDimStyle.Render(fmt.Sprintf("%d older UI entries hidden; saved session is unaffected", model.hiddenEntries)), width, true))
	}
	for index := range model.entries {
		if output.Len() > 0 {
			output.WriteString("\n\n")
		}
		output.WriteString(model.renderEntry(&model.entries[index], width))
	}
	if pending := model.renderPending(); pending != "" {
		if output.Len() > 0 {
			output.WriteString("\n\n")
		}
		output.WriteString(ansi.Hardwrap(pending, width, true))
	}
	return output.String()
}

func TestTUIModelFooterShowsTurnUsage(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 120
	model.height = 24
	model.resize()
	model.applyEvent(UIEvent{Kind: UIEventMetrics, Metrics: &UIMetrics{
		ContextBytes:       2048,
		InputTokens:        12345,
		OutputTokens:       1100,
		ContextTokens:      68000,
		ContextLimitTokens: 200000,
	}})
	view := model.View().Content
	if model.metrics.InputTokens != 12345 || model.metrics.ContextTokens != 68000 {
		t.Fatalf("metrics were not retained: %+v", model.metrics)
	}
	if !strings.Contains(view, "12.3k in / 1.1k out · ctx 34%") {
		t.Fatalf("footer does not show turn usage: %s", view)
	}
	for _, unwanted := range []string{"Enter send", "Alt+Enter", "PgUp/PgDn"} {
		if strings.Contains(view, unwanted) {
			t.Errorf("TUI view unexpectedly contains %q: %s", unwanted, view)
		}
	}
}

func TestTUIModelFooterOmitsUsageBeforeFirstResponse(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 120
	model.height = 24
	model.resize()
	if strings.Contains(model.View().Content, " in / ") {
		t.Fatal("footer shows usage before any response reported tokens")
	}
}

func TestTUIAgentStopClosesActiveEntries(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.entries = []tuiEntry{
		{kind: tuiEntryAssistant, text: "partial", active: true},
		{kind: tuiEntryTool, name: "run_command", active: true},
	}
	model.activeAssistant = 0
	model.activeTool = 1

	model.Update(tuiAgentStoppedMsg{err: errors.New("stream disconnected")})

	if model.entries[0].active || model.entries[1].active {
		t.Fatalf("active entries were not closed: %#v", model.entries)
	}
	if model.activeAssistant != -1 || model.activeTool != -1 {
		t.Fatalf("active indexes = assistant %d tool %d", model.activeAssistant, model.activeTool)
	}
	if model.status != "Stopped after an error" {
		t.Fatalf("status = %q", model.status)
	}
}

func TestNewTUIWorkspaceProvidesAClosedFallbackReader(t *testing.T) {
	workspace, err := newTUIWorkspace(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.input == nil {
		t.Fatal("TUI workspace did not receive a fallback reader")
	}
	if workspace.confirmPrompt("Apply changes? [y/N] ") {
		t.Fatal("empty TUI fallback reader approved a change")
	}
}

func TestTUIKeepsNonEmptyInputVerbatim(t *testing.T) {
	controller := newTUIController(nil)
	model := newTUIModel(controller, tuiInitialState{})
	model.input.SetValue("  preserve this  ")

	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))

	select {
	case message := <-controller.messages:
		if message != "  preserve this  " {
			t.Fatalf("sent message = %q", message)
		}
	default:
		t.Fatal("non-empty input was not sent")
	}
}

func TestTUIModelRestoresSessionMessages(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{
		messages: []SessionMessage{
			{Role: "user", Content: "inspect the project"},
			{Role: "assistant", Content: "I will inspect it."},
		},
	})

	if len(model.entries) != 2 {
		t.Fatalf("restored entries = %d, want 2", len(model.entries))
	}
	if model.entries[0].kind != tuiEntryUser || model.entries[1].kind != tuiEntryAssistant {
		t.Fatalf("restored entry kinds = %#v", model.entries)
	}
	if timeline := model.renderTimeline(); !strings.Contains(timeline, "inspect the project") || !strings.Contains(timeline, "I will inspect it.") {
		t.Fatalf("restored timeline = %q", timeline)
	}
}

func TestTUIUserMessageSourceDeliversInitialPromptBeforeInteractiveInput(t *testing.T) {
	interactiveMessages := []string{"follow-up"}
	getInteractiveMessage := func() (string, bool) {
		if len(interactiveMessages) == 0 {
			return "", false
		}
		message := interactiveMessages[0]
		interactiveMessages = interactiveMessages[1:]
		return message, true
	}
	getMessage := tuiUserMessageSource("fix the bug", getInteractiveMessage)

	message, ok := getMessage()
	if !ok || message != "fix the bug" {
		t.Fatalf("initial message = %q, %v", message, ok)
	}
	message, ok = getMessage()
	if !ok || message != "follow-up" {
		t.Fatalf("interactive message = %q, %v", message, ok)
	}
}

func TestTUIIgnoresStaleReadyAfterSubmit(t *testing.T) {
	controller := newTUIController(nil)
	model := newTUIModel(controller, tuiInitialState{})
	model.input.SetValue("request")

	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	if !model.busy || !model.submissionPending || model.status != "Sending" {
		t.Fatalf("submitted state = busy %v, pending %v, status %q", model.busy, model.submissionPending, model.status)
	}

	model.applyEvent(UIEvent{Kind: UIEventStatus, Text: "Ready"})
	if !model.busy || !model.submissionPending || model.status != "Sending" {
		t.Fatalf("stale Ready reopened composer: busy %v, pending %v, status %q", model.busy, model.submissionPending, model.status)
	}

	model.applyEvent(UIEvent{Kind: UIEventStatus, Text: "Thinking"})
	if !model.busy || model.submissionPending || model.status != "Thinking" {
		t.Fatalf("Thinking state = busy %v, pending %v, status %q", model.busy, model.submissionPending, model.status)
	}

	model.applyEvent(UIEvent{Kind: UIEventAssistantDone})
	model.applyEvent(UIEvent{Kind: UIEventStatus, Text: "Ready"})
	if model.busy || model.submissionPending || model.status != "Ready" {
		t.Fatalf("post-response Ready state = busy %v, pending %v, status %q", model.busy, model.submissionPending, model.status)
	}
}

func TestTUIToolCompletionReturnsToThinking(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.resize()

	model.applyEvent(UIEvent{Kind: UIEventToolStarted, Name: "list_files"})
	if model.status != "Running list_files" || !model.busy {
		t.Fatalf("tool start state = status %q, busy %v", model.status, model.busy)
	}

	model.applyEvent(UIEvent{Kind: UIEventToolFinished, Name: "list_files", Detail: "[\"main.go\"]"})
	if model.status != "Thinking" || !model.busy {
		t.Fatalf("tool finish state = status %q, busy %v", model.status, model.busy)
	}
	if model.activeTool != -1 || model.entries[0].active {
		t.Fatalf("tool entry remained active: %#v", model.entries)
	}
	if !strings.Contains(model.renderTimeline(), "done") {
		t.Fatalf("completed tool was not rendered as done: %q", model.renderTimeline())
	}
}

func TestTUIExplorationKeepsFailuresVisible(t *testing.T) {
	m := newTUIModel(newTUIController(nil), tuiInitialState{})
	m.width, m.height = 76, 16
	m.resize()
	for _, name := range []string{"read_file", "list_files", "search_files"} {
		m.applyEvent(UIEvent{Kind: UIEventToolStarted, Name: name})
		m.applyEvent(UIEvent{Kind: UIEventToolFinished, Name: name, Status: "succeeded", Detail: "No output"})
	}
	m.applyEvent(UIEvent{Kind: UIEventToolStarted, Name: "read_file"})
	if got := ansi.Strip(m.renderViewportTimeline()); got != "Exploring ×4" {
		t.Fatal(got)
	}
	m.applyEvent(UIEvent{Kind: UIEventToolFinished, Name: "read_file", Status: "failed", Detail: "failed: file not found"})
	m.applyEvent(UIEvent{Kind: UIEventToolStarted, Name: "search_files"})
	got := ansi.Strip(m.renderViewportTimeline())
	if got != "Explored ×3\n\nread_file · failed  file not found\n\nExploring ×1" {
		t.Fatal(got)
	}
	t.Log("\n" + ansi.Strip(m.View().Content))
}

func TestTUIPendingApprovalRequiresExplicitY(t *testing.T) {
	controller := newTUIController(nil)
	model := newTUIModel(controller, tuiInitialState{})
	answer := make(chan bool, 1)
	model.pending = &tuiApprovalMsg{answer: answer}

	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	select {
	case approved := <-answer:
		if approved {
			t.Fatal("Enter approved a pending request")
		}
	default:
		t.Fatal("Enter did not resolve the pending request")
	}

	answer = make(chan bool, 1)
	model.pending = &tuiApprovalMsg{answer: answer}
	model.handleKey(tea.KeyPressMsg(tea.Key{Text: "y"}))
	select {
	case approved := <-answer:
		if !approved {
			t.Fatal("y did not approve a pending request")
		}
	default:
		t.Fatal("y did not resolve the pending request")
	}
}

func TestTUIPendingApprovalInstructionsAndFooterMatch(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 120
	model.height = 24
	model.pending = &tuiApprovalMsg{request: ApprovalRequest{Title: "Review changes"}}
	model.resize()

	content := model.View().Content
	for _, text := range []string{"[y] approve", "[n] reject", "[enter/esc] reject", "Approval: y approve · n/Enter reject"} {
		if !strings.Contains(content, text) {
			t.Fatalf("pending approval view is missing %q: %q", text, content)
		}
	}
	if strings.Contains(content, "Enter send") {
		t.Fatalf("pending approval footer still advertises send: %q", content)
	}
}

func TestTUIPendingApprovalAllowsViewportScrolling(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 10
	model.resize()
	answer := make(chan bool, 1)
	model.Update(tuiApprovalMsg{request: ApprovalRequest{
		Title:  "Review file changes",
		Detail: strings.Repeat("changed line\n", 30),
	}, answer: answer})
	if model.viewport.YOffset() == 0 {
		t.Fatal("long approval was not positioned at the bottom")
	}
	before := model.viewport.YOffset()
	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyPgUp}))
	if model.viewport.YOffset() >= before {
		t.Fatalf("page-up did not scroll approval: before %d, after %d", before, model.viewport.YOffset())
	}
	model.resolveApproval(false)
}

func TestTUITimelineFollowsOutputUntilTheUserScrollsBack(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.entries = []tuiEntry{{kind: tuiEntryUser, text: "earlier request"}, {kind: tuiEntryAssistant, text: strings.Repeat("earlier answer line\n", 30)}}
	model.resize()
	model.applyEvent(UIEvent{Kind: UIEventUserMessage, Text: "first request"})
	model.addEntry(tuiEntry{kind: tuiEntryTool, name: "read_file", status: "succeeded", detail: strings.Repeat("line of tool output\n", 40)})
	if model.viewport.YOffset() == 0 {
		t.Fatal("a new turn did not follow the timeline to its latest entry")
	}
	if content := ansi.Strip(model.View().Content); !strings.Contains(content, "line of tool output") {
		t.Fatal("the newest entry is not visible")
	}
	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyPgUp}))
	scrolled := model.viewport.YOffset()
	if scrolled >= model.viewport.TotalLineCount()-1 {
		t.Fatalf("page-up did not scroll back: offset %d", scrolled)
	}
	beforeFocus := scrolled
	model.input.Focus()
	model.handleKey(tea.KeyPressMsg(tea.Key{Code: tea.KeyPgUp}))
	scrolled = model.viewport.YOffset()
	if scrolled >= beforeFocus {
		t.Fatalf("page-up must scroll history while the input is focused: %d, want below %d", scrolled, beforeFocus)
	}
	model.input.Blur()
	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: strings.Repeat("streamed answer line\n", 20)})
	model.applyEvent(UIEvent{Kind: UIEventAssistantDone})
	if got := model.viewport.YOffset(); got != scrolled {
		t.Fatalf("reviewing earlier output was interrupted: offset %d, want %d", got, scrolled)
	}
	model.applyEvent(UIEvent{Kind: UIEventUserMessage, Text: "next request"})
	if !model.viewport.AtBottom() {
		t.Fatal("a new request did not bring the latest output back into view")
	}
	model.applyEvent(UIEvent{Kind: UIEventAssistantDelta, Text: strings.Repeat("long streamed answer line\n", 60)})
	model.applyEvent(UIEvent{Kind: UIEventAssistantDone})
	if !model.viewport.AtBottom() || !strings.Contains(ansi.Strip(model.View().Content), "long streamed answer line") || model.viewport.YOffset() == 0 {
		t.Fatal("streamed output stopped following the end of the timeline")
	}
}

func TestTUIAutoApprovedOperationStaysVisible(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.resize()
	model.Update(tuiApprovalPreviewMsg{request: ApprovalRequest{
		Title:  "Review file changes",
		Detail: "--- a/main.go\n+++ b/main.go\n+safe change\n",
	}})
	if timeline := model.renderTimeline(); !strings.Contains(timeline, "Auto-approved: Review file changes") || !strings.Contains(timeline, "+safe change") {
		t.Fatalf("auto-approved operation was not visible: %q", timeline)
	}
}

func TestTUIViewRequestsTerminalWheelEvents(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.resize()

	if got := model.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("mouse mode = %v, want %v", got, tea.MouseModeCellMotion)
	}
}

func TestTUIInputStylesKeepTerminalBackground(t *testing.T) {
	for _, darkBackground := range []bool{false, true} {
		styles := tuiInputStyles(&darkBackground)
		if background := styles.Focused.CursorLine.GetBackground(); !isNoColor(background) {
			t.Fatalf("dark background %v gave the focused input an opaque background: %v", darkBackground, background)
		}
		if foreground := styles.Focused.Text.GetForeground(); isNoColor(foreground) {
			t.Fatalf("dark background %v did not set a readable input text color", darkBackground)
		}
	}

	fallback := tuiInputStyles(nil)
	if background := fallback.Focused.CursorLine.GetBackground(); !isNoColor(background) {
		t.Fatalf("fallback input style has an opaque background: %v", background)
	}
	if foreground := fallback.Focused.Text.GetForeground(); !isNoColor(foreground) {
		t.Fatalf("fallback input text color = %v, want terminal default", foreground)
	}
}

func TestTUIViewPublishesRealCursorForIMEPositioning(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{
		workspace: "/tmp/project",
		model:     "gpt-test",
	})
	model.width = 100
	model.height = 24
	model.input.Focus()
	model.input.SetValue("你好")
	model.resize()

	view := model.View()
	if view.Cursor == nil {
		t.Fatal("TUI did not publish a real cursor for the focused composer")
	}
	if view.Cursor.Position.X <= 0 || view.Cursor.Position.Y < tuiHeaderHeight {
		t.Fatalf("cursor position = %+v, want an input-box position", view.Cursor.Position)
	}
}

func isNoColor(value any) bool {
	_, ok := value.(lipgloss.NoColor)
	return ok
}

func TestTUIViewHeaderIncludesCurrentVersion(t *testing.T) {
	originalVersion := version
	version = "v1.2.3"
	t.Cleanup(func() { version = originalVersion })

	model := newTUIModel(newTUIController(nil), tuiInitialState{
		workspace: "/tmp/project",
		model:     "gpt-test",
	})
	model.width = 80
	model.height = 24
	model.resize()

	if content := sanitizeTerminalText(model.View().Content); !strings.Contains(content, "MELDRA  v1.2.3  project  gpt-test") {
		t.Fatalf("header does not include the current version: %q", content)
	}
}

func TestTerminalIsDumb(t *testing.T) {
	t.Setenv("TERM", "dumb")
	if !terminalIsDumb() {
		t.Fatal("TERM=dumb did not disable the TUI")
	}

	t.Setenv("TERM", "xterm-256color")
	if terminalIsDumb() {
		t.Fatal("non-dumb terminal disabled the TUI")
	}
}

func TestShouldUseTUIRejectsCharacterDevicesThatAreNotTerminals(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()

	if shouldUseTUI(input, output) {
		t.Fatal("non-terminal character devices enabled the TUI")
	}
}

func TestTUIRoutesMouseWheelToTimelineWhileIdle(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 10
	model.entries = []tuiEntry{{kind: tuiEntryAssistant, text: strings.Repeat("history\n", 30)}}
	model.resize()
	model.viewport.GotoBottom()
	before := model.viewport.YOffset()
	if before == 0 {
		t.Fatal("timeline did not overflow")
	}
	model.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if model.viewport.YOffset() >= before {
		t.Fatalf("mouse wheel did not scroll timeline: before %d, after %d", before, model.viewport.YOffset())
	}
}

func TestTUIViewportPreWrapsLongStreamedLines(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 28
	model.height = 12
	model.entries = []tuiEntry{{
		kind:   tuiEntryAssistant,
		text:   strings.Repeat("unbroken-streamed-text-", 20),
		active: true,
	}}
	model.activeAssistant = 0
	model.resize()

	if model.viewport.SoftWrap {
		t.Fatal("viewport still performs its own soft wrapping")
	}
	for _, line := range strings.Split(model.viewport.GetContent(), "\n") {
		if width := ansi.StringWidth(line); width > model.viewport.Width() {
			t.Fatalf("viewport line width = %d, want at most %d: %q", width, model.viewport.Width(), line)
		}
	}
}

func TestTUIPasteResizesViewport(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.resize()
	model.input.Focus()
	model.Update(tea.PasteMsg{Content: "one\ntwo\nthree\nfour"})

	want := model.height - tuiHeaderHeight - tuiFooterHeight - tuiLayoutSeparators - model.input.Height() - tuiInputStyle.GetVerticalFrameSize()
	if got := model.viewport.Height(); got != want {
		t.Fatalf("viewport height after paste = %d, want %d", got, want)
	}
}

func TestTUIControllerDropsQueuedMessageAfterStop(t *testing.T) {
	controller := newTUIController(nil)
	controller.messages <- "cancelled request"
	controller.stop()

	if message, ok := controller.nextMessage(); ok || message != "" {
		t.Fatalf("next message = %q, %v after stop", message, ok)
	}
}

func TestTUIControllerRendersFirstDeltaAndBatchesTheRest(t *testing.T) {
	controller := newTUIController(nil)
	controller.queueAssistantDelta("first ")
	controller.queueAssistantDelta("second")
	controller.deltaMu.Lock()
	got := controller.deltas.String()
	timer := controller.deltaTimer
	active := controller.deltaActive
	controller.deltaMu.Unlock()
	if got != "second" || timer == nil || !active {
		t.Fatalf("pending deltas = %q, timer = %v, active = %v", got, timer, active)
	}

	controller.flushAssistantDeltas()
	controller.deltaMu.Lock()
	got = controller.deltas.String()
	timer = controller.deltaTimer
	controller.deltaMu.Unlock()
	if got != "" || timer != nil {
		t.Fatalf("flush left deltas = %q, timer = %v", got, timer)
	}
	controller.Emit(UIEvent{Kind: UIEventAssistantDone})
	controller.deltaMu.Lock()
	active = controller.deltaActive
	controller.deltaMu.Unlock()
	controller.stop()
	if active {
		t.Fatal("assistant delta state was not reset after completion")
	}
}

func TestTUIControllerStartsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller := newTUIController(cancel)
	input, closeInput := io.Pipe()
	defer closeInput.Close()
	var output bytes.Buffer
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- controller.run(ctx, input, &output, tuiInitialState{}, func() {
			close(started)
		})
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("TUI controller did not start")
	}
	cancel()
	_ = closeInput.Close()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("TUI controller returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("TUI controller did not stop")
	}
}

func TestTUIControllerDeliversAgentEventsInOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller := newTUIController(cancel)
	input, closeInput := io.Pipe()
	defer closeInput.Close()
	var output bytes.Buffer
	model := &observingTUIModel{
		model:  newTUIModel(controller, tuiInitialState{}),
		events: make(chan UIEvent, 16),
	}
	program := tea.NewProgram(
		model,
		tea.WithInput(input),
		tea.WithOutput(&output),
		tea.WithContext(ctx),
		tea.WithWindowSize(80, 24),
		tea.WithoutSignalHandler(),
	)
	controller.program = program
	programDone := make(chan error, 1)
	go func() {
		_, err := program.Run()
		programDone <- err
	}()
	defer func() {
		controller.stop()
		select {
		case <-programDone:
		case <-time.After(time.Second):
			t.Error("Bubble Tea program did not stop")
		}
	}()

	select {
	case <-controller.ready:
	case <-time.After(time.Second):
		t.Fatal("Bubble Tea model did not become ready")
	}

	stream := &scriptedResponseStream{events: []responses.ResponseStreamEventUnion{
		{Type: "response.output_text.delta", Delta: "streamed reply"},
		{Type: "response.completed", Response: streamedCompletedResponse(t, "streamed reply")},
	}}
	agent := Agent{
		getUserMessage: controller.nextMessage,

		events: controller, backend: &provider.Client{CreateStream: func(context.Context, responses.ResponseNewParams) provider.Stream {
			return stream
		}},
	}
	agentDone := make(chan error, 1)
	go func() { agentDone <- agent.Run(ctx) }()

	controller.messages <- "reply"
	want := []UIEventKind{
		UIEventMode,
		UIEventStatus,
		UIEventUserMessage,
		UIEventStatus,
		UIEventAssistantDelta,
		UIEventAssistantDone,
		UIEventStatus,
	}
	for index, kind := range want {
		for {
			select {
			case event := <-model.events:
				if event.Kind == UIEventMetrics {
					continue
				}
				if event.Kind != kind {
					t.Fatalf("event %d = %q, want %q", index, event.Kind, kind)
				}
			case <-time.After(time.Second):
				t.Fatalf("event %d (%q) was not delivered", index, kind)
			}
			break
		}
	}

	controller.stop()
	select {
	case err := <-agentDone:
		if err != nil {
			t.Fatalf("agent returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("agent did not stop")
	}
}

func TestTUIControllerApprovalBridgeResolvesUserDecision(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller := newTUIController(cancel)
	input, closeInput := io.Pipe()
	defer closeInput.Close()
	var output bytes.Buffer
	model := &observingTUIModel{
		model:     newTUIModel(controller, tuiInitialState{}),
		events:    make(chan UIEvent, 1),
		approvals: make(chan tuiApprovalMsg, 1),
	}
	program := tea.NewProgram(
		model,
		tea.WithInput(input),
		tea.WithOutput(&output),
		tea.WithContext(ctx),
		tea.WithWindowSize(80, 24),
		tea.WithoutSignalHandler(),
	)
	controller.program = program
	programDone := make(chan error, 1)
	go func() {
		_, err := program.Run()
		programDone <- err
	}()
	defer func() {
		controller.stop()
		select {
		case <-programDone:
		case <-time.After(time.Second):
			t.Error("Bubble Tea program did not stop")
		}
	}()

	select {
	case <-controller.ready:
	case <-time.After(time.Second):
		t.Fatal("Bubble Tea model did not become ready")
	}

	approved := make(chan bool, 1)
	go func() {
		approved <- controller.approve(ctx, ApprovalRequest{Kind: ApprovalChanges, Title: "Review file changes", Detail: "+safe change"})
	}()
	select {
	case request := <-model.approvals:
		if request.request.Kind != ApprovalChanges || request.request.Title != "Review file changes" {
			t.Fatalf("approval request = %#v", request.request)
		}
	case <-time.After(time.Second):
		t.Fatal("approval request was not delivered to the TUI")
	}

	program.Send(tea.KeyPressMsg(tea.Key{Text: "y"}))
	select {
	case got := <-approved:
		if !got {
			t.Fatal("TUI approval bridge rejected an explicit y")
		}
	case <-time.After(time.Second):
		t.Fatal("TUI approval bridge did not resolve")
	}
}

func TestTUIViewportAccountsForMultiLineComposer(t *testing.T) {
	model := newTUIModel(newTUIController(nil), tuiInitialState{})
	model.width = 80
	model.height = 24
	model.input.SetValue("one\ntwo\nthree\nfour")
	model.resize()

	want := model.height - tuiHeaderHeight - tuiFooterHeight - tuiLayoutSeparators - model.input.Height() - tuiInputStyle.GetVerticalFrameSize()
	if got := model.viewport.Height(); got != want {
		t.Fatalf("viewport height = %d, want %d", got, want)
	}
}
