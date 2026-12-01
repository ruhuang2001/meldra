package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	taskstore "meldra/internal/store"
	"meldra/internal/task"
)

const observeUsage = `usage: meldra observe [summary [--workspace DIR] [--fixture SHA256] [--json | --html] [--local-tool-names] | show RUN [--json] | feedback RUN STEP LABEL EVIDENCE [--case CASE_ID] | export RUN | case RUN STEP --input TEXT --expect TEXT --fixture SHA256 | compare CASE_ID BASE_RUN CANDIDATE_RUN]`

func observeFlags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func runObserveCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"summary"}
	}
	if args[0] == "--help" || args[0] == "help" {
		_, err := fmt.Fprintln(out, observeUsage)
		return err
	}
	paths, err := ResolveConfigPaths()
	if err != nil {
		return err
	}
	if _, err := verifyConfigHome(paths); err != nil {
		return err
	}
	db, err := taskstore.OpenInspection(ctx, taskDirectory(paths))
	if err == nil {
		defer db.Close()
	} else if args[0] != "summary" || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if args[0] == "summary" {
		return observeSummary(ctx, db, args[1:], out)
	}
	if args[0] == "compare" && len(args) == 4 {
		return compareCase(ctx, paths, db, args[1], args[2], args[3], out)
	}
	if len(args) < 2 || !validSessionID(args[1]) {
		return errors.New(observeUsage)
	}
	id := args[1]
	switch args[0] {
	case "show":
		if len(args) != 2 && !(len(args) == 3 && args[2] == "--json") {
			return errors.New(observeUsage)
		}
		r, err := readRequestReport(ctx, db, id, true)
		if err != nil {
			return err
		}
		if len(args) == 3 {
			return json.NewEncoder(out).Encode(r)
		}
		w := &taskOutput{Writer: out}
		fmt.Fprintf(w, "Request %s (task %s, Meldra %s)\n%s\nRun: %s; outcome: %s\n", id, r.TaskID, sanitizeTerminalText(r.Version), sanitizeTerminalText(r.Request), r.Status, r.Outcome)
		fmt.Fprintf(w, "Elapsed: %s; to accepted step: %s; model: %s; tools excluding approvals: %s; approval wait: %s\n", msText(r.ElapsedMS), msText(r.UsableMS), msText(r.ModelMS), msText(r.ToolMS), msText(r.ApprovalMS))
		for _, step := range r.Steps {
			fmt.Fprintf(w, "  #%d %s %s %s", step.Sequence, sanitizeTerminalText(step.Kind), sanitizeTerminalText(step.Name), sanitizeTerminalText(step.Status))
			if step.CallID != "" {
				fmt.Fprintf(w, " [%s]", sanitizeTerminalText(step.CallID))
			}
			if step.ExitCode != nil {
				fmt.Fprintf(w, " exit=%d", *step.ExitCode)
			}
			if step.Model != nil && step.Model.DurationMS != nil {
				fmt.Fprintf(w, " %s=%s", sanitizeTerminalText(step.Model.Purpose), msText(step.Model.DurationMS))
			}
			if step.Model != nil && step.Model.Proposed != nil {
				fmt.Fprintf(w, " proposed=%d", *step.Model.Proposed)
				for _, p := range step.Model.Proposals {
					fmt.Fprintf(w, " %s", sanitizeTerminalText(p.Name))
				}
				if step.Model.ProposalText != "" {
					fmt.Fprintf(w, " — %s", sanitizeTerminalText(step.Model.ProposalText))
				}
			}
			if step.Detail != "" {
				fmt.Fprintf(w, " — %s", sanitizeTerminalText(step.Detail))
			}
			if f := step.Feedback; f != nil {
				fmt.Fprintf(w, " — #%d %s: %s", f.Step, f.Label, sanitizeTerminalText(f.Evidence))
			}
			fmt.Fprintln(w)
		}
		for _, pair := range r.RepeatFailures {
			fmt.Fprintf(w, "Inspect #%d → #%d: identical failed calls; not necessarily avoidable.\n", pair[0], pair[1])
		}
		return w.err
	case "feedback", "export", "case":
		run, err := db.GetRun(ctx, id)
		if err != nil {
			return err
		}
		home, err := filepath.EvalSymlinks(paths.Home)
		if err != nil {
			return err
		}
		if withinFold(run.Config.Workspace, home) {
			return fmt.Errorf("keep MELDRA_HOME outside the recorded workspace for observation writes")
		}
		switch args[0] {
		case "feedback":
			if len(args) != 5 && !(len(args) == 7 && args[5] == "--case") {
				return errors.New(observeUsage)
			}
			seq, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid step sequence")
			}
			f := task.Feedback{Step: seq, Label: args[3], Evidence: args[4]}
			if len(args) == 7 {
				c, err := readCase(paths, args[6])
				if err != nil {
					return err
				}
				r, err := readRequestReport(ctx, db, id, true)
				if err != nil {
					return err
				}
				if r.Request != c.Input || run.Config.FixtureSHA256 != c.Fixture {
					return errors.New("request does not match case input and fixture")
				}
				f.CaseID = args[6]
			}
			if err := f.Validate(); err != nil {
				return err
			}
			writer, err := taskstore.Open(taskDirectory(paths))
			if err != nil {
				return err
			}
			defer writer.Close()
			if err := writer.RecordFeedback(ctx, id, f); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "Recorded %s feedback for %s step %d.\n", f.Label, id, seq)
			return err
		case "export":
			if len(args) != 2 {
				return errors.New(observeUsage)
			}
			r, err := readRequestReport(ctx, db, id, false)
			if err != nil {
				return err
			}
			r.ToolSuccessRates = r.ToolSuccessRates.redacted()
			return writeObservation(paths, "report-"+id, r, out)
		case "case":
			return createCase(ctx, paths, db, id, args[2:], out)
		}
	}
	return errors.New(observeUsage)
}

func readRequestReport(ctx context.Context, db *taskstore.Store, id string, details bool) (requestReport, error) {
	r, err := db.GetRun(ctx, id)
	if err != nil {
		return requestReport{}, err
	}
	h, err := db.InspectHistory(ctx, r.TaskID, id)
	if err != nil {
		return requestReport{}, err
	}
	report, err := inspectRequest(ctx, db, &h, details)
	if err == nil && report.RequestStep == 0 {
		err = fmt.Errorf("run %s has no recorded request", id)
	}
	return report, err
}

func msText(v *int64) string {
	if v == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d ms", *v)
}

type versionReview struct {
	ToolSuccessRates  toolRates        `json:"tool_success_rates,omitempty"`
	Outcomes          map[string]int   `json:"outcomes"`
	Verified          int              `json:"verified"`
	UsableSamples     int              `json:"accepted_step_timing_samples"`
	MeanUsableMS      *int64           `json:"mean_time_to_accepted_step_ms"`
	RepeatCandidates  int              `json:"repeated_failure_pairs"`
	Avoidable         int              `json:"reviewer_marked_avoidable_steps"`
	InputTokens       int64            `json:"input_tokens,omitzero"`
	OutputTokens      int64            `json:"output_tokens,omitzero"`
	LargestOutputTool string           `json:"largest_output_tool,omitempty"`
	LargestOutputByte int              `json:"largest_output_bytes,omitzero"`
	Requests          []requestSummary `json:"requests"`
}

type workspaceReview struct {
	Versions         map[string]*versionReview `json:"versions"`
	MissingHistory   []string                  `json:"tasks_with_missing_history,omitempty"`
	TaskLimitReached bool                      `json:"task_limit_reached"`
	LocalToolNames   bool                      `json:"local_tool_names,omitzero"`
}

func observeSummary(ctx context.Context, db *taskstore.Store, args []string, out io.Writer) error {
	f := observeFlags("summary")
	workspace := f.String("workspace", ".", "workspace")
	fixture := f.String("fixture", "", "review only this fixture")
	asJSON := f.Bool("json", false, "JSON output")
	asHTML := f.Bool("html", false, "standalone HTML output")
	localNames := f.Bool("local-tool-names", false, "include private tool names in JSON or HTML")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *workspace == "" || *fixture != "" && !observationDigest(*fixture) || *asJSON && *asHTML || *localNames && !*asJSON && !*asHTML {
		return errors.New(observeUsage)
	}
	root, err := taskstore.CanonicalWorkspace(*workspace)
	if err != nil {
		return err
	}
	result := workspaceReview{Versions: map[string]*versionReview{}, LocalToolNames: *localNames}
	if db != nil {
		tasks, err := db.ListTasks(ctx, root, 1000)
		if err != nil {
			return err
		}
		result.TaskLimitReached = len(tasks) == 1000
		for _, t := range tasks {
			h, err := db.InspectHistory(ctx, t.ID, "")
			if err != nil {
				return err
			}
			byRun := splitRunHistory(h)
			missing := t.LegacyHistoryMissing || len(h.Runs) == 0
			for _, run := range h.Runs {
				if *fixture != "" && run.Config.FixtureSHA256 != *fixture {
					continue
				}
				r, err := inspectRequest(ctx, db, byRun[run.ID], false)
				if err != nil {
					return err
				}
				if r.RequestStep == 0 {
					missing = true
					continue
				}
				g := result.Versions[r.Version]
				if g == nil {
					g = &versionReview{Outcomes: map[string]int{}, ToolSuccessRates: toolRates{}}
					result.Versions[r.Version] = g
				}
				if !*localNames {
					r.ToolSuccessRates = r.ToolSuccessRates.redacted()
				} else {
					r.LargestOutputTool = cmp.Or(r.rawLargestOutputTool, r.LargestOutputTool)
				}
				for name, counts := range r.ToolSuccessRates {
					g.ToolSuccessRates.add(name, counts)
				}
				g.Requests = append(g.Requests, r.requestSummary)
				g.Outcomes[r.Outcome]++
				if r.Outcome != "unverified" {
					g.Verified++
				}
				if r.UsableMS != nil {
					g.UsableSamples++
					if g.MeanUsableMS == nil {
						g.MeanUsableMS = new(int64)
					}
					*g.MeanUsableMS += *r.UsableMS
				}
				g.RepeatCandidates += len(r.RepeatFailures)
				g.Avoidable += len(r.Avoidable)
				g.InputTokens += r.InputTokens
				g.OutputTokens += r.OutputTokens
				if r.LargestOutputBytes > g.LargestOutputByte {
					g.LargestOutputByte, g.LargestOutputTool = r.LargestOutputBytes, r.LargestOutputTool
				}
			}
			if missing {
				result.MissingHistory = append(result.MissingHistory, t.ID)
			}
		}
	}
	for _, g := range result.Versions {
		if g.UsableSamples != 0 {
			*g.MeanUsableMS /= int64(g.UsableSamples)
		}
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	if *asHTML {
		return renderHTMLSummary(result, out)
	}
	w := &taskOutput{Writer: out}
	if len(result.Versions) == 0 {
		fmt.Fprintln(w, "No matching recorded requests.")
	}
	for _, version := range slices.Sorted(maps.Keys(result.Versions)) {
		g := result.Versions[version]
		fmt.Fprintf(w, "Meldra %s: %d requests; %d verified (%d first-pass, %d rework, %d failed); %d unverified.\n", sanitizeTerminalText(version), len(g.Requests), g.Verified, g.Outcomes["first-pass"], g.Outcomes["rework"], g.Outcomes["failed"], g.Outcomes["unverified"])
		fmt.Fprintf(w, "  Mean time to accepted step: %s (%d measured); %d repeated failure pairs, %d steps marked avoidable.\n", msText(g.MeanUsableMS), g.UsableSamples, g.RepeatCandidates, g.Avoidable)
		fmt.Fprintf(w, "  Tokens: %d in / %d out; largest tool output: %d bytes from %s.\n", g.InputTokens, g.OutputTokens, g.LargestOutputByte, sanitizeTerminalText(cmp.Or(g.LargestOutputTool, "none")))
		for _, name := range slices.Sorted(maps.Keys(g.ToolSuccessRates)) {
			t := g.ToolSuccessRates[name]
			fmt.Fprintf(w, "  Tool %s: %s (%d/%d succeeded; %d unknown, %d declined, %d cancelled).\n", sanitizeTerminalText(name), percentText(t.Rate), t.Succeeded, t.Samples(), t.Unknown, t.Declined, t.Cancelled)
		}
		for _, r := range g.Requests {
			fmt.Fprintf(w, "  %s  %-10s  to accepted step: %s; %d dispatches; %d in / %d out; largest output %d bytes from %s; repeated failure steps %v; marked avoidable %v\n", r.RunID, r.Outcome, msText(r.UsableMS), r.Dispatched, r.InputTokens, r.OutputTokens, r.LargestOutputBytes, sanitizeTerminalText(cmp.Or(r.LargestOutputTool, "none")), r.RepeatFailures, r.Avoidable)
		}
	}
	if len(result.MissingHistory) > 0 {
		fmt.Fprintf(w, "Missing historical requests in tasks: %s\n", strings.Join(result.MissingHistory, ", "))
	}
	if result.TaskLimitReached {
		fmt.Fprintln(w, "Review limited to the latest 1000 workspace tasks.")
	}
	return w.err
}
