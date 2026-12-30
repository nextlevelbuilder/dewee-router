package adapter

import (
	"context"
	"net/http"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// PreparedRequest holds the exact finalized HTTP method, URL, headers and
// serialized body bytes before transmission. Separating Prepare from Execute
// lets router/core run PrivacyEnforcer.InspectPayload on the exact wire bytes
// and substitute sanitized bytes without TOCTOU drift or caller mutation.
type PreparedRequest struct {
	Method        string
	URL           string
	Headers       http.Header
	Body          []byte
	SecretsToMask []string // ephemeral tokens used only to redact upstream error bodies
	Route         contract.RouteCandidate
	Operation     contract.OperationKind
}

// Adapter implements one wire protocol family (e.g. "openai_compat", "systemone_jev",
// "systemone_clef"). Unsupported operations return contract.ErrCapabilityUnsupported.
type Adapter interface {
	Family() string
	Supports(op contract.OperationKind) bool

	PrepareChat(ctx context.Context, req contract.ChatRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error)
	ExecuteChat(ctx context.Context, client *http.Client, prep *PreparedRequest) (*contract.ChatResponse, error)
	ExecuteChatStream(ctx context.Context, client *http.Client, prep *PreparedRequest, onChunk func(contract.StreamChunk)) (*contract.ChatResponse, error)

	PrepareEmbedding(ctx context.Context, req contract.EmbeddingRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error)
	ExecuteEmbedding(ctx context.Context, client *http.Client, prep *PreparedRequest, expectedSpace *contract.EmbeddingSpace) (*contract.EmbeddingResponse, error)

	PrepareSystemOne(ctx context.Context, req contract.SystemOneRequest, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error)
	ExecuteSystemOne(ctx context.Context, client *http.Client, prep *PreparedRequest) (*contract.SystemOneResponse, error)

	PrepareDiscoverModels(ctx context.Context, route contract.RouteCandidate, cred host.Credential) (*PreparedRequest, error)
	ExecuteDiscoverModels(ctx context.Context, client *http.Client, prep *PreparedRequest) ([]contract.ModelDescriptor, error)
}

// applyCredentialHeaders applies host-resolved auth and non-secret connection headers.
func applyCredentialHeaders(h http.Header, conn contract.ConnectionSpec, cred host.Credential) {
	for k, v := range conn.Headers {
		if k != "" && v != "" {
			h.Set(k, v)
		}
	}
	for k, v := range cred.ExtraHeaders {
		if k != "" && v != "" {
			h.Set(k, v)
		}
	}
	if cred.BearerToken != "" {
		headerName := cred.AuthHeader
		if headerName == "" {
			headerName = "Authorization"
		}
		scheme := cred.AuthScheme
		if cred.AuthHeader == "" && scheme == "" {
			scheme = "Bearer"
		}
		if scheme != "" {
			h.Set(headerName, scheme+" "+cred.BearerToken)
		} else {
			h.Set(headerName, cred.BearerToken)
		}
	}
}

func collectSecretsToMask(cred host.Credential) []string {
	var out []string
	if cred.BearerToken != "" {
		out = append(out, cred.BearerToken)
	}
	for _, v := range cred.ExtraHeaders {
		if len(v) >= 8 {
			out = append(out, v)
		}
	}
	return out
}

func unsupportedOp(family string, op contract.OperationKind, routeID string) error {
	return &contract.TypedError{
		Code:       contract.ErrCapabilityUnsupported,
		HTTPStatus: 400,
		RouteID:    routeID,
		Operation:  op,
		Message:    "adapter " + family + " does not support operation " + string(op),
	}
}
