package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"slices"
	"strings"
	"time"

	taskstore "meldra/internal/store"
	"meldra/internal/task"
)

type requestSummary struct {
	RunID              string         `json:"run_id"`
	TaskID             string         `json:"task_id"`
	RequestStep        int64          `json:"request_step"`
	Version            string         `json:"meldra_version"`
	Status             task.RunStatus `json:"run_status"`
	Outcome            string         `json:"outcome"`
	OutcomeStep        int64          `json:"outcome_step,omitzero"`
	OutcomeCase        string         `json:"outcome_case,omitempty"`
	ElapsedMS          *int64         `json:"elapsed_ms"`
	UsableMS           *int64         `json:"time_to_accepted_step_ms"`
	ModelMS            *int64         `json:"model_ms"`
	ToolMS             *int64         `json:"tool_excluding_approval_ms"`
	ApprovalMS         *int64         `json:"approval_wait_ms"`
	Proposed           *int           `json:"proposed_calls"`
	Dispatched         int            `json:"tool_dispatches"`
	ReviewedDispatches int            `json:"reviewed_dispatches"`
	InputTokens        int64          `json:"input_tokens,omitzero"`
	OutputTokens       int64          `json:"output_tokens,omitzero"`
	LargestOutputBytes int            `json:"largest_tool_output_bytes,omitzero"`
	LargestOutputTool  string         `json:"largest_tool_output_tool,omitempty"`
	ToolSuccessRates   toolRates      `json:"tool_success_rates,omitempty"`
	RepeatFailures     [][2]int64     `json:"repeated_failure_candidates,omitempty"`
	Avoidable          []int64        `json:"avoidable_steps,omitempty"`
	Corrections        []int64        `json:"correction_steps,omitempty"`
	Steers             []int64        `json:"applied_steer_steps,omitempty"`
}

type toolRates map[string]toolOutcomes

type toolOutcomes struct {
	Succeeded int      `json:"succeeded"`
	Failed    int      `json:"failed"`
	Unknown   int      `json:"unknown"`
	Declined  int      `json:"declined"`
	Cancelled int      `json:"cancelled"`
	Rate      *float64 `json:"rate"`
}

func (t toolOutcomes) Samples() int { return t.Succeeded + t.Failed }

func (rates toolRates) add(name string, counts toolOutcomes) {
	t := rates[name]
	t.Succeeded += counts.Succeeded
	t.Failed += counts.Failed
	t.Unknown += counts.Unknown
	t.Declined += counts.Declined
	t.Cancelled += counts.Cancelled
	if n := t.Samples(); n > 0 {
		t.Rate = new(float64(t.Succeeded) / float64(n))
	}
	rates[name] = t
}

func (rates toolRates) redacted() toolRates {
	out := toolRates{}
	for name, counts := range rates {
		out.add(exportToolName(name), counts)
	}
	return out
}

type observationStep struct {
	Sequence         int64             `json:"step"`
	Kind             string            `json:"kind"`
	Time             time.Time         `json:"time"`
	CallID           string            `json:"call_id,omitempty"`
	Name             string            `json:"name,omitempty"`
	Status           string            `json:"status,omitempty"`
	Detail           string            `json:"detail,omitempty"`
	ParameterHash    string            `json:"parameters_sha256,omitempty"`
	ProviderCallHash string            `json:"provider_call_sha256,omitempty"`
	HandlerMS        *int64            `json:"handler_ms,omitempty"`
	ApprovalMS       *int64            `json:"approval_wait_ms,omitempty"`
	ExitCode         *int              `json:"exit_code,omitempty"`
	Artifacts        []string          `json:"artifact_ids,omitempty"`
	Model            *modelMeasurement `json:"model,omitempty"`
	Feedback         *task.Feedback    `json:"feedback,omitempty"`
}

type requestReport struct {
	SchemaVersion int `json:"schema_version"`
	requestSummary
	Request              string             `json:"request,omitempty"`
	Config               *task.Config       `json:"config,omitempty"`
	Steps                []observationStep  `json:"steps"`
	Approvals            []observedApproval `json:"approvals,omitempty"`
	Processes            []observedProcess  `json:"processes,omitempty"`
	initialContext       string
	hookContexts         []string
	rawLargestOutputTool string
	inputs               []string
}

type observedApproval struct {
	ID       string        `json:"id"`
	CallID   string        `json:"call_id"`
	Decision task.Decision `json:"decision"`
	Source   string        `json:"source,omitempty"`
}

type observedProcess struct {
	ID       string            `json:"id"`
	CallID   string            `json:"call_id"`
	State    task.ProcessState `json:"state"`
	Effects  string            `json:"effects"`
	ExitCode *int              `json:"exit_code"`
}

func splitRunHistory(h taskstore.History) map[string]*taskstore.History {
	byRun := make(map[string]*taskstore.History, len(h.Runs))
	for _, r := range h.Runs {
		byRun[r.ID] = &taskstore.History{Runs: []task.Run{r}}
	}
	for _, e := range h.Events {
		if v := byRun[e.RunID]; v != nil {
			v.Events = append(v.Events, e)
		}
	}
	for _, c := range h.Calls {
		if v := byRun[c.RunID]; v != nil {
			v.Calls = append(v.Calls, c)
		}
	}
	for _, a := range h.Approvals {
		if v := byRun[a.RunID]; v != nil {
			v.Approvals = append(v.Approvals, a)
		}
	}
	for _, p := range h.Processes {
		if v := byRun[p.RunID]; v != nil {
			v.Processes = append(v.Processes, p)
		}
	}
	return byRun
}

func elapsedMS(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	return new(end.Sub(start).Milliseconds())
}

func inspectRequest(ctx context.Context, db *taskstore.Store, h *taskstore.History, details bool) (requestReport, error) {
	run := h.Runs[0]
	r := requestReport{SchemaVersion: 1, requestSummary: requestSummary{RunID: run.ID, TaskID: run.TaskID,
		Version: cmp.Or(run.Config.MeldraVersion, "unknown"), Status: run.Status, Outcome: "unverified"}}
	if details {
		r.Config = &run.Config
	}
	calls := make(map[string]task.ToolCall, len(h.Calls))
	for _, c := range h.Calls {
		calls[c.ID] = c
	}
	for _, a := range h.Approvals {
		var d struct{ Source string }
		if len(a.Detail) > 0 {
			if err := json.Unmarshal(a.Detail, &d); err != nil {
				return r, err
			}
		}
		if !details && !slices.Contains([]string{"human", "detail-hash", "auto-approve", "workspace-edit-policy"}, d.Source) {
			d.Source = ""
		}
		r.Approvals = append(r.Approvals, observedApproval{a.ID, a.ToolCallID, a.Decision, d.Source})
	}
	for _, p := range h.Processes {
		r.Processes = append(r.Processes, observedProcess{p.ID, p.ToolCallID, p.State, p.Effects, p.ExitCode})
	}
	lastFailure := map[[2]string]int64{}
	seen := map[int64]task.Event{}
	labels := map[int64]string{}
	dispatched := map[string]bool{}
	endStatus := map[string]task.ToolStatus{}
	var modelMS, toolMS, approvalMS int64
	var modelStarts, modelEnds, measuredModels, proposed, proposalBatches, measuredTools int
	var start time.Time
	for _, e := range h.Events {
		s := observationStep{Sequence: e.Sequence, Kind: e.Kind, Time: e.Time, CallID: e.ToolCallID, Status: e.Status}
		c := calls[e.ToolCallID]
		s.Name = c.Name
		switch e.Kind {
		case "turn.started":
			if r.RequestStep != 0 {
				return r, fmt.Errorf("ambiguous request boundary for run %s", run.ID)
			}
			r.RequestStep, start = e.Sequence, e.Time
			if details {
				input, err := decodeRecordedRequest(ctx, db, e)
				if err != nil {
					return r, err
				}
				r.Request = input.Request
				if len(input.References) > 0 {
					refs, err := json.Marshal(input.References)
					if err != nil {
						return r, err
					}
					r.inputs = append(r.inputs, "references:"+digest(refs))
				}
			}
		case "context.snapshot":
			var d struct {
				Digest      string
				HookContext string `json:"hook_context_sha256"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return r, err
			}
			if len(r.hookContexts) == 0 {
				r.initialContext = d.Digest
			}
			if n := len(r.hookContexts); n == 0 || r.hookContexts[n-1] != d.HookContext {
				r.hookContexts = append(r.hookContexts, d.HookContext)
			}
		case "request.references":
			var d struct {
				References json.RawMessage `json:"references"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return r, err
			}
			r.inputs = append(r.inputs, "references:"+digest(d.References))
		case "model.requested":
			modelStarts++
		case "model.completed", "model.failed":
			var m modelMeasurement
			if err := json.Unmarshal(e.Data, &m); err != nil {
				return r, err
			}
			modelEnds++
			if m.DurationMS != nil {
				measuredModels++
				modelMS += *m.DurationMS
			}
			if m.Proposed != nil {
				proposalBatches++
				proposed += *m.Proposed
			}
			r.InputTokens += m.InputTokens
			r.OutputTokens += m.OutputTokens
			if !details {
				m.ResponseID, m.ProposalText = "", ""
				if m.Purpose != "compaction" && m.Purpose != "turn" {
					m.Purpose = ""
				}
				for i := range m.Proposals {
					m.Proposals[i].Name = exportToolName(m.Proposals[i].Name)
				}
			}
			s.Model = &m
		case "tool.planned":
			s.ParameterHash = c.ParameterHash
			s.ProviderCallHash = providerCallHash(c.ProviderCallID)
			if details {
				s.Detail = truncateUTF8(string(c.Arguments), 1024, "…")
			}
		case "tool.started":
			if c.ID == "" {
				return r, fmt.Errorf("missing tool call for step %d", e.Sequence)
			}
			dispatched[e.ToolCallID] = false
		case "tool.finished", "tool.reconciled", "tool.interrupted":
			if c.ID == "" {
				return r, fmt.Errorf("missing tool call for step %d", e.Sequence)
			}
			if string(c.Status) == e.Status {
				endStatus[c.ID] = c.Status
				s.ExitCode = c.Result.ExitCode
				if len(c.Result.Output) > r.LargestOutputBytes {
					r.LargestOutputBytes, r.LargestOutputTool = len(c.Result.Output), c.Name
				}
				for _, ref := range c.Result.Artifacts {
					s.Artifacts = append(s.Artifacts, ref.ID)
				}
				if details {
					s.Detail = truncateUTF8(cmp.Or(c.Result.Error, c.Result.Output, e.Reason), 1024, "…")
				}
			}
			key := [2]string{c.Name, c.ParameterHash}
			if e.Kind == "tool.finished" && e.Status == string(task.ToolFailed) {
				if prev := lastFailure[key]; prev != 0 {
					r.RepeatFailures = append(r.RepeatFailures, [2]int64{prev, e.Sequence})
				}
				lastFailure[key] = e.Sequence
			} else {
				delete(lastFailure, key)
			}
			if e.Kind == "tool.finished" && e.Status == string(c.Status) && c.Result.ApprovalWaitMS != nil {
				wait := *c.Result.ApprovalWaitMS
				if wait < 0 || wait > c.Result.DurationMS {
					return r, fmt.Errorf("invalid tool timing at step %d", e.Sequence)
				}
				s.HandlerMS, s.ApprovalMS = &c.Result.DurationMS, c.Result.ApprovalWaitMS
				measuredTools++
				approvalMS += wait
				toolMS += c.Result.DurationMS - wait
			}
		case "tool.rejected", "tool.policy_denied", "tool.reused":
			var d struct {
				Name, Reason     string
				CallID           string `json:"call_id"`
				ProviderCallHash string `json:"provider_call_sha256"`
				Parameters       string `json:"parameters_sha256"`
				Arguments        string `json:"arguments_sha256"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return r, err
			}
			s.Name, s.ParameterHash, s.CallID = d.Name, cmp.Or(d.Parameters, d.Arguments), d.CallID
			s.ProviderCallHash = d.ProviderCallHash
			if details {
				s.Detail = d.Reason
			}
		case "assistant.completed", "control.received", "control.applied", "control.cancelled":
			var d struct {
				Text, Kind string
				References json.RawMessage
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return r, err
			}
			if e.Kind == "control.applied" && d.Kind == "steer" {
				r.Steers = append(r.Steers, e.Sequence)
			}
			if e.Kind == "control.applied" && d.Kind != "queue" {
				r.inputs = append(r.inputs, d.Kind+":"+digest([]byte(d.Text))+":"+digest(d.References))
			}
			s.Status = d.Kind
			if details && d.Kind != "queue" {
				s.Detail = truncateUTF8(d.Text, 2048, "…")
			}
		case "request.feedback":
			var f task.Feedback
			if err := json.Unmarshal(e.Data, &f); err != nil {
				return r, err
			}
			target, ok := seen[f.Step]
			if err := f.Validate(); err != nil || !ok {
				return r, fmt.Errorf("invalid feedback at step %d", e.Sequence)
			}
			if f.IsOutcome() {
				r.Outcome, r.OutcomeStep, r.OutcomeCase, r.UsableMS = f.Label, f.Step, f.CaseID, nil
				if (f.Label == "first-pass" || f.Label == "rework") && (target.Kind == "assistant.completed" || target.Kind == "tool.finished" || target.Kind == "process.updated") {
					r.UsableMS = elapsedMS(start, target.Time)
				}
			} else {
				labels[f.Step] = f.Label
			}
			if !details {
				f.Evidence = ""
			}
			s.Feedback = &f
		default:
			if details {
				s.Detail = e.Reason
			}
		}
		if e.Kind != "request.feedback" {
			seen[e.Sequence] = e
		}
		if !details {
			s.Name = exportToolName(s.Name)
			s.Kind, s.Status = exportEventField(s.Kind), exportEventField(s.Status)
		}
		r.Steps = append(r.Steps, s)
	}
	for seq, label := range labels {
		if id := seen[seq].ToolCallID; label == "useful" || label == "avoidable" {
			if _, ok := dispatched[id]; ok {
				dispatched[id] = true
			}
		}
		if label == "avoidable" {
			r.Avoidable = append(r.Avoidable, seq)
		}
		if label == "correction" {
			r.Corrections = append(r.Corrections, seq)
		}
	}
	r.Dispatched = len(dispatched)
	r.ToolSuccessRates = toolRates{}
	for id, reviewed := range dispatched {
		var counts toolOutcomes
		switch endStatus[id] {
		case task.ToolSucceeded:
			counts.Succeeded = 1
		case task.ToolFailed:
			counts.Failed = 1
		case task.ToolDeclined:
			counts.Declined = 1
		case task.ToolCancelled:
			counts.Cancelled = 1
		default:
			counts.Unknown = 1
		}
		r.ToolSuccessRates.add(calls[id].Name, counts)
		if reviewed {
			r.ReviewedDispatches++
		}
	}
	slices.Sort(r.Avoidable)
	slices.Sort(r.Corrections)
	if run.Status.Terminal() && run.Status != task.RunInterrupted {
		r.ElapsedMS = elapsedMS(start, run.EndedAt)
	}
	if modelStarts > 0 && modelStarts == modelEnds && measuredModels == modelEnds {
		r.ModelMS = &modelMS
	}
	if modelStarts > 0 && modelStarts == modelEnds && proposalBatches == modelEnds {
		r.Proposed = &proposed
	}
	if measuredTools == r.Dispatched {
		r.ToolMS, r.ApprovalMS = &toolMS, &approvalMS
	}
	if !details {
		r.rawLargestOutputTool = r.LargestOutputTool
		r.LargestOutputTool = exportToolName(r.LargestOutputTool)
	}
	return r, nil
}

func exportToolName(name string) string {
	switch name {
	case "", "read_file", "list_files", "search_files", "read_project_context", "read_skill", "edit_file", "apply_patch", "undo_last_change", "update_plan", "save_summary", "session_status", "run_command", "verify", "git_review", "git_commit", "start_process", "wait_process", "stop_process", "process_status", "web_fetch", "web_search":
		return name
	}
	if strings.HasPrefix(name, "mcp_") {
		return "mcp_tool"
	}
	return "other_tool"
}

func exportEventField(s string) string {
	switch s {
	case "", "turn.started", "run.started", "run.finished", "context.snapshot", "context.compacted", "command.started", "request.references", "model.requested", "model.completed", "model.failed", "tool.planned", "tool.started", "tool.finished", "tool.reconciled", "tool.interrupted", "tool.reused", "tool.policy_denied", "tool.rejected", "approval.recorded", "approval.decided", "approval.expired", "process.planned", "process.updated", "process.interrupted", "process.resolved", "assistant.completed", "control.received", "control.applied", "control.cancelled", "request.feedback":
		return s
	case "starting", "planned", "running", "waiting_approval", "declined", "pending", "expired", "approved", "succeeded", "failed", "cancelled", "interrupted", "unknown", "exited", "stopped", "timed_out", "steer", "queue", "mode", "stop":
		return s
	}
	return "other"
}

const reportTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
    <title>Meldra · Request review</title>
    <style>
        body { max-width: 76rem; margin: auto; padding: 2rem clamp(1rem,4vw,3rem); font: 1rem/1.5 system-ui,sans-serif; color: #172f43; background: #f7fafc; }
        header { border-top: .32rem solid #28688a; } header small, code, table { font-family: ui-monospace,monospace; }
        header small { display: block; margin-top: 1rem; color: #28688a; } h1 { margin: .2rem 0; } h2 { margin-bottom: 0; overflow-wrap: anywhere; }
        section { margin-top: 2rem; } .scroll { overflow-x: auto; } table { border-collapse: collapse; width: 100%; font-size: .9rem; background: white; }
        caption { text-align: left; font: 600 1rem/2 system-ui; } th,td { text-align: right; padding: .5rem .75rem; border-bottom: 1px solid #cbdbe2; } th:first-child,td:first-child { text-align: left; }
        th { background: #e8f1f5; } details { margin: 1rem 0; } summary { cursor: pointer; color: #185574; } td { font-variant-numeric: tabular-nums; }
    </style>
</head>
<body>
    <header><small>MELDRA / OBSERVE</small><h1>Request review</h1></header>
    <p>Tool success = succeeded / (succeeded + failed). Unknown, declined and cancelled calls are shown separately. Tool success does not verify a request.</p>
    {{if .LocalToolNames}}<p><strong>Local report:</strong> private tool names are visible. Do not share without review.</p>{{end}}
    {{if .MissingHistory}}<p>Missing request history in {{len .MissingHistory}} task(s).</p>{{end}}
    {{if .TaskLimitReached}}<p>Review limited to the latest 1000 workspace tasks.</p>{{end}}
    {{range $version, $g := .Versions}}
        <section><h2>Version: {{$version}}</h2>
        <p>Requests: {{len $g.Requests}} | Verified: {{$g.Verified}} (First-pass: {{(index $g.Outcomes "first-pass")}}, Rework: {{(index $g.Outcomes "rework")}}, Failed: {{(index $g.Outcomes "failed")}}) | Unverified: {{(index $g.Outcomes "unverified")}} | Tokens: {{$g.InputTokens}} in / {{$g.OutputTokens}} out | Largest tool output: {{$g.LargestOutputByte}} bytes ({{or $g.LargestOutputTool "none"}})</p>
        <div class="scroll"><table><caption>Tool outcomes by version</caption>
            <tr><th>Tool</th><th>Success rate</th><th>Samples</th><th>Succeeded</th><th>Failed</th><th>Unknown</th><th>Declined</th><th>Cancelled</th></tr>
            {{range $name, $t := $g.ToolSuccessRates}}<tr><td>{{$name}}</td><td>{{percent $t.Rate}}</td><td>{{$t.Samples}}</td><td>{{$t.Succeeded}}</td><td>{{$t.Failed}}</td><td>{{$t.Unknown}}</td><td>{{$t.Declined}}</td><td>{{$t.Cancelled}}</td></tr>
            {{else}}<tr><td colspan="8">No tools dispatched.</td></tr>{{end}}
        </table></div>
        <details><summary>Requests ({{len $g.Requests}})</summary><div class="scroll"><table>
            <tr>
                <th>RunID</th>
                <th>Outcome</th>
                <th>Time to Accepted (ms)</th>
                <th>Dispatches</th>
                <th>Tokens in / out</th>
                <th>Largest tool output</th>
                <th>Tool Success Rates</th>
            </tr>
            {{range $r := $g.Requests}}
            <tr>
                <td>{{$r.RunID}}</td>
                <td>{{$r.Outcome}}</td>
                <td>{{if $r.UsableMS}}{{$r.UsableMS}}{{else}}unknown{{end}}</td>
                <td>{{$r.Dispatched}}</td>
                <td>{{$r.InputTokens}} / {{$r.OutputTokens}}</td>
                <td>{{$r.LargestOutputBytes}} bytes ({{or $r.LargestOutputTool "none"}})</td>
                <td>
                    <ul>
                    {{range $tool, $t := $r.ToolSuccessRates}}
                        <li>{{$tool}}: {{percent $t.Rate}} ({{$t.Succeeded}} / {{$t.Samples}})</li>
                    {{else}}<li>No dispatch</li>{{end}}
                    </ul>
                </td>
            </tr>
            {{end}}
        </table></div></details></section>
    {{else}}<p>No matching recorded requests. Check the workspace and fixture filter.</p>{{end}}
</body>
</html>
`

func percentText(rate *float64) string {
	if rate == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.1f%%", *rate*100)
}

func renderHTMLSummary(data workspaceReview, out io.Writer) error {
	funcMap := template.FuncMap{
		"percent": percentText,
	}
	tmpl, err := template.New("report").Funcs(funcMap).Parse(reportTemplate)
	if err != nil {
		return err
	}
	return tmpl.Execute(out, data)
}
