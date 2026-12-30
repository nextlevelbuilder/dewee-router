package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// SystemOneMaxResponseBytes limits the response body to 1 MiB.
const SystemOneMaxResponseBytes int64 = 1 << 20

// SystemOneFraming selects the upstream HTTP envelope for OperationSystemOne.
type SystemOneFraming string

const (
	// FramingTypeSafeJev uses POST {APIBase}/v1/systemone with bare JSON response.
	FramingTypeSafeJev SystemOneFraming = "systemone_jev"
	// FramingCloudflareClef unwraps Cloudflare Workers AI {"success":true,"result":{...}} envelopes.
	FramingCloudflareClef SystemOneFraming = "systemone_clef"
)

// SystemOneAdapter implements native typed System One decision calls.
type SystemOneAdapter struct {
	framing          SystemOneFraming
	MaxResponseBytes int64
}

// NewSystemOneAdapter creates a System One adapter for the given framing family.
func NewSystemOneAdapter(framing SystemOneFraming) *SystemOneAdapter {
	if framing == "" {
		framing = FramingTypeSafeJev
	}
	return &SystemOneAdapter{
		framing:          framing,
		MaxResponseBytes: SystemOneMaxResponseBytes,
	}
}

func (a *SystemOneAdapter) Family() string { return string(a.framing) }

func (a *SystemOneAdapter) Supports(op contract.OperationKind) bool {
	return op == contract.OperationSystemOne
}

func (a *SystemOneAdapter) PrepareChat(_ context.Context, _ contract.ChatRequest, route contract.RouteCandidate, _ host.Credential) (*PreparedRequest, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationChat, route.RouteID)
}

func (a *SystemOneAdapter) ExecuteChat(_ context.Context, _ *http.Client, prep *PreparedRequest) (*contract.ChatResponse, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationChat, prep.Route.RouteID)
}

func (a *SystemOneAdapter) ExecuteChatStream(_ context.Context, _ *http.Client, prep *PreparedRequest, _ func(contract.StreamChunk)) (*contract.ChatResponse, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationChatStream, prep.Route.RouteID)
}

func (a *SystemOneAdapter) PrepareEmbedding(_ context.Context, _ contract.EmbeddingRequest, route contract.RouteCandidate, _ host.Credential) (*PreparedRequest, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationEmbedding, route.RouteID)
}

func (a *SystemOneAdapter) ExecuteEmbedding(_ context.Context, _ *http.Client, prep *PreparedRequest, _ *contract.EmbeddingSpace) (*contract.EmbeddingResponse, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationEmbedding, prep.Route.RouteID)
}

func (a *SystemOneAdapter) PrepareDiscoverModels(_ context.Context, route contract.RouteCandidate, _ host.Credential) (*PreparedRequest, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationModelDiscovery, route.RouteID)
}

func (a *SystemOneAdapter) ExecuteDiscoverModels(_ context.Context, _ *http.Client, prep *PreparedRequest) ([]contract.ModelDescriptor, error) {
	return nil, unsupportedOp(a.Family(), contract.OperationModelDiscovery, prep.Route.RouteID)
}

func (a *SystemOneAdapter) PrepareSystemOne(_ context.Context, req contract.SystemOneRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error) {
	base := strings.TrimRight(strings.TrimSpace(route.Connection.APIBase), "/")
	if base == "" {
		return nil, &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: 400,
			RouteID:    route.RouteID,
			Operation:  contract.OperationSystemOne,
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
			Operation:  contract.OperationSystemOne,
			Message:    "model is required for system_one",
		}
	}

	payload := map[string]any{
		"model":     model,
		"state":     req.State,
		"questions": req.Questions,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrInternal,
			HTTPStatus: 500,
			RouteID:    route.RouteID,
			Operation:  contract.OperationSystemOne,
			Message:    "failed to encode system_one request",
			Cause:      err,
		}
	}

	endpoint := base + "/v1/systemone"
	if a.framing == FramingCloudflareClef {
		endpoint = base
	}
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	applyCredentialHeaders(headers, route.Connection, cred)

	return &PreparedRequest{
		Method:        http.MethodPost,
		URL:           endpoint,
		Headers:       headers,
		Body:          raw,
		SecretsToMask: collectSecretsToMask(cred),
		Route:         route,
		Operation:     contract.OperationSystemOne,
	}, nil
}

func (a *SystemOneAdapter) ExecuteSystemOne(ctx context.Context, client *http.Client, prep *PreparedRequest) (*contract.SystemOneResponse, error) {
	started := time.Now()
	resp, err := doHTTP(ctx, client, prep)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationSystemOne, false)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, classifyHTTPError(resp, prep.SecretsToMask, prep.Route.RouteID, contract.OperationSystemOne, false)
	}

	limit := a.MaxResponseBytes
	if limit <= 0 {
		limit = SystemOneMaxResponseBytes
	}
	data, truncated, err := ReadBounded(resp.Body, limit)
	if err != nil {
		return nil, classifyTransportError(ctx, err, prep.Route.RouteID, contract.OperationSystemOne, false)
	}
	if truncated {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationSystemOne,
			Message:    "system_one response exceeded maximum byte limit (outcome unknown)",
		}
	}

	unwrapped := data
	if a.framing == FramingCloudflareClef {
		var env struct {
			Success bool            `json:"success"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(data, &env); err != nil || !env.Success || len(env.Result) == 0 {
			return nil, &contract.TypedError{
				Code:       contract.ErrUnknownOutcome,
				HTTPStatus: http.StatusBadGateway,
				RouteID:    prep.Route.RouteID,
				Operation:  contract.OperationSystemOne,
				Message:    "failed to unwrap Cloudflare Clef system_one envelope",
				Cause:      err,
			}
		}
		unwrapped = env.Result
	}

	var wire struct {
		Model   string                     `json:"model"`
		Answers map[string]json.RawMessage `json:"answers"`
		Usage   *struct {
			InputTokens  *int64 `json:"input_tokens"`
			OutputTokens *int64 `json:"output_tokens"`
			PromptTokens *int64 `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(unwrapped, &wire); err != nil {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationSystemOne,
			Message:    "failed to decode system_one response",
			Cause:      err,
		}
	}
	if len(wire.Answers) == 0 {
		return nil, &contract.TypedError{
			Code:       contract.ErrUnknownOutcome,
			HTTPStatus: http.StatusBadGateway,
			RouteID:    prep.Route.RouteID,
			Operation:  contract.OperationSystemOne,
			Message:    "system_one response missing answers",
		}
	}

	answers := make(map[string]contract.SystemOneAnswer, len(wire.Answers))
	for id, rawAns := range wire.Answers {
		var ans contract.SystemOneAnswer
		if err := json.Unmarshal(rawAns, &ans); err != nil {
			return nil, &contract.TypedError{
				Code:       contract.ErrUnknownOutcome,
				HTTPStatus: http.StatusBadGateway,
				RouteID:    prep.Route.RouteID,
				Operation:  contract.OperationSystemOne,
				Message:    "failed to decode system_one answer entry",
				Cause:      err,
			}
		}
		ans.Raw = append(json.RawMessage(nil), rawAns...)
		// Backfill canonical fields from TypeSafe Jev native vendor shapes
		// ({"type":"noul","noul":p}, {"type":"score","score":s}, {"type":"choice","choice":c})
		// whether or not "type" was already present on the wire.
		if ans.Value == nil && ans.Probability == nil {
			var vendorShape struct {
				Noul          *float64           `json:"noul"`
				Score         *float64           `json:"score"`
				Choice        *string            `json:"choice"`
				Probabilities map[string]float64 `json:"probabilities"`
			}
			if json.Unmarshal(rawAns, &vendorShape) == nil {
				switch {
				case vendorShape.Noul != nil:
					if ans.Type == "" {
						ans.Type = contract.QuestionNoul
					}
					ans.Probability = vendorShape.Noul
					ans.Value = *vendorShape.Noul >= 0.5
				case vendorShape.Choice != nil:
					if ans.Type == "" {
						ans.Type = contract.QuestionChoice
					}
					ans.Value = *vendorShape.Choice
					if len(ans.Distribution) == 0 {
						ans.Distribution = vendorShape.Probabilities
					}
				case vendorShape.Score != nil:
					if ans.Type == "" {
						ans.Type = contract.QuestionScore
					}
					ans.Value = *vendorShape.Score
					if len(ans.Distribution) == 0 {
						ans.Distribution = vendorShape.Probabilities
					}
				}
			}
		}
		answers[id] = ans
	}

	model := wire.Model
	if model == "" {
		model = prep.Route.Model
	}
	usageEv := &contract.UsageEvent{
		ProviderID:     prep.Route.Connection.ProviderID,
		ConnectionID:   prep.Route.Connection.ID,
		RouteID:        prep.Route.RouteID,
		Operation:      contract.OperationSystemOne,
		Model:          model,
		Unit:           contract.UsageUnitTokens,
		CostProvenance: contract.CostProvenanceUnknown,
		LatencyMS:      time.Since(started).Milliseconds(),
	}
	if wire.Usage != nil {
		switch {
		case wire.Usage.InputTokens != nil:
			usageEv.InputTokens = contract.Int64Ptr(*wire.Usage.InputTokens)
		case wire.Usage.PromptTokens != nil:
			usageEv.InputTokens = contract.Int64Ptr(*wire.Usage.PromptTokens)
		}
		if wire.Usage.OutputTokens != nil {
			usageEv.OutputTokens = contract.Int64Ptr(*wire.Usage.OutputTokens)
		}
	}

	return &contract.SystemOneResponse{
		Model:   model,
		RouteID: prep.Route.RouteID,
		Answers: answers,
		Usage:   usageEv,
	}, nil
}
