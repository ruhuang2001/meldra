package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/openai/openai-go/v3"
)

type ProtocolChoices struct {
	mu       sync.Mutex
	selected map[serviceModel]Protocol
}

type serviceModel struct{ service, model string }

func (c *ProtocolChoices) lookup(key serviceModel) Protocol {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.selected[key]
}

func (c *ProtocolChoices) remember(key serviceModel, protocol Protocol) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.selected == nil {
		c.selected = make(map[serviceModel]Protocol)
	}
	c.selected[key] = protocol
}

type automaticClient struct {
	responses *Client
	chat      *ChatCompletionsClient
	choices   *ProtocolChoices
	service   string
}

func (c *automaticClient) Capabilities(model string) Capabilities {
	if c.choices.lookup(serviceModel{c.service, model}) == ProtocolChatCompletions {
		return c.chat.Capabilities(model)
	}
	return c.responses.Capabilities(model)
}

func (c *automaticClient) Infer(ctx context.Context, req Request, opts Options, observer Observer) (Result, error) {
	key := serviceModel{c.service, req.Model}
	switch c.choices.lookup(key) {
	case ProtocolResponses:
		return c.responses.Infer(ctx, req, opts, observer)
	case ProtocolChatCompletions:
		return c.chat.Infer(ctx, req, opts, observer)
	}
	protocol := ProtocolResponses
	result, err := c.responses.Infer(ctx, req, opts, observer)
	if err != nil {
		if ctx.Err() != nil || req.PreviousResponseID != "" || result.StreamHadEvent || result.Response != nil || result.StreamedText != "" || !responsesEndpointRejected(err) {
			return result, err
		}
		protocol = ProtocolChatCompletions
		if opts.MaxReplayBytes > 0 {
			items := req.Input.items
			if req.Input.hasText {
				items = UserItems(req.Input.text)
			}
			bounded, _, _, err := protocol.BoundInput(items, opts.MaxReplayBytes)
			if err != nil {
				return Result{}, err
			}
			req.Input = ItemsInput(bounded)
		}
		opts.singleAttempt = true
		result, err = c.chat.Infer(ctx, req, opts, observer)
	}
	if err == nil && ctx.Err() == nil && successfulInference(result.Response) {
		c.choices.remember(key, protocol)
	}
	return result, err
}

func successfulInference(r *Response) bool {
	if Validate(r) != nil {
		return false
	}
	output := r.Text != ""
	for _, item := range r.Output {
		if item.Type == "function_call" {
			if r.ID == "" {
				return false
			}
			output = true
		}
	}
	return output
}

const (
	routeDetailLimit = 4096
	responsesPath    = `(?:post )?/(?:v1/)?responses/?`
	responsesTarget  = `(?:the )?(?:(?:openai )?responses api(?: endpoint)?|responses endpoint|` + responsesPath + `(?: endpoint)?|(?:endpoint|route) ` + responsesPath + `)`
)

var rejectedRoute = regexp.MustCompile(`^(?:` + strings.Join([]string{
	`(?:unknown|unrecognized|unsupported|invalid|unexpected) (?:api )?(?:route|endpoint|endpoint or method)(?: ` + responsesPath + `)?`,
	`(?:invalid url|cannot post|(?:route|endpoint) not found|no (?:matching )?route (?:for|matches)) ` + responsesPath,
	`(?:route|endpoint) not found`,
	responsesTarget + ` (?:is )?(?:not (?:found|supported|implemented)|unsupported|unimplemented|does not exist)(?: (?:on|by) this (?:server|provider))?`,
	`this (?:server|provider|model) does not support ` + responsesTarget,
}, `|`) + `)(?:[.;,] (?:please )?use /(?:v1/)?chat/completions(?: instead)?)?$`)

var routePunctuation = strings.NewReplacer(". (", " ", ":", " ", "(", " ", ")", " ", "'", "", `"`, "", "`", "")

var errResponsesEndpointUnsupported = errors.New("provider does not support the Responses endpoint")

func responsesEndpointRejected(err error) bool {
	if errors.Is(err, errResponsesEndpointUnsupported) {
		return true
	}
	e, ok := errors.AsType[*openai.Error](err)
	if !ok {
		return false
	}
	switch e.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity, http.StatusNotImplemented:
	default:
		return false
	}
	if e.Response == nil || e.Response.Body == nil {
		return false
	}
	if final := e.Response.Request; final != nil && e.Request != nil && (final.Method != e.Request.Method || final.URL.Path != e.Request.URL.Path) {
		return false
	}
	body := e.Response.Body
	raw, err := io.ReadAll(io.LimitReader(body, routeDetailLimit+1))
	e.Response.Body = &prefixedReadCloser{Reader: io.MultiReader(bytes.NewReader(raw), body), Closer: body}
	if err != nil || len(raw) > routeDetailLimit {
		return false
	}
	return rejectedRouteBody(raw, e.StatusCode)
}

func rejectedRouteBody(raw []byte, status int) bool {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return status != http.StatusOK && routeMessageMatches(string(raw), false, status)
	}
	if len(envelope) != 1 {
		return false
	}
	detail := envelope["error"]
	if len(detail) == 0 && status != http.StatusOK {
		detail = envelope["detail"]
		if len(detail) == 0 {
			detail = envelope["message"]
		}
	}
	if len(detail) != 0 && detail[0] == '"' {
		var message string
		return json.Unmarshal(detail, &message) == nil && routeMessageMatches(message, false, status)
	}
	var e struct{ Code, Type, Message, Param string }
	if json.Unmarshal(detail, &e) != nil {
		return false
	}
	if e.Param != "" && e.Param != "endpoint" && e.Param != "path" && e.Param != "route" {
		return false
	}
	routeCode := false
	for _, tag := range []string{e.Code, e.Type} {
		switch strings.ToLower(tag) {
		case "unsupported_endpoint", "unknown_endpoint", "endpoint_not_found", "route_not_found", "unknown_route":
			routeCode = true
		case "", "invalid_request_error", "invalid_request", "invalid_url", "bad_request", "not_found", "not_found_error", "unsupported", "not_implemented", "method_not_allowed":
		default:
			return false
		}
	}
	return routeMessageMatches(e.Message, routeCode, status)
}

func routeMessageMatches(message string, routeCode bool, status int) bool {
	message = routePunctuation.Replace(strings.ToLower(message))
	message = strings.TrimRight(strings.Join(strings.Fields(message), " "), ".!")
	switch message {
	case "", "not found", "not supported", "not implemented":
		return routeCode
	case "method not allowed":
		return status == http.StatusMethodNotAllowed
	}
	return rejectedRoute.MatchString(message)
}
