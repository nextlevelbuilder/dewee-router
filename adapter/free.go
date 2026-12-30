package adapter

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

func bindFreeChat(body map[string]any, req contract.ChatRequest, route contract.RouteCandidate, cred host.Credential) error {
	deny := func(code contract.ErrorCode, status int, reason string) error {
		return &contract.TypedError{Code: code, HTTPStatus: status, RouteID: route.RouteID, Operation: route.Operation, Message: reason}
	}
	if route.Connection.APIBase != freeroute.APIBase || !freeroute.IsFreeModel(route.Model) ||
		len(route.Connection.Headers) > 0 || len(cred.ExtraHeaders) > 0 || cred.AuthHeader != "" || cred.AuthScheme != "" {
		return deny(contract.ErrEgressDenied, 403, "invalid free model binding")
	}
	if strings.TrimSpace(cred.BearerToken) == "" {
		return deny(contract.ErrUnauthorized, 401, "free chat requires an credential")
	}
	// Hosted server tools and plug-ins can incur separate charges. Local
	// function tools are executed and authorized by the host.
	for _, tool := range req.Tools {
		if tool.Type != "function" {
			return deny(contract.ErrCapabilityUnsupported, 400, "free chat supports function tools only")
		}
	}
	body["provider"] = freeroute.Preferences()
	return nil
}

// A privacy rewrite can change messages, never the selected target or
// provider constraints. Reject new top-level extensions (e.g. paid plugins).
func checkFreePayload(prep *PreparedRequest) error {
	var payload map[string]json.RawMessage
	var model string
	bad := errors.New("free chat payload no longer matches the approved route")
	if prep.URL != freeroute.APIBase+"/chat/completions" || !freeroute.IsFreeModel(prep.Route.Model) ||
		json.Unmarshal(prep.Body, &payload) != nil || json.Unmarshal(payload["model"], &model) != nil || model != prep.Route.Model {
		return bad
	}
	var provider any
	if json.Unmarshal(payload["provider"], &provider) != nil {
		return bad
	}
	got, _ := json.Marshal(provider)
	want, _ := json.Marshal(freeroute.Preferences())
	if string(got) != string(want) {
		return bad
	}
	for field := range payload {
		switch field {
		case "model", "provider", "messages", "max_tokens", "temperature", "tool_choice", "stream", "stream_options":
		case "tools":
			var tools []contract.ToolDefinition
			if json.Unmarshal(payload[field], &tools) != nil {
				return bad
			}
			for _, tool := range tools {
				if tool.Type != "function" {
					return bad
				}
			}
		default:
			return bad
		}
	}
	return nil
}

func chatHTTPError(resp *http.Response, prep *PreparedRequest) *contract.TypedError {
	if !prep.Route.FreeOnly {
		return classifyHTTPError(resp, prep.SecretsToMask, prep.Route.RouteID, prep.Operation, false)
	}
	// Do not include upstream error text in a shared route's caller response.
	// Explicit provider attribution can distinguish a capacity refusal from
	// the account's shared 429. Never retry when the account is exhausted.
	providerLimited := false
	if resp.StatusCode == http.StatusTooManyRequests && resp.Header.Get("X-RateLimit-Remaining") != "0" {
		var envelope struct {
			Error struct {
				Metadata struct {
					Provider string `json:"provider_name"`
				} `json:"metadata"`
			} `json:"error"`
		}
		raw, truncated, err := ReadBounded(resp.Body, DefaultMaxErrorBodyBytes)
		if err == nil && !truncated && json.Unmarshal(raw, &envelope) == nil {
			name := strings.TrimSpace(envelope.Error.Metadata.Provider)
			providerLimited = name != "" && !strings.EqualFold(name, "openrouter")
		}
	}
	// Reuse the adapter's status taxonomy without passing an error body.
	empty := *resp
	empty.Body = http.NoBody
	out := classifyHTTPError(&empty, nil, prep.Route.RouteID, prep.Operation, false)
	out.ProviderLimited = providerLimited
	out.StopFallback = !freeroute.CanAdvance(resp.StatusCode, resp.Header.Get("Retry-After") != "", providerLimited)
	if out.HTTPStatus < 400 {
		out.HTTPStatus = http.StatusBadGateway
	}
	return out
}

func chatProtocolError(prep *PreparedRequest, partial bool) *contract.TypedError {
	return &contract.TypedError{Code: contract.ErrUnknownOutcome, HTTPStatus: http.StatusBadGateway,
		RouteID: prep.Route.RouteID, Operation: prep.Operation, PartialOutput: partial,
		Message: "chat response was incomplete or ended with an error"}
}

// Treat the wire model as untrusted metadata. Never store an opaque provider
// string, a secret or an inferred model name in the served-model field.
var modelID = regexp.MustCompile(`^([a-zA-Z0-9._-]{1,80}/)?[a-zA-Z0-9._:-]{1,140}$`)

func chatUsage(prep *PreparedRequest, usage *contract.UsageEvent, model string, raw *openAIUsage) bool {
	usage.RequestedModel = prep.Route.Model
	if prep.Route.FreeOnly {
		usage.RequestedModel = freeroute.Alias
	}
	if modelID.MatchString(model) && model != freeroute.FinalModel && model != freeroute.Alias {
		for _, secret := range prep.SecretsToMask {
			if secret != "" && strings.Contains(model, secret) {
				return false
			}
		}
		usage.ServedModel = model
	}
	var cost *float64
	if raw != nil && json.Unmarshal(raw.Cost, &cost) == nil && cost != nil {
		if *cost < 0 || *cost >= float64(math.MaxInt64)/1e6 || (prep.Route.FreeOnly && *cost != 0) {
			return false
		}
		usage.CostMicrosUSD = contract.Int64Ptr(int64(math.Ceil(*cost * 1e6)))
		usage.CostProvenance = contract.CostProvenanceActual
	}
	return true
}

// ApprovedPayload checks the actual serialized request after privacy
// processing and before admission. No alternate routes, provider hints or
// paid plugins may be introduced by a sanitizer.
func ApprovedPayload(prep *PreparedRequest, route contract.RouteCandidate) bool {
	base := strings.TrimRight(route.Connection.APIBase, "/")
	if route.Operation == contract.OperationModelDiscovery {
		return prep.Method == http.MethodGet && prep.URL == base+"/models" && len(prep.Body) == 0
	}
	if prep.Method != http.MethodPost || prep.Operation != route.Operation {
		return false
	}
	if route.FreeOnly {
		return checkFreePayload(prep) == nil && prep.Route.Model == route.Model
	}
	var payload map[string]json.RawMessage
	var model string
	if json.Unmarshal(prep.Body, &payload) != nil || json.Unmarshal(payload["model"], &model) != nil || model != route.Model {
		return false
	}
	for field := range payload {
		switch field {
		case "model", "messages", "max_tokens", "temperature", "tools", "tool_choice", "stream", "stream_options", "input", "encoding_format", "questions", "state":
		default:
			return false
		}
	}
	switch route.Operation {
	case contract.OperationChat, contract.OperationChatStream:
		return prep.URL == base+"/chat/completions"
	case contract.OperationEmbedding:
		return prep.URL == base+"/embeddings"
	case contract.OperationSystemOne:
		return prep.URL == base+"/v1/systemone" || (route.Connection.AdapterFamily == "systemone_clef" && prep.URL == base)
	default:
		return false
	}
}
