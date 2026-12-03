package provider

import (
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

type Protocol string

type Capabilities struct {
	Protocol         Protocol
	PreviousResponse bool
}

const (
	ProtocolResponses       Protocol = "responses"
	ProtocolChatCompletions Protocol = "chat-completions"
)

const DefaultBaseURL = "https://api.openai.com/v1"

func ParseProtocol(value string) (Protocol, error) {
	switch Protocol(value) {
	case "", ProtocolResponses, ProtocolChatCompletions:
		return Protocol(value), nil
	default:
		return "", fmt.Errorf("omit provider_api for automatic selection or set it to %q or %q", ProtocolResponses, ProtocolChatCompletions)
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
	Choices  *ProtocolChoices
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
	options := []option.RequestOption{option.WithAPIKey(connection.APIKey), option.WithBaseURL(connection.BaseURL)}
	if protocol == "" {
		options = append(options, option.WithMaxRetries(0))
	}
	client := openai.NewClient(options...)
	if protocol == ProtocolChatCompletions {
		return NewChatCompletions(&client), nil
	}
	responses := &Client{sdk: &client, customEndpoint: isCustomBaseURL(connection.BaseURL)}
	if protocol == ProtocolResponses {
		return responses, nil
	}
	if connection.Choices == nil {
		connection.Choices = new(ProtocolChoices)
	}
	return &automaticClient{responses: responses, chat: NewChatCompletions(&client), choices: connection.Choices, service: strings.TrimRight(connection.BaseURL, "/")}, nil
}
