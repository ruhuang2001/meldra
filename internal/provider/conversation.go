package provider

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"meldra/internal/tool"
)

func toolFollowUpInput(output []responses.ResponseOutputItemUnion, toolResults responses.ResponseInputParam) (responses.ResponseInputParam, error) {
	input := make(responses.ResponseInputParam, 0, len(output)+len(toolResults))
	for _, item := range output {
		switch item.Type {
		case "message":
			message := item.AsMessage().ToParam()
			input = append(input, responses.ResponseInputItemUnionParam{OfOutputMessage: &message})
		case "reasoning":
			reasoning := item.AsReasoning().ToParam()
			input = append(input, responses.ResponseInputItemUnionParam{OfReasoning: &reasoning})
		case "function_call":
			call := item.AsFunctionCall().ToParam()
			input = append(input, responses.ResponseInputItemUnionParam{OfFunctionCall: &call})
		case "web_search_call":
			search := item.AsWebSearchCall().ToParam()
			input = append(input, responses.ResponseInputItemUnionParam{OfWebSearchCall: &search})
		default:
			return nil, fmt.Errorf("cannot replay unsupported response output type %q for custom base URL", item.Type)
		}
	}
	return append(input, toolResults...), nil
}

const compactedToolOutput = "[older tool output omitted to fit the custom-provider context budget]"

func compactFunctionOutput(item responses.ResponseInputItemUnionParam) (responses.ResponseInputItemUnionParam, error) {
	output := *item.OfFunctionCallOutput
	output.Output = responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openai.String(compactedToolOutput)}
	replacement := item
	replacement.OfFunctionCallOutput = &output
	_, itemOverride := item.Overrides()
	_, outputOverride := item.OfFunctionCallOutput.Overrides()
	if !itemOverride && !outputOverride && len(item.ExtraFields()) == 0 && len(output.ExtraFields()) == 0 {
		return replacement, nil
	}

	encoded, err := json.Marshal(item)
	if err != nil {
		return replacement, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return replacement, err
	}
	if fields == nil {
		return replacement, errors.New("function output override is not an object")
	}
	fields["output"], _ = json.Marshal(compactedToolOutput)
	encoded, err = json.Marshal(fields)
	if err != nil {
		return replacement, err
	}
	param.SetJSON(encoded, &output)
	return replacement, nil
}

type itemKind uint8

const (
	itemResponses itemKind = iota
	itemMessage
	itemUserImages
	itemAssistantTurn
	itemFunctionCall
	itemToolOutput
	itemToolContent
)

type assistantToolCall struct {
	CallID    string
	Name      string
	Arguments string
}

type Item struct {
	kind   itemKind
	role   string
	text   string
	images []ImageContent
	callID string
	parts  []tool.ContentPart
	calls  []assistantToolCall
	wire   *responses.ResponseInputItemUnionParam
}
type Items []Item

func (i Item) responsesParam() responses.ResponseInputItemUnionParam {
	switch i.kind {
	case itemMessage:
		return responses.ResponseInputItemParamOfMessage(i.text, responses.EasyInputMessageRole(i.role))
	case itemUserImages:
		content := make(responses.ResponseInputMessageContentListParam, 0, 1+len(i.images))
		if i.text != "" {
			content = append(content, responses.ResponseInputContentParamOfInputText(i.text))
		}
		for _, img := range i.images {
			image := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetail(img.Detail))
			image.OfInputImage.ImageURL = param.NewOpt(img.URL)
			content = append(content, image)
		}
		return responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser)
	case itemFunctionCall:
		call := i.calls[0]
		return responses.ResponseInputItemParamOfFunctionCall(call.Arguments, call.CallID, call.Name)
	case itemToolOutput:
		return functionCallOutput(i.callID, i.text)
	case itemToolContent:
		parts := make(responses.ResponseFunctionCallOutputItemListParam, 0, len(i.parts))
		for _, part := range i.parts {
			if part.Image != nil {
				parts = append(parts, responses.ResponseFunctionCallOutputItemUnionParam{
					OfInputImage: &responses.ResponseInputImageContentParam{
						ImageURL: openai.String("data:" + part.Image.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(part.Image.Data)),
					},
				})
			} else {
				parts = append(parts, responses.ResponseFunctionCallOutputItemParamOfInputText(part.Text))
			}
		}
		item := functionCallOutput(i.callID, "")
		item.OfFunctionCallOutput.Output = responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfResponseFunctionCallOutputItemArray: parts}
		return item
	default:
		if i.wire != nil {
			return *i.wire
		}
		return responses.ResponseInputItemUnionParam{}
	}
}

func (i Item) MarshalJSON() ([]byte, error) {
	if i.kind == itemAssistantTurn {
		return json.Marshal(i.chatAssistantParam())
	}
	return json.Marshal(i.responsesParam())
}

func (i Item) chatAssistantParam() openai.ChatCompletionAssistantMessageParam {
	msg := openai.ChatCompletionAssistantMessageParam{}
	if i.text != "" {
		msg.Content = openai.ChatCompletionAssistantMessageParamContentUnion{OfString: openai.String(i.text)}
	}
	for _, call := range i.calls {
		msg.ToolCalls = append(msg.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID: call.CallID,
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
					Name:      call.Name,
					Arguments: call.Arguments,
				},
			},
		})
	}
	return msg
}

func (i Item) isToolOutput() bool {
	return i.kind == itemToolOutput || i.kind == itemToolContent || (i.wire != nil && i.wire.OfFunctionCallOutput != nil)
}

func (i Item) compactToolOutput() (Item, error) {
	if i.kind == itemResponses && i.wire != nil && i.wire.OfFunctionCallOutput != nil {
		compacted, err := compactFunctionOutput(*i.wire)
		if err != nil {
			return Item{}, err
		}
		return Item{kind: itemResponses, wire: &compacted}, nil
	}
	return Item{
		kind:   itemToolOutput,
		callID: i.callID,
		text:   compactedToolOutput,
	}, nil
}

type Input struct {
	text    string
	items   Items
	hasText bool
}

func (in Input) responsesInput() responses.ResponseNewParamsInputUnion {
	if in.items != nil {
		return responses.ResponseNewParamsInputUnion{OfInputItemList: wireItems(in.items)}
	}
	if in.hasText {
		return responses.ResponseNewParamsInputUnion{OfString: openai.String(in.text)}
	}
	return responses.ResponseNewParamsInputUnion{}
}

func UserInput(text string) Input {
	return Input{text: text, hasText: true}
}
func UserItems(text string) Items {
	return MessageItems("user", text)
}
func MessageItems(role, text string) Items {
	return Items{{
		kind: itemMessage,
		role: role,
		text: text,
	}}
}

type ImageContent struct {
	URL    string
	Detail string
}

func UserItemsWithImages(text string, images []ImageContent) (Items, error) {
	copied := make([]ImageContent, 0, len(images))
	for _, img := range images {
		if img.URL == "" {
			return nil, errors.New("image content requires a URL or data URL")
		}
		detail, err := imageDetail(img.Detail)
		if err != nil {
			return nil, err
		}
		copied = append(copied, ImageContent{URL: img.URL, Detail: string(detail)})
	}
	if text == "" && len(copied) == 0 {
		return nil, errors.New("user message requires text or at least one image")
	}
	return Items{{
		kind:   itemUserImages,
		role:   "user",
		text:   text,
		images: copied,
	}}, nil
}

func imageDetail(detail string) (responses.ResponseInputImageDetail, error) {
	switch responses.ResponseInputImageDetail(detail) {
	case "":
		return responses.ResponseInputImageDetailAuto, nil
	case responses.ResponseInputImageDetailLow, responses.ResponseInputImageDetailHigh,
		responses.ResponseInputImageDetailAuto, responses.ResponseInputImageDetailOriginal:
		return responses.ResponseInputImageDetail(detail), nil
	default:
		return "", fmt.Errorf("unsupported image detail %q", detail)
	}
}
func FunctionCall(call OutputItem) Item {
	return Item{kind: itemFunctionCall, calls: []assistantToolCall{{CallID: call.CallID, Name: call.Name, Arguments: call.Arguments}}}
}

func ToolOutput(callID, output string) Item {
	return Item{
		kind:   itemToolOutput,
		callID: callID,
		text:   output,
	}
}

func ToolContent(callID string, content []tool.ContentPart) Item {
	return Item{
		kind:   itemToolContent,
		callID: callID,
		parts:  slices.Clone(content),
	}
}

func ItemsInput(items Items) Input {
	if items == nil {
		items = Items{}
	}
	return Input{items: items}
}
func wireItems(items Items) responses.ResponseInputParam {
	if items == nil {
		return nil
	}
	result := make(responses.ResponseInputParam, len(items))
	for i, item := range items {
		result[i] = item.responsesParam()
	}
	return result
}
func domainItems(items responses.ResponseInputParam) Items {
	if items == nil {
		return nil
	}
	result := make(Items, len(items))
	for i := range items {
		result[i] = Item{kind: itemResponses, wire: &items[i]}
	}
	return result
}
func (p Protocol) itemSize(item Item) (int, error) {
	if p == ProtocolChatCompletions {
		msg, attachment, err := item.chatMessages()
		if err != nil {
			return 0, err
		}
		encoded, err := json.Marshal(msg)
		if err != nil || attachment == nil {
			return len(encoded), err
		}
		image, err := json.Marshal(attachment)
		return len(encoded) + 1 + len(image), err
	}
	encoded, err := json.Marshal(item.responsesParam())
	return len(encoded), err
}

func (p Protocol) BoundInput(items Items, limit int) (Items, int, bool, error) {
	size := 2 + max(0, len(items)-1)
	if p != ProtocolChatCompletions && items == nil {
		size = len("null")
	}
	sizes := make([]int, len(items))
	for index, item := range items {
		itemBytes, err := p.itemSize(item)
		if err != nil {
			return nil, 0, false, fmt.Errorf("measure custom-provider context: %w", err)
		}
		sizes[index] = itemBytes
		size += itemBytes
	}
	if size <= limit {
		return items, size, false, nil
	}
	bounded := slices.Clone(items)
	compacted := false
	for index, item := range bounded {
		if !item.isToolOutput() {
			continue
		}
		replacement, err := item.compactToolOutput()
		if err != nil {
			return nil, 0, compacted, fmt.Errorf("compact custom-provider context: %w", err)
		}
		itemBytes, err := p.itemSize(replacement)
		if err != nil {
			return nil, 0, compacted, fmt.Errorf("measure compacted custom-provider context: %w", err)
		}
		if itemBytes >= sizes[index] {
			continue
		}
		bounded[index] = replacement
		compacted = true
		size += itemBytes - sizes[index]
		if size <= limit {
			return bounded, size, compacted, nil
		}
	}
	return nil, size, compacted, fmt.Errorf("custom-provider context exceeds %d byte limit", limit)
}
func (p Protocol) FollowUp(output []OutputItem, results Items) (Items, error) {
	if p.ReplayReasoning() {
		items := make([]responses.ResponseOutputItemUnion, len(output))
		for i, item := range output {
			items[i] = item.value
		}
		followUp, err := toolFollowUpInput(items, nil)
		if err != nil {
			return nil, err
		}
		return append(domainItems(followUp), results...), nil
	}
	var text string
	var calls []assistantToolCall
	for _, item := range output {
		switch item.Type {
		case "message":
			text += item.Text
		case "function_call":
			calls = append(calls, assistantToolCall{CallID: item.CallID, Name: item.Name, Arguments: item.Arguments})
		case "reasoning":
			continue
		default:
			return nil, fmt.Errorf("cannot replay unsupported response output type %q for custom base URL", item.Type)
		}
	}
	combined := make(Items, 0, 1+len(results))
	if text != "" || len(calls) > 0 {
		combined = append(combined, Item{kind: itemAssistantTurn, text: text, calls: calls})
	}
	return append(combined, results...), nil
}

type OutputItem struct {
	Type      string
	CallID    string
	Name      string
	Arguments string
	Text      string
	value     responses.ResponseOutputItemUnion
}

func outputItem(item responses.ResponseOutputItemUnion) OutputItem {
	call := item.AsFunctionCall()
	return OutputItem{Type: item.Type, CallID: call.CallID, Name: call.Name, Arguments: call.Arguments, value: item}
}
func (item *OutputItem) UnmarshalJSON(data []byte) error {
	var value responses.ResponseOutputItemUnion
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*item = outputItem(value)
	return nil
}

type Response struct {
	ID               string
	Status           string
	Text             string
	ErrorMessage     string
	IncompleteReason string
	Output           []OutputItem
	InputTokens      int64
	OutputTokens     int64
}

func (r *Response) OutputText() string {
	if r == nil {
		return ""
	}
	return r.Text
}
func domainResponse(response *responses.Response) *Response {
	if response == nil {
		return nil
	}
	result := &Response{ID: response.ID, Status: string(response.Status), Text: OutputText(response), ErrorMessage: response.Error.Message,
		IncompleteReason: response.IncompleteDetails.Reason, InputTokens: response.Usage.InputTokens, OutputTokens: response.Usage.OutputTokens}
	for _, item := range response.Output {
		result.Output = append(result.Output, outputItem(item))
	}
	return result
}
func Validate(response *Response) error {
	if response == nil {
		return errors.New("response stream completed without a response")
	}
	if response.Status == "completed" {
		seen := map[string]bool{}
		for _, item := range response.Output {
			if item.Type != "function_call" {
				continue
			}
			if item.CallID == "" || seen[item.CallID] {
				return errors.New("response contains missing or duplicate tool call identity")
			}
			seen[item.CallID] = true
		}
		return nil
	}
	if response.ErrorMessage != "" {
		return fmt.Errorf("response %s: %s", response.Status, response.ErrorMessage)
	}
	if response.IncompleteReason != "" {
		return fmt.Errorf("response %s: %s", response.Status, response.IncompleteReason)
	}
	return fmt.Errorf("response ended with status %q", response.Status)
}

func functionCallOutput(callID, output string) responses.ResponseInputItemUnionParam {
	item := responses.ResponseInputItemParamOfFunctionCallOutput(output)
	item.OfFunctionCallOutput.CallID = openai.String(callID)
	return item
}
