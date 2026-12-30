// Package contract defines versioned, storage-agnostic inference, catalog,
// routing, usage and error contracts shared by Dewee Router OSS, Dewee Gateway
// and standalone consumers.
package contract

import (
	"encoding/json"
	"fmt"
	"time"
)

// ContractVersion identifies the wire and Go contract revision.
const ContractVersion = "v1alpha1"

// OperationKind enumerates supported and reserved inference operations.
// Model-less and service-only operations (such as search) are first-class.
type OperationKind string

const (
	OperationChat            OperationKind = "chat"
	OperationChatStream      OperationKind = "chat_stream"
	OperationEmbedding       OperationKind = "embedding"
	OperationSystemOne       OperationKind = "system_one"
	OperationModelDiscovery  OperationKind = "model_discovery"
	OperationTTS             OperationKind = "tts"
	OperationSTT             OperationKind = "stt"
	OperationImageGeneration OperationKind = "image_generation"
	OperationVideoGeneration OperationKind = "video_generation"
	OperationAudioGeneration OperationKind = "audio_generation"
	OperationOCR             OperationKind = "ocr"
	OperationRerank          OperationKind = "rerank"
	OperationSearch          OperationKind = "search"
	OperationModeration      OperationKind = "moderation"
	OperationRealtime        OperationKind = "realtime"
)

// EntitlementStatus distinguishes verified entitlement from unknown or denied states.
type EntitlementStatus string

const (
	EntitlementUnknown  EntitlementStatus = "unknown"
	EntitlementEntitled EntitlementStatus = "entitled"
	EntitlementDenied   EntitlementStatus = "denied"
)

// VerificationLevel distinguishes static claims from fixture or live-smoke proof.
type VerificationLevel string

const (
	VerificationUnverified VerificationLevel = "unverified"
	VerificationFixture    VerificationLevel = "fixture"
	VerificationLiveSmoke  VerificationLevel = "live_smoke"
)

// ProviderClass classifies how a provider is reached and billed.
type ProviderClass string

const (
	ProviderClassDirectAPI    ProviderClass = "direct_api"
	ProviderClassAggregator   ProviderClass = "aggregator"
	ProviderClassSubscription ProviderClass = "subscription"
	ProviderClassLocal        ProviderClass = "local"
	ProviderClassCloudManaged ProviderClass = "cloud_managed"
	ProviderClassNativeCLI    ProviderClass = "native_runtime"
)

// ProviderDefinition describes static protocol metadata for a provider family.
// It never carries customer secrets.
type ProviderDefinition struct {
	ID                  string          `json:"id"`
	DisplayName         string          `json:"display_name"`
	Class               ProviderClass   `json:"class"`
	AdapterFamily       string          `json:"adapter_family"` // e.g. "openai_compat", "systemone_jev", "systemone_clef"
	DefaultAPIBase      string          `json:"default_api_base,omitempty"`
	SupportedOperations []OperationKind `json:"supported_operations"`
	RequiresModelID     bool            `json:"requires_model_id"`
	RequiresAPIKey      bool            `json:"requires_api_key"`
}

// ConnectionSpec identifies an authorized provider connection without embedding
// raw secret material. The host resolves secrets per attempt via CredentialRef.
type ConnectionSpec struct {
	Source            FundingSource     `json:"source"`
	OwnerID           string            `json:"owner_id,omitempty"`
	ID                string            `json:"id"`
	ProviderID        string            `json:"provider_id"`
	Class             ProviderClass     `json:"class,omitempty"`
	AdapterFamily     string            `json:"adapter_family"`
	APIBase           string            `json:"api_base"`
	Region            string            `json:"region,omitempty"`
	AccountID         string            `json:"account_id,omitempty"`
	CredentialRef     string            `json:"credential_ref,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"` // non-secret headers only (e.g. HTTP-Referer, X-Title)
	AllowPrivateHosts bool              `json:"allow_private_hosts,omitempty"`
	// LocalProcessingDeclared records whether the operator explicitly verified
	// local processing. A loopback/private URL alone does NOT imply local processing.
	LocalProcessingDeclared bool `json:"local_processing_declared,omitempty"`
}

// EmbeddingSpace uniquely identifies a vector space so incompatible vectors are
// never mixed or fallen back across spaces.
type EmbeddingSpace struct {
	AdapterFamily  string `json:"adapter_family"`
	CanonicalModel string `json:"canonical_model"`
	Dimensions     int    `json:"dimensions"`
	Metric         string `json:"metric,omitempty"` // e.g. "cosine"
}

// Compatible reports whether two embedding spaces can safely share an index or fallback.
func (s EmbeddingSpace) Compatible(other EmbeddingSpace) bool {
	if s.Dimensions <= 0 || other.Dimensions <= 0 {
		return false
	}
	if s.Dimensions != other.Dimensions {
		return false
	}
	if s.CanonicalModel == "" || other.CanonicalModel == "" || s.CanonicalModel != other.CanonicalModel {
		return false
	}
	if s.AdapterFamily != "" && other.AdapterFamily != "" && s.AdapterFamily != other.AdapterFamily {
		return false
	}
	if s.Metric != "" && other.Metric != "" && s.Metric != other.Metric {
		return false
	}
	return true
}

// ModelLimits captures optional model constraints; nil/0 values mean unknown, not unlimited.
type ModelLimits struct {
	MaxContextTokens *int `json:"max_context_tokens,omitempty"`
	MaxOutputTokens  *int `json:"max_output_tokens,omitempty"`
	MaxBatchSize     *int `json:"max_batch_size,omitempty"`
	MaxInputBytes    *int `json:"max_input_bytes,omitempty"`
}

// ModelDescriptor separates advertised, discovered, entitled, implemented,
// verified and available states independently.
type ModelDescriptor struct {
	ID               string            `json:"id"`
	CanonicalID      string            `json:"canonical_id,omitempty"`
	ProviderID       string            `json:"provider_id"`
	DisplayName      string            `json:"display_name,omitempty"`
	Operations       []OperationKind   `json:"operations"`
	InputModalities  []string          `json:"input_modalities,omitempty"`
	OutputModalities []string          `json:"output_modalities,omitempty"`
	Limits           ModelLimits       `json:"limits,omitempty"`
	EmbeddingSpace   *EmbeddingSpace   `json:"embedding_space,omitempty"`
	Advertised       bool              `json:"advertised"`
	Discovered       bool              `json:"discovered"`
	Entitled         EntitlementStatus `json:"entitled"`
	Implemented      bool              `json:"implemented"`
	Verified         VerificationLevel `json:"verified"`
	Available        bool              `json:"available"`
	Deprecated       bool              `json:"deprecated,omitempty"`
	RetiredAt        *time.Time        `json:"retired_at,omitempty"`
	DiscoverySource  string            `json:"discovery_source,omitempty"`
	DiscoveredAt     *time.Time        `json:"discovered_at,omitempty"`
	PricingRef       string            `json:"pricing_ref,omitempty"`
}

// RouteCandidate is one host-permitted execution target inside a RoutePlan.
type RouteCandidate struct {
	// FreeOnly binds this candidate to the strict dewee/free chat policy.
	FreeOnly       bool            `json:"free_only,omitempty"`
	RouteID        string          `json:"route_id"`
	Connection     ConnectionSpec  `json:"connection"`
	Model          string          `json:"model,omitempty"`
	Operation      OperationKind   `json:"operation"`
	EmbeddingSpace *EmbeddingSpace `json:"embedding_space,omitempty"`
	Timeout        time.Duration   `json:"timeout,omitempty"`
	// NonIdempotent marks calls that must never be retried or fallen back on ambiguous errors.
	NonIdempotent bool `json:"non_idempotent,omitempty"`
	// Deprecated: v0.1 rejects cross-source plans even if this flag is set.
	AllowCrossBillingFallback bool `json:"allow_cross_billing_fallback,omitempty"`
}

// RoutePlan carries the host-approved ordered candidate list and ceilings.
// Gateway chooses permitted candidates; Router executes strictly within them.
type RoutePlan struct {
	Candidates  []RouteCandidate `json:"candidates"`
	MaxAttempts int              `json:"max_attempts,omitempty"` // <= 0 defaults to len(Candidates)
	// AllowCache opts this call into the host/core scope-safe cache (default false).
	AllowCache bool `json:"allow_cache,omitempty"`
}

// Message represents a chat conversation turn.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Thinking   string     `json:"thinking,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ToolDefinition declares a model-callable function schema.
type ToolDefinition struct {
	Type     string             `json:"type"` // "function"
	Function ToolFunctionSchema `json:"function"`
}

// ToolFunctionSchema describes a callable tool's name, description and JSON schema parameters.
type ToolFunctionSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ToolCall represents a tool invocation returned by a model.
type ToolCall struct {
	ID        string `json:"id"`
	Type      string `json:"type,omitempty"` // "function"
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatRequest is the normalized input for OperationChat and OperationChatStream.
type ChatRequest struct {
	Model       string           `json:"model,omitempty"`
	Messages    []Message        `json:"messages"`
	Tools       []ToolDefinition `json:"tools,omitempty"`
	MaxTokens   *int             `json:"max_tokens,omitempty"`
	Temperature *float64         `json:"temperature,omitempty"`
	ToolChoice  any              `json:"tool_choice,omitempty"`
	Stream      bool             `json:"stream,omitempty"`
	Metadata    map[string]any   `json:"metadata,omitempty"`
}

// ChatResponse is the normalized output for chat completions.
type ChatResponse struct {
	ID           string      `json:"id,omitempty"`
	Model        string      `json:"model"`
	RouteID      string      `json:"route_id,omitempty"`
	Content      string      `json:"content"`
	Thinking     string      `json:"thinking,omitempty"`
	ToolCalls    []ToolCall  `json:"tool_calls,omitempty"`
	FinishReason string      `json:"finish_reason,omitempty"`
	Usage        *UsageEvent `json:"usage,omitempty"`
	Cached       bool        `json:"cached,omitempty"`
}

// StreamChunk represents one incremental SSE/streaming frame.
type StreamChunk struct {
	Content      string      `json:"content,omitempty"`
	Thinking     string      `json:"thinking,omitempty"`
	ToolCalls    []ToolCall  `json:"tool_calls,omitempty"`
	FinishReason string      `json:"finish_reason,omitempty"`
	Done         bool        `json:"done,omitempty"`
	Usage        *UsageEvent `json:"usage,omitempty"`
}

// EmbeddingRequest is the normalized input for OperationEmbedding.
type EmbeddingRequest struct {
	Model          string          `json:"model,omitempty"`
	Inputs         []string        `json:"inputs"`
	ExpectedSpace  *EmbeddingSpace `json:"expected_space,omitempty"`
	EncodingFormat string          `json:"encoding_format,omitempty"`
}

// EmbeddingResponse is the normalized output for OperationEmbedding.
type EmbeddingResponse struct {
	Model      string          `json:"model"`
	RouteID    string          `json:"route_id,omitempty"`
	Space      *EmbeddingSpace `json:"space,omitempty"`
	Embeddings [][]float32     `json:"embeddings"`
	Usage      *UsageEvent     `json:"usage,omitempty"`
	Cached     bool            `json:"cached,omitempty"`
}

// QuestionType enumerates System One typed question primitives.
type QuestionType string

const (
	QuestionNoul   QuestionType = "noul"
	QuestionChoice QuestionType = "choice"
	QuestionScore  QuestionType = "score"
)

// NoulCriteria describes the true and false criteria for a yes/no System One question.
type NoulCriteria struct {
	True  string `json:"true"`
	False string `json:"false"`
}

// SystemOneQuestion matches the TypeSafe Jev and Dewee Reflex wire contract.
type SystemOneQuestion struct {
	Type         QuestionType `json:"type"`
	Instructions any          `json:"instructions"`
	Criteria     any          `json:"criteria,omitempty"`
}

// SystemOneRequest is the normalized input for OperationSystemOne.
type SystemOneRequest struct {
	Model     string                       `json:"model,omitempty"`
	State     string                       `json:"state"`
	Questions map[string]SystemOneQuestion `json:"questions"`
}

// SystemOneAnswer captures one typed probabilistic decision answer.
type SystemOneAnswer struct {
	Type         QuestionType       `json:"type,omitempty"`
	Value        any                `json:"value,omitempty"`
	Probability  *float64           `json:"probability,omitempty"`
	Confidence   *float64           `json:"confidence,omitempty"`
	Distribution map[string]float64 `json:"distribution,omitempty"`
	// Raw preserves the verbatim upstream JSON answer object (e.g. TypeSafe Jev
	// {"noul":...} / {"score":...} / {"choice":...}) for lossless host decoding.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// SystemOneResponse is the normalized output for OperationSystemOne.
type SystemOneResponse struct {
	Model   string                     `json:"model"`
	RouteID string                     `json:"route_id,omitempty"`
	Answers map[string]SystemOneAnswer `json:"answers"`
	Usage   *UsageEvent                `json:"usage,omitempty"`
	Cached  bool                       `json:"cached,omitempty"`
}

// UsageUnit names the billable or measured quantity unit.
type UsageUnit string

const (
	UsageUnitTokens     UsageUnit = "tokens"
	UsageUnitRequests   UsageUnit = "requests"
	UsageUnitCharacters UsageUnit = "characters"
	UsageUnitSeconds    UsageUnit = "seconds"
	UsageUnitImages     UsageUnit = "images"
	UsageUnitCredits    UsageUnit = "credits"
	UsageUnitQuota      UsageUnit = "quota"
)

// CostProvenance distinguishes authoritative upstream billing from estimates or unknown cost.
type CostProvenance string

const (
	CostProvenanceUnknown   CostProvenance = "unknown"
	CostProvenanceActual    CostProvenance = "actual"
	CostProvenanceEstimated CostProvenance = "estimated"
	CostProvenanceReference CostProvenance = "reference"
	CostProvenanceCacheHit  CostProvenance = "cache_hit"
)

// UsageEvent records normalized resource consumption.
// Pointer fields distinguish "unknown" (nil) from a verified 0; unknown is NEVER coerced to 0.
type UsageEvent struct {
	Source FundingSource `json:"source,omitempty"`
	// Model remains the target slug. The upstream can resolve a router slug to a different model.
	RequestedModel   string         `json:"requested_model,omitempty"`
	ServedModel      string         `json:"served_model,omitempty"`
	ProviderID       string         `json:"provider_id"`
	ConnectionID     string         `json:"connection_id,omitempty"`
	RouteID          string         `json:"route_id,omitempty"`
	Operation        OperationKind  `json:"operation"`
	Model            string         `json:"model,omitempty"`
	Attempt          int            `json:"attempt"`
	Cached           bool           `json:"cached"`
	Unit             UsageUnit      `json:"unit"`
	InputTokens      *int64         `json:"input_tokens,omitempty"`
	OutputTokens     *int64         `json:"output_tokens,omitempty"`
	TotalTokens      *int64         `json:"total_tokens,omitempty"`
	CacheReadTokens  *int64         `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64         `json:"cache_write_tokens,omitempty"`
	CostMicrosUSD    *int64         `json:"cost_micros_usd,omitempty"`
	CostProvenance   CostProvenance `json:"cost_provenance"`
	LatencyMS        int64          `json:"latency_ms"`
}

// Int64Ptr returns a pointer to v for explicit known usage counts.
func Int64Ptr(v int64) *int64 { return &v }

// ErrorCode classifies Router errors cleanly for callers, fallback logic and traces.
type ErrorCode string

const (
	ErrInvalidRequest         ErrorCode = "invalid_request"
	ErrUnauthorized           ErrorCode = "unauthorized"
	ErrForbidden              ErrorCode = "forbidden"
	ErrCapabilityUnsupported  ErrorCode = "capability_unsupported"
	ErrRouteUnknown           ErrorCode = "route_unknown"
	ErrPrivacyBlocked         ErrorCode = "privacy_blocked"
	ErrEgressDenied           ErrorCode = "egress_denied"
	ErrBudgetExceeded         ErrorCode = "budget_exceeded"
	ErrRateLimited            ErrorCode = "rate_limited"
	ErrInsufficientCredit     ErrorCode = "insufficient_credit"
	ErrUpstreamRefused        ErrorCode = "upstream_refused"
	ErrUnknownOutcome         ErrorCode = "unknown_outcome"
	ErrTimeout                ErrorCode = "timeout"
	ErrCancelled              ErrorCode = "cancelled"
	ErrEmbeddingSpaceMismatch ErrorCode = "embedding_space_mismatch"
	ErrInternal               ErrorCode = "internal_error"
)

// TypedError is the canonical redacted error type returned by Router OSS.
// Messages must NEVER contain raw secrets, API keys, or unredacted sensitive payload values.
type TypedError struct {
	Source          FundingSource `json:"source,omitempty"`
	ProviderLimited bool          `json:"-"` // explicit model/provider capacity refusal, never an account limit
	StopFallback    bool          `json:"-"` // explicit stop for an otherwise retryable refusal
	// DoNotRetry means the upstream explicitly forbade repeating the unchanged request.
	// False does not imply that replay is safe.
	DoNotRetry bool          `json:"do_not_retry,omitempty"`
	Code       ErrorCode     `json:"code"`
	Message    string        `json:"message"`
	HTTPStatus int           `json:"http_status,omitempty"`
	RetryAfter time.Duration `json:"retry_after,omitempty"`
	RouteID    string        `json:"route_id,omitempty"`
	Operation  OperationKind `json:"operation,omitempty"`
	// PartialOutput is true when a streaming response already emitted data before failing.
	PartialOutput bool `json:"partial_output,omitempty"`
	// Cause is kept unserialized so internal error details cannot accidentally leak over JSON.
	Cause error `json:"-"`
}

func (e *TypedError) Error() string {
	if e == nil {
		return ""
	}
	if e.RouteID != "" {
		return fmt.Sprintf("router [%s] (route=%s): %s", e.Code, e.RouteID, e.Message)
	}
	return fmt.Sprintf("router [%s]: %s", e.Code, e.Message)
}

func (e *TypedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsUnknownOutcome reports whether the upstream may have accepted/executed the
// request even though no clean response arrived (e.g. 502, timeout, EOF, partial stream).
func (e *TypedError) IsUnknownOutcome() bool {
	if e == nil {
		return false
	}
	return e.Code == ErrUnknownOutcome || e.Code == ErrTimeout || e.Code == ErrCancelled || e.PartialOutput
}

// AllowsFallback reports whether the routing engine may try a subsequent authorized
// candidate. Privacy blocks, egress denials, auth failures, invalid inputs, embedding
// space mismatches, unknown outcomes and partial streams NEVER trigger fallback.
func (e *TypedError) AllowsFallback() bool {
	if e == nil || e.DoNotRetry || e.PartialOutput || e.StopFallback || e.RetryAfter > 0 {
		return false
	}
	switch e.Code {
	case ErrRateLimited:
		return e.ProviderLimited
	case ErrUpstreamRefused, ErrRouteUnknown:
		return true
	default:
		return false
	}
}
