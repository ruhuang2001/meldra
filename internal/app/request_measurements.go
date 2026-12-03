package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
	Purpose      string            `json:"purpose,omitempty"`
	ProviderAPI  provider.Protocol `json:"provider_api,omitempty"`
	ResponseID   string            `json:"response_id,omitempty"`
	ProposalText string            `json:"proposal_text,omitempty"`
	DurationMS   *int64            `json:"duration_ms,omitempty"`
	InputTokens  int64             `json:"input_tokens,omitzero"`
	OutputTokens int64             `json:"output_tokens,omitzero"`
	Proposed     *int              `json:"proposed_calls,omitempty"`
	Proposals    []proposedTool    `json:"proposal_sample,omitempty"`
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

type inferenceResult struct {
	provider.Result
	text   string
	replay provider.Items
}

func (a *Agent) validateInference(purpose string, result *inferenceResult) error {
	r := result.Response
	if err := provider.Validate(r); err != nil {
		return err
	}
	if purpose == "compaction" {
		var err error
		result.text, err = a.compactionSummary(result.Result)
		return err
	}
	result.text = cmp.Or(r.OutputText(), result.StreamedText)
	calls := countToolCalls(r.Output)
	if calls == 0 && result.text == "" {
		return fmt.Errorf("response %s completed without assistant output or tool call", r.ID)
	}
	if caps := a.capabilities(); !caps.PreviousResponse && calls > 0 {
		if r.ID == "" {
			return errors.New("custom-provider tool response requires a stable response ID")
		}
		var err error
		result.replay, err = caps.Protocol.FollowUp(r.Output, nil)
		return err
	}
	return nil
}

func (a *Agent) inferRecorded(ctx context.Context, purpose string, request provider.Request, observer provider.Observer) (inferenceResult, error) {
	options := provider.Options{CustomProvider: !a.capabilities().PreviousResponse, IdleTimeout: a.streamIdleTimeout, MaxResponseBytes: a.maxProviderResponseBytes}
	if purpose == "turn" {
		options.MaxReplayBytes = a.customTurnInputLimit()
	}
	infer := func() (inferenceResult, error) {
		raw, err := a.backend.Infer(ctx, request, options, observer)
		result := inferenceResult{Result: raw, text: raw.StreamedText}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = a.validateInference(purpose, &result)
		}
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
		return inferenceResult{}, err
	}
	started := time.Now()
	result, err := infer()
	m.DurationMS = new(time.Since(started).Milliseconds())
	kind, status := "model.completed", ""
	if err != nil {
		kind, status = "model.failed", "failed"
		if ctx.Err() != nil {
			status = "cancelled"
		}
	} else {
		m.ProviderAPI = a.capabilities().Protocol
		r := result.Response
		m.Proposed = new(countToolCalls(r.Output))
		if purpose == "turn" && *m.Proposed > 0 && !a.compactionContainsSecret(result.text) {
			m.ProposalText = truncateUTF8(result.text, 2048, "…")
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
