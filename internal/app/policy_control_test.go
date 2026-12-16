package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"meldra/internal/provider"
	"meldra/internal/tool"
)

func TestPolicyPlanRejectsBareAgentWritesAndAllowsMetadata(t *testing.T) {
	calls := 0
	definitions := []ToolDefinition{
		{Name: "edit_file", Function: func(context.Context, json.RawMessage) (string, error) {
			t.Fatal("Plan invoked write handler")
			return "", nil
		}},
		{Name: "update_plan", Function: func(context.Context, json.RawMessage) (string, error) { calls++; return "saved metadata", nil }},
		{Name: "external_readonly_hint", Function: func(context.Context, json.RawMessage) (string, error) {
			t.Fatal("Plan trusted unclassified external effect")
			return "", nil
		}},
	}
	a := NewAgent(nil, nil, definitions)
	a.output = io.Discard
	if err := a.SetMode(ModePlan); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"edit_file", "external_readonly_hint"} {
		if _, err := a.executeTool(t.Context(), name, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("Plan allowed %s", name)
		}
	}
	if _, err := a.executeTool(t.Context(), "update_plan", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("metadata calls=%d", calls)
	}
	for _, raw := range []string{`{"preset":"test"}`, `{"preset":"format"}`, `{"preset":"build"}`} {
		if _, err := a.policy.invocation(t.Context(), "verify", json.RawMessage(raw)); err == nil {
			t.Fatalf("Plan allowed executable verification %s", raw)
		}
	}
	if _, err := a.policy.invocation(t.Context(), "verify", json.RawMessage(`{"preset":"diff"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyInvalidatedApprovalCannotWriteOrApproveReplacement(t *testing.T) {
	w := contextWorkspace(t)
	writeContextFixture(t, w, "file.txt", "before")
	if _, err := w.projectContext.Instructions(); err != nil {
		t.Fatal(err)
	}
	w.policy, _ = newRuntimePolicy(ModeBuild, PermissionInteractive)
	w.autoApprove = false
	entered, release := make(chan struct{}), make(chan struct{})
	w.SetApprovalFunc(func(context.Context, ApprovalRequest) bool { close(entered); <-release; return true })
	registry, err := tool.New(w.ToolDefinitions())
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result tool.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := registry.Invoke(t.Context(), "edit_file", json.RawMessage(`{"path":"file.txt","old_str":"before","new_str":"after"}`))
		done <- outcome{result, err}
	}()
	<-entered
	w.policy.invalidate()
	close(release)
	got := <-done
	if !errors.Is(got.err, ErrOperationSuperseded) {
		t.Fatalf("result=%+v err=%v", got.result, got.err)
	}
	data, err := os.ReadFile(filepath.Join(w.root, "file.txt"))
	if err != nil || string(data) != "before" {
		t.Fatalf("stale approval wrote file=%s err=%v", data, err)
	}
	w.SetApprovalFunc(func(context.Context, ApprovalRequest) bool { return false })
	result, err := registry.Invoke(t.Context(), "edit_file", json.RawMessage(`{"path":"file.txt","old_str":"before","new_str":"replacement"}`))
	if err != nil || result.Status != tool.Declined {
		t.Fatalf("replacement result=%+v err=%v", result, err)
	}
}

func TestPolicyStopBeforeAdmissionPreventsMutation(t *testing.T) {
	w := contextWorkspace(t)
	writeContextFixture(t, w, "file.txt", "before")
	if _, err := w.projectContext.Instructions(); err != nil {
		t.Fatal(err)
	}
	w.policy, _ = newRuntimePolicy(ModeBuild, PermissionInteractive)
	ctx, err := w.policy.invocation(t.Context(), "edit_file", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	changes, err := w.prepare([]changeInput{{Path: "file.txt", OldStr: "before", NewStr: "after"}})
	if err != nil {
		t.Fatal(err)
	}
	w.SetContext(ctx)
	w.policy.invalidate()
	if err := w.writeChanges(changes, false); !errors.Is(err, ErrOperationSuperseded) {
		t.Fatalf("admission err=%v", err)
	}
	data, err := os.ReadFile(filepath.Join(w.root, "file.txt"))
	if err != nil || string(data) != "before" {
		t.Fatalf("stopped mutation=%s err=%v", data, err)
	}
}

func TestSelectedQueueCrashBeforeSnapshotRestoresIdentityAndReferences(t *testing.T) {
	a, paths := recordedAgent(t, nil, nil)
	w := a.execution.workspace
	w.projectContext = NewProjectContext(w)
	a.projectContext = w.projectContext
	writeContextFixture(t, w, "source.txt", "accepted snapshot")
	if err := a.execution.begin(t.Context(), "first request"); err != nil {
		t.Fatal(err)
	}
	_, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	if err := a.beginControl(t.Context(), cancel); err != nil {
		t.Fatal(err)
	}
	if err := a.SubmitControl("queue", "review @source.txt"); err != nil {
		t.Fatal(err)
	}
	selected, err := a.pendingControl()
	if err != nil || selected == nil {
		t.Fatalf("selected=%v err=%v", selected, err)
	}
	a.endControl()
	if err := a.execution.finish(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := a.execution.startRun(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.execution.recordRequest(t.Context(), selected.Text, selected.ID, selected.References); err != nil {
		t.Fatal(err)
	}
	if err := a.execution.close(); err != nil {
		t.Fatal(err)
	}
	a.execution.resume = true
	if err := a.execution.begin(t.Context(), "explicit resume"); err != nil {
		t.Fatal(err)
	}
	if err := a.execution.finish(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	var matched int
	for _, message := range a.session.Messages {
		if message.ControlID == selected.ID {
			matched++
			if len(message.References) != 1 || message.References[0].Digest != digest([]byte("accepted snapshot")) {
				t.Fatalf("restored refs=%+v", message.References)
			}
		}
	}
	if matched != 1 {
		t.Fatalf("selected identity restored %d times", matched)
	}
	loaded, err := newTaskSessionStore(paths).Load(a.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	recovered := NewAgent(inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		t.Fatal("recovery inspection executed model")
		return provider.Result{}, nil
	}), nil, nil)
	recovered.session = loaded
	recovered.execution = &taskExecution{paths: paths, session: loaded, workspace: w}
	if err := recovered.loadPendingControls(); err != nil {
		t.Fatal(err)
	}
	if len(recovered.control.recovered) != 0 {
		t.Fatalf("already restored queue replayed: %+v", recovered.control.recovered)
	}
}

func TestStopAtControlQueueCapacity(t *testing.T) {
	for _, count := range []int{31, 32} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			a, _ := recordedAgent(t, nil, nil)
			a.backend = inferenceFunc(func(ctx context.Context, _ provider.Request, _ provider.Options, _ provider.Observer) (provider.Result, error) {
				for i := range count {
					if err := a.SubmitControl("queue", fmt.Sprintf("follow-up %d", i)); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 {
					if err := a.SubmitControl("stop", ""); err != nil || ctx.Err() == nil {
						t.Fatalf("stop: error=%v inference=%v", err, ctx.Err())
					}
				}
				return provider.Result{}, ctx.Err()
			})
			if err := a.RunTurn(t.Context(), "start"); !errors.Is(err, errTurnStopped) {
				t.Fatalf("turn did not stop: %v", err)
			}
			stop, err := a.pendingControl()
			if err != nil || stop == nil || stop.Kind != "stop" || len(a.control.pending) != count {
				t.Fatalf("next=%v remaining=%d err=%v", stop, len(a.control.pending), err)
			}
		})
	}
}

func resumeControlAgent(t *testing.T, prior *Agent, messages ...string) *Agent {
	t.Helper()
	a := NewAgent(nil, userMessages(messages...), nil)
	a.output = io.Discard
	a.execution = recoveryExecution(t, prior.execution.paths, prior.session.Workspace, prior.session.ID)
	a.session = a.execution.session
	a.store = newTaskSessionStore(a.execution.paths)
	if err := a.loadPendingControls(); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRecoveredControlsCountTowardsAdmission(t *testing.T) {
	a, paths := recordedAgent(t, nil, nil)
	a.backend = inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		for i := range 31 {
			if err := a.SubmitControl("queue", fmt.Sprintf("follow-up %d", i)); err != nil {
				t.Fatal(err)
			}
		}
		return provider.Result{Response: finishResponse()}, nil
	})
	if err := a.RunTurn(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	last := resumeControlAgent(t, a)
	last.hooks = mustLoadHooks(t, paths, `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"true"}]}]}}`)
	last.backend = inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		check, err := last.prepareControl("queue", "last slot")
		if err != nil || check == nil {
			t.Fatalf("could not reserve last slot: %v", err)
		}
		if err := last.SubmitControl("mode", "plan"); err == nil || !strings.Contains(err.Error(), "control queue is full") {
			t.Fatalf("mode ignored pending prompt check: %v", err)
		}
		if err := check(); err != nil {
			t.Fatal(err)
		}
		return provider.Result{Response: finishResponse()}, nil
	})
	if err := last.RunTurn(t.Context(), "resume with a free slot"); err != nil {
		t.Fatal(err)
	}
	for _, hooks := range []bool{false, true} {
		resumed := resumeControlAgent(t, a, "ordinary resume")
		if hooks {
			resumed.hooks = last.hooks
		}
		requests := 0
		resumed.backend = inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
			requests++
			if requests != 1 {
				t.Fatal("ordinary resume ran queued work")
			}
			for _, kind := range []string{"queue", "steer", "mode"} {
				if err := resumed.SubmitControl(kind, "plan"); err == nil || !strings.Contains(err.Error(), "control queue is full") {
					t.Fatalf("hooks=%t accepted %s beyond 32 recovered controls: %v", hooks, kind, err)
				}
			}
			return provider.Result{Response: finishResponse()}, nil
		})
		if err := resumed.Run(t.Context()); err != nil || requests != 1 {
			t.Fatalf("ordinary resume: requests=%d error=%v", requests, err)
		}
	}
	if got := len(resumeControlAgent(t, a).control.recovered); got != 32 {
		t.Fatalf("after restart recovered %d requests, want 32", got)
	}
}

func TestContinueQueueDrainsLegacyOverflowInExplicitBatches(t *testing.T) {
	a, _ := recordedAgent(t, nil, nil)
	var queued []string
	a.backend = inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		for i := range 34 {
			text := fmt.Sprintf("follow-up %d", i)
			queued = append(queued, text)
			if err := a.control.record("control.received", ControlRequest{ID: fmt.Sprint(i), Kind: "queue", Text: text}); err != nil {
				t.Fatal(err)
			}
		}
		return provider.Result{Response: finishResponse()}, nil
	})
	if err := a.RunTurn(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	resumed := resumeControlAgent(t, a, "ordinary", "/continue-queue", "between batches", "/continue-queue")
	var got []string
	resumed.backend = inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		messages := resumed.session.Messages
		got = append(got, messages[len(messages)-1].Content)
		return provider.Result{Response: finishResponse()}, nil
	})
	if err := resumed.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := slices.Concat([]string{"ordinary"}, queued[:32], []string{"between batches"}, queued[32:])
	if !slices.Equal(got, want) {
		t.Fatalf("executed %q, want %q", got, want)
	}
	if resumeControlAgent(t, a).continueRecovered() {
		t.Fatal("applied controls replayed on next restart")
	}
}

func TestQueuedSlashTextIsNotReinterpretedAsModeCommand(t *testing.T) {
	var a *Agent
	calls := 0
	a, _ = recordedAgent(t, inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		calls++
		if calls == 1 {
			if err := a.SubmitControl("queue", "/plan"); err != nil {
				t.Fatal(err)
			}
		}
		return provider.Result{Response: finishResponse()}, nil
	}), nil)
	provided := false
	a.getUserMessage = func() (string, bool) {
		if provided {
			return "", false
		}
		provided = true
		return "initial", true
	}
	if err := a.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	mode, _, _ := a.policy.snapshot()
	if calls != 2 || mode != ModeBuild {
		t.Fatalf("queued text changed runtime mode: calls=%d mode=%s", calls, mode)
	}
	last := a.session.Messages[len(a.session.Messages)-2]
	if last.Content != "/plan" || last.ControlID == "" {
		t.Fatalf("queued text was not preserved: %+v", last)
	}
}

func TestModeControlsPrecedeQueuedWork(t *testing.T) {
	a := NewAgent(nil, nil, nil)
	a.output = io.Discard
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	if err := a.beginControl(ctx, cancel); err != nil {
		t.Fatal(err)
	}
	defer a.endControl()
	if err := a.SubmitControl("queue", "modify files"); err != nil {
		t.Fatal(err)
	}
	if err := a.SubmitControl("mode", "plan"); err != nil {
		t.Fatal(err)
	}
	first, err := a.pendingControl()
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || first.Kind != "mode" {
		t.Fatalf("queued work ran before mode control: %+v", first)
	}
	if err := a.applyMode(ModePlan); err != nil {
		t.Fatal(err)
	}
	second, err := a.pendingControl()
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || !strings.Contains(second.Text, "modify") {
		t.Fatalf("lost queued work: %+v", second)
	}
}

type signalPromptWriter struct {
	once   sync.Once
	prompt chan struct{}
}

func (w *signalPromptWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.prompt) })
	return len(p), nil
}

func TestLineControlStopsApprovalAndPreservesLiteralMCPForm(t *testing.T) {
	for _, form := range []bool{false, true} {
		t.Run(fmt.Sprint(form), func(t *testing.T) {
			a := NewAgent(nil, nil, nil)
			a.output = io.Discard
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			if err := a.beginControl(ctx, cancel); err != nil {
				t.Fatal(err)
			}
			defer a.endControl()
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			output := &signalPromptWriter{prompt: make(chan struct{})}
			controller := newLineController(t.Context(), &mcpCLIInput{Reader: bufio.NewReader(reader)}, a, output)
			defer controller.close()
			result := make(chan string, 1)
			go func() {
				if form {
					text, _ := controller.humanInput(ctx, "form")
					result <- text
				} else {
					if controller.approve(ctx, ApprovalRequest{Title: "approval"}) {
						result <- "approved"
					} else {
						result <- "declined"
					}
				}
			}()
			<-output.prompt
			if _, err := io.WriteString(writer, "/stop\n"); err != nil {
				t.Fatal(err)
			}
			got := <-result
			if form {
				if got != "/stop" || ctx.Err() != nil {
					t.Fatalf("form answer became control: got=%s err=%v", got, ctx.Err())
				}
			} else {
				if got != "declined" || !errors.Is(context.Cause(ctx), errTurnStopped) {
					t.Fatalf("stop did not cancel approval: got=%s cause=%v", got, context.Cause(ctx))
				}
			}
		})
	}
}
