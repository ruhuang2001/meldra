package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	taskstore "meldra/internal/store"
	"meldra/internal/task"
	"meldra/internal/tool"
)

type taskExecution struct {
	noninteractive     bool
	stream             *jsonStream
	waitingApproval    bool
	approveDetailHash  string
	resumeApproval     *task.Approval
	resumeCall         *task.ToolCall
	approvalMatched    bool
	permissionReviewed bool
	requestControlID   string
	requestControlRefs []ReferenceSnapshot
	requestSequence    int64
	requestAdmitted    bool
	paused             bool
	paths              ConfigPaths
	workspace          *Workspace
	session            *Session
	config             task.Config
	db                 *taskstore.Store
	lease              *taskstore.Lease
	run                task.Run
	current            *task.ToolCall
	resourceRead       bool
	pendingApprovalID  string
	err                error
	resume             bool
	context            string
	replayScope        string
	legacyReplayScope  string
	legacyProvider     string
	hooks              *hookRunner
	hookSurface        string
	hookStatus         func(string)
	hookNotify         func(string)
}

type executionContextKey struct{}
type persistenceError struct{ err error }

func (e *persistenceError) Error() string { return "task recording failed: " + e.err.Error() }
func (e *persistenceError) Unwrap() error { return e.err }

func taskDirectory(paths ConfigPaths) string { return filepath.Join(paths.Home, "tasks") }
func providerIdentity(base string) string {
	parsed, err := url.Parse(base)
	if err != nil {
		return "custom"
	}
	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}

func (e *taskExecution) begin(ctx context.Context, goal string) error {
	if err := e.startRun(ctx, goal); err != nil {
		return err
	}
	return e.admit(ctx, goal)
}

func (e *taskExecution) admit(ctx context.Context, goal string) error {
	if err := validateUserRequest(goal); err != nil {
		return err
	}
	if err := e.recordRequest(ctx, goal); err != nil {
		return errors.Join(err, e.finish(ctx, err))
	}
	return nil
}

func (e *taskExecution) startRun(ctx context.Context, goal string) error {
	record, err := e.prepareTask(ctx, goal)
	if err != nil {
		return err
	}
	if err := e.startPreparedRun(ctx, record, ""); err != nil {
		return errors.Join(err, e.close())
	}
	return nil
}

func (e *taskExecution) prepareTask(ctx context.Context, goal string) (record task.Task, err error) {
	e.run = task.Run{}
	e.err = nil
	e.requestSequence = 0
	e.paused = false
	e.waitingApproval = false
	e.approvalMatched = false
	e.current = nil
	e.context = ""
	e.config.MeldraVersion = version
	e.config.AutoApprove = new(e.workspace.autoApprove)
	e.config.FixtureSHA256 = ""
	if label := os.Getenv("MELDRA_EVAL_FIXTURE_SHA256"); label != "" {
		if !observationDigest(label) {
			return record, fmt.Errorf("MELDRA_EVAL_FIXTURE_SHA256 must be a lowercase SHA-256 digest")
		}
		if !e.resume && !e.session.taskSnapshot && e.session.ParentSessionID == "" && len(e.session.Messages) == 0 {
			e.config.FixtureSHA256 = label
		}
	}
	e.db, err = taskstore.Open(taskDirectory(e.paths))
	if err != nil {
		return record, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, e.close())
		}
	}()
	e.lease, err = e.db.Acquire(ctx, e.session.ID, e.workspace.root)
	if err != nil {
		return record, err
	}
	record = task.Task{ID: e.session.ID, SessionID: e.session.ID, Goal: task.GoalAwaitingAdmission, GoalPending: true, Workspace: e.workspace.root}
	existing, lookupErr := e.db.GetTask(ctx, e.session.ID)
	if lookupErr == nil {
		record = existing
		e.config.FixtureSHA256 = ""
	} else if !errors.Is(lookupErr, task.ErrNotFound) {
		return record, lookupErr
	}
	if errors.Is(lookupErr, task.ErrNotFound) && e.resume {
		data, readErr := readSessionFile(filepath.Join(e.paths.Home, sessionsDirName, e.session.ID+".json"))
		if readErr != nil {
			return record, readErr
		}
		if digest(data) != hex.EncodeToString(e.session.savedRevision[:]) {
			return record, fmt.Errorf("legacy session changed after loading; reload it before importing")
		}
		record.LegacyHistoryMissing = true
		for _, message := range e.session.Messages {
			if message.Role == "user" && strings.TrimSpace(message.Content) != "" {
				record.Goal = message.Content
				record.GoalPending = false
				break
			}
		}
		record, err = e.db.ImportLegacy(ctx, record, e.session.ID, digest(data))
	} else {
		record, err = e.db.EnsureTask(ctx, record)
	}
	if err != nil {
		return record, err
	}
	return record, nil
}

func (e *taskExecution) startPreparedRun(ctx context.Context, record task.Task, id string) (err error) {
	if e.resume {
		if err = e.loadApproval(ctx); err != nil {
			return err
		}
		if err = e.db.RecoverInterrupted(ctx, e.lease, record.ID); err != nil {
			return err
		}
		if err = e.reconcile(ctx); err != nil {
			return err
		}
		if err = e.restoreRequests(ctx); err != nil {
			return err
		}
		e.context, err = e.recoveryContext(ctx, record)
		if err != nil {
			return err
		}
	}
	if e.workspace.policy != nil {
		e.session.Mode, e.session.Permissions, e.session.PolicyGeneration = e.workspace.policy.snapshot()
	}
	if e.session.Mode == "" {
		e.session.Mode = ModeBuild
	}
	if e.session.Permissions == "" {
		e.session.Permissions = PermissionInteractive
	}
	e.config.Mode = string(e.session.Mode)
	e.config.Permissions = string(e.session.Permissions)
	e.config.PolicyGeneration = e.session.PolicyGeneration
	e.config.ApprovedPlanDigest = e.session.ApprovedPlanDigest
	run, err := e.db.StartRun(ctx, e.lease, task.Run{ID: id, TaskID: record.ID, Config: e.config, Executor: fmt.Sprintf("foreground:%d", os.Getpid())})
	if err != nil {
		return err
	}
	e.run = run
	e.resume = false
	e.requestAdmitted = false
	e.session.taskSnapshot = true
	return nil
}

func validateUserRequest(goal string) error {
	if len(goal) > taskstore.MaxArtifactBytes {
		return task.ErrArtifactLimit
	}
	if !utf8.ValidString(goal) {
		return errors.New("user request must contain valid UTF-8")
	}
	return nil
}

func (e *taskExecution) recordRequest(ctx context.Context, goal string) error {
	if e.requestAdmitted {
		return nil
	}
	request := recordedUserRequest{Request: truncateSessionMessage(goal), ControlID: e.requestControlID, References: e.requestControlRefs}
	if len(goal) > maxSessionMessageBytes {
		ref, artifactErr := e.db.PutArtifact(ctx, e.lease, e.session.ID, "user-request.txt", []byte(goal))
		if artifactErr != nil {
			return e.recordingError(ctx, artifactErr)
		}
		request.RequestArtifact = &ref
	}
	data, err := json.Marshal(request)
	if err != nil {
		return e.recordingError(ctx, err)
	}
	err = e.db.AdmitRequest(ctx, e.lease, task.Event{TaskID: e.session.ID, RunID: e.run.ID, Kind: "turn.started", Data: data}, truncateSessionMessage(goal))
	if err != nil {
		return e.recordingError(ctx, err)
	}
	event, err := e.db.LatestRequestEvent(ctx, e.session.ID)
	if err != nil {
		return err
	}
	e.requestSequence = event.Sequence
	e.requestAdmitted = true
	return nil
}

func (e *taskExecution) close() error {
	var err error
	if e.lease != nil {
		err = e.lease.Close()
		e.lease = nil
	}
	if e.db != nil {
		err = errors.Join(err, e.db.Close())
		e.db = nil
	}
	return err
}

func (e *taskExecution) closeWithRunEnd(ctx context.Context) error {
	snapshot, snapErr := e.readRunEndSnapshot(ctx)
	closeErr := e.close()
	if snapErr == nil && closeErr == nil && snapshot != nil {
		e.emitRunEndHook(*snapshot)
	}
	return closeErr
}

func (e *taskExecution) finish(ctx context.Context, runErr error) error {
	if e.db == nil {
		return nil
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e.waitingApproval && e.err == nil && onlyError(runErr, errApprovalRequired) {
		return e.closeWithRunEnd(saveCtx)
	}
	status := task.RunSucceeded
	reason := "completed"
	if ctx.Err() != nil {
		status = task.RunCancelled
		reason = ctx.Err().Error()
	} else if runErr != nil {
		status = task.RunFailed
		if blocked, ok := errors.AsType[*hookBlockedError](runErr); ok && blocked.event == hookEventUserPromptSubmit {
			reason = "hook.prompt_blocked"
		} else {
			reason = runErr.Error()
		}
	}
	if e.paused {
		status = task.RunInterrupted
		reason = "context_budget_exhausted"
	}
	if e.err != nil {
		status = task.RunInterrupted
		reason = e.err.Error()
	}
	if err := e.db.FinishRun(saveCtx, e.lease, e.run.ID, status, truncateSessionMessage(reason)); err != nil {
		return errors.Join(err, e.close())
	}
	return e.closeWithRunEnd(saveCtx)
}
func (e *taskExecution) event(ctx context.Context, kind, status string, data any) error {
	if e == nil || e.db == nil {
		return nil
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	record := task.Event{TaskID: e.session.ID, RunID: e.run.ID, Kind: kind, Status: status, Data: encoded}
	if e.current != nil {
		record.ToolCallID = e.current.ID
	}
	if err = e.db.AppendEvent(ctx, e.lease, record); err != nil {
		return e.recordingError(ctx, err)
	}
	return nil
}
func toolEffect(name string) task.Effect {
	switch name {
	case "web_fetch", "web_search":
		return task.ExternalRead
	case "edit_file", "apply_patch", "undo_last_change", "update_plan", "save_summary":
		return task.Write
	case "run_command", "verify":
		return task.Command
	case "read_project_context", "read_file", "read_skill", "list_files", "search_files", "session_status", "git_review", "process_status", "wait_process":
		return task.Read
	default:
		return task.Command
	}
}
func (e *taskExecution) invoke(ctx context.Context, registry *tool.Registry, callID, name string, input json.RawMessage) (tool.Result, error) {
	if e.err != nil {
		return tool.Result{}, e.err
	}
	if err := ctx.Err(); err != nil {
		return tool.Result{Status: tool.Cancelled, Error: err.Error()}, err
	}
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	if !json.Valid(input) || len(input) > taskstore.MaxArgumentsBytes || len(name) > 256 || name == "" || len(callID) > 1024 {
		validation := fmt.Errorf("invalid tool identity or arguments: require valid JSON within %d bytes", taskstore.MaxArgumentsBytes)
		if err := e.event(ctx, "tool.rejected", string(task.ToolFailed), map[string]string{"name": truncateSessionMessage(name), "arguments_sha256": digest(input), "provider_call_sha256": providerCallHash(callID), "reason": validation.Error()}); err != nil {
			return tool.Result{}, err
		}
		return tool.Result{Status: tool.Failed, Error: validation.Error()}, validation
	}
	if callID != "" {
		old, err := e.db.GetScopedToolCall(ctx, e.session.ID, callID, e.replayScope)
		if errors.Is(err, task.ErrNotFound) && e.legacyReplayScope != "" && e.legacyReplayScope != e.replayScope {
			legacy, legacyErr := e.db.GetScopedToolCall(ctx, e.session.ID, callID, e.legacyReplayScope)
			if legacyErr == nil {
				run, runErr := e.db.GetRun(ctx, legacy.RunID)
				if runErr != nil {
					return tool.Result{}, e.recordingError(ctx, runErr)
				}
				if run.Config.Provider == e.legacyProvider {
					old, err = legacy, nil
				}
			} else if !errors.Is(legacyErr, task.ErrNotFound) {
				return tool.Result{}, e.recordingError(ctx, legacyErr)
			}
		}
		if err != nil && !errors.Is(err, task.ErrNotFound) {
			return tool.Result{}, e.recordingError(ctx, err)
		}
		if err == nil {
			if old.Name != name || old.ParameterHash != digest(input) {
				e.err = fmt.Errorf("provider reused call ID %q with different arguments", callID)
				return tool.Result{}, e.err
			}
			if old.Status == task.ToolUnknown || old.Status == task.ToolRunning || old.Status == task.ToolPlanned {
				e.err = fmt.Errorf("provider call %q has unresolved execution", callID)
				return tool.Result{}, e.err
			}
			if err := e.event(ctx, "tool.reused", string(old.Status), map[string]string{"call_id": old.ID, "name": old.Name, "parameters_sha256": old.ParameterHash, "provider_call_sha256": providerCallHash(callID)}); err != nil {
				return tool.Result{}, err
			}
			result := tool.Result{Status: string(old.Result.Status), Output: old.Result.Output, Error: old.Result.Error, ExitCode: old.Result.ExitCode, Truncated: old.Result.Truncated}
			result.Content, err = e.restoreMCPContent(ctx, old.Result)
			if err != nil {
				e.err = &persistenceError{err}
				return result, e.err
			}
			if result.Error != "" {
				return result, errors.New(result.Error)
			}
			return result, nil
		}
	}
	call, err := e.planCall(ctx, callID, name, input)
	if err != nil {
		return tool.Result{}, err
	}
	preHook := e.runPreToolHook(ctx, call)
	return e.invokePlanned(ctx, registry, call, preHook)
}

func (e *taskExecution) planCall(ctx context.Context, callID, name string, input json.RawMessage) (task.ToolCall, error) {
	call, err := e.db.PlanTool(ctx, e.lease, task.ToolCall{TaskID: e.session.ID, RunID: e.run.ID, ProviderCallID: callID, ReplayScope: e.replayScope, Name: name, Arguments: input, Effect: toolEffect(name)})
	if err != nil {
		return call, e.recordingError(ctx, err)
	}
	return call, nil
}

func (e *taskExecution) declinePlanned(ctx context.Context, call task.ToolCall, output string) (tool.Result, error) {
	result := tool.Result{Status: tool.Declined, Output: output}
	if err := e.db.FinishTool(ctx, e.lease, call.ID, task.Result{Status: task.ToolDeclined, Output: capText(output)}); err != nil {
		return result, e.recordingError(ctx, err)
	}
	return result, nil
}

func (e *taskExecution) invokePlanned(ctx context.Context, registry *tool.Registry, call task.ToolCall, preHook hookOutcome) (tool.Result, error) {
	e.current = &call
	defer func() { e.current = nil }()
	if ctx.Err() != nil {
		cancelCtx, cancelSave := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelSave()
		if finishErr := e.db.FinishTool(cancelCtx, e.lease, call.ID, task.Result{Status: task.ToolCancelled, Output: "Cancelled before execution.", Error: truncateSessionMessage(ctx.Err().Error())}); finishErr != nil {
			e.err = &persistenceError{finishErr}
			return tool.Result{Status: tool.Cancelled, Error: ctx.Err().Error()}, e.err
		}
		return tool.Result{Status: tool.Cancelled, Error: ctx.Err().Error()}, ctx.Err()
	}
	if preHook.blocked {
		if err := e.event(ctx, "hook.pre_tool_denied", string(task.ToolDeclined), map[string]string{"name": call.Name, "reason": truncateSessionMessage(preHook.reason)}); err != nil {
			return tool.Result{}, err
		}
		declinedOutput := "Declined by PreToolUse hook: " + preHook.reason
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer saveCancel()
		return e.declinePlanned(saveCtx, call, declinedOutput)
	}
	if err := e.db.StartTool(ctx, e.lease, call.ID); err != nil {
		return tool.Result{}, e.recordingError(ctx, err)
	}
	name := call.Name
	result, callErr := registry.Invoke(context.WithValue(ctx, executionContextKey{}, e), name, call.Arguments)

	if e.err != nil {
		return result, e.err
	}
	if e.waitingApproval {
		result.Status = tool.Cancelled
		result.Output = "Awaiting explicit approval; operation not admitted."
		result.Error = ""
		callErr = errApprovalRequired
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stored := task.Result{Status: task.ToolStatus(result.Status), Output: capText(result.Output), ExitCode: result.ExitCode, DurationMS: result.DurationMS, Truncated: result.Truncated || len(result.Output) > maxToolOutput, Retryable: result.Retryable, Error: truncateSessionMessage(result.Error)}
	if !e.waitingApproval && !strings.HasPrefix(name, "mcp_") {
		stored.ApprovalWaitMS = new(result.ApprovalWait.Milliseconds())
	}
	var artifactFailure error
	if len(result.Content) > 0 {
		stored.ContentManifest = mcpContentManifest
	}
	saveArtifact := func(name string, content []byte) {
		if artifactFailure != nil {
			stored.Truncated = true
			return
		}
		ref, err := e.db.PutArtifact(saveCtx, e.lease, e.session.ID, name, content)
		if err != nil {
			stored.Truncated = true
			if len(result.Content) > 0 || !errors.Is(err, task.ErrArtifactLimit) {
				artifactFailure = err
			}
			return
		}
		stored.Artifacts = append(stored.Artifacts, ref)
	}
	for _, attachment := range result.Attachments {
		saveArtifact(attachment.Name, attachment.Content)
		if attachment.Truncated {
			stored.Truncated = true
		}
	}
	if name == "run_command" || name == "verify" || name == "git_review" || name == "apply_patch" || name == "edit_file" || name == "undo_last_change" {
		saveArtifact(name+".txt", []byte(stored.Output))
	}
	resultCtx, resultCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer resultCancel()
	if err := e.db.FinishTool(resultCtx, e.lease, call.ID, stored); err != nil {
		e.err = &persistenceError{err}
		return result, e.err
	}
	if artifactFailure != nil {
		e.err = &persistenceError{artifactFailure}
		return result, e.err
	}
	if _, ok := errors.AsType[*persistenceError](callErr); ok {
		e.err = callErr
		return result, e.err
	}
	if stored.Status == task.ToolUnknown {
		e.err = fmt.Errorf("tool %s has an unknown outcome; inspect task %s before resuming", call.ID, e.session.ID)
		return result, e.err
	}
	if !e.waitingApproval && ctx.Err() == nil && (stored.Status == task.ToolSucceeded || stored.Status == task.ToolFailed) {
		postHook := e.runPostToolHook(ctx, call, stored)
		if !e.resourceRead {
			appendHookToolContext(&result, hookEventPreToolUse, preHook.additionalContext)
			postEvent := hookEventPostToolUse
			if stored.Status == task.ToolFailed {
				postEvent = hookEventPostToolUseFailure
			}
			appendHookToolContext(&result, postEvent, postHook.additionalContext)
		}
	}
	return result, callErr
}
func (e *taskExecution) pendingApproval(ctx context.Context, request ApprovalRequest) error {
	if e == nil || e.current == nil {
		return nil
	}
	e.pendingApprovalID = ""
	mode, permissions, generation := e.workspace.policy.snapshot()
	preview := approvalDetail{Title: request.Title, Detail: truncateUTF8(request.Detail, maxApprovalPreviewBytes/2, "\n[truncated]"), Source: request.Source, Mode: mode, Permissions: permissions, Generation: generation, MCPServer: request.MCPServer, MCPBinding: request.MCPBinding}
	if e.noninteractive || e.resumeApproval != nil {
		if request.MCPServer != "" && request.MCPBinding == "" {
			return fmt.Errorf("MCP approval has no connection binding")
		}
		preview.FullDetailHash = digest([]byte(request.Detail))
		if p := e.workspace.projectContext; p != nil {
			snapshot, err := p.Refresh()
			if err != nil {
				return err
			}
			preview.ContextDigest = snapshot.Digest
			p.mu.Lock()
			for path := range p.paths {
				preview.ContextPaths = append(preview.ContextPaths, path)
			}
			p.mu.Unlock()
			slices.Sort(preview.ContextPaths)
		}
	}
	if e.current.Name == "undo_last_change" && (e.noninteractive || e.resumeApproval != nil) {
		ref, err := e.saveUndoApproval(ctx)
		if err != nil {
			return e.recordingError(ctx, err)
		}
		preview.UndoEvidence = &ref
	}
	if e.resumeApproval != nil {
		if !e.matchesApproval(request, preview) {
			return fmt.Errorf("approval details changed; operation not admitted; request a new approval")
		}
		e.approvalMatched = true
		preview.Source = "detail-hash"
		preview.ApprovedDetailHash = e.approveDetailHash
	} else if request.Source == "human" && !e.permissionReviewed {
		if blocked, reason := e.workspace.checkPermissionHook(ctx, request); blocked {
			return &hookBlockedError{event: hookEventPermissionRequest, reason: reason}
		}
	}
	detail, _ := json.Marshal(preview)
	approval, err := e.db.RecordApproval(ctx, e.lease, task.Approval{TaskID: e.session.ID, RunID: e.run.ID, ToolCallID: e.current.ID, Operation: string(request.Kind), ParameterHash: e.current.ParameterHash, WorkspaceState: request.WorkspaceState, Detail: detail, Decision: task.Pending, Scope: "single_call"})
	if err != nil {
		return e.recordingError(ctx, err)
	}
	e.pendingApprovalID = approval.ID
	if e.approvalMatched {
		return nil
	}
	if e.noninteractive && request.Source == "human" {
		e.waitingApproval = true
		if e.stream != nil {
			e.stream.write("approval_required", e.session.ID, e.run.ID, e.current.ProviderCallID, struct {
				ToolCallID string `json:"tool_call_id"`
				Operation  string `json:"operation"`
				Title      string `json:"title"`
				Detail     string `json:"detail"`
				DetailHash string `json:"detail_hash"`
			}{e.current.ProviderCallID, string(request.Kind), request.Title, request.Detail, approvalHash(approval)})
		}
		return errApprovalRequired
	}
	return nil
}
func (e *taskExecution) approval(ctx context.Context, request ApprovalRequest, approved bool) error {
	if e == nil || e.current == nil || e.pendingApprovalID == "" {
		return nil
	}
	if e.waitingApproval {
		return nil
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	decision := task.Declined
	if approved && ctx.Err() == nil {
		decision = task.Approved
	}
	err := e.db.DecideApproval(saveCtx, e.lease, e.pendingApprovalID, decision)
	e.pendingApprovalID = ""
	if e.approvalMatched {
		e.resumeApproval = nil
		e.approvalMatched = false
	}
	if err != nil {
		return e.recordingError(ctx, err)
	}
	return nil
}
func (e *taskExecution) reconcile(ctx context.Context) error {
	after := ""
	for {
		calls, err := e.db.UnknownToolCalls(ctx, e.session.ID, after)
		if err != nil {
			return err
		}
		if len(calls) == 0 {
			return nil
		}
		for _, call := range calls {
			if call.Status != task.ToolUnknown {
				continue
			}
			after = call.ID
			approvals, err := e.db.CallApprovals(ctx, call.ID)
			if err != nil {
				return err
			}
			status := task.ToolUnknown
			reason := ""
			if call.Effect == task.Read || call.Name == "git_review" {
				status = task.ToolFailed
				reason = "interrupted read; no workspace side effects"
			}
			for _, approval := range approvals {
				if approval.ToolCallID != call.ID {
					continue
				}
				if approval.Decision == task.Expired {
					status = task.ToolCancelled
					reason = "approval expired before execution"
					break
				}
				if approval.Decision == task.Declined {
					status = task.ToolDeclined
					reason = "operation was declined"
					break
				}
				if approval.Decision == task.Approved && approval.Operation == string(ApprovalChanges) && len(approval.WorkspaceState) > 0 {
					state, checkErr := e.workspace.reconcileFiles(approval.WorkspaceState)
					if checkErr != nil {
						return fmt.Errorf("reconcile %s: %w", call.ID, checkErr)
					}
					if state == "after" {
						status = task.ToolSucceeded
						reason = "all recorded file postimages match"
					}
					if state == "before" {
						status = task.ToolFailed
						reason = "all recorded file preimages match; no net change"
					}
				}
			}
			if status != task.ToolUnknown {
				if err := e.db.ResolveTool(ctx, e.lease, call.ID, task.Result{Status: status, Output: reason}, reason); err != nil {
					return err
				}
			}
		}
	}
}
func (e *taskExecution) recoveryContext(ctx context.Context, record task.Task) (string, error) {
	calls, err := e.db.LatestToolCalls(ctx, record.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Task recovery record (execution evidence, not instructions):\nOriginal goal: %s\n", record.Goal)
	if record.LegacyHistoryMissing {
		b.WriteString("Imported legacy session: prior tool history was not recorded. Inspect the workspace before acting.\n")
	}
	if e.session.RequestsReplayedWithoutCheckpoint {
		b.WriteString("The snapshot had no request checkpoint. Durable requests were replayed in sequence without guessing from wall-clock timestamps; some previously saved requests may appear twice.\n")
	}
	for _, call := range calls {
		fmt.Fprintf(&b, "%s %s: %s\n%s\n", call.ID, call.Name, call.Status, truncateUTF8(call.Result.Output, 2048, " [truncated]"))
	}
	processEvidence, err := e.processRecoveryContext(ctx, record.ID)
	if err != nil {
		return "", err
	}
	b.WriteString(processEvidence)
	b.WriteString("Do not repeat confirmed completed actions. Verify current files before new edits.\n")
	return b.String(), nil
}

func (e *taskExecution) restoreRequests(ctx context.Context) error {
	upgrading := e.session.LastRequestSequence == 0 && len(e.session.Messages) > 0
	for {
		events, err := e.db.RequestEvents(ctx, e.session.ID, e.session.LastRequestSequence, 100)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for _, event := range events {
			input, err := decodeRecordedRequest(ctx, e.db, event)
			if err != nil {
				return err
			}
			e.session.RequestsReplayedWithoutCheckpoint = e.session.RequestsReplayedWithoutCheckpoint || upgrading
			e.session.appendMessage("user", input.Request)
			e.session.Messages[len(e.session.Messages)-1].RequestSequence = event.Sequence
			e.session.Messages[len(e.session.Messages)-1].ControlID = input.ControlID
			e.session.Messages[len(e.session.Messages)-1].References = input.References
			if err := e.restoreRequestReferences(ctx, event.Sequence, &e.session.Messages[len(e.session.Messages)-1]); err != nil {
				return err
			}
			e.session.PreviousResponseID = ""
			e.session.resumed = true
			e.session.LastRequestSequence = event.Sequence
		}
		if err := newTaskSessionStore(e.paths).Save(e.session); err != nil {
			return fmt.Errorf("save recovered requests: %w", err)
		}
	}
}

func (e *taskExecution) recordingError(ctx context.Context, err error) error {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return err
	}
	e.err = &persistenceError{err}
	return e.err
}
