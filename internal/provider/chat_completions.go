package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/shared"
)

type ChatStream interface {
	Next() bool
	Current() openai.ChatCompletionChunk
	Err() error
	Close() error
}

type ChatCompletionsClient struct {
	sdk                      *openai.Client
	CreateCompletion         func(context.Context, openai.ChatCompletionNewParams) (*openai.ChatCompletion, error)
	CreateStream             func(context.Context, openai.ChatCompletionNewParams) ChatStream
	streamUnsupported        bool
	streamOptionsUnsupported bool
}

func NewChatCompletions(client *openai.Client) *ChatCompletionsClient {
	return &ChatCompletionsClient{sdk: client}
}

func (c *ChatCompletionsClient) StreamingUnsupported() bool { return c.streamUnsupported }
func (c *ChatCompletionsClient) Capabilities(string) Capabilities {
	return Capabilities{Protocol: ProtocolChatCompletions}
}

func (c *ChatCompletionsClient) Infer(ctx context.Context, request Request, options Options, observer Observer) (Result, error) {
	if request.PreviousResponseID != "" {
		return Result{}, errors.New("chat completions does not support previous_response_id")
	}
	messages, err := chatMessages(request.Instructions, request.Input)
	if err != nil {
		return Result{}, err
	}
	params := openai.ChatCompletionNewParams{Model: request.Model, Messages: messages}
	if request.MaxOutputTokens > 0 {
		params.MaxCompletionTokens = openai.Int(request.MaxOutputTokens)
	}
	for _, tool := range request.Tools {
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name: tool.Name, Description: openai.String(tool.Description), Parameters: tool.Parameters, Strict: openai.Bool(!tool.NonStrict),
		}))
	}
	limit := cmp.Or(options.MaxResponseBytes, defaultProviderResponseBytes)
	create, stream := c.CreateCompletion, c.CreateStream
	var directJSON []byte
	if c.sdk != nil {
		bound := option.WithMiddleware(limitProviderResponseWithLimit(limit))
		create = func(ctx context.Context, params openai.ChatCompletionNewParams) (*openai.ChatCompletion, error) {
			return c.sdk.Chat.Completions.New(ctx, params, bound, option.WithMaxRetries(0))
		}
		stream = func(ctx context.Context, params openai.ChatCompletionNewParams) ChatStream {
			normalize := normalizeJSONStream(limit, func(raw []byte) (io.Reader, error) {
				directJSON = raw
				return strings.NewReader("data: [DONE]\n\n"), nil
			})
			return c.sdk.Chat.Completions.NewStreaming(ctx, params, option.WithHeader("Accept", "text/event-stream"), option.WithMiddleware(normalize), bound, option.WithMaxRetries(0))
		}
	}
	if stream != nil && !c.streamUnsupported {
		for {
			streamParams := params
			if !c.streamOptionsUnsupported {
				streamParams.StreamOptions.IncludeUsage = openai.Bool(true)
			}
			result, err := readChatStream(ctx, streamParams, stream, observer, cmp.Or(options.IdleTimeout, defaultStreamIdleTimeout), limit, &directJSON)
			if err == nil || options.singleAttempt || result.StreamHadEvent || ctx.Err() != nil {
				return result, err
			}
			apiErr, ok := errors.AsType[*openai.Error](err)
			if !ok || apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusUnprocessableEntity {
				return result, err
			}
			if !c.streamOptionsUnsupported && rejectsChatUsageOption(apiErr) {
				c.streamOptionsUnsupported = true
				continue
			}
			if create == nil || !isUnsupportedStreamError(err) {
				return result, err
			}
			break
		}
	}
	if create == nil {
		return Result{}, errors.New("chat completions client is not configured")
	}
	completion, err := create(ctx, params)
	if err != nil {
		return Result{}, err
	}
	response, err := chatResponse(completion)
	if err == nil {
		c.streamUnsupported = true
	}
	return Result{Response: response}, err
}

const chatUsageOption = `(?:stream_options(?:\.include_usage)?|include_usage)`

var chatUsageRejection = regexp.MustCompile(`^(?:(?:unknown|unsupported|unrecognized) (?:field|parameter|argument|option) ` + chatUsageOption + `|` + chatUsageOption + ` (?:is )?(?:unsupported|not supported))(?: (?:by|on|for) this (?:model|endpoint|server))?$`)

func rejectsChatUsageOption(e *openai.Error) bool {
	switch e.Param {
	case "stream_options", "stream_options.include_usage", "include_usage":
		if e.Code == "unsupported_parameter" || e.Code == "unknown_parameter" {
			return true
		}
	case "":
	default:
		return false
	}
	switch e.Code {
	case "", "invalid_request_error", "unsupported_parameter", "unknown_parameter":
		message := routePunctuation.Replace(strings.ToLower(e.Message))
		return chatUsageRejection.MatchString(strings.TrimRight(strings.Join(strings.Fields(message), " "), ".!"))
	}
	return false
}

func readChatStream(ctx context.Context, params openai.ChatCompletionNewParams, create func(context.Context, openai.ChatCompletionNewParams) ChatStream, observer Observer, idle time.Duration, limit int64, directJSON *[]byte) (Result, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	closer := &responseStreamCloser{}
	watchdog := newResponseStreamIdleWatchdog(idle, func() {
		cancel()
		closer.close()
	})
	defer watchdog.stop()
	stream := create(streamCtx, params)
	closer.set(stream)
	defer closer.close()
	var result Result
	if watchdog.expired() {
		return result, &IdleTimeoutError{Timeout: idle}
	}
	if stream == nil {
		return result, errors.New("chat completion stream is not configured")
	}
	var acc openai.ChatCompletionAccumulator
	var accumulated int
	var receivedUsageOnly bool
	for stream.Next() {
		if !watchdog.noteEvent() {
			return result, &IdleTimeoutError{Timeout: idle}
		}
		chunk := stream.Current()
		if !result.StreamHadEvent && observer.Status != nil {
			observer.Status("Thinking")
		}
		result.StreamHadEvent = true
		if !chatStringFields(chunk.JSON.ID) {
			return result, errors.New("invalid streamed chat completion ID")
		}
		chunk.ID = cmp.Or(chunk.ID, acc.ID)
		finished := len(acc.Choices) != 0 && acc.Choices[0].FinishReason != ""
		if len(chunk.Choices) == 0 {
			if !finished || receivedUsageOnly || !chunk.JSON.Usage.Valid() || acc.ID != chunk.ID || !acc.AddChunk(chunk) {
				return result, errors.New("invalid chat completion usage chunk")
			}
			receivedUsageOnly = true
			continue
		}
		choice := chunk.Choices[0]
		if finished || len(chunk.Choices) != 1 || choice.Index != 0 {
			return result, errors.New("unexpected choice in chat completion stream")
		}
		delta := choice.Delta
		if choice.RawJSON() != "" && (choice.JSON.Index.Raw() != "0" || !choice.JSON.Delta.Valid() || !chatStringFields(delta.JSON.Content, delta.JSON.Refusal, choice.JSON.FinishReason)) {
			return result, errors.New("malformed chat completion delta")
		}
		if delta.Role != "" && delta.Role != "assistant" || delta.FunctionCall.Name != "" || delta.FunctionCall.Arguments != "" {
			return result, errors.New("invalid chat role or legacy function_call in chat completion")
		}
		additional := len(delta.Content) + len(delta.Refusal)
		var seen [256]bool
		for _, call := range delta.ToolCalls {
			if call.Index < 0 || call.Index >= int64(len(seen)) || seen[call.Index] || call.RawJSON() != "" && call.JSON.Index.Raw() != strconv.FormatInt(call.Index, 10) {
				return result, fmt.Errorf("invalid streamed tool call index %d", call.Index)
			}
			seen[call.Index] = true
			if !chatStringFields(call.JSON.ID, call.Function.JSON.Name, call.Function.JSON.Arguments) {
				return result, errors.New("malformed chat tool call fragment")
			}
			if call.Type != "" && call.Type != "function" {
				return result, fmt.Errorf("unsupported tool call type %q", call.Type)
			}
			var old openai.ChatCompletionMessageToolCallUnion
			if len(acc.Choices) > 0 && call.Index < int64(len(acc.Choices[0].Message.ToolCalls)) {
				old = acc.Choices[0].Message.ToolCalls[call.Index]
			}
			if call.ID != "" && old.ID != "" && call.ID != old.ID {
				return result, errors.New("conflicting streamed tool call identity")
			}
			if old.Function.Name == "" && call.Function.Name != "" && observer.Status != nil {
				observer.Status("Preparing " + call.Function.Name)
			}
			additional += len(call.ID) + len(call.Function.Name) + len(call.Function.Arguments)
		}
		if exceedsProviderResponseLimit(accumulated, additional, limit) {
			return result, &ResponseLimitError{Limit: limit}
		}
		accumulated += additional
		if !acc.AddChunk(chunk) {
			return result, errors.New("invalid chat completion chunk identity or size")
		}
		result.StreamedText = acc.Choices[0].Message.Content
		if text := delta.Content; text != "" {
			result.ReceivedTextDelta = true
			if observer.FilterText != nil {
				text = observer.FilterText(text)
			}
			if text != "" {
				if observer.Text != nil {
					observer.Text(text, !result.StreamedTextShown)
				}
				result.StreamedTextShown = true
			}
		}
	}
	if watchdog.expired() {
		return result, &IdleTimeoutError{Timeout: idle}
	}
	if err := stream.Err(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if *directJSON != nil {
		var completion openai.ChatCompletion
		if err := json.Unmarshal(*directJSON, &completion); err != nil {
			return result, err
		}
		response, err := chatResponse(&completion)
		return Result{Response: response}, err
	}
	if len(acc.Choices) == 0 || acc.Choices[0].FinishReason == "" {
		return result, errors.New("chat completion stream ended without a finish reason")
	}
	response, err := chatResponse(&acc.ChatCompletion)
	result.Response = response
	return result, err
}

func chatStringFields(fields ...respjson.Field) bool {
	for _, field := range fields {
		if raw := field.Raw(); raw != "" && raw != "null" && raw[0] != '"' {
			return false
		}
	}
	return true
}

func chatResponse(completion *openai.ChatCompletion) (*Response, error) {
	if completion == nil {
		return nil, errors.New("chat completion returned no response")
	}
	if raw := completion.JSON.ExtraFields["error"].Raw(); raw != "" && raw != "null" {
		var failure struct{ Message string }
		_ = json.Unmarshal([]byte(raw), &failure)
		return nil, fmt.Errorf("chat completion error: %s", cmp.Or(failure.Message, "unknown provider error"))
	}
	if len(completion.Choices) != 1 || completion.Choices[0].Index != 0 {
		return nil, errors.New("expected one primary chat completion choice")
	}
	choice := completion.Choices[0]
	msg := choice.Message
	r := &Response{ID: completion.ID, Text: msg.Content, InputTokens: completion.Usage.PromptTokens, OutputTokens: completion.Usage.CompletionTokens}
	if choice.RawJSON() != "" && (choice.JSON.Index.Raw() != "0" || !choice.JSON.Message.Valid()) {
		return r, errors.New("invalid chat completion choice")
	}
	if msg.Role != "" && msg.Role != "assistant" || !chatStringFields(completion.JSON.ID, msg.JSON.Content, msg.JSON.Refusal) {
		return r, errors.New("invalid chat completion message")
	}
	switch choice.FinishReason {
	case "length":
		r.Status, r.IncompleteReason = "incomplete", "max_output_tokens"
	case "content_filter":
		r.Status, r.ErrorMessage = "failed", "content filtered"
	case "stop", "tool_calls":
		if msg.Refusal != "" {
			r.Status, r.ErrorMessage = "failed", "model refused request: "+msg.Refusal
			return r, nil
		}
		if (choice.FinishReason == "tool_calls") != (len(msg.ToolCalls) > 0) || msg.FunctionCall.Name != "" || msg.FunctionCall.Arguments != "" {
			return r, errors.New("chat completion finish reason does not match tool calls")
		}
		if len(msg.ToolCalls) > 0 && strings.TrimSpace(r.ID) == "" {
			return r, errors.New("chat completion tool response requires a stable response ID")
		}
		if msg.Content != "" {
			r.Output = append(r.Output, OutputItem{Type: "message", Text: msg.Content})
		}
		for _, call := range msg.ToolCalls {
			if strings.TrimSpace(call.Function.Name) == "" {
				return r, errors.New("chat completion tool call is missing function name")
			}
			if strings.TrimSpace(call.ID) == "" || call.Type != "function" || !chatStringFields(call.JSON.ID, call.Function.JSON.Name, call.Function.JSON.Arguments) {
				return r, errors.New("invalid chat completion function call")
			}
			if !strings.HasPrefix(strings.TrimSpace(call.Function.Arguments), "{") || !json.Valid([]byte(call.Function.Arguments)) {
				return r, errors.New("chat completion function arguments must be a JSON object")
			}
			r.Output = append(r.Output, OutputItem{Type: "function_call", CallID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments})
		}
		r.Status = "completed"
	default:
		r.Status, r.IncompleteReason = "incomplete", cmp.Or(choice.FinishReason, "missing finish_reason")
	}
	return r, nil
}
