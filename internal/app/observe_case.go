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
	"unicode/utf8"

	taskstore "meldra/internal/store"
)

type regressionCase struct {
	Schema   int    `json:"schema_version"`
	Source   string `json:"source_run"`
	Step     int64  `json:"source_step"`
	Input    string `json:"redacted_input"`
	Expected string `json:"expected_behavior"`
	Fixture  string `json:"fixture_sha256"`
}

func observationDigest(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

func (c regressionCase) valid() bool {
	textOK := func(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 4096 && utf8.ValidString(s) }
	return c.Schema == 1 && validSessionID(c.Source) && c.Step > 0 && textOK(c.Input) && textOK(c.Expected) && observationDigest(c.Fixture)
}

func createCase(ctx context.Context, paths ConfigPaths, db *taskstore.Store, run string, args []string, out io.Writer) error {
	if len(args) < 1 {
		return errors.New(observeUsage)
	}
	seq, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return errors.New("invalid source step")
	}
	c := regressionCase{Schema: 1, Source: run, Step: seq}
	f := observeFlags("case")
	f.StringVar(&c.Input, "input", "", "minimal redacted reproduction input")
	f.StringVar(&c.Expected, "expect", "", "independently checkable expected behavior")
	f.StringVar(&c.Fixture, "fixture", "", "digest of the prepared starting fixture")
	if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || !c.valid() {
		return errors.New(observeUsage)
	}
	r, err := readRequestReport(ctx, db, run, false)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(r.Steps, func(s observationStep) bool { return s.Sequence == seq && s.Feedback == nil }) {
		return fmt.Errorf("source step does not belong to this request")
	}
	return writeObservation(paths, "case", c, out)
}

func observationDirectory(paths ConfigPaths, create bool) (*os.Root, error) {
	home, err := os.OpenRoot(paths.Home)
	if err != nil {
		return nil, err
	}
	defer home.Close()
	const dir = "observations"
	if create {
		if err := home.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		} else if err == nil {
			if err := syncDirectory(paths.Home); err != nil {
				return nil, err
			}
		}
	}
	info, err := home.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("observations must be a private directory, not a symlink")
	}
	return home.OpenRoot(dir)
}

func writeObservation(paths ConfigPaths, stem string, value any, out io.Writer) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if stem == "case" {
		stem += "-" + digest(raw)
	}
	dir, err := observationDirectory(paths, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	name := stem + ".json"
	tmp := ".pending-" + taskstore.NewID()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := dir.Rename(tmp, name); err != nil {
		return err
	}
	if err := syncDirectory(dir.Name()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, filepath.Join(dir.Name(), name))
	return err
}

func readCase(paths ConfigPaths, caseID string) (regressionCase, error) {
	var c regressionCase
	if !observationDigest(caseID) {
		return c, errors.New("invalid case digest")
	}
	dir, err := observationDirectory(paths, false)
	if err != nil {
		return c, err
	}
	defer dir.Close()
	name := "case-" + caseID + ".json"
	info, err := dir.Lstat(name)
	if err != nil {
		return c, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
		return c, errors.New("invalid case file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return c, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil {
		return c, err
	}
	if digest(raw) != caseID || json.Unmarshal(raw, &c) != nil || !c.valid() {
		return c, errors.New("invalid or changed case file")
	}
	return c, nil
}

func compareCase(ctx context.Context, paths ConfigPaths, db *taskstore.Store, caseID, baseID, candidateID string, out io.Writer) error {
	if !validSessionID(baseID) || !validSessionID(candidateID) || baseID == candidateID {
		return errors.New("compare requires two distinct recorded runs")
	}
	c, err := readCase(paths, caseID)
	if err != nil {
		return err
	}
	base, err := readRequestReport(ctx, db, baseID, true)
	if err != nil {
		return err
	}
	candidate, err := readRequestReport(ctx, db, candidateID, true)
	if err != nil {
		return err
	}
	if len(base.hookContexts) == 0 || !slices.Equal(base.hookContexts, candidate.hookContexts) {
		return errors.New("not comparable: missing or different recorded hook context")
	}
	for _, hash := range base.hookContexts {
		if !observationDigest(hash) {
			return errors.New("not comparable: hook context digest is missing or invalid; rerun both builds with hook context recording")
		}
	}
	a, b := base.Config, candidate.Config
	if a.FixtureSHA256 != c.Fixture || b.FixtureSHA256 != c.Fixture || base.Request != c.Input || candidate.Request != c.Input ||
		!observationDigest(base.initialContext) || base.initialContext != candidate.initialContext || a.ApprovedPlanDigest != b.ApprovedPlanDigest ||
		a.Model == "" || a.Model != b.Model || a.Provider == "" || a.Provider != b.Provider || a.Mode == "" || a.Mode != b.Mode || a.Permissions == "" || a.Permissions != b.Permissions ||
		a.AutoApprove == nil || b.AutoApprove == nil || *a.AutoApprove != *b.AutoApprove ||
		a.Budgets == nil || b.Budgets == nil || *a.Budgets != *b.Budgets || !slices.Equal(base.inputs, candidate.inputs) {
		return errors.New("not comparable: require the case input, declared starting fixture, recorded context, model, provider, budgets and permission settings to match")
	}
	type delta struct {
		Dispatches      int    `json:"tool_dispatches"`
		MarkedAvoidable *int   `json:"reviewer_marked_avoidable_steps"`
		UsableMS        *int64 `json:"time_to_accepted_step_ms"`
		ElapsedMS       *int64 `json:"elapsed_ms"`
	}
	result := struct {
		Case        string         `json:"case_id"`
		Correctness string         `json:"correctness"`
		Baseline    requestSummary `json:"baseline"`
		Candidate   requestSummary `json:"candidate"`
		Delta       *delta         `json:"candidate_minus_baseline,omitempty"`
	}{Case: caseID, Baseline: base.requestSummary, Candidate: candidate.requestSummary}
	for _, summary := range []*requestSummary{&result.Baseline, &result.Candidate} {
		summary.ToolSuccessRates = summary.ToolSuccessRates.redacted()
		summary.LargestOutputTool = exportToolName(summary.LargestOutputTool)
	}
	switch {
	case !base.Status.Terminal() || !candidate.Status.Terminal() || base.OutcomeCase != caseID || candidate.OutcomeCase != caseID || base.Outcome == "unverified" || candidate.Outcome == "unverified":
		result.Correctness = "unverified"
	case candidate.Outcome == "failed":
		result.Correctness = "candidate_failed"
	case base.Outcome == "failed":
		result.Correctness = "candidate_fixed_failure"
	case base.Outcome == "first-pass" && candidate.Outcome == "rework":
		result.Correctness = "candidate_required_rework"
	default:
		result.Correctness = "both_accepted"
		d := &delta{Dispatches: candidate.Dispatched - base.Dispatched}
		if base.ReviewedDispatches == base.Dispatched && candidate.ReviewedDispatches == candidate.Dispatched {
			d.MarkedAvoidable = new(len(candidate.Avoidable) - len(base.Avoidable))
		}
		if base.UsableMS != nil && candidate.UsableMS != nil {
			d.UsableMS = new(*candidate.UsableMS - *base.UsableMS)
		}
		if base.ElapsedMS != nil && candidate.ElapsedMS != nil {
			d.ElapsedMS = new(*candidate.ElapsedMS - *base.ElapsedMS)
		}
		result.Delta = d
	}
	return json.NewEncoder(out).Encode(result)
}
