package provider

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
)

func chatMessages(instructions string, input Input) ([]openai.ChatCompletionMessageParamUnion, error) {
	messages := make([]openai.ChatCompletionMessageParamUnion, 0, 1+len(input.items))
	if instructions != "" {
		messages = append(messages, openai.SystemMessage(instructions))
	}
	if input.hasText {
		return append(messages, openai.UserMessage(input.text)), nil
	}
	var attachments []openai.ChatCompletionMessageParamUnion
	for _, item := range input.items {
		if !item.isToolOutput() {
			messages = append(messages, attachments...)
			attachments = nil
		}
		message, attachment, err := item.chatMessages()
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
		if attachment != nil {
			attachments = append(attachments, *attachment)
		}
	}
	return append(messages, attachments...), nil
}

func (i Item) chatMessages() (openai.ChatCompletionMessageParamUnion, *openai.ChatCompletionMessageParamUnion, error) {
	var message openai.ChatCompletionMessageParamUnion
	switch i.kind {
	case itemMessage:
		switch i.role {
		case "user":
			message = openai.UserMessage(i.text)
		case "assistant":
			message = openai.AssistantMessage(i.text)
		case "system":
			message = openai.SystemMessage(i.text)
		case "developer":
			message = openai.DeveloperMessage(i.text)
		default:
			return message, nil, fmt.Errorf("unsupported chat completion message role %q", i.role)
		}
	case itemUserImages:
		var parts []openai.ChatCompletionContentPartUnionParam
		if i.text != "" {
			parts = append(parts, openai.TextContentPart(i.text))
		}
		for _, img := range i.images {
			parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: img.URL, Detail: img.Detail}))
		}
		message = openai.UserMessage(parts)
	case itemAssistantTurn, itemFunctionCall:
		assistant := i.chatAssistantParam()
		message.OfAssistant = &assistant
	case itemToolOutput:
		message = openai.ToolMessage(i.text, i.callID)
	case itemToolContent:
		var text []string
		var images []openai.ChatCompletionContentPartUnionParam
		for _, part := range i.parts {
			if img := part.Image; img != nil {
				if len(images) == 0 {
					images = append(images, openai.TextContentPart("Image output from tool call "+i.callID+":"))
				}
				images = append(images, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
					URL: "data:" + img.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(img.Data), Detail: "auto",
				}))
				text = append(text, "[image attached after tool results]")
			} else {
				text = append(text, part.Text)
			}
		}
		message = openai.ToolMessage(strings.Join(text, "\n"), i.callID)
		if len(images) > 0 {
			attachment := openai.UserMessage(images)
			return message, &attachment, nil
		}
	default:
		return message, nil, fmt.Errorf("cannot replay opaque Responses input in Chat Completions")
	}
	return message, nil, nil
}
