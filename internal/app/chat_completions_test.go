package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"meldra/internal/provider"
)

func TestConfigProviderAPIRoundTripAndEnvOverride(t *testing.T) {
	t.Setenv(ProviderAPIEnv, "")
	defaults, err := effectiveSettings(Settings{})
	if err != nil || defaults.ProviderAPI != "" {
		t.Fatalf("default provider_api = %q, err=%v", defaults.ProviderAPI, err)
	}
	paths, err := ConfigPathsForHome(filepath.Join(t.TempDir(), "meldra-home"))
	if err != nil {
		t.Fatal(err)
	}
	if err := InitializeConfig(paths); err != nil {
		t.Fatal(err)
	}
	for _, save := range []bool{false, true} {
		if save {
			if err := SaveConfig(paths, Config{Model: "local"}); err != nil {
				t.Fatal(err)
			}
		}
		loaded, err := LoadSettings(paths)
		if err != nil || loaded.ProviderAPI != "" || ConfigShowData(paths, loaded).ProviderAPI != "auto" {
			t.Fatalf("generated config pinned provider_api = %q, error %v", loaded.ProviderAPI, err)
		}
	}
	cfg := Config{
		Model:                "local-chat",
		BaseURL:              "http://127.0.0.1:8080/v1",
		ProviderAPI:          string(provider.ProtocolChatCompletions),
		AllowInsecureBaseURL: true,
	}
	if err := SaveConfig(paths, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProviderAPI != string(provider.ProtocolChatCompletions) {
		t.Fatalf("loaded ProviderAPI = %q, want %q", loaded.ProviderAPI, provider.ProtocolChatCompletions)
	}

	settings, err := LoadSettings(paths)
	if err != nil {
		t.Fatal(err)
	}
	settings, err = effectiveSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	formatted := FormatConfigShow(ConfigShowData(paths, settings))
	if !strings.Contains(formatted, "provider_api=chat-completions\n") {
		t.Fatalf("FormatConfigShow missing provider_api:\n%s", formatted)
	}

	t.Setenv(ProviderAPIEnv, "responses")
	overridden, err := effectiveSettings(Settings{ProviderAPI: "chat-completions"})
	if err != nil || overridden.ProviderAPI != "responses" {
		t.Fatalf("env override = %q err=%v", overridden.ProviderAPI, err)
	}

	t.Setenv(ProviderAPIEnv, "unsupported")
	if _, err := effectiveSettings(Settings{}); err == nil {
		t.Fatal("invalid MELDRA_PROVIDER_API was accepted")
	}

	if err := SaveConfig(paths, Config{ProviderAPI: "unsupported"}); err == nil {
		t.Fatal("SaveConfig accepted invalid provider_api")
	}
	if _, err := parseConfigTOML("provider_api = \"unsupported\"\n"); err == nil {
		t.Fatal("parseConfigTOML accepted invalid provider_api")
	}
	if _, err := parseConfigTOML("provider_api = \"responses\"\nprovider_api = \"chat-completions\"\n"); err == nil {
		t.Fatal("parseConfigTOML accepted duplicate provider_api")
	}
}

func TestChatCompletionsRuntimeToolLoopSessionAndResume(t *testing.T) {
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected endpoint %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, hasPrev := payload["previous_response_id"]; hasPrev {
			t.Errorf("chat completions request included previous_response_id: %v", payload)
		}
		requests = append(requests, payload)
		w.Header().Set("Content-Type", "text/event-stream")
		switch len(requests) {
		case 1:
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn1-a\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"chat-fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_read_1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"note.txt\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn1-a\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"chat-fixture\",\"choices\":[],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":10,\"total_tokens\":40}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		case 2:
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn1-b\",\"object\":\"chat.completion.chunk\",\"created\":2,\"model\":\"chat-fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Read CHAT_FIXTURE.\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn1-b\",\"object\":\"chat.completion.chunk\",\"created\":2,\"model\":\"chat-fixture\",\"choices\":[],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":5,\"total_tokens\":55}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn2\",\"object\":\"chat.completion.chunk\",\"created\":3,\"model\":\"chat-fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Follow-up confirmed.\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-turn2\",\"object\":\"chat.completion.chunk\",\"created\":3,\"model\":\"chat-fixture\",\"choices\":[],\"usage\":{\"prompt_tokens\":60,\"completion_tokens\":4,\"total_tokens\":64}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer server.Close()

	home := filepath.Join(t.TempDir(), "meldra-home")
	paths, err := ConfigPathsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "note.txt"), []byte("CHAT_FIXTURE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := Settings{
		Model:                "chat-fixture",
		BaseURL:              server.URL + "/v1",
		ProviderAPI:          string(provider.ProtocolChatCompletions),
		AllowInsecureBaseURL: true,
		APIKey:               "test-key",
	}
	var out bytes.Buffer
	runtime, err := newChatRuntime(t.Context(), paths, settings, ChatOptions{Workspace: wsDir, Mode: ModePlan}, func(root string, auto bool) (*Workspace, error) {
		w, _ := testWorkspace(t, root, "", auto)
		return w, nil
	}, userMessages("Read note.txt", "Summarize what you found"), &out)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.mcp.close()
	if runtime.agent.capabilities().PreviousResponse {
		t.Fatal("chat completions runtime must use stateless customProvider history")
	}
	if err := runtime.agent.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	if got := out.String(); !strings.Contains(got, "Read CHAT_FIXTURE.") || !strings.Contains(got, "Follow-up confirmed.") {
		t.Fatalf("unexpected output: %q", got)
	}
	turn2Wire, _ := json.Marshal(requests[1]["messages"])
	if !strings.Contains(string(turn2Wire), "call_read_1") || !strings.Contains(string(turn2Wire), "CHAT_FIXTURE") {
		t.Fatalf("tool follow-up missing tool call or result: %s", turn2Wire)
	}
	turn3Wire, _ := json.Marshal(requests[2]["messages"])
	if !strings.Contains(string(turn3Wire), "Read CHAT_FIXTURE.") {
		t.Fatalf("follow-up turn did not reconstruct prior assistant message: %s", turn3Wire)
	}
	loadedSession, err := runtime.store.Load(runtime.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedSession.PreviousResponseID != "" {
		t.Fatalf("chat completions saved non-empty PreviousResponseID %q", loadedSession.PreviousResponseID)
	}
	db := openTaskDB(t, paths)
	runs, err := db.Runs(t.Context(), runtime.session.ID)
	if err != nil || len(runs) == 0 {
		t.Fatalf("runs: %v err=%v", runs, err)
	}
	if runs[0].Config.ProviderAPI != string(provider.ProtocolChatCompletions) {
		t.Fatalf("run config ProviderAPI = %q, want %q", runs[0].Config.ProviderAPI, provider.ProtocolChatCompletions)
	}
	loadedSession.PreviousResponseID = "resp_from_responses_session"
	if err := runtime.store.Save(loadedSession); err != nil {
		t.Fatal(err)
	}
	resumed, err := newChatRuntime(t.Context(), paths, settings, ChatOptions{Resume: loadedSession.ID, Mode: ModePlan}, func(root string, auto bool) (*Workspace, error) {
		w, _ := testWorkspace(t, root, "", auto)
		return w, nil
	}, userMessages("Continue on chat completions"), &out)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.mcp.close()
	if err := resumed.agent.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 4 {
		t.Fatalf("resumed request count = %d, want 4", len(requests))
	}
}

func TestMCPSamplingOverChatCompletions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected sampling path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			Messages []struct{ Role, Content string }
			Limit    int `json:"max_completion_tokens"`
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Limit != 16 || len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[0].Content != "Be short" || req.Messages[1].Content != "hello" {
			t.Errorf("unexpected sampling request: %+v, err=%v", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-sample","object":"chat.completion","created":1,"model":"sample-model","choices":[{"index":0,"message":{"role":"assistant","content":"truncated answer"},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	defer server.Close()

	home := filepath.Join(t.TempDir(), "meldra-home")
	t.Setenv(MeldraHomeEnv, home)
	t.Setenv("OPENAI_API_KEY", "sample-key")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_MODEL", "")
	t.Setenv(ProviderAPIEnv, "")
	paths, err := ConfigPathsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(paths, Config{
		Model:                "sample-model",
		BaseURL:              server.URL + "/v1",
		ProviderAPI:          string(provider.ProtocolChatCompletions),
		AllowInsecureBaseURL: true,
	}); err != nil {
		t.Fatal(err)
	}

	ws, _ := testWorkspace(t, t.TempDir(), "", true)
	ws.SetApprovalFunc(func(context.Context, ApprovalRequest) bool { return true })
	res, err := ws.sampleMCP(t.Context(), "fixture-server", &mcp.CreateMessageParams{
		MaxTokens:    16,
		SystemPrompt: "Be short",
		Messages:     []*mcp.SamplingMessage{{Role: "user", Content: &mcp.TextContent{Text: "hello"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "maxTokens" {
		t.Fatalf("StopReason = %q, want maxTokens", res.StopReason)
	}
	text, ok := res.Content.(*mcp.TextContent)
	if !ok || text.Text != "truncated answer" {
		t.Fatalf("unexpected sampling content: %#v", res.Content)
	}
}
