package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// OpenAICompatAdapter implements OpenAI-compatible Chat, SSE ChatStream,
// Embeddings and Model Discovery over HTTP.
type OpenAICompatAdapter struct {
	MaxResponseBytes int64
}

// NewOpenAICompatAdapter creates an OpenAI-compatible adapter with safe defaults.
func NewOpenAICompatAdapter() *OpenAICompatAdapter {
	return &OpenAICompatAdapter{MaxResponseBytes: DefaultMaxResponseBytes}
}

func (a *OpenAICompatAdapter) Family() string { return "openai_compat" }

func (a *OpenAICompatAdapter) Supports(op contract.OperationKind) bool {
	switch op {
	case contract.OperationChat, contract.OperationChatStream, contract.OperationEmbedding, contract.OperationModelDiscovery:
		return true
	default:
		return false
	}
}

func (a *OpenAICompatAdapter) PrepareChat(_ context.Context, req contract.ChatRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error) {
	base := strings.TrimRight(strings.TrimSpace(route.Connection.APIBase), "/")
	if base == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  route.Operation,
			Message:    "connection api_base is required",
		}
	}
	model := route.Model
	if model == "" {
		model = req.Model
	}
	if model == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  route.Operation,
			Message:    "model is required for chat",
		}
	}

	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		entry := map[string]any{
			"role":    m.Role,
			"content": m.Content,
		}
		if m.Name != "" {
			entry["name"] = m.Name
		}
		if m.ToolCallID != "" {
			entry["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			tcs := make([]map[string]any, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				tType := tc.Type
				if tType == "" {
					tType = "function"
				}
				tcs = append(tcs, map[string]any{
					"id":   tc.ID,
					"type": tType,
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}
			entry["tool_calls"] = tcs
		}
		msgs = append(msgs, entry)
	}

	bodyMap := map[string]any{
		"model":    model,
		"messages": msgs,
	}
	if req.Stream || route.Operation == contract.OperationChatStream {
		bodyMap["stream"] = true
		bodyMap["stream_options"] = map[string]any{"include_usage": true}
	}
	if req.MaxTokens != nil {
		bodyMap["max_tokens"] = *req.MaxTokens
	}
	if req.Temperature != nil {
		bodyMap["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		bodyMap["tools"] = req.Tools
	}
	if req.ToolChoice != nil {
		bodyMap["tool_choice"] = req.ToolChoice
	}

	if route.FreeOnly {
		if err := bindFreeChat(bodyMap, req, route, cred); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrInternal,
			HTTPStatus: 500,
			RouteID:    route.RouteID,
			Operation:  route.Operation,
			Message:    "failed to encode chat request",
			Cause:      err,
		}
	}
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	if req.Stream || route.Operation == contract.OperationChatStream {
		headers.Set("Accept", "text/event-stream")
	}
	applyCredentialHeaders(headers, route.Connection, cred)

	return &PreparedRequest{
		Method:        http.MethodPost,
		URL:           base + "/chat/completions",
		Headers:       headers,
		Body:          raw,
		SecretsToMask: collectSecretsToMask(cred),
		Route:         route,
		Operation:     route.Operation,
	}, nil
}

func (a *OpenAICompatAdapter) ExecuteChat(ctx context.Context, client *http.Client, prep *PreparedRequest) (*contract.ChatResponse, error) {
	started := time.Now()
	resp, err := doHTTP(ctx, client, prep)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, prep.Operation, false)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, chatHTTPError(resp, prep)
	}
	data, truncated, err := ReadBounded(resp.Body, a.maxBytes())
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, prep.Operation, false)
	}
	if truncated {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  prep.Operation,
			Message:    "upstream chat response exceeded maximum byte limit",
		}
	}

	var wire openAIChatResponse
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  prep.Operation,
			Message:    "failed to decode upstream chat response",
			Cause:      err,
		}
	}

	out := &contract.ChatResponse{
		ID:      wire.ID,
		Model:   wire.Model,
		RouteID: prep.Route.RouteID,
		Usage:   openAIUsageToEvent(wire.Usage, prep, time.Since(started)),
	}
	if wire.Error != nil || len(wire.Choices) == 0 || wire.Choices[0].FinishReason == "error" ||
		(strings.TrimSpace(wire.Choices[0].Message.Content) == "" && len(wire.Choices[0].Message.ToolCalls) == 0) {
		return nil, chatProtocolError(prep, false)
	}
	if !chatUsage(prep, out.Usage, wire.Model, wire.Usage) {
		return nil, chatProtocolError(prep, false)
	}
	if out.Model == "" {
		out.Model = prep.Route.Model
	}
	if len(wire.Choices) > 0 {
		ch := wire.Choices[0]
		out.Content = ch.Message.Content
		out.Thinking = ch.Message.ReasoningContent
		out.FinishReason = ch.FinishReason
		for _, tc := range ch.Message.ToolCalls {
			out.ToolCalls = append(out.ToolCalls, contract.ToolCall{
				ID:        tc.ID,
				Type:      tc.Type,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
	}
	return out, nil
}

func (a *OpenAICompatAdapter) ExecuteChatStream(ctx context.Context, client *http.Client, prep *PreparedRequest, onChunk func(contract.StreamChunk)) (*contract.ChatResponse, error) {
	started := time.Now()
	resp, err := doHTTP(ctx, client, prep)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, prep.Operation, false)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, chatHTTPError(resp, prep)
	}

	var contentBuf, thinkingBuf strings.Builder
	var model, id, finishReason string
	var wireUsage *openAIUsage
	toolCallsByIdx := make(map[int]*contract.ToolCall)
	emitted := false
	complete := false

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, classifyTransportError(ctx, err, prep.Route.RouteID, prep.Operation, emitted)
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			if finishReason == "" || (strings.TrimSpace(contentBuf.String()) == "" && len(toolCallsByIdx) == 0) {
				return nil, chatProtocolError(prep, emitted)
			}
			complete = true
			break
		}
		var ev openAIStreamChunk
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			return nil, &contract.TypedError{
				Code:          contract.ErrUnknownOutcome,
				HTTPStatus:    http.StatusBadGateway,
				RouteID:       prep.Route.RouteID,
				Operation:     prep.Operation,
				PartialOutput: emitted,
				Message:       "malformed SSE chunk from upstream",
				Cause:         err,
			}
		}
		if ev.Error != nil || (len(ev.Choices) > 0 && ev.Choices[0].FinishReason == "error") {
			return nil, chatProtocolError(prep, emitted)
		}
		if ev.ID != "" {
			id = ev.ID
		}
		if ev.Model != "" {
			model = ev.Model
		}
		if ev.Usage != nil {
			wireUsage = ev.Usage
		}
		if len(ev.Choices) > 0 {
			ch := ev.Choices[0]
			if ch.FinishReason != "" {
				finishReason = ch.FinishReason
			}
			var chunk contract.StreamChunk
			if ch.Delta.Content != "" {
				contentBuf.WriteString(ch.Delta.Content)
				chunk.Content = ch.Delta.Content
			}
			if ch.Delta.ReasoningContent != "" {
				thinkingBuf.WriteString(ch.Delta.ReasoningContent)
				chunk.Thinking = ch.Delta.ReasoningContent
			}
			for _, dtc := range ch.Delta.ToolCalls {
				emitted = true
				tc, ok := toolCallsByIdx[dtc.Index]
				if !ok {
					tc = &contract.ToolCall{Type: "function"}
					toolCallsByIdx[dtc.Index] = tc
				}
				if dtc.ID != "" {
					tc.ID = dtc.ID
				}
				if dtc.Type != "" {
					tc.Type = dtc.Type
				}
				if dtc.Function.Name != "" {
					tc.Name += dtc.Function.Name
				}
				if dtc.Function.Arguments != "" {
					tc.Arguments += dtc.Function.Arguments
				}
			}
			if chunk.Content != "" || chunk.Thinking != "" {
				emitted = true
				if onChunk != nil {
					onChunk(chunk)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, prep.Operation, emitted)
	}

	if !complete {
		return nil, chatProtocolError(prep, emitted)
	}
	usage := openAIUsageToEvent(wireUsage, prep, time.Since(started))
	if !chatUsage(prep, usage, model, wireUsage) {
		return nil, chatProtocolError(prep, emitted)
	}
	if onChunk != nil {
		onChunk(contract.StreamChunk{Done: true, FinishReason: finishReason})
	}
	if model == "" {
		model = prep.Route.Model
	}
	var toolCalls []contract.ToolCall
	if len(toolCallsByIdx) > 0 {
		idxs := make([]int, 0, len(toolCallsByIdx))
		for idx := range toolCallsByIdx {
			idxs = append(idxs, idx)
		}
		sort.Ints(idxs)
		for _, idx := range idxs {
			toolCalls = append(toolCalls, *toolCallsByIdx[idx])
		}
	}

	return &contract.ChatResponse{
		ID:           id,
		Model:        model,
		RouteID:      prep.Route.RouteID,
		Content:      contentBuf.String(),
		Thinking:     thinkingBuf.String(),
		ToolCalls:    toolCalls,
		FinishReason: finishReason,
		Usage:        usage,
	}, nil
}

func (a *OpenAICompatAdapter) PrepareEmbedding(_ context.Context, req contract.EmbeddingRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error) {
	base := strings.TrimRight(strings.TrimSpace(route.Connection.APIBase), "/")
	if base == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "connection api_base is required",
		}
	}
	model := route.Model
	if model == "" {
		model = req.Model
	}
	if model == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "model is required for embeddings",
		}
	}
	bodyMap := map[string]any{
		"model": model,
		"input": req.Inputs,
	}
	if req.EncodingFormat != "" {
		bodyMap["encoding_format"] = req.EncodingFormat
	}
	raw, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrInternal,
			HTTPStatus: 500,
			RouteID:    route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "failed to encode embedding request",
			Cause:      err,
		}
	}
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	applyCredentialHeaders(headers, route.Connection, cred)

	return &PreparedRequest{
		Method:        http.MethodPost,
		URL:           base + "/embeddings",
		Headers:       headers,
		Body:          raw,
		SecretsToMask: collectSecretsToMask(cred),
		Route:         route,
		Operation:     contract.OperationEmbedding,
	}, nil
}

func (a *OpenAICompatAdapter) ExecuteEmbedding(ctx context.Context, client *http.Client, prep *PreparedRequest, expectedSpace *contract.EmbeddingSpace) (*contract.EmbeddingResponse, error) {
	started := time.Now()
	resp, err := doHTTP(ctx, client, prep)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationEmbedding, false)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, classifyHTTPError(resp, prep.SecretsToMask, prep.Route.RouteID, contract.OperationEmbedding, false)
	}
	data, truncated, err := ReadBounded(resp.Body, a.maxBytes())
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationEmbedding, false)
	}
	if truncated {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "upstream embedding response exceeded maximum byte limit",
		}
	}

	var wire openAIEmbeddingResponse
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "failed to decode upstream embedding response",
			Cause:      err,
		}
	}
	if len(wire.Data) == 0 {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "upstream returned empty embedding data",
		}
	}

	sort.Slice(wire.Data, func(i, j int) bool { return wire.Data[i].Index < wire.Data[j].Index })
	vectors := make([][]float32, len(wire.Data))
	observedDim := 0
	for i, item := range wire.Data {
		if expectedSpace != nil && expectedSpace.Dimensions > 0 && len(item.Embedding) != expectedSpace.Dimensions {
			return nil, &contract.TypedError{
				Code:       contract.ErrEmbeddingSpaceMismatch,
				HTTPStatus: http.StatusUnprocessableEntity,
				RouteID:    prep.Route.RouteID,
				Operation:  contract.OperationEmbedding,
				Message:    fmt.Sprintf("embedding dimension mismatch: got %d, expected %d", len(item.Embedding), expectedSpace.Dimensions),
			}
		}
		if observedDim == 0 {
			observedDim = len(item.Embedding)
		} else if len(item.Embedding) != observedDim {
			return nil, &contract.TypedError{
				Code:       contract.ErrEmbeddingSpaceMismatch,
				HTTPStatus: http.StatusBadGateway,
				RouteID:    prep.Route.RouteID,
				Operation:  contract.OperationEmbedding,
				Message:    "inconsistent embedding dimensions within upstream batch",
			}
		}
		vec := make([]float32, len(item.Embedding))
		for j, v := range item.Embedding {
			vec[j] = float32(v)
		}
		vectors[i] = vec
	}

	model := wire.Model
	if model == "" {
		model = prep.Route.Model
	}
	space := prep.Route.EmbeddingSpace
	if space == nil && observedDim > 0 {
		space = &contract.EmbeddingSpace{
			AdapterFamily:  a.Family(),
			CanonicalModel: model,
			Dimensions:     observedDim,
		}
	}
	if expectedSpace != nil && (space == nil || !expectedSpace.Compatible(*space)) {
		return nil, &contract.TypedError{
			Code:       contract.ErrEmbeddingSpaceMismatch,
			HTTPStatus: http.StatusUnprocessableEntity,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "upstream embedding space is incompatible with expected_space",
		}
	}

	return &contract.EmbeddingResponse{
		Model:      model,
		RouteID:    prep.Route.RouteID,
		Space:      space,
		Embeddings: vectors,
		Usage:      openAIUsageToEvent(wire.Usage, prep, time.Since(started)),
	}, nil
}

func (a *OpenAICompatAdapter) PrepareSystemOne(_ context.Context, _ contract.SystemOneRequest, route contract.RouteCandidate, _ host.Credential) (*PreparedRequest, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationSystemOne, route.RouteID)
}

func (a *OpenAICompatAdapter) ExecuteSystemOne(_ context.Context, _ *http.Client, prep *PreparedRequest) (*contract.SystemOneResponse, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationSystemOne, prep.Route.RouteID)
}

func (a *OpenAICompatAdapter) PrepareDiscoverModels(_ context.Context, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error) {
	base := strings.TrimRight(strings.TrimSpace(route.Connection.APIBase), "/")
	if base == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  contract.OperationModelDiscovery,
			Message:    "connection api_base is required",
		}
	}
	headers := make(http.Header)
	applyCredentialHeaders(headers, route.Connection, cred)
	return &PreparedRequest{
		Method:        http.MethodGet,
		URL:           base + "/models",
		Headers:       headers,
		SecretsToMask: collectSecretsToMask(cred),
		Route:         route,
		Operation:     contract.OperationModelDiscovery,
	}, nil
}

func (a *OpenAICompatAdapter) ExecuteDiscoverModels(ctx context.Context, client *http.Client, prep *PreparedRequest) ([]contract.ModelDescriptor, error) {
	resp, err := doHTTP(ctx, client, prep)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationModelDiscovery, false)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, classifyHTTPError(resp, prep.SecretsToMask, prep.Route.RouteID, contract.OperationModelDiscovery, false)
	}
	data, truncated, err := ReadBounded(resp.Body, a.maxBytes())
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationModelDiscovery, false)
	}
	if truncated {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationModelDiscovery,
			Message:    "upstream model list exceeded maximum byte limit",
		}
	}

	var wire struct {
		Data []struct {
			ID            string   `json:"id"`
			Name          string   `json:"name"`
			ContextLength *int     `json:"context_length"`
			Capabilities  []string `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationModelDiscovery,
			Message:    "failed to decode upstream model list",
			Cause:      err,
		}
	}
	now := time.Now().UTC()
	out := make([]contract.ModelDescriptor, 0, len(wire.Data))
	for _, m := range wire.Data {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		// Never blindly assume entitlement or unverified operations from /models alone.
		out = append(out, contract.ModelDescriptor{
			ID:              m.ID,
			ProviderID:      prep.Route.Connection.ProviderID,
			DisplayName:     m.Name,
			Limits:          contract.ModelLimits{MaxContextTokens: m.ContextLength},
			Advertised:      true,
			Discovered:      true,
			Entitled:        contract.EntitlementUnknown,
			Implemented:     true,
			Verified:        contract.VerificationUnverified,
			Available:       true,
			DiscoverySource: "upstream_models_api",
			DiscoveredAt:    &now,
		})
	}
	return out, nil
}

func (a *OpenAICompatAdapter) maxBytes() int64 {
	if a.MaxResponseBytes > 0 {
		return a.MaxResponseBytes
	}
	return DefaultMaxResponseBytes
}

func doHTTP(ctx context.Context, client *http.Client, prep *PreparedRequest) (*http.Response, error) {
	var body io.Reader
	if len(prep.Body) > 0 {
		body = bytes.NewReader(prep.Body)
	}
	req, err := http.NewRequestWithContext(ctx, prep.Method, prep.URL, body)
	if err != nil {
		return nil, err
	}
	for k, vals := range prep.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if prep.Route.FreeOnly {
		if err := checkFreePayload(prep); err != nil {
			return nil, fmt.Errorf("%w: free route policy denied request", ErrBlockedDestination)
		}
	}
	// Redirects and transport-level replays must never reuse this credential.
	// In particular, a paid POST can carry an Idempotency-Key header.
	req.GetBody = nil
	pinned := *client
	pinned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return ErrCrossOriginRedirect }
	return pinned.Do(req)
}

func classifyTransportError(ctx context.Context, err error, routeID string, op contract.OperationKind, partial bool) *contract.TypedError {
	if errors.Is(err, ErrBlockedDestination) || errors.Is(err, ErrCrossOriginRedirect) {
		return &contract.TypedError{
			Code:          contract.ErrEgressDenied,
			HTTPStatus:    http.StatusForbidden,
			RouteID:       routeID,
			Operation:     op,
			PartialOutput: partial,
			Message:       "outbound destination blocked by SSRF/redirect policy",
			Cause:         err,
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return &contract.TypedError{
			Code:          contract.ErrCancelled,
			HTTPStatus:    499,
			RouteID:       routeID,
			Operation:     op,
			PartialOutput: partial,
			Message:       "request cancelled",
			Cause:         err,
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &contract.TypedError{
			Code:          contract.ErrTimeout,
			HTTPStatus:    http.StatusGatewayTimeout,
			RouteID:       routeID,
			Operation:     op,
			PartialOutput: partial,
			Message:       "upstream request timed out (outcome unknown)",
			Cause:         err,
		}
	}
	return &contract.TypedError{
		Code:          contract.ErrUnknownOutcome,
		HTTPStatus:    http.StatusBadGateway,
		RouteID:       routeID,
		Operation:     op,
		PartialOutput: partial,
		Message:       "upstream transport failure (outcome unknown)",
		Cause:         err,
	}
}

// classifyHTTPError separates clear pre-execution refusals (which may fall back)
// from non-retryable client/auth errors and unknown outcomes (e.g. 502/504).
func classifyHTTPError(resp *http.Response, _ []string, routeID string, op contract.OperationKind, partial bool) *contract.TypedError {
	// A provider may echo the entire input in its error body. Only expose
	// a stable status and an optional, parsed cooldown.
	code := contract.ErrUnknownOutcome
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		code = contract.ErrUnauthorized
	case http.StatusPaymentRequired:
		code = contract.ErrInsufficientCredit
	case http.StatusForbidden:
		code = contract.ErrForbidden
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
		code = contract.ErrInvalidRequest
	case http.StatusNotFound:
		code = contract.ErrRouteUnknown
	case http.StatusTooManyRequests:
		code = contract.ErrRateLimited
	case http.StatusServiceUnavailable:
		code = contract.ErrUpstreamRefused
	}
	retry := resp.Header.Get("Retry-After")
	return &contract.TypedError{Code: code, HTTPStatus: resp.StatusCode, RouteID: routeID, Operation: op, PartialOutput: partial,
		RetryAfter: ParseRetryAfter(retry), StopFallback: retry != "", Message: fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)}
}

type openAIUsage struct {
	Cost             json.RawMessage `json:"cost"`
	PromptTokens     *int64          `json:"prompt_tokens"`
	CompletionTokens *int64          `json:"completion_tokens"`
	TotalTokens      *int64          `json:"total_tokens"`
}

func openAIUsageToEvent(u *openAIUsage, prep *PreparedRequest, latency time.Duration) *contract.UsageEvent {
	ev := &contract.UsageEvent{
		ProviderID:     prep.Route.Connection.ProviderID,
		ConnectionID:   prep.Route.Connection.ID,
		RouteID:        prep.Route.RouteID,
		Operation:      prep.Operation,
		Model:          prep.Route.Model,
		Unit:           contract.UsageUnitTokens,
		CostProvenance: contract.CostProvenanceUnknown,
		LatencyMS:      latency.Milliseconds(),
	}
	if u != nil {
		if u.PromptTokens != nil {
			ev.InputTokens = contract.Int64Ptr(*u.PromptTokens)
		}
		if u.CompletionTokens != nil {
			ev.OutputTokens = contract.Int64Ptr(*u.CompletionTokens)
		}
		if u.TotalTokens != nil {
			ev.TotalTokens = contract.Int64Ptr(*u.TotalTokens)
		}
	}
	return ev
}

type openAIChatResponse struct {
	Error   any    `json:"error"`
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}

type openAIStreamChunk struct {
	Error   any    `json:"error"`
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}

type openAIEmbeddingResponse struct {
	Model string `json:"model"`
	Data  []struct {
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
	Usage *openAIUsage `json:"usage"`
}
