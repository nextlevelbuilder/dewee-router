// Package host defines the narrow authority, credential, privacy, budget,
// caching and audit interfaces supplied by the embedding host (Dewee Gateway
// or the standalone server).
//
// Host-supplied authority is mandatory: Router OSS never owns tenant ACLs,
// never stores customer secrets, and never derives authority from model output
// or unverified request parameters.
package host

import (
	"context"
	"net/http"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
)

// RequestScope carries host-verified identity and cache/policy versions.
// The host constructs RequestScope from verified credentials, never raw request claims.
type RequestScope struct {
	Grant                *Grant `json:"-"`
	Purpose              string
	TenantID             string
	PrincipalID          string
	AgentID              string
	SessionID            string
	RequestID            string
	PolicyVersion        string
	PrivacyPolicyVersion string
	CacheEpoch           string
	CacheBypass          bool
	IdempotencyKey       string
}

// Credential holds ephemeral, per-attempt authentication material resolved by the host.
// Callers must never log, serialize or cache Credential values in plaintext.
type Credential struct {
	// Ref and Version must identify the selected key the host actually read.
	Ref string `json:"-"`
	// BearerToken is sent as Authorization: Bearer <token> unless AuthHeader overrides it.
	BearerToken string `json:"-"`
	// AuthHeader optionally overrides the header name (e.g. "x-api-key").
	AuthHeader string `json:"-"`
	// AuthScheme optionally overrides the scheme prefix (e.g. "" for raw header value, "Bearer" by default).
	AuthScheme string `json:"-"`
	// ExtraHeaders carries additional host-authorized headers for this attempt.
	ExtraHeaders map[string]string `json:"-"`
	// Version identifies the credential rotation revision for cache/audit correlation.
	Version string `json:"-"`
}

// CredentialResolver resolves credentials per attempt from host-owned secret authority.
// Calling it per attempt ensures rotation and revocation take effect immediately.
type CredentialResolver interface {
	Resolve(ctx context.Context, scope RequestScope, conn contract.ConnectionSpec, op contract.OperationKind) (Credential, error)
}

// EgressTarget describes the concrete destination being attempted.
type EgressTarget struct {
	Source                            contract.FundingSource
	OwnerID, AccountID, CredentialRef string
	RouteID                           string
	ConnectionID                      string
	ProviderID                        string
	ProviderClass                     contract.ProviderClass
	LocalProcessingDeclared           bool
	Operation                         contract.OperationKind
	Model                             string
	EndpointURL                       string
	Attempt                           int
}

// EgressDecision reports whether the host authorizes an attempt to EgressTarget.
type EgressDecision struct {
	Allowed       bool
	Reason        string
	PolicyVersion string
	// HTTPClient optionally overrides the HTTP transport for this attempt.
	HTTPClient *http.Client
}

// EgressAuthorizer verifies permission, entitlement, consent and destination policy
// before every outbound attempt, including retries and fallbacks.
type EgressAuthorizer interface {
	AuthorizeEgress(ctx context.Context, scope RequestScope, target EgressTarget) (EgressDecision, error)
}

// PrivacyMode identifies an enforcement mode.
type PrivacyMode string

const (
	PrivacyModeOff      PrivacyMode = "off"
	PrivacyModeMonitor  PrivacyMode = "monitor"
	PrivacyModeBalanced PrivacyMode = "balanced"
	PrivacyModeStrict   PrivacyMode = "strict"
)

// PrivacyAction is the enforcement verdict for a serialized outbound payload.
type PrivacyAction string

const (
	PrivacyActionAllow    PrivacyAction = "allow"
	PrivacyActionRedact   PrivacyAction = "redact"
	PrivacyActionTokenize PrivacyAction = "tokenize"
	PrivacyActionBlock    PrivacyAction = "block"
)

// PrivacyFinding records a safe, redacted finding metadata item.
// It MUST NEVER contain the original matched secret or PII value.
type PrivacyFinding struct {
	Category   string  `json:"category"`
	Severity   string  `json:"severity"`
	Detector   string  `json:"detector"`
	RuleID     string  `json:"rule_id"`
	Confidence float64 `json:"confidence,omitempty"`
	Count      int     `json:"count"`
}

// PrivacyDecision is returned by PrivacyEnforcer after inspecting the final
// serialized outbound payload bytes.
type PrivacyDecision struct {
	Mode          PrivacyMode      `json:"mode"`
	Action        PrivacyAction    `json:"action"`
	PolicyVersion string           `json:"policy_version,omitempty"`
	Reason        string           `json:"reason,omitempty"`
	Findings      []PrivacyFinding `json:"findings,omitempty"`
	// SanitizedPayload replaces the outbound payload when Action is redact or tokenize.
	// It must be a fresh copy; callers never mutate source requests.
	SanitizedPayload []byte `json:"-"`
	// AllowCache reports whether this payload/response may be cached under current privacy policy.
	AllowCache bool `json:"allow_cache"`
}

// PrivacyEnforcer inspects the final serialized outbound payload immediately
// before transmission. A Block decision stops execution immediately with zero
// upstream network calls and zero fallback attempts.
type PrivacyEnforcer interface {
	InspectPayload(ctx context.Context, scope RequestScope, target EgressTarget, serializedPayload []byte) (PrivacyDecision, error)
}

// BudgetReservation tracks an admitted spend/rate reservation for one logical call.
type BudgetReservation struct {
	MaxCostMicrosUSD int64
	ReservationID    string
}

// BudgetAdmitter enforces host-owned rate, concurrency or spend ceilings.
type BudgetAdmitter interface {
	Admit(ctx context.Context, scope RequestScope, target EgressTarget) (BudgetReservation, error)
	Settle(ctx context.Context, scope RequestScope, res BudgetReservation, usage contract.UsageEvent) error
	Release(ctx context.Context, scope RequestScope, res BudgetReservation, reason string) error
}

// AuditEvent is a safe, redacted structured telemetry record emitted by Router OSS
// so embedding hosts can connect attempts into their causal trace hierarchy.
type AuditEvent struct {
	Source        contract.FundingSource `json:"source,omitempty"`
	Timestamp     time.Time              `json:"timestamp"`
	RequestID     string                 `json:"request_id,omitempty"`
	TenantID      string                 `json:"tenant_id,omitempty"`
	RouteID       string                 `json:"route_id,omitempty"`
	ConnectionID  string                 `json:"connection_id,omitempty"`
	ProviderID    string                 `json:"provider_id,omitempty"`
	Operation     contract.OperationKind `json:"operation"`
	Model         string                 `json:"model,omitempty"`
	Attempt       int                    `json:"attempt"`
	Outcome       string                 `json:"outcome"` // "ok", "cache_hit", "privacy_blocked", "egress_denied", "error", "fallback"
	ErrorCode     contract.ErrorCode     `json:"error_code,omitempty"`
	PrivacyMode   PrivacyMode            `json:"privacy_mode,omitempty"`
	PrivacyAction PrivacyAction          `json:"privacy_action,omitempty"`
	FindingCounts map[string]int         `json:"finding_counts,omitempty"`
	PolicyVersion string                 `json:"policy_version,omitempty"`
	LatencyMS     int64                  `json:"latency_ms"`
	Usage         *contract.UsageEvent   `json:"usage,omitempty"`
}

// AuditSink receives redacted execution events for logging, tracing or metrics.
type AuditSink interface {
	Record(ctx context.Context, event AuditEvent)
}

// CacheEntry stores a scope-isolated cached response payload.
type CacheEntry struct {
	Body          []byte
	PolicyVersion string
	StoredAt      time.Time
	ExpiresAt     time.Time
}

// ResponseCache provides optional, scope-safe response caching.
// Keys are always opaque domain-separated digests computed by router/core.
type ResponseCache interface {
	Get(ctx context.Context, key string) (CacheEntry, bool)
	Put(ctx context.Context, scopeKey string, key string, entry CacheEntry)
	InvalidateScope(ctx context.Context, scopeKey string)
}
