package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
)

const (
	responsesPathV1 = "/v1/responses"
	chatPathV1      = "/v1/chat/completions"
	noRoute         = `{"error":{"message":"Unknown endpoint: POST /v1/responses"}}`
	chatOK          = `{"id":"chat-1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"hello from chat"}}]}`
	responsesOK     = `{"id":"resp-1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello from responses"}]}]}`
)

func TestAutomaticProtocolRequiresAnExplicitRouteRejection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		chat   bool
	}{
		{"missing route", 404, noRoute, true},
		{"machine readable rejection", 400, `{"error":{"code":"unsupported_endpoint","type":"invalid_request_error"}}`, true},
		{"gateway error string", 200, `{"error":"Unexpected endpoint or method. (POST /v1/responses)"}`, true},
		{"plain routing error", 404, "Cannot POST /v1/responses\n", true},
		{"not implemented", 501, `{"error":{"message":"Responses API is not implemented; use /v1/chat/completions instead."}}`, true},
		{"method rejected", 405, `{"detail":"Method Not Allowed"}`, true},
		{"ambiguous 404", 404, `{"detail":"Not Found"}`, false},
		{"empty 404", 404, "", false},
		{"model not found", 404, `{"error":{"code":"model_not_found","message":"Model not found for /v1/responses"}}`, false},
		{"model code wins over route text", 400, `{"error":{"code":"model_not_found","message":"/v1/responses is not supported"}}`, false},
		{"model param wins over route text", 422, `{"error":{"param":"model","message":"unsupported endpoint"}}`, false},
		{"argument not supported on route", 400, `{"error":{"message":"Tool results are not supported on /v1/responses"}}`, false},
		{"missing continuation", 404, `{"error":{"message":"Response not found: resp_missing"}}`, false},
		{"authentication", 401, noRoute, false},
		{"permission", 403, `{"error":{"message":"streaming is not supported"}}`, false},
		{"rate limited", 429, noRoute, false},
		{"timeout", 408, noRoute, false},
		{"upstream failure", 502, noRoute, false},
		{"conflicting evidence", 404, `{"error":{"code":"unknown_endpoint"},"output":[{"type":"message"}]}`, false},
		{"model named stream", 400, `{"error":{"message":"model stream is not available"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != "POST" || body["model"] != "m" || body["stream"] != true {
					t.Errorf("not a streamed inference: %s %v err=%v", r.Method, body, err)
				}
				if r.URL.Path == chatPathV1 {
					if !strings.Contains(fmt.Sprint(body["messages"]), "actual question") {
						t.Errorf("lost input on fallback: %v", body)
					}
					fmt.Fprint(w, chatOK)
					return
				}
				if body["input"] != "actual question" {
					t.Errorf("not the actual first request: %v", body)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			client, err := Connect(Connection{APIKey: "fixture", BaseURL: s.URL + "/v1"})
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.Infer(t.Context(), Request{Model: "m", Input: UserInput("actual question")}, Options{}, Observer{})
			want := []string{responsesPathV1}
			if tc.chat {
				want = append(want, chatPathV1)
				if err != nil || result.Response.OutputText() != "hello from chat" {
					t.Errorf("fallback text=%q err=%v", result.Response.OutputText(), err)
				}
			} else if apiErr, ok := errors.AsType[*openai.Error](err); !ok || apiErr.StatusCode != tc.status {
				t.Errorf("lost original HTTP error: %v", err)
			} else if raw, readErr := io.ReadAll(apiErr.Response.Body); readErr != nil || string(raw) != tc.body {
				t.Errorf("lost error body: %q err=%v", raw, readErr)
			}
			if !slices.Equal(paths, want) {
				t.Errorf("paths=%v, want %v", paths, want)
			}
		})
	}
}

func TestAutomaticProtocolRemembersOnlySuccessByServiceAndModel(t *testing.T) {
	var seen []string
	var aChats int
	var bResponded bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		seen = append(seen, r.URL.Path+" "+body.Model)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			aChats++
			if aChats == 1 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"message":"unknown field stream_options"}}`)
				return
			}
			if aChats == 3 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":"model_not_found","param":"model","message":"unknown model: stream_options"}}`)
				return
			}
			fmt.Fprint(w, chatOK)
		case r.URL.Path == responsesPathV1 && (body.Model == "A" || bResponded):
			w.WriteHeader(404)
			fmt.Fprint(w, noRoute)
		default:
			if body.Model == "B" {
				bResponded = true
			}
			fmt.Fprint(w, responsesOK)
		}
	}))
	defer s.Close()
	connect := func(root string, choices *ProtocolChoices, pin Protocol) Inference {
		t.Helper()
		client, err := Connect(Connection{BaseURL: s.URL + root, APIKey: "fixture", Protocol: pin, Choices: choices})
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	call := func(client Inference, model, text string, wantPaths ...string) {
		t.Helper()
		seen = nil
		result, err := client.Infer(t.Context(), Request{Model: model, Input: UserInput("hi")}, Options{}, Observer{})
		if (err != nil) != (text == "") || result.Response.OutputText() != text || !slices.Equal(seen, wantPaths) {
			t.Fatalf("text=%q err=%v requests=%v; want text=%q requests=%v", result.Response.OutputText(), err, seen, text, wantPaths)
		}
	}
	choices := new(ProtocolChoices)
	client := connect("/v1", choices, "")
	call(client, "A", "", responsesPathV1+" A", chatPathV1+" A")
	call(client, "A", "hello from chat", responsesPathV1+" A", chatPathV1+" A")
	call(client, "B", "hello from responses", responsesPathV1+" B")
	call(client, "A", "", chatPathV1+" A")
	call(client, "A", "hello from chat", chatPathV1+" A")
	call(connect("/v1/", choices, ""), "A", "hello from chat", chatPathV1+" A")
	call(connect("/other/v1", choices, ""), "A", "hello from responses", "/other/v1/responses A")
	call(connect("/v1", choices, ProtocolResponses), "A", "", responsesPathV1+" A")
	call(connect("/v1", choices, ProtocolChatCompletions), "B", "hello from chat", chatPathV1+" B")
	call(client, "B", "", responsesPathV1+" B")
	call(connect("/v1", nil, ""), "A", "hello from chat", responsesPathV1+" A", chatPathV1+" A")
}

func TestAutomaticProtocolDoesNotResendAStreamOrContinuation(t *testing.T) {
	for _, tc := range []struct{ name, event, text string }{
		{"first SSE error", `{"type":"error","message":"Responses API is not supported"}`, ""},
		{"status then SSE error", `{"type":"response.created"}`, ""},
		{"partial text then SSE error", `{"type":"response.output_text.delta","delta":"partial"}`, "partial"},
		{"idle after headers", "", ""},
		{"cancelled before headers", "", ""},
		{"continuation ID", "", ""},
		{"chat replay over budget", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				if r.URL.Path != responsesPathV1 {
					t.Errorf("unexpected replay to %s", r.URL.Path)
				}
				if tc.event != "" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"error\",\"message\":\"Responses API is not supported\"}\n\n", tc.event)
				} else if tc.name == "idle after headers" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				} else if tc.name == "cancelled before headers" {
					cancel()
					<-r.Context().Done()
				} else {
					w.WriteHeader(404)
					fmt.Fprint(w, noRoute)
				}
			}))
			defer s.Close()
			client, err := Connect(Connection{APIKey: "fixture", BaseURL: s.URL + "/v1"})
			if err != nil {
				t.Fatal(err)
			}
			req := Request{Model: "m", Input: UserInput("hi")}
			opts := Options{}
			switch tc.name {
			case "continuation ID":
				req.PreviousResponseID = "native-history"
			case "chat replay over budget":
				opts.MaxReplayBytes = 4
			case "idle after headers":
				opts.IdleTimeout = 100 * time.Millisecond
			}
			result, err := client.Infer(ctx, req, opts, Observer{})
			if err == nil || count.Load() != 1 || result.StreamedText != tc.text || (tc.event != "") != result.StreamHadEvent {
				t.Fatalf("result=%+v err=%v requests=%d", result, err, count.Load())
			}
			switch tc.name {
			case "cancelled before headers":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", err)
				}
			case "idle after headers":
				if _, ok := errors.AsType[*IdleTimeoutError](err); !ok {
					t.Fatalf("lost idle error: %v", err)
				}
			case "chat replay over budget":
				if !strings.Contains(err.Error(), "context exceeds") {
					t.Fatalf("not a replay budget error: %v", err)
				}
			}
		})
	}
}
