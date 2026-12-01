package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"meldra/internal/provider"
	"meldra/internal/task"
)

func observeOutput(t *testing.T, args ...string) string {
	t.Helper()
	var out strings.Builder
	if err := runCLIContext(t.Context(), append([]string{"observe"}, args...), nil, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func observedRun(t *testing.T, id string) requestReport {
	t.Helper()
	var report requestReport
	if err := json.Unmarshal([]byte(observeOutput(t, "show", id, "--json")), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestObserveRepeatedRequestsAndFeedback(t *testing.T) {
	fixture := strings.Repeat("b", 64)
	t.Setenv("MELDRA_EVAL_FIXTURE_SHA256", fixture)
	var n int
	agent, paths := recordedAgent(t, inferenceFunc(func(_ context.Context, req provider.Request, _ provider.Options, _ provider.Observer) (provider.Result, error) {
		if strings.Contains(fmt.Sprint(req), "PRIVATE_REVIEW_NOTE") {
			t.Fatal("feedback entered the next inference")
		}
		n++
		r := finishResponse()
		if n == 1 || n == 3 {
			r = callResponse("same-call", "read_file", `{"path":"missing.txt"}`)
			r.Text = "check this path first"
		}
		return provider.Result{Response: r}, nil
	}), nil)
	t.Setenv(MeldraHomeEnv, paths.Home)
	if err := agent.RunTurn(t.Context(), "same input"); err != nil {
		t.Fatal(err)
	}
	one := observedRun(t, agent.execution.run.ID)
	if one.Outcome != "unverified" || one.Dispatched != 1 || one.Config.FixtureSHA256 != fixture {
		t.Fatalf("first report: %+v", one.requestSummary)
	}
	var failed, completed string
	for _, s := range one.Steps {
		switch s.Kind {
		case "tool.finished":
			if s.Status == "failed" {
				failed = strconv.FormatInt(s.Sequence, 10)
			}
		case "assistant.completed":
			completed = strconv.FormatInt(s.Sequence, 10)
		}
	}
	observeOutput(t, "feedback", one.RunID, failed, "avoidable", "PRIVATE_REVIEW_NOTE: repeated path")
	observeOutput(t, "feedback", one.RunID, failed, "useful", "Actually this was the first check")
	observeOutput(t, "feedback", one.RunID, completed, "rework", "Accepted after manual corrections")
	if err := agent.RunTurn(t.Context(), "same input"); err != nil {
		t.Fatal(err)
	}
	two := observedRun(t, agent.execution.run.ID)
	if one.TaskID != two.TaskID || one.RunID == two.RunID || one.RequestStep == two.RequestStep || two.Config.FixtureSHA256 != "" || two.Request != "same input" || two.Outcome != "unverified" || two.Dispatched != 0 || two.Proposed == nil || *two.Proposed != 1 {
		t.Fatalf("second request mixed up with first: %+v", two)
	}
	if err := runObserveCommand(t.Context(), []string{"feedback", two.RunID, failed, "useful", "wrong request"}, io.Discard); err == nil {
		t.Fatal("attached feedback to another request's step")
	}
	one = observedRun(t, one.RunID)
	if one.Outcome != "rework" || one.UsableMS == nil || len(one.Avoidable) != 0 || !strings.Contains(observeOutput(t, "show", one.RunID), "check this path first") {
		t.Fatalf("lost review or proposal: %+v", one)
	}
	feedback := func(s observationStep) bool { return s.Feedback != nil }
	if slices.ContainsFunc(two.Steps, feedback) || !slices.ContainsFunc(one.Steps, feedback) || !slices.ContainsFunc(two.Steps, func(s observationStep) bool { return s.Kind == "tool.reused" }) {
		t.Fatal("reuse or reviews attributed to the wrong request")
	}
	for _, test := range []struct {
		workspace          string
		filtered, wantBoth bool
	}{{agent.session.Workspace, false, true}, {agent.session.Workspace, true, false}, {t.TempDir(), false, false}} {
		args := []string{"summary", "--workspace", test.workspace}
		if test.filtered {
			args = append(args, "--fixture", fixture)
		}
		out := observeOutput(t, args...)
		if strings.Contains(out, one.RunID) != (test.workspace == agent.session.Workspace) || strings.Contains(out, two.RunID) != test.wantBoth {
			t.Fatal(out)
		}
	}
}

func TestObserveSummaryReportsTokensAndOversizedToolOutput(t *testing.T) {
	fixture := strings.Repeat("c", 64)
	t.Setenv("MELDRA_EVAL_FIXTURE_SHA256", fixture)
	var n int
	agent, paths := recordedAgent(t, inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		n++
		if n == 1 {
			response := callResponse("big-read", "read_file", `{"path":"big.txt"}`)
			response.InputTokens, response.OutputTokens = 1000, 40
			return provider.Result{Response: response}, nil
		}
		response := finishResponse()
		response.InputTokens, response.OutputTokens = 3000, 30
		return provider.Result{Response: response}, nil
	}), nil)
	t.Setenv(MeldraHomeEnv, paths.Home)
	if err := os.WriteFile(filepath.Join(agent.session.Workspace, "big.txt"), []byte(strings.Repeat("x", 4096)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := agent.RunTurn(t.Context(), "read the big file"); err != nil {
		t.Fatal(err)
	}
	report := observedRun(t, agent.execution.run.ID)
	if report.InputTokens != 4000 || report.OutputTokens != 70 || report.LargestOutputBytes < 4000 || report.LargestOutputTool != "read_file" {
		t.Fatalf("missing token or output measurement: %+v", report.requestSummary)
	}
	summary := observeOutput(t, "summary", "--workspace", agent.session.Workspace)
	if !strings.Contains(summary, "Tokens: 4000 in / 70 out") || !strings.Contains(summary, "from read_file") {
		t.Fatal(summary)
	}
	page := observeOutput(t, "summary", "--workspace", agent.session.Workspace, "--html")
	if !strings.Contains(page, "4000 in / 70 out") || !strings.Contains(page, "bytes (read_file)") {
		t.Fatal(page)
	}
}

func TestObserveMissingMeasurementsAndApprovalTime(t *testing.T) {
	var n int
	agent, paths := recordedAgent(t, inferenceFunc(func(context.Context, provider.Request, provider.Options, provider.Observer) (provider.Result, error) {
		n++
		if n == 1 {
			return provider.Result{Response: callResponse("edit", "edit_file", `{"path":"changed","old_str":"","new_str":"ok"}`)}, nil
		}
		return provider.Result{}, errors.New("fixture provider unavailable")
	}), nil)
	t.Setenv(MeldraHomeEnv, paths.Home)
	w := agent.execution.workspace
	w.autoApprove = false
	w.SetApprovalFunc(func(context.Context, ApprovalRequest) bool { time.Sleep(25 * time.Millisecond); return true })
	if err := agent.RunTurn(t.Context(), "edit with approval"); err == nil {
		t.Fatal("expected provider failure")
	}
	r := observedRun(t, agent.execution.run.ID)
	if r.Status != task.RunFailed || r.Outcome != "unverified" || r.Proposed != nil || r.ModelMS == nil || r.ToolMS == nil || r.ApprovalMS == nil || *r.ApprovalMS < 25 || len(r.Approvals) != 1 || r.Approvals[0].Source != "human" {
		t.Fatalf("approval or failed inference not measured: %+v", r)
	}
	if !slices.ContainsFunc(r.Steps, func(s observationStep) bool {
		return s.Kind == "tool.finished" && s.HandlerMS != nil && *s.HandlerMS == *r.ToolMS+*r.ApprovalMS
	}) {
		t.Fatal("human wait also counted as tool time")
	}
	db := openTaskDB(t, paths)
	lease, err := db.Acquire(t.Context(), r.TaskID, w.root)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	old, err := db.StartRun(t.Context(), lease, task.Run{TaskID: r.TaskID, Config: task.Config{Workspace: w.root}})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []task.Event{{Kind: "turn.started", Data: json.RawMessage(`{"request":"old"}`)}, {Kind: "model.requested"}, {Kind: "model.completed", Data: json.RawMessage(`{"response_id":"old"}`)}} {
		e.TaskID, e.RunID = r.TaskID, old.ID
		if err := db.AppendEvent(t.Context(), lease, e); err != nil {
			t.Fatal(err)
		}
	}
	c, err := db.PlanTool(t.Context(), lease, task.ToolCall{TaskID: r.TaskID, RunID: old.ID, Name: "read_file", Effect: task.Read})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.StartTool(t.Context(), lease, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishTool(t.Context(), lease, c.ID, task.Result{Status: task.ToolSucceeded, DurationMS: 5}); err != nil {
		t.Fatal(err)
	}
	legacy := observedRun(t, old.ID)
	if legacy.Version != "unknown" || legacy.Outcome != "unverified" || legacy.Dispatched != 1 || legacy.ModelMS != nil || legacy.Proposed != nil || legacy.ToolMS != nil || legacy.ApprovalMS != nil || legacy.ElapsedMS != nil || legacy.UsableMS != nil || legacy.Status != task.RunRunning {
		t.Fatalf("invented historical metrics or recovered active run: %+v", legacy)
	}
	const private = "mcp_PRIVATE_<ledger>"
	for _, tc := range []struct {
		name   string
		status task.ToolStatus
	}{{private, task.ToolSucceeded}, {"mcp_PRIVATE_b", task.ToolFailed}, {"mcp_PRIVATE_b", task.ToolFailed}, {private, task.ToolDeclined}, {private, task.ToolCancelled}, {"PRIVATE_pending", task.ToolRunning}, {"PRIVATE_unused", task.ToolPlanned}} {
		call, err := db.PlanTool(t.Context(), lease, task.ToolCall{TaskID: r.TaskID, RunID: old.ID, Name: tc.name, Effect: task.Read})
		if err != nil {
			t.Fatal(err)
		}
		if tc.status == task.ToolPlanned {
			continue
		}
		if err := db.StartTool(t.Context(), lease, call.ID); err != nil {
			t.Fatal(err)
		}
		if tc.status != task.ToolRunning {
			result := task.Result{Status: tc.status}
			if tc.status == task.ToolSucceeded && tc.name == private {
				result.Output = strings.Repeat("p", 4096)
			}
			if err := db.FinishTool(t.Context(), lease, call.ID, result); err != nil {
				t.Fatal(err)
			}
		}
	}
	local := observedRun(t, old.ID)
	if local.Dispatched != 7 || local.ToolSuccessRates[private].Succeeded != 1 || local.ToolSuccessRates["PRIVATE_pending"].Unknown != 1 {
		t.Fatalf("local rates: %+v", local.requestSummary)
	}
	exported, err := os.ReadFile(strings.TrimSpace(observeOutput(t, "export", old.ID)))
	if err != nil {
		t.Fatal(err)
	}
	var report requestReport
	if err := json.Unmarshal(exported, &report); err != nil {
		t.Fatal(err)
	}
	mcp := report.ToolSuccessRates["mcp_tool"]
	other := report.ToolSuccessRates["other_tool"]
	if strings.Contains(string(exported), "PRIVATE") || mcp.Succeeded != 1 || mcp.Failed != 2 || mcp.Declined != 1 || mcp.Cancelled != 1 || mcp.Rate == nil || *mcp.Rate != 1.0/3 || other.Unknown != 1 || other.Rate != nil {
		t.Fatalf("bad redacted export: %s", exported)
	}
	for _, format := range []string{"--json", "--html"} {
		out := observeOutput(t, "summary", "--workspace", w.root, format)
		if strings.Contains(out, "PRIVATE") || !strings.Contains(out, "mcp_tool") || !strings.Contains(out, old.ID) {
			t.Fatal(out)
		}
		if format == "--html" && (!strings.Contains(out, "33.3%") || !strings.Contains(out, "N/A")) {
			t.Fatal(out)
		}
	}
	page := observeOutput(t, "summary", "--workspace", w.root, "--html", "--local-tool-names")
	if !strings.Contains(page, "mcp_PRIVATE_&lt;ledger&gt;") || strings.Contains(page, private) {
		t.Fatal(page)
	}
	localJSON := observeOutput(t, "summary", "--workspace", w.root, "--json", "--local-tool-names")
	if !strings.Contains(localJSON, `"largest_output_tool":"mcp_PRIVATE_`) {
		t.Fatalf("local summaries pooled the largest-output tool name: %s", localJSON)
	}
	if pooled := observeOutput(t, "summary", "--workspace", w.root, "--json"); !strings.Contains(pooled, `"largest_output_tool":"mcp_tool"`) || strings.Contains(pooled, "PRIVATE") {
		t.Fatalf("default summary leaked or lost the pooled largest-output tool: %s", pooled)
	}
}

func TestObserveEmptyHomeAndPrivateOutput(t *testing.T) {
	home := filepath.Join(t.TempDir(), "meldra")
	t.Setenv(MeldraHomeEnv, home)
	if out := observeOutput(t, "summary"); !strings.Contains(out, "No matching") {
		t.Fatal(out)
	}
	if out := observeOutput(t, "summary", "--html"); !strings.Contains(out, "No matching recorded requests") {
		t.Fatal(out)
	}
	if err := runObserveCommand(t.Context(), []string{"summary", "--html", "--json"}, io.Discard); err == nil {
		t.Fatal("accepted conflicting formats")
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created home: %v", err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(home, "observations")); err != nil {
		t.Fatal(err)
	}
	paths, err := ConfigPathsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeObservation(paths, "case", regressionCase{}, io.Discard); err == nil {
		t.Fatal("wrote through linked output directory")
	}
	if entries, err := os.ReadDir(out); err != nil || len(entries) != 0 {
		t.Fatalf("export escaped: %v, %v", entries, err)
	}
}
