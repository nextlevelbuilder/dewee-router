// Package core implements the embeddable Dewee Router OSS execution engine.
//
// Design invariants:
//   - Host supplies authority (EgressAuthorizer, CredentialResolver, PrivacyEnforcer, BudgetAdmitter).
//   - Privacy inspection runs on the FINAL serialized payload before every outbound attempt.
//   - A privacy block (or invalid/empty sanitization result) terminates immediately: zero upstream calls, zero fallback.
//   - Unknown outcomes (502, timeout, EOF, partial stream) NEVER blindly retry or fall back.
//   - Embedding fallback NEVER crosses incompatible EmbeddingSpaces.
//   - Non-cloud_managed (BYOK/local) routes NEVER silently fall back to cloud_managed prepaid routes.
//   - Cache is opt-in, scope/policy/epoch/endpoint isolated, and cache HIT emits 0 upstream billed tokens.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nextlevelbuilder/dewee-router/adapter"
	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// Config configures a Router Engine instance.
type Config struct {
	// Credentials resolves ephemeral credentials per attempt (optional only for keyless routes).
	Credentials host.CredentialResolver
	// Egress authorizes every outbound attempt before dispatch (mandatory in secure deployments).
	Egress host.EgressAuthorizer
	// Privacy inspects every final serialized outbound payload before transmission.
	Privacy host.PrivacyEnforcer
	// Limits optionally applies non-financial rate/concurrency limits to BYOK.
	Limits host.BudgetAdmitter
	// Budget is never touched on personal or workspace BYOK.
	Budget host.BudgetAdmitter
	// Audit receives redacted execution events for host tracing/logging.
	Audit host.AuditSink
	// Cache is opt-in; nil disables response caching completely.
	Cache host.ResponseCache
	// CacheTTL sets default cache lifetime when Cache is non-nil (default 5m).
	CacheTTL time.Duration
	// CacheKeySecret keys HMAC cache digests; if empty, an ephemeral per-process secret is generated.
	CacheKeySecret []byte
	// MaxCachedBodyBytes caps cacheable response size (default 256 KiB).
	MaxCachedBodyBytes int
	// DefaultTimeout bounds attempts that omit RouteCandidate.Timeout (default 60s).
	DefaultTimeout time.Duration
	// HTTPClientFactory optionally overrides default HTTP client creation when
	// EgressDecision.HTTPClient is nil.
	HTTPClientFactory func(timeout time.Duration, allowPrivate bool) *http.Client
}

// Engine executes inference operations over registered adapters within host-permitted RoutePlans.
type Engine struct {
	cfg            Config
	cacheKeySecret []byte
	mu             sync.RWMutex
	adapters       map[string]adapter.Adapter
}

// NewEngine creates an Engine pre-registered with built-in OpenAI-compatible and
// System One (Jev + Clef) adapters.
func NewEngine(cfg Config) *Engine {
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 60 * time.Second
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 5 * time.Minute
	}
	if cfg.MaxCachedBodyBytes <= 0 {
		cfg.MaxCachedBodyBytes = DefaultMaxCachedBodyBytes
	}
	secret := cfg.CacheKeySecret
	if len(secret) == 0 {
		secret = newRandomCacheSecret()
	} else {
		secret = append([]byte(nil), secret...)
	}
	e := &Engine{
		cfg:            cfg,
		cacheKeySecret: secret,
		adapters:       make(map[string]adapter.Adapter),
	}
	e.RegisterAdapter(adapter.NewOpenAICompatAdapter())
	e.RegisterAdapter(adapter.NewSystemOneAdapter(adapter.FramingTypeSafeJev))
	e.RegisterAdapter(adapter.NewSystemOneAdapter(adapter.FramingCloudflareClef))
	return e
}

// RegisterAdapter adds or replaces an adapter for its family name.
func (e *Engine) RegisterAdapter(a adapter.Adapter) {
	if a == nil || a.Family() == "" {
		return
	}
	e.mu.Lock()
	e.adapters[a.Family()] = a
	e.mu.Unlock()
}

func (e *Engine) getAdapter(family string) (adapter.Adapter, bool) {
	e.mu.RLock()
	a, ok := e.adapters[family]
	e.mu.RUnlock()
	return a, ok
}

// Chat executes a non-streaming chat completion over plan.
func (e *Engine) Chat(ctx context.Context, scope host.RequestScope, plan contract.RoutePlan, req contract.ChatRequest) (*contract.ChatResponse, error) {
	if err := contract.ValidateChatRequest(req); err != nil {
		return nil, err
	}
	req.Stream = false
	var result *contract.ChatResponse
	err := e.executePlan(ctx, scope, plan, contract.OperationChat, req.Model, nil, func(actx context.Context, adp adapter.Adapter, route contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error) {
		return adp.PrepareChat(actx, req, route, cred)
	}, func(actx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error) {
		resp, err := adp.ExecuteChat(actx, client, prep)
		if err != nil {
			return nil, nil, nil, err
		}
		raw, _ := json.Marshal(resp)
		return resp, resp.Usage, raw, nil
	}, func(cachedBody []byte, route contract.RouteCandidate, attempt int) (any, *contract.UsageEvent, error) {
		var resp contract.ChatResponse
		if err := json.Unmarshal(cachedBody, &resp); err != nil {
			return nil, nil, err
		}
		resp.Cached = true
		resp.RouteID = route.RouteID
		resp.Usage = cacheHitUsage(route, contract.OperationChat, resp.Model, attempt)
		return &resp, resp.Usage, nil
	}, func(v any) {
		result = v.(*contract.ChatResponse)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ChatStream executes a streaming chat completion over plan. Streaming requests
// always bypass response cache and never fall back after emitting any chunk.
func (e *Engine) ChatStream(ctx context.Context, scope host.RequestScope, plan contract.RoutePlan, req contract.ChatRequest, onChunk func(contract.StreamChunk)) (*contract.ChatResponse, error) {
	if err := contract.ValidateChatRequest(req); err != nil {
		return nil, err
	}
	req.Stream = true
	plan.AllowCache = false // streaming must never read/write response cache
	var result *contract.ChatResponse
	err := e.executePlan(ctx, scope, plan, contract.OperationChatStream, req.Model, nil, func(actx context.Context, adp adapter.Adapter, route contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error) {
		return adp.PrepareChat(actx, req, route, cred)
	}, func(actx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error) {
		resp, err := adp.ExecuteChatStream(actx, client, prep, onChunk)
		if err != nil {
			return nil, nil, nil, err
		}
		return resp, resp.Usage, nil, nil
	}, nil, func(v any) {
		result = v.(*contract.ChatResponse)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Embed executes an embedding call while enforcing strict EmbeddingSpace compatibility
// across primary and all fallback candidates (forbidding cross-space vector mixing).
func (e *Engine) Embed(ctx context.Context, scope host.RequestScope, plan contract.RoutePlan, req contract.EmbeddingRequest) (*contract.EmbeddingResponse, error) {
	if err := contract.ValidateEmbeddingRequest(req); err != nil {
		return nil, err
	}
	var result *contract.EmbeddingResponse
	err := e.executePlan(ctx, scope, plan, contract.OperationEmbedding, req.Model, req.ExpectedSpace, func(actx context.Context, adp adapter.Adapter, route contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error) {
		return adp.PrepareEmbedding(actx, req, route, cred)
	}, func(actx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error) {
		expected := req.ExpectedSpace
		if expected == nil {
			expected = prep.Route.EmbeddingSpace
		}
		resp, err := adp.ExecuteEmbedding(actx, client, prep, expected)
		if err != nil {
			return nil, nil, nil, err
		}
		raw, _ := json.Marshal(resp)
		return resp, resp.Usage, raw, nil
	}, func(cachedBody []byte, route contract.RouteCandidate, attempt int) (any, *contract.UsageEvent, error) {
		var resp contract.EmbeddingResponse
		if err := json.Unmarshal(cachedBody, &resp); err != nil {
			return nil, nil, err
		}
		resp.Cached = true
		resp.RouteID = route.RouteID
		resp.Usage = cacheHitUsage(route, contract.OperationEmbedding, resp.Model, attempt)
		return &resp, resp.Usage, nil
	}, func(v any) {
		result = v.(*contract.EmbeddingResponse)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// EvaluateSystemOne executes a typed System One decision call over plan.
func (e *Engine) EvaluateSystemOne(ctx context.Context, scope host.RequestScope, plan contract.RoutePlan, req contract.SystemOneRequest) (*contract.SystemOneResponse, error) {
	if err := contract.ValidateSystemOneRequest(req); err != nil {
		return nil, err
	}
	var result *contract.SystemOneResponse
	err := e.executePlan(ctx, scope, plan, contract.OperationSystemOne, req.Model, nil, func(actx context.Context, adp adapter.Adapter, route contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error) {
		return adp.PrepareSystemOne(actx, req, route, cred)
	}, func(actx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error) {
		resp, err := adp.ExecuteSystemOne(actx, client, prep)
		if err != nil {
			return nil, nil, nil, err
		}
		raw, _ := json.Marshal(resp)
		return resp, resp.Usage, raw, nil
	}, func(cachedBody []byte, route contract.RouteCandidate, attempt int) (any, *contract.UsageEvent, error) {
		var resp contract.SystemOneResponse
		if err := json.Unmarshal(cachedBody, &resp); err != nil {
			return nil, nil, err
		}
		resp.Cached = true
		resp.RouteID = route.RouteID
		resp.Usage = cacheHitUsage(route, contract.OperationSystemOne, resp.Model, attempt)
		return &resp, resp.Usage, nil
	}, func(v any) {
		result = v.(*contract.SystemOneResponse)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// DiscoverModels queries models advertised/discovered on a single authorized route.
func (e *Engine) DiscoverModels(ctx context.Context, scope host.RequestScope, route contract.RouteCandidate) ([]contract.ModelDescriptor, error) {
	route.Operation = contract.OperationModelDiscovery
	plan := contract.RoutePlan{Candidates: []contract.RouteCandidate{route}, MaxAttempts: 1}
	var result []contract.ModelDescriptor
	err := e.executePlan(ctx, scope, plan, contract.OperationModelDiscovery, "", nil, func(actx context.Context, adp adapter.Adapter, r contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error) {
		return adp.PrepareDiscoverModels(actx, r, cred)
	}, func(actx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error) {
		models, err := adp.ExecuteDiscoverModels(actx, client, prep)
		if err != nil {
			return nil, nil, nil, err
		}
		return models, nil, nil, nil
	}, nil, func(v any) {
		result = v.([]contract.ModelDescriptor)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type prepareFn func(ctx context.Context, adp adapter.Adapter, route contract.RouteCandidate, cred host.Credential) (*adapter.PreparedRequest, error)
type executeFn func(ctx context.Context, client *http.Client, adp adapter.Adapter, prep *adapter.PreparedRequest) (any, *contract.UsageEvent, []byte, error)
type decodeCacheFn func(cachedBody []byte, route contract.RouteCandidate, attempt int) (any, *contract.UsageEvent, error)

func (e *Engine) executePlan(
	ctx context.Context,
	scope host.RequestScope,
	plan contract.RoutePlan,
	op contract.OperationKind,
	requestModel string,
	expectedSpace *contract.EmbeddingSpace,
	prepare prepareFn,
	execute executeFn,
	decodeCache decodeCacheFn,
	assign func(any),
) (resultErr error) {
	if len(plan.Candidates) == 0 {
		return &contract.TypedError{
			Code:       contract.ErrRouteUnknown,
			HTTPStatus: http.StatusNotFound,
			Operation:  op,
			Message:    "route plan contains no permitted candidates",
		}
	}
	first := plan.Candidates[0]
	source := first.Connection.Source
	defer func() {
		if typed, ok := resultErr.(*contract.TypedError); ok {
			typed.Source = source
		}
	}()
	plan, selected, invalid := e.bindPlan(scope, plan, op, requestModel, expectedSpace)
	if invalid != nil {
		e.recordErrorAudit(ctx, scope, first, op, 1, "egress_denied", invalid.Code, scope.PolicyVersion, time.Now())
		return invalid
	}
	budget := e.cfg.Budget
	if source.BYOK() {
		budget = e.cfg.Limits
	}
	var remaining int64
	if g := scope.Grant; g != nil {
		remaining = g.MaxCostMicrosUSD
		deadline := g.ExpiresAt
		if first.FreeOnly {
			if ceiling := time.Now().Add(time.Minute); ceiling.Before(deadline) {
				deadline = ceiling
			}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	maxAttempts := plan.MaxAttempts
	if maxAttempts <= 0 || maxAttempts > len(plan.Candidates) {
		maxAttempts = len(plan.Candidates)
	}

	var lastErr error
	for idx := 0; idx < maxAttempts; idx++ {
		if err := ctx.Err(); err != nil {
			return &contract.TypedError{
				Code:       contract.ErrCancelled,
				HTTPStatus: 499,
				Operation:  op,
				Message:    "request cancelled before attempt",
				Cause:      err,
			}
		}

		attempt := idx + 1
		route := plan.Candidates[idx]
		route.Operation = op
		// Resolve effective model BEFORE egress auth, privacy, budget, cache key and audit.
		route.Model = nonEmptyOr(route.Model, requestModel)
		attemptStart := time.Now()

		adp, ok := e.getAdapter(route.Connection.AdapterFamily)
		if !ok || !adp.Supports(op) {
			err := &contract.TypedError{
				Code:       contract.ErrCapabilityUnsupported,
				HTTPStatus: http.StatusBadRequest,
				RouteID:    route.RouteID,
				Operation:  op,
				Message:    "adapter does not support requested operation",
			}
			e.recordErrorAudit(ctx, scope, route, op, attempt, "error", err.Code, scope.PolicyVersion, attemptStart)
			return err
		}

		// 1. Per-attempt host egress authorization (including retries and fallbacks).
		target := host.EgressTarget{
			Source: source, OwnerID: route.Connection.OwnerID, AccountID: route.Connection.AccountID,
			CredentialRef:           selected.ID,
			RouteID:                 route.RouteID,
			ConnectionID:            route.Connection.ID,
			ProviderID:              route.Connection.ProviderID,
			ProviderClass:           route.Connection.Class,
			LocalProcessingDeclared: route.Connection.LocalProcessingDeclared,
			Operation:               op,
			Model:                   route.Model,
			EndpointURL:             route.Connection.APIBase,
			Attempt:                 attempt,
		}
		var egressDecision host.EgressDecision
		if e.cfg.Egress != nil {
			var err error
			egressDecision, err = e.cfg.Egress.AuthorizeEgress(ctx, scope, target)
			if err != nil {
				typed := &contract.TypedError{
					Code:       contract.ErrEgressDenied,
					HTTPStatus: http.StatusForbidden,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "egress authorization failed",
					Cause:      err,
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "egress_denied", typed.Code, scope.PolicyVersion, attemptStart)
				return typed
			}
			if !egressDecision.Allowed {
				typed := &contract.TypedError{
					Code:       contract.ErrEgressDenied,
					HTTPStatus: http.StatusForbidden,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "egress denied by host policy",
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "egress_denied", typed.Code, nonEmptyOr(egressDecision.PolicyVersion, scope.PolicyVersion), attemptStart)
				return typed
			}
		}

		// 2. Per-attempt host credential resolution (picks up rotation/revocation immediately).
		var cred host.Credential
		if e.cfg.Credentials != nil {
			var err error
			cred, err = e.cfg.Credentials.Resolve(ctx, scope, route.Connection, op)
			if err != nil || (scope.Grant != nil && !matchesKey(cred, selected, scope.Grant)) {
				typed := &contract.TypedError{
					Code:       contract.ErrUnauthorized,
					HTTPStatus: http.StatusUnauthorized,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "host credential resolution failed",
					Cause:      err,
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "error", typed.Code, nonEmptyOr(egressDecision.PolicyVersion, scope.PolicyVersion), attemptStart)
				return typed
			}
		}

		// 3. Prepare exact serialized outbound HTTP request.
		prep, err := prepare(ctx, adp, route, cred)
		if err != nil {
			var typed *contract.TypedError
			if errors.As(err, &typed) {
				e.recordErrorAudit(ctx, scope, route, op, attempt, "error", typed.Code, nonEmptyOr(egressDecision.PolicyVersion, scope.PolicyVersion), attemptStart)
			}
			return err
		}
		target.EndpointURL = prep.URL

		// 4. Privacy inspection on FINAL serialized outbound payload before any wire I/O.
		var privacyDecision host.PrivacyDecision
		privacyDecision.AllowCache = true
		if e.cfg.Privacy != nil && len(prep.Body) > 0 {
			privacyDecision, err = e.cfg.Privacy.InspectPayload(ctx, scope, target, prep.Body)
			if err != nil {
				typed := &contract.TypedError{
					Code:       contract.ErrPrivacyBlocked,
					HTTPStatus: http.StatusForbidden,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "privacy inspection failed closed",
					Cause:      err,
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "privacy_blocked", typed.Code, scope.PrivacyPolicyVersion, attemptStart)
				return typed
			}
			switch privacyDecision.Action {
			case host.PrivacyActionAllow:
				// proceed with unmodified prepared payload
			case host.PrivacyActionRedact, host.PrivacyActionTokenize:
				if len(privacyDecision.SanitizedPayload) == 0 {
					typed := &contract.TypedError{
						Code:       contract.ErrPrivacyBlocked,
						HTTPStatus: http.StatusForbidden,
						RouteID:    route.RouteID,
						Operation:  op,
						Message:    "privacy enforcer returned empty sanitized payload: failing closed",
					}
					e.recordAudit(ctx, host.AuditEvent{
						Source:        route.Connection.Source,
						Timestamp:     time.Now().UTC(),
						RequestID:     scope.RequestID,
						TenantID:      scope.TenantID,
						RouteID:       route.RouteID,
						ConnectionID:  route.Connection.ID,
						ProviderID:    route.Connection.ProviderID,
						Operation:     op,
						Model:         route.Model,
						Attempt:       attempt,
						Outcome:       "privacy_blocked",
						ErrorCode:     typed.Code,
						PrivacyMode:   privacyDecision.Mode,
						PrivacyAction: privacyDecision.Action,
						FindingCounts: summarizeFindings(privacyDecision.Findings),
						PolicyVersion: nonEmptyOr(privacyDecision.PolicyVersion, scope.PrivacyPolicyVersion),
						LatencyMS:     time.Since(attemptStart).Milliseconds(),
					})
					return typed
				}
				prep.Body = privacyDecision.SanitizedPayload
			case host.PrivacyActionBlock:
				typed := &contract.TypedError{
					Code:       contract.ErrPrivacyBlocked,
					HTTPStatus: http.StatusForbidden,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "outbound payload blocked by privacy policy",
				}
				e.recordAudit(ctx, host.AuditEvent{
					Source:        route.Connection.Source,
					Timestamp:     time.Now().UTC(),
					RequestID:     scope.RequestID,
					TenantID:      scope.TenantID,
					RouteID:       route.RouteID,
					ConnectionID:  route.Connection.ID,
					ProviderID:    route.Connection.ProviderID,
					Operation:     op,
					Model:         route.Model,
					Attempt:       attempt,
					Outcome:       "privacy_blocked",
					ErrorCode:     typed.Code,
					PrivacyMode:   privacyDecision.Mode,
					PrivacyAction: privacyDecision.Action,
					FindingCounts: summarizeFindings(privacyDecision.Findings),
					PolicyVersion: nonEmptyOr(privacyDecision.PolicyVersion, scope.PrivacyPolicyVersion),
					LatencyMS:     time.Since(attemptStart).Milliseconds(),
				})
				// Hard invariant: NEVER call upstream and NEVER fall back after a privacy block.
				return typed
			default:
				typed := &contract.TypedError{
					Code:       contract.ErrPrivacyBlocked,
					HTTPStatus: http.StatusForbidden,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "privacy enforcer returned unknown action: failing closed",
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "privacy_blocked", typed.Code, nonEmptyOr(privacyDecision.PolicyVersion, scope.PrivacyPolicyVersion), attemptStart)
				return typed
			}
		}

		if scope.Grant != nil && !adapter.ApprovedPayload(prep, route) {
			e.recordErrorAudit(ctx, scope, route, op, attempt, "privacy_blocked", contract.ErrPrivacyBlocked, scope.PrivacyPolicyVersion, attemptStart)
			return &contract.TypedError{Code: contract.ErrPrivacyBlocked, HTTPStatus: http.StatusForbidden, RouteID: route.RouteID, Operation: op, Message: "final payload does not match route"}
		}

		// 5. Optional scope-safe response cache check (post-privacy, never for streaming/bypass).
		policyVer := nonEmptyOr(egressDecision.PolicyVersion, scope.PolicyVersion)
		privacyVer := nonEmptyOr(privacyDecision.PolicyVersion, scope.PrivacyPolicyVersion)
		canCache := e.cfg.Cache != nil && plan.AllowCache && !scope.CacheBypass && decodeCache != nil && privacyDecision.AllowCache
		var cacheKey, scopeKey string
		if canCache {
			scopeKey = ScopeKey(scope.TenantID, route.Connection.ID)
			cacheKey = ComputeCacheKey(e.cacheKeySecret, CacheKeyInput{
				TenantID:             scope.TenantID,
				ConnectionID:         route.Connection.ID,
				RouteID:              route.RouteID,
				EndpointURL:          prep.URL,
				Operation:            op,
				Model:                route.Model,
				PolicyVersion:        policyVer,
				PrivacyPolicyVersion: privacyVer,
				CacheEpoch:           scope.CacheEpoch,
				CredentialVersion:    cred.Version,
				SanitizedPayload:     prep.Body,
			})
			if entry, hit := e.cfg.Cache.Get(ctx, cacheKey); hit {
				if decoded, usage, decErr := decodeCache(entry.Body, route, attempt); decErr == nil {
					e.recordAudit(ctx, host.AuditEvent{
						Source:        route.Connection.Source,
						Timestamp:     time.Now().UTC(),
						RequestID:     scope.RequestID,
						TenantID:      scope.TenantID,
						RouteID:       route.RouteID,
						ConnectionID:  route.Connection.ID,
						ProviderID:    route.Connection.ProviderID,
						Operation:     op,
						Model:         route.Model,
						Attempt:       attempt,
						Outcome:       "cache_hit",
						PrivacyMode:   privacyDecision.Mode,
						PrivacyAction: privacyDecision.Action,
						PolicyVersion: policyVer,
						LatencyMS:     time.Since(attemptStart).Milliseconds(),
						Usage:         usage,
					})
					assign(decoded)
					return nil
				}
			}
		}

		if err := ctx.Err(); err != nil {
			e.recordErrorAudit(ctx, scope, route, op, attempt, "error", contract.ErrCancelled, policyVer, attemptStart)
			return &contract.TypedError{Code: contract.ErrCancelled, HTTPStatus: 499, Operation: op, Message: "request no longer authorized"}
		}
		// 6. Budget admission per outbound attempt.
		var reservation host.BudgetReservation
		if budget != nil {
			reservation, err = budget.Admit(ctx, scope, target)
			if err == nil && source.Paid() && (reservation.MaxCostMicrosUSD <= 0 || reservation.MaxCostMicrosUSD > remaining || (source == contract.FundingPrepaid && !validTurnLimit(prep.Headers, reservation.MaxCostMicrosUSD))) {
				_ = budget.Release(ctx, scope, reservation, "invalid_hold")
				err = errors.New("invalid hold")
			}
			if err != nil || strings.TrimSpace(reservation.ReservationID) == "" {
				typed := &contract.TypedError{
					Code:       contract.ErrBudgetExceeded,
					HTTPStatus: http.StatusTooManyRequests,
					RouteID:    route.RouteID,
					Operation:  op,
					Message:    "request rejected by host budget/rate policy",
					Cause:      err,
				}
				e.recordErrorAudit(ctx, scope, route, op, attempt, "error", typed.Code, policyVer, attemptStart)
				return typed
			}
		}

		if source.Paid() {
			remaining -= reservation.MaxCostMicrosUSD
		}
		// 7. Execute outbound attempt with bounded timeout and pooled SSRF-safe HTTP client.
		timeout := route.Timeout
		if timeout <= 0 {
			timeout = e.cfg.DefaultTimeout
		}
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		client := egressDecision.HTTPClient
		if client == nil {
			if e.cfg.HTTPClientFactory != nil {
				client = e.cfg.HTTPClientFactory(timeout, route.Connection.AllowPrivateHosts)
			} else {
				client = adapter.NewSafeHTTPClient(timeout, !route.Connection.AllowPrivateHosts)
			}
		}

		val, usage, rawResp, execErr := execute(attemptCtx, client, adp, prep)
		cancel()

		if execErr == nil {
			if usage != nil {
				usage.Attempt = attempt
				usage.Source = source
			}
			if budget != nil {
				settleUsage := usage
				if settleUsage == nil {
					// Ensure every admitted reservation is settled even for metadata calls like DiscoverModels.
					settleUsage = &contract.UsageEvent{
						Source:         source,
						ProviderID:     route.Connection.ProviderID,
						ConnectionID:   route.Connection.ID,
						RouteID:        route.RouteID,
						Operation:      op,
						Model:          route.Model,
						Attempt:        attempt,
						Unit:           contract.UsageUnitRequests,
						CostProvenance: contract.CostProvenanceUnknown,
						LatencyMS:      time.Since(attemptStart).Milliseconds(),
					}
				}
				if source.Paid() && settleUsage.CostMicrosUSD != nil && *settleUsage.CostMicrosUSD > reservation.MaxCostMicrosUSD {
					_ = closeReservation(ctx, scope, budget, reservation, nil, true)
					e.recordErrorAudit(ctx, scope, route, op, attempt, "error", contract.ErrUnknownOutcome, policyVer, attemptStart)
					return &contract.TypedError{Code: contract.ErrUnknownOutcome, HTTPStatus: http.StatusBadGateway, RouteID: route.RouteID, Operation: op, Message: "reported cost exceeds authorized hold"}
				}
				if err := closeReservation(ctx, scope, budget, reservation, settleUsage, false); err != nil {
					typed := &contract.TypedError{Code: contract.ErrUnknownOutcome, HTTPStatus: http.StatusBadGateway, RouteID: route.RouteID, Operation: op, PartialOutput: op == contract.OperationChatStream, Message: "attempt settlement failed"}
					e.recordErrorAudit(ctx, scope, route, op, attempt, "error", typed.Code, policyVer, attemptStart)
					return typed
				}
			}
			if canCache && len(rawResp) > 0 && len(rawResp) <= e.cfg.MaxCachedBodyBytes {
				now := time.Now().UTC()
				e.cfg.Cache.Put(ctx, scopeKey, cacheKey, host.CacheEntry{
					Body:          rawResp,
					PolicyVersion: policyVer,
					StoredAt:      now,
					ExpiresAt:     now.Add(e.cfg.CacheTTL),
				})
			}
			e.recordAudit(ctx, host.AuditEvent{
				Source:        route.Connection.Source,
				Timestamp:     time.Now().UTC(),
				RequestID:     scope.RequestID,
				TenantID:      scope.TenantID,
				RouteID:       route.RouteID,
				ConnectionID:  route.Connection.ID,
				ProviderID:    route.Connection.ProviderID,
				Operation:     op,
				Model:         route.Model,
				Attempt:       attempt,
				Outcome:       "ok",
				PrivacyMode:   privacyDecision.Mode,
				PrivacyAction: privacyDecision.Action,
				FindingCounts: summarizeFindings(privacyDecision.Findings),
				PolicyVersion: policyVer,
				LatencyMS:     time.Since(attemptStart).Milliseconds(),
				Usage:         usage,
			})
			assign(val)
			return nil
		}

		var typed *contract.TypedError
		if !errors.As(execErr, &typed) {
			typed = &contract.TypedError{
				Code:       contract.ErrUnknownOutcome,
				HTTPStatus: http.StatusBadGateway,
				RouteID:    route.RouteID,
				Operation:  op,
				Message:    "unexpected adapter error",
				Cause:      execErr,
			}
		}
		if budget != nil {
			pending := source.Paid() && typed.IsUnknownOutcome()
			if err := closeReservation(ctx, scope, budget, reservation, nil, pending); err != nil {
				typed = &contract.TypedError{Code: contract.ErrUnknownOutcome, HTTPStatus: http.StatusBadGateway, RouteID: route.RouteID, Operation: op, PartialOutput: typed.PartialOutput, Message: "attempt reconciliation failed"}
			}
		}
		lastErr = typed

		canFallback := (!source.Paid() || remaining > 0) && ctx.Err() == nil && typed.AllowsFallback() && !route.NonIdempotent && !typed.IsUnknownOutcome() && idx+1 < maxAttempts
		outcome := "error"
		if canFallback {
			outcome = "fallback"
		}
		e.recordAudit(ctx, host.AuditEvent{
			Source:        route.Connection.Source,
			Timestamp:     time.Now().UTC(),
			RequestID:     scope.RequestID,
			TenantID:      scope.TenantID,
			RouteID:       route.RouteID,
			ConnectionID:  route.Connection.ID,
			ProviderID:    route.Connection.ProviderID,
			Operation:     op,
			Model:         route.Model,
			Attempt:       attempt,
			Outcome:       outcome,
			ErrorCode:     typed.Code,
			PrivacyMode:   privacyDecision.Mode,
			PrivacyAction: privacyDecision.Action,
			FindingCounts: summarizeFindings(privacyDecision.Findings),
			PolicyVersion: policyVer,
			LatencyMS:     time.Since(attemptStart).Milliseconds(),
		})
		if !canFallback {
			return typed
		}
	}
	return lastErr
}

func verifyCandidateEmbeddingSpace(primary *contract.EmbeddingSpace, route contract.RouteCandidate, isFallback bool) *contract.TypedError {
	if route.EmbeddingSpace != nil {
		if !primary.Compatible(*route.EmbeddingSpace) {
			return &contract.TypedError{
				Code:       contract.ErrEmbeddingSpaceMismatch,
				HTTPStatus: http.StatusUnprocessableEntity,
				RouteID:    route.RouteID,
				Operation:  contract.OperationEmbedding,
				Message:    "refused cross-space embedding candidate",
			}
		}
		return nil
	}
	if isFallback {
		// Fallback candidates must explicitly declare a compatible EmbeddingSpace.
		return &contract.TypedError{
			Code:       contract.ErrEmbeddingSpaceMismatch,
			HTTPStatus: http.StatusUnprocessableEntity,
			RouteID:    route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "refused embedding fallback without declared compatible embedding_space",
		}
	}
	inferred := contract.EmbeddingSpace{
		AdapterFamily:  route.Connection.AdapterFamily,
		CanonicalModel: route.Model,
		Dimensions:     primary.Dimensions,
		Metric:         primary.Metric,
	}
	if !primary.Compatible(inferred) {
		return &contract.TypedError{
			Code:       contract.ErrEmbeddingSpaceMismatch,
			HTTPStatus: http.StatusUnprocessableEntity,
			RouteID:    route.RouteID,
			Operation:  contract.OperationEmbedding,
			Message:    "route model/adapter is incompatible with expected embedding_space",
		}
	}
	return nil
}

func (e *Engine) recordErrorAudit(ctx context.Context, scope host.RequestScope, route contract.RouteCandidate, op contract.OperationKind, attempt int, outcome string, code contract.ErrorCode, policyVer string, started time.Time) {
	e.recordAudit(ctx, host.AuditEvent{
		Source:        route.Connection.Source,
		Timestamp:     time.Now().UTC(),
		RequestID:     scope.RequestID,
		TenantID:      scope.TenantID,
		RouteID:       route.RouteID,
		ConnectionID:  route.Connection.ID,
		ProviderID:    route.Connection.ProviderID,
		Operation:     op,
		Model:         route.Model,
		Attempt:       attempt,
		Outcome:       outcome,
		ErrorCode:     code,
		PolicyVersion: policyVer,
		LatencyMS:     time.Since(started).Milliseconds(),
	})
}

func (e *Engine) recordAudit(ctx context.Context, ev host.AuditEvent) {
	if e.cfg.Audit != nil {
		e.cfg.Audit.Record(ctx, ev)
	}
}

func cacheHitUsage(route contract.RouteCandidate, op contract.OperationKind, model string, attempt int) *contract.UsageEvent {
	return &contract.UsageEvent{
		Source:         route.Connection.Source,
		ProviderID:     route.Connection.ProviderID,
		ConnectionID:   route.Connection.ID,
		RouteID:        route.RouteID,
		Operation:      op,
		Model:          model,
		Attempt:        attempt,
		Cached:         true,
		Unit:           contract.UsageUnitTokens,
		InputTokens:    contract.Int64Ptr(0),
		OutputTokens:   contract.Int64Ptr(0),
		TotalTokens:    contract.Int64Ptr(0),
		CostMicrosUSD:  contract.Int64Ptr(0),
		CostProvenance: contract.CostProvenanceCacheHit,
		LatencyMS:      0,
	}
}

func summarizeFindings(findings []host.PrivacyFinding) map[string]int {
	if len(findings) == 0 {
		return nil
	}
	out := make(map[string]int, len(findings))
	for _, f := range findings {
		out[f.Category] += f.Count
	}
	return out
}

func nonEmptyOr(val, fallback string) string {
	if val != "" {
		return val
	}
	return fallback
}
