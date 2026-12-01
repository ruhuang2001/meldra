package app

import (
	"cmp"
	"context"
	"errors"
	"time"

	"meldra/internal/provider"
	"meldra/internal/task"
)

type proposedTool struct {
	Name             string `json:"name"`
	ParameterHash    string `json:"parameters_sha256"`
	ProviderCallHash string `json:"provider_call_sha256,omitempty"`
}

type modelMeasurement struct {
	Purpose      string         `json:"purpose,omitempty"`
	ResponseID   string         `json:"response_id,omitempty"`
	ProposalText string         `json:"proposal_text,omitempty"`
	DurationMS   *int64         `json:"duration_ms,omitempty"`
	InputTokens  int64          `json:"input_tokens,omitzero"`
	OutputTokens int64          `json:"output_tokens,omitzero"`
	Proposed     *int           `json:"proposed_calls,omitempty"`
	Proposals    []proposedTool `json:"proposal_sample,omitempty"`
}

func providerCallHash(id string) string {
	if id == "" {
		return ""
	}
	return digest([]byte(id))
}

func (a *Agent) requestBudgets() *task.Budgets {
	return &task.Budgets{TurnContextBytes: a.turnContextLimit(), CustomInputBytes: a.customTurnInputLimit(),
		ResponseBytes: cmp.Or(a.maxProviderResponseBytes, defaultProviderResponseBytes), ContextWindowTokens: a.contextWindowTokens,
		CompactThresholdPercent: a.compactThresholdPercent, CompactKeepMessages: cmp.Or(a.compactKeepMessages, defaultCompactKeepMessages),
		CommandTimeoutSeconds: cmp.Or(a.execution.workspace.commandTimeout, defaultTimeout)}
}

func (a *Agent) inferRecorded(ctx context.Context, purpose string, request provider.Request, observer provider.Observer) (provider.Result, error) {
	options := provider.Options{CustomProvider: a.customProvider, IdleTimeout: a.streamIdleTimeout, MaxResponseBytes: a.maxProviderResponseBytes}
	infer := func() (provider.Result, error) {
		result, err := a.backend.Infer(ctx, request, options, observer)
		if err != nil && ctx.Err() == nil {
			return result, modelFailure{err}
		}
		return result, err
	}
	e := a.execution
	if e == nil || e.db == nil || e.requestSequence == 0 {
		return infer()
	}
	m := modelMeasurement{Purpose: purpose}
	if err := e.event(ctx, "model.requested", "", m); err != nil {
		return provider.Result{}, err
	}
	started := time.Now()
	result, err := infer()
	m.DurationMS = new(time.Since(started).Milliseconds())
	kind, status := "model.completed", ""
	if err != nil || result.Response == nil || result.Response.Status != "completed" {
		kind, status = "model.failed", "failed"
		if ctx.Err() != nil {
			status = "cancelled"
		}
	} else {
		r := result.Response
		m.Proposed = new(countToolCalls(r.Output))
		if purpose == "turn" && r.Status == "completed" && *m.Proposed > 0 {
			text := cmp.Or(r.OutputText(), result.StreamedText)
			if !a.compactionContainsSecret(text) {
				m.ProposalText = truncateUTF8(text, 2048, "…")
			}
		}
		for _, item := range r.Output {
			if item.Type == "function_call" {
				m.Proposals = append(m.Proposals, proposedTool{Name: truncateUTF8(item.Name, 128, "…"), ParameterHash: digest([]byte(item.Arguments)), ProviderCallHash: providerCallHash(item.CallID)})
				if len(m.Proposals) == 32 {
					break
				}
			}
		}
	}
	if r := result.Response; r != nil {
		m.ResponseID, m.InputTokens, m.OutputTokens = truncateUTF8(r.ID, 1024, "…"), r.InputTokens, r.OutputTokens
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if recordErr := e.event(save, kind, status, m); recordErr != nil {
		return result, errors.Join(err, recordErr)
	}
	return result, err
}
