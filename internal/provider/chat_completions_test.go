package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"meldra/internal/tool"
)

type scriptedChatStream struct {
	chunks []openai.ChatCompletionChunk
	index  int
	err    error
	closed atomic.Bool
	wait   chan struct{}
}

func (s *scriptedChatStream) Next() bool {
	if s.index < len(s.chunks) {
		s.index++
		return true
	}
	if s.wait != nil {
		<-s.wait
	}
	return false
}

func (s *scriptedChatStream) Current() openai.ChatCompletionChunk {
	return s.chunks[s.index-1]
}

func (s *scriptedChatStream) Err() error { return s.err }
func (s *scriptedChatStream) Close() error {
	if !s.closed.Swap(true) && s.wait != nil {
		close(s.wait)
	}
	return nil
}

func TestConnectCapabilitiesAndProtocolValidation(t *testing.T) {
	tests := []struct {
		name           string
		connection     Connection
		wantPrevResp   bool
		wantReplayReas bool
		wantErr        bool
	}{
		{
			name:           "native responses default",
			connection:     Connection{APIKey: "k"},
			wantPrevResp:   true,
			wantReplayReas: true,
		},
		{
			name:           "native responses trailing slash",
			connection:     Connection{APIKey: "k", BaseURL: DefaultBaseURL + "/"},
			wantPrevResp:   true,
			wantReplayReas: true,
		},
		{
			name:           "custom responses",
			connection:     Connection{APIKey: "k", BaseURL: "https://gateway.example/v1", Protocol: ProtocolResponses},
			wantPrevResp:   false,
			wantReplayReas: true,
		},
		{
			name:           "openai chat completions",
			connection:     Connection{APIKey: "k", BaseURL: DefaultBaseURL, Protocol: ProtocolChatCompletions},
			wantPrevResp:   false,
			wantReplayReas: false,
		},
		{
			name:           "custom chat completions",
			connection:     Connection{APIKey: "k", BaseURL: "http://127.0.0.1:8080/v1", Protocol: ProtocolChatCompletions},
			wantPrevResp:   false,
			wantReplayReas: false,
		},
		{
			name:           "invalid protocol fails closed",
			connection:     Connection{APIKey: "k", BaseURL: DefaultBaseURL, Protocol: Protocol("anthropic")},
			wantPrevResp:   false,
			wantReplayReas: false,
			wantErr:        true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			backend, err := Connect(tc.connection)
			if (err != nil) != tc.wantErr {
				t.Fatalf("connect error = %v, want error %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			caps := backend.Capabilities("model")
			if got := caps.PreviousResponse; got != tc.wantPrevResp {
				t.Errorf("SupportsPreviousResponse = %t, want %t", got, tc.wantPrevResp)
			}
			if got := caps.Protocol.ReplayReasoning(); got != tc.wantReplayReas {
				t.Errorf("ReplayReasoning = %t, want %t", got, tc.wantReplayReas)
			}
		})
	}
}

func TestChatCompletionsStreamingTextToolsUsageAndReplay(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		bodies = append(bodies, payload)
		w.Header().Set("Content-Type", "text/event-stream")
		if len(bodies) == 1 {
			chunks := []string{
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Checking "},"finish_reason":null}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"files."},"finish_reason":null}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"list_files","arguments":"{\"path\":\".\"}"}}]},"finish_reason":null}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":null}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":13,"total_tokens":55}}`,
			}
			for _, c := range chunks {
				fmt.Fprintf(w, "data: %s\n\n", c)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-2\",\"object\":\"chat.completion.chunk\",\"created\":2,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"All done.\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-2\",\"object\":\"chat.completion.chunk\",\"created\":2,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-2\",\"object\":\"chat.completion.chunk\",\"created\":2,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":90,\"completion_tokens\":4,\"total_tokens\":94}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	backend, err := Connect(Connection{APIKey: "test-key", BaseURL: server.URL + "/v1", Protocol: ProtocolChatCompletions})
	if err != nil {
		t.Fatal(err)
	}

	var statuses []string
	var streamed strings.Builder
	res1, err := backend.Infer(t.Context(), Request{
		Model:           "gpt-test",
		Instructions:    "Be concise.",
		Input:           ItemsInput(UserItems("Inspect the repo")),
		MaxOutputTokens: 256,
		Tools: []Tool{
			{Name: "list_files", Description: "list", Parameters: map[string]any{"type": "object"}},
			{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}, NonStrict: true},
		},
	}, Options{CustomProvider: true}, Observer{
		Status: func(s string) { statuses = append(statuses, s) },
		Text:   func(s string, _ bool) { streamed.WriteString(s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(res1.Response); err != nil {
		t.Fatalf("Validate(res1): %v", err)
	}
	if res1.Response.ID != "chatcmpl-1" || res1.Response.Text != "Checking files." || streamed.String() != "Checking files." {
		t.Fatalf("unexpected res1: %+v streamed=%q", res1.Response, streamed.String())
	}
	if res1.Response.InputTokens != 42 || res1.Response.OutputTokens != 13 {
		t.Fatalf("unexpected usage: in=%d out=%d", res1.Response.InputTokens, res1.Response.OutputTokens)
	}
	if !res1.ReceivedTextDelta || !res1.StreamedTextShown {
		t.Fatalf("expected delta flags set: %+v", res1)
	}
	var gotCalls []OutputItem
	for _, item := range res1.Response.Output {
		if item.Type == "function_call" {
			gotCalls = append(gotCalls, item)
		}
	}
	if len(gotCalls) != 2 || gotCalls[0].CallID != "call_a" || gotCalls[0].Name != "list_files" || gotCalls[1].CallID != "call_b" || gotCalls[1].Arguments != `{"path":"a.txt"}` {
		t.Fatalf("interleaved tool calls not ordered by index: %+v", gotCalls)
	}
	if len(statuses) < 3 || statuses[0] != "Thinking" {
		t.Fatalf("unexpected statuses: %v", statuses)
	}

	req1 := bodies[0]
	if req1["max_completion_tokens"] != float64(256) || req1["stream"] != true {
		t.Fatalf("unexpected req1 params: %v", req1)
	}
	streamOpts, _ := req1["stream_options"].(map[string]any)
	if streamOpts["include_usage"] != true {
		t.Fatalf("missing stream_options.include_usage: %v", req1)
	}
	toolsPayload, _ := req1["tools"].([]any)
	if len(toolsPayload) != 2 {
		t.Fatalf("tools count = %d, want 2", len(toolsPayload))
	}
	fn0 := toolsPayload[0].(map[string]any)["function"].(map[string]any)
	fn1 := toolsPayload[1].(map[string]any)["function"].(map[string]any)
	if fn0["strict"] != true || fn1["strict"] != false {
		t.Fatalf("tool strictness mismatch: fn0=%v fn1=%v", fn0, fn1)
	}

	protocol := backend.Capabilities("m").Protocol
	replay, err := protocol.FollowUp(res1.Response.Output, Items{
		ToolOutput("call_a", "a.txt"),
		ToolContent("call_b", []tool.ContentPart{
			{Text: "contents"},
			{Image: &tool.OutputImage{MIMEType: "image/png", Data: []byte{1, 2, 3}}},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	history := append(UserItems("Inspect the repo"), replay...)
	bounded, size, _, err := protocol.BoundInput(history, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := backend.Infer(t.Context(), Request{
		Model:        "gpt-test",
		Instructions: "Be concise.",
		Input:        ItemsInput(bounded),
	}, Options{CustomProvider: true}, Observer{})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Response.Text != "All done." || res2.Response.InputTokens != 90 || res2.Response.OutputTokens != 4 {
		t.Fatalf("unexpected res2: %+v", res2.Response)
	}

	msgs, _ := bodies[1]["messages"].([]any)
	if len(msgs) != 6 {
		t.Fatalf("turn 2 messages count = %d, want 6 (system, user, assistant, tool, tool, user-image): %v", len(msgs), msgs)
	}
	encodedHistory, _ := json.Marshal(msgs[1:])
	if len(encodedHistory) != size {
		t.Fatalf("reported %d bytes, sent %d", size, len(encodedHistory))
	}
	roles := make([]string, len(msgs))
	for i, m := range msgs {
		roles[i], _ = m.(map[string]any)["role"].(string)
	}
	wantRoles := []string{"system", "user", "assistant", "tool", "tool", "user"}
	for i, want := range wantRoles {
		if roles[i] != want {
			t.Fatalf("message %d role = %q, want %q (all=%v)", i, roles[i], want, roles)
		}
	}
	assistant := msgs[2].(map[string]any)
	if assistant["content"] != "Checking files." || len(assistant["tool_calls"].([]any)) != 2 {
		t.Fatalf("assistant replay message lost content or tool calls: %v", assistant)
	}
	encodedUserImg, _ := json.Marshal(msgs[5])
	if !strings.Contains(string(encodedUserImg), "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte{1, 2, 3})) || !strings.Contains(string(encodedUserImg), "call_b") {
		t.Fatalf("tool image user message missing image or call id: %s", encodedUserImg)
	}
}

func TestChatCompletionsBoundInputCompactsToolOutputsAndStripsImages(t *testing.T) {
	replay, err := ProtocolChatCompletions.FollowUp([]OutputItem{
		{Type: "message", Text: "Running tool."},
		{Type: "function_call", CallID: "call_img", Name: "shot", Arguments: `{}`},
		{Type: "function_call", CallID: "call_txt", Name: "read", Arguments: `{}`},
	}, Items{
		ToolContent("call_img", []tool.ContentPart{
			{Text: "before"},
			{Image: &tool.OutputImage{MIMEType: "image/png", Data: bytes.Repeat([]byte{7}, 1024)}},
		}),
		ToolOutput("call_txt", strings.Repeat("y", 2048)),
	})
	if err != nil {
		t.Fatal(err)
	}
	history := append(UserItems("prompt"), replay...)
	fullMessages, err := chatMessages("", ItemsInput(history))
	if err != nil {
		t.Fatal(err)
	}
	limit := len(mustMarshalConversation(t, fullMessages)) - 1
	bounded, size, compacted, err := ProtocolChatCompletions.BoundInput(history, limit)
	if err != nil || !compacted || size > limit {
		t.Fatalf("BoundInput = size %d compacted %t err %v (limit %d)", size, compacted, err, limit)
	}
	msgs, err := chatMessages("", ItemsInput(bounded))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "image_url") {
		t.Fatalf("compacted tool content still emitted image_url: %s", wire)
	}
	if size != len(wire) {
		t.Fatalf("compacted size %d != actual message bytes %d", size, len(wire))
	}
	if !strings.Contains(string(wire), compactedToolOutput) || !strings.Contains(string(wire), `"tool_call_id":"call_img"`) {
		t.Fatalf("compaction lost omission marker or call_id: %s", wire)
	}
	if !strings.Contains(string(wire), strings.Repeat("y", 128)) {
		t.Fatalf("newer tool output was compacted unnecessarily: %s", wire)
	}
}

func TestChatCompletionsUserImagesWireFormat(t *testing.T) {
	items, err := UserItemsWithImages("describe this", []ImageContent{{URL: "data:image/png;base64,AAAA", Detail: "high"}})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := chatMessages("system prompt", ItemsInput(items))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["role"] != "system" || got[1]["role"] != "user" {
		t.Fatalf("unexpected messages: %s", encoded)
	}
	parts := got[1]["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 content parts: %s", encoded)
	}
	imgPart := parts[1].(map[string]any)["image_url"].(map[string]any)
	if imgPart["url"] != "data:image/png;base64,AAAA" || imgPart["detail"] != "high" {
		t.Fatalf("unexpected image_url part: %v", imgPart)
	}
}

func TestChatCompletionsRejectsPreviousResponseID(t *testing.T) {
	client := &ChatCompletionsClient{}
	if _, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi"), PreviousResponseID: "resp_1"}, Options{}, Observer{}); err == nil {
		t.Fatal("chat completions accepted previous_response_id")
	}
}

func TestChatCompletionsRejectsAmbiguousToolBatchesWithoutRetry(t *testing.T) {
	const call = `{"index":0,"id":"read-1","type":"function","function":{"name":"read_file","arguments":"{}"}}`
	const usage = "data: {\"id\":\"first\",\"choices\":[],\"usage\":{\"prompt_tokens\":7}}\n\n"
	chunk := func(calls, finish string) string {
		return `data: {"id":"first","choices":[{"index":0,"delta":{"tool_calls":[` + calls + `]},"finish_reason":"` + finish + `"}]}` + "\n\n"
	}
	for name, body := range map[string]string{
		"repeated index":       chunk(call+","+call, "tool_calls"),
		"missing index":        chunk(strings.Replace(call, `"index":0,`, "", 1), "tool_calls"),
		"non-string arguments": chunk(strings.Replace(call, `"arguments":"{}"`, `"arguments":{}`, 1), "tool_calls"),
		"conflicting finish":   chunk(call, "length") + chunk("", "tool_calls"),
		"stop with calls":      chunk(call, "stop"),
		"duplicate usage":      chunk(call, "tool_calls") + usage + usage,
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"first\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n", body, "data: [DONE]\n\n")
			}))
			defer server.Close()
			client, err := Connect(Connection{APIKey: "k", BaseURL: server.URL, Protocol: ProtocolChatCompletions})
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.Infer(t.Context(), Request{Input: UserInput("read")}, Options{}, Observer{})
			if err == nil || requests != 1 || result.StreamedText != "partial" {
				t.Fatalf("ambiguous batch: err=%v requests=%d partial=%q", err, requests, result.StreamedText)
			}
		})
	}
}

func TestChatCompletionsNonSSEJSONAndFallbacks(t *testing.T) {
	t.Run("authentication error is not a capability rejection", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"message":"stream_options not allowed for this account"}}`)
		}))
		defer server.Close()
		sdk := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		_, err := NewChatCompletions(&sdk).Infer(t.Context(), Request{Input: UserInput("hi")}, Options{}, Observer{})
		apiErr, ok := errors.AsType[*openai.Error](err)
		if !ok || apiErr.StatusCode != http.StatusForbidden || requests != 1 {
			t.Fatalf("err=%v requests=%d", err, requests)
		}
	})

	t.Run("normalizes pretty JSON response to stream request in one call", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{
  "id": "chatcmpl-json",
  "object": "chat.completion",
  "created": 1,
  "model": "m",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "pretty json reply"},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8}
}`)
		}))
		defer server.Close()
		client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		res, err := NewChatCompletions(&client).Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{CustomProvider: true}, Observer{})
		if err != nil {
			t.Fatal(err)
		}
		if requests != 1 || res.Response.Text != "pretty json reply" || res.ReceivedTextDelta || res.StreamedTextShown {
			t.Fatalf("requests=%d res=%+v", requests, res)
		}
	})

	t.Run("HTTP 200 JSON error body fails closed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"error":{"message":"upstream model overloaded"}}`)
		}))
		defer server.Close()
		client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		_, err := NewChatCompletions(&client).Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{CustomProvider: true}, Observer{})
		if err == nil || !strings.Contains(err.Error(), "upstream model overloaded") {
			t.Fatalf("err = %v, want upstream error", err)
		}
	})

	t.Run("oversized non-SSE JSON fails with ResponseLimitError without retry", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"chatcmpl-big","choices":[{"index":0,"message":{"role":"assistant","content":"too large"},"finish_reason":"stop"}]}`)
		}))
		defer server.Close()
		client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		_, err := NewChatCompletions(&client).Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{CustomProvider: true, MaxResponseBytes: 16}, Observer{})
		var limitErr *ResponseLimitError
		if !errors.As(err, &limitErr) || limitErr.Limit != 16 || requests != 1 {
			t.Fatalf("err=%v requests=%d", err, requests)
		}
	})

	t.Run("falls back when streaming is unsupported and remembers capability", func(t *testing.T) {
		var seenStream []bool
		var seenStreamOpts []bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			stream, _ := payload["stream"].(bool)
			_, hasOpts := payload["stream_options"]
			seenStream = append(seenStream, stream)
			seenStreamOpts = append(seenStreamOpts, hasOpts)
			w.Header().Set("Content-Type", "application/json")
			if stream {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"stream is not supported"}}`)
				return
			}
			fmt.Fprint(w, `{"id":"chatcmpl-fb","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"fallback ok"},"finish_reason":"stop"}]}`)
		}))
		defer server.Close()
		sdk := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		chat := NewChatCompletions(&sdk)
		for range 2 {
			res, err := chat.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{CustomProvider: true}, Observer{})
			if err != nil || res.Response.Text != "fallback ok" {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		}
		if !chat.StreamingUnsupported() || len(seenStream) != 3 || !seenStream[0] || seenStream[1] || seenStream[2] {
			t.Fatalf("seenStream=%v unsupported=%t", seenStream, chat.StreamingUnsupported())
		}
		if seenStreamOpts[1] || seenStreamOpts[2] {
			t.Fatalf("non-streaming request included stream_options: %v", seenStreamOpts)
		}
	})

	t.Run("retries streaming without stream_options when gateway rejects stream_options", func(t *testing.T) {
		var seenStreamOpts []bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			_, hasOpts := payload["stream_options"]
			seenStreamOpts = append(seenStreamOpts, hasOpts)
			if hasOpts {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"unknown field stream_options"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-noopts\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"streamed ok\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()
		sdk := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL))
		chat := NewChatCompletions(&sdk)
		for range 2 {
			res, err := chat.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{CustomProvider: true}, Observer{})
			if err != nil || res.Response.Text != "streamed ok" || !res.ReceivedTextDelta {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		}
		if len(seenStreamOpts) != 3 || !seenStreamOpts[0] || seenStreamOpts[1] || seenStreamOpts[2] {
			t.Fatalf("seenStreamOpts=%v, want [true false false]", seenStreamOpts)
		}
	})
}

func TestChatCompletionsFailureModesAndWatchdog(t *testing.T) {
	t.Run("abrupt EOF without finish_reason preserves partial text", func(t *testing.T) {
		stream := &scriptedChatStream{
			chunks: []openai.ChatCompletionChunk{
				{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{Content: "partial"}}}},
			},
		}
		client := &ChatCompletionsClient{
			CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream { return stream },
		}
		res, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{}, Observer{})
		if err == nil || !strings.Contains(err.Error(), "finish reason") || res.StreamedText != "partial" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("length finish_reason maps to incomplete max_output_tokens", func(t *testing.T) {
		stream := &scriptedChatStream{
			chunks: []openai.ChatCompletionChunk{
				{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{Content: "cut off"}, FinishReason: "length"}}},
			},
		}
		client := &ChatCompletionsClient{
			CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream { return stream },
		}
		res, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{}, Observer{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Response.Status != "incomplete" || res.Response.IncompleteReason != "max_output_tokens" {
			t.Fatalf("unexpected response: %+v", res.Response)
		}
		if err := Validate(res.Response); err == nil {
			t.Fatal("Validate accepted truncated length response")
		}
	})

	t.Run("content_filter and refusal fail closed", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			choice openai.ChatCompletionChunkChoice
			want   string
		}{
			{
				name:   "content_filter",
				choice: openai.ChatCompletionChunkChoice{Index: 0, FinishReason: "content_filter"},
				want:   "content filtered",
			},
			{
				name:   "refusal",
				choice: openai.ChatCompletionChunkChoice{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{Refusal: "cannot comply"}, FinishReason: "stop"},
				want:   "cannot comply",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &ChatCompletionsClient{
					CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream {
						return &scriptedChatStream{chunks: []openai.ChatCompletionChunk{{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{tc.choice}}}}
					},
				}
				res, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{}, Observer{})
				if err != nil {
					t.Fatal(err)
				}
				if err := Validate(res.Response); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Validate err=%v want substring %q", err, tc.want)
				}
			})
		}
	})

	t.Run("conflicting tool call ID, invalid index, unsupported type, and legacy function_call fail closed", func(t *testing.T) {
		cases := []struct {
			name   string
			chunks []openai.ChatCompletionChunk
			want   string
		}{
			{
				name: "conflicting tool call ID",
				chunks: []openai.ChatCompletionChunk{
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: 0, ID: "call_1", Type: "function", Function: openai.ChatCompletionChunkChoiceDeltaToolCallFunction{Name: "read_file"}}}}}}},
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: 0, ID: "call_2"}}}}}},
				},
				want: "conflicting streamed tool call identity",
			},
			{
				name: "negative tool call index",
				chunks: []openai.ChatCompletionChunk{
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: -1, ID: "call_1"}}}}}},
				},
				want: "invalid streamed tool call index",
			},
			{
				name: "unsupported tool call type",
				chunks: []openai.ChatCompletionChunk{
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: 0, ID: "call_1", Type: "custom"}}}}}},
				},
				want: "unsupported tool call type",
			},
			{
				name: "legacy function_call",
				chunks: []openai.ChatCompletionChunk{
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{FunctionCall: openai.ChatCompletionChunkChoiceDeltaFunctionCall{Name: "old"}}}}},
				},
				want: "legacy function_call",
			},
			{
				name: "missing function name",
				chunks: []openai.ChatCompletionChunk{
					{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: 0, ID: "call_1", Function: openai.ChatCompletionChunkChoiceDeltaToolCallFunction{Arguments: "{}"}}}}, FinishReason: "tool_calls"}}},
				},
				want: "missing function name",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				client := &ChatCompletionsClient{
					CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream {
						return &scriptedChatStream{chunks: tc.chunks}
					},
				}
				_, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{}, Observer{})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err=%v want substring %q", err, tc.want)
				}
			})
		}
	})

	t.Run("idle watchdog closes stalled stream and returns IdleTimeoutError", func(t *testing.T) {
		stream := &scriptedChatStream{
			chunks: []openai.ChatCompletionChunk{
				{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{Content: "hello"}}}},
			},
			wait: make(chan struct{}),
		}
		client := &ChatCompletionsClient{
			CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream { return stream },
		}
		res, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{IdleTimeout: 20 * time.Millisecond}, Observer{})
		var timeoutErr *IdleTimeoutError
		if !errors.As(err, &timeoutErr) || res.StreamedText != "hello" || !stream.closed.Load() {
			t.Fatalf("res=%+v err=%v closed=%t", res, err, stream.closed.Load())
		}
	})

	t.Run("streaming byte limit stops oversized tool arguments", func(t *testing.T) {
		stream := &scriptedChatStream{
			chunks: []openai.ChatCompletionChunk{
				{ID: "c1", Choices: []openai.ChatCompletionChunkChoice{{Index: 0, Delta: openai.ChatCompletionChunkChoiceDelta{ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{{Index: 0, ID: "call_1", Function: openai.ChatCompletionChunkChoiceDeltaToolCallFunction{Name: "write", Arguments: strings.Repeat("a", 32)}}}}}}},
			},
		}
		client := &ChatCompletionsClient{
			CreateStream: func(context.Context, openai.ChatCompletionNewParams) ChatStream { return stream },
		}
		_, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{MaxResponseBytes: 16}, Observer{})
		var limitErr *ResponseLimitError
		if !errors.As(err, &limitErr) || limitErr.Limit != 16 {
			t.Fatalf("err=%v want ResponseLimitError(16)", err)
		}
	})

	t.Run("non-streaming empty choices fails closed", func(t *testing.T) {
		client := &ChatCompletionsClient{
			CreateCompletion: func(context.Context, openai.ChatCompletionNewParams) (*openai.ChatCompletion, error) {
				return &openai.ChatCompletion{ID: "c1"}, nil
			},
		}
		if _, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("hi")}, Options{}, Observer{}); err == nil {
			t.Fatal("empty choices accepted")
		}
	})
}
