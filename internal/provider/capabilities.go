package provider

import (
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

type Protocol string

const (
	ProtocolResponses       Protocol = "responses"
	ProtocolChatCompletions Protocol = "chat-completions"
)

const DefaultBaseURL = "https://api.openai.com/v1"

func ParseProtocol(value string) (Protocol, error) {
	switch Protocol(value) {
	case "", ProtocolResponses:
		return ProtocolResponses, nil
	case ProtocolChatCompletions:
		return ProtocolChatCompletions, nil
	default:
		return "", fmt.Errorf("provider_api must be %q or %q", ProtocolResponses, ProtocolChatCompletions)
	}
}

func isCustomBaseURL(baseURL string) bool {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return baseURL != "" && !strings.EqualFold(baseURL, DefaultBaseURL)
}

type Connection struct {
	APIKey   string
	BaseURL  string
	Protocol Protocol
}

func (p Protocol) ReplayReasoning() bool { return p == ProtocolResponses || p == "" }

func Connect(connection Connection) (Inference, error) {
	protocol, err := ParseProtocol(string(connection.Protocol))
	if err != nil {
		return nil, err
	}
	if connection.BaseURL == "" {
		connection.BaseURL = DefaultBaseURL
	}
	client := openai.NewClient(option.WithAPIKey(connection.APIKey), option.WithBaseURL(connection.BaseURL))
	if protocol == ProtocolChatCompletions {
		return NewChatCompletions(&client), nil
	}
	return &Client{sdk: &client, customEndpoint: isCustomBaseURL(connection.BaseURL)}, nil
}
