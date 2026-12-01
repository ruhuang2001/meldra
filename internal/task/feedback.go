package task

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type Feedback struct {
	Step     int64  `json:"step"`
	Label    string `json:"label"`
	Evidence string `json:"evidence"`
	CaseID   string `json:"case_id,omitempty"`
}

func (f Feedback) IsOutcome() bool {
	return f.Label == "first-pass" || f.Label == "rework" || f.Label == "failed" || f.Label == "unverified"
}

func (f Feedback) Validate() error {
	if f.Step <= 0 || strings.TrimSpace(f.Evidence) == "" || len(f.Evidence) > 4096 || !utf8.ValidString(f.Evidence) {
		return errors.New("feedback requires an event sequence and 1–4096 bytes of UTF-8 evidence")
	}
	if f.CaseID != "" && (!f.IsOutcome() || len(f.CaseID) != 64 || strings.Trim(f.CaseID, "0123456789abcdef") != "") {
		return errors.New("case feedback requires an outcome and a case digest")
	}
	if !f.IsOutcome() && f.Label != "useful" && f.Label != "avoidable" && f.Label != "correction" {
		return errors.New("label must be first-pass, rework, failed, unverified, useful, avoidable, or correction")
	}
	return nil
}
