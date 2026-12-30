package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/core"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
	"github.com/nextlevelbuilder/dewee-router/privacy"
)

// Server is the thin standalone HTTP wrapper around router/core.Engine.
type Server struct {
	cfg      Config
	engine   *core.Engine
	readKey  func(string) string
	digests  map[string][32]byte
	routes   map[string]RouteConfig
	routeSeq []RouteConfig
	keys     []compiledAPIKey
	limiter  *scopeBudgetAdmitter
	usage    *usageDiagnostics
	mux      *http.ServeMux
	reqSeq   atomic.Uint64
}

type compiledAPIKey struct {
	cfg           APIKeyConfig
	secretHash    [32]byte
	allowedRoutes map[string]bool
}

// New validates cfg and constructs a ready-to-serve standalone Router Server.
func New(cfg Config) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	routes := make(map[string]RouteConfig, len(cfg.Routes))
	routeSeq := make([]RouteConfig, len(cfg.Routes))
	for i, r := range cfg.Routes {
		if r.Class == "" {
			if r.LocalProcessingDeclared {
				r.Class = contract.ProviderClassLocal
			} else {
				r.Class = contract.ProviderClassDirectAPI
			}
		}
		routes[r.ID] = r
		routeSeq[i] = r
	}

	keys := make([]compiledAPIKey, len(cfg.APIKeys))
	keyLimits := make(map[string]APIKeyConfig, len(cfg.APIKeys))
	for i, k := range cfg.APIKeys {
		allowed := make(map[string]bool, len(k.AllowedRoutes))
		for _, rid := range k.AllowedRoutes {
			allowed[rid] = true
		}
		keys[i] = compiledAPIKey{
			cfg:           k,
			secretHash:    sha256.Sum256([]byte(k.resolvedSecret())),
			allowedRoutes: allowed,
		}
		keyLimits[k.ID] = k
	}

	digests := make(map[string][32]byte)
	for _, rc := range routeSeq {
		for _, k := range rc.keyRefs() {
			if k.Env != "" {
				digests[k.Env] = sha256.Sum256([]byte(strings.TrimSpace(os.Getenv(k.Env))))
			}
		}
	}
	s := &Server{
		digests: digests, readKey: os.Getenv,
		cfg:      cfg,
		routes:   routes,
		routeSeq: routeSeq,
		keys:     keys,
		limiter:  newScopeBudgetAdmitter(keyLimits),
		usage:    newUsageDiagnostics(),
		mux:      http.NewServeMux(),
	}

	var cache host.ResponseCache
	if cfg.CacheEnabled {
		cache = core.NewMemoryCache(1024)
	}

	s.engine = core.NewEngine(core.Config{
		Credentials: s,
		Egress:      s,
		Privacy: privacy.NewLocalEnforcer(privacy.LocalConfig{
			Mode:              host.PrivacyMode(cfg.PrivacyMode),
			PolicyVersion:     cfg.PolicyVersion,
			AllowCacheOnClean: cfg.CacheEnabled,
		}),
		Budget:         s.limiter,
		Limits:         s.limiter,
		Audit:          s.usage,
		Cache:          cache,
		CacheTTL:       time.Duration(cfg.CacheTTLSeconds) * time.Second,
		DefaultTimeout: DefaultTimeoutSeconds * time.Second,
	})

	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	s.mux.HandleFunc("POST /v1/embeddings", s.handleEmbeddings)
	s.mux.HandleFunc("POST /v1/systemone", s.handleSystemOne)
	s.mux.HandleFunc("GET /v1/diagnostics/usage", s.handleDiagnosticsUsage)
	return s, nil
}

// ServeHTTP dispatches HTTP requests to the standalone Router server.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// Resolve implements host.CredentialResolver per attempt from configured route env refs.
func (s *Server) Resolve(_ context.Context, scope host.RequestScope, conn contract.ConnectionSpec, op contract.OperationKind) (host.Credential, error) {
	denied := errors.New("credential unavailable for selected scope")
	rc, ok := s.routes[conn.ID]
	caller, verified := s.findKeyByID(scope.PrincipalID)
	if !ok || !verified || !caller.allowedRoutes[rc.ID] || caller.cfg.ScopeID != scope.TenantID ||
		!rc.supportsOp(op) || rc.ProviderID != conn.ProviderID || rc.APIBase != conn.APIBase || rc.Source != conn.Source ||
		rc.OwnerID != conn.OwnerID || rc.AccountID != conn.AccountID {
		return host.Credential{}, denied
	}
	if rc.Source == contract.FundingLocal {
		return host.Credential{BearerToken: rc.resolvedUpstreamKey(), Version: s.cfg.PolicyVersion}, nil
	}
	g := scope.Grant
	if g == nil || !g.ExpiresAt.After(time.Now()) || g.Revision != s.cfg.PolicyVersion || g.Source != rc.Source ||
		g.Purpose != string(op) || g.ConnectionID != rc.ID || g.OwnerID != rc.OwnerID || g.AccountID != rc.AccountID ||
		g.TenantID != scope.TenantID || g.PrincipalID != scope.PrincipalID || g.AgentID != scope.AgentID {
		return host.Credential{}, denied
	}
	for _, key := range rc.keyRefs() {
		if conn.CredentialRef != key.ID {
			continue
		}
		secret := rc.APIKeyLiteral
		if secret == "" {
			secret = strings.TrimSpace(s.readKey(key.Env))
			// A changed key needs a fresh configuration and policy revision.
			if secret == "" || sha256.Sum256([]byte(secret)) != s.digests[key.Env] {
				return host.Credential{}, denied
			}
		}
		return host.Credential{Ref: key.ID, BearerToken: secret, Version: g.Revision}, nil
	}
	return host.Credential{}, denied
}

// Bind one authenticated caller to the selected route. Never infer a grant
// from the requested model, prompt, tool output, or caller-provided headers.
func (s *Server) bindScope(scope host.RequestScope, rc RouteConfig, op contract.OperationKind) host.RequestScope {
	scope.AgentID = "standalone"
	scope.Purpose = string(op)
	if rc.Source == contract.FundingLocal {
		return scope
	}
	models := rc.Models
	if rc.Preset == freeroute.Alias {
		models = freeroute.Models()
	}
	g := &host.Grant{
		TenantID: scope.TenantID, PrincipalID: scope.PrincipalID, AgentID: scope.AgentID, Purpose: scope.Purpose,
		Source: rc.Source, OwnerID: rc.OwnerID, AccountID: rc.AccountID, Revision: s.cfg.PolicyVersion,
		ConnectionID: rc.ID, ProviderID: rc.ProviderID, APIBase: rc.APIBase, GroupID: rc.GroupID, Models: models,
		Operations: []contract.OperationKind{op}, AllowDynamicFree: rc.AllowDynamicFree, ExpiresAt: time.Now().Add(rc.timeout()),
	}
	for _, key := range rc.keyRefs() {
		g.Keys = append(g.Keys, host.KeyRef{ID: key.ID, Version: g.Revision})
	}
	scope.Grant = g
	return scope
}

// AuthorizeEgress implements host.EgressAuthorizer for standalone caller scopes.
func (s *Server) AuthorizeEgress(_ context.Context, scope host.RequestScope, target host.EgressTarget) (host.EgressDecision, error) {
	key, ok := s.findKeyByID(scope.PrincipalID)
	if !ok || key.cfg.ScopeID != scope.TenantID {
		return host.EgressDecision{Allowed: false, Reason: "unverified caller scope"}, nil
	}
	if !key.allowedRoutes[target.RouteID] {
		return host.EgressDecision{Allowed: false, Reason: "caller key is not permitted to use this route", PolicyVersion: s.cfg.PolicyVersion}, nil
	}
	rc, ok := s.routes[target.RouteID]
	if !ok || !rc.supportsOp(target.Operation) || target.ConnectionID != rc.ID || target.EndpointURL != rc.APIBase ||
		target.Source != rc.Source || target.ProviderID != rc.ProviderID || target.OwnerID != rc.OwnerID || target.AccountID != rc.AccountID {
		return host.EgressDecision{Allowed: false, Reason: "operation not enabled on route", PolicyVersion: s.cfg.PolicyVersion}, nil
	}
	allowed := routeAllowsModel(rc, target.Model)
	if rc.Preset == freeroute.Alias {
		allowed = freeroute.IsFreeModel(target.Model) && (target.Model != freeroute.FinalModel || rc.AllowDynamicFree)
	}
	if !allowed {
		return host.EgressDecision{Allowed: false, Reason: "model not allowed on route", PolicyVersion: s.cfg.PolicyVersion}, nil
	}
	return host.EgressDecision{
		Allowed:       true,
		PolicyVersion: s.cfg.PolicyVersion,
	}, nil
}

func (s *Server) findKeyByID(id string) (compiledAPIKey, bool) {
	for _, k := range s.keys {
		if k.cfg.ID == id {
			return k, true
		}
	}
	return compiledAPIKey{}, false
}

// authenticate extracts a Bearer token and compares SHA-256 digests in constant
// time against all configured keys to prevent length or prefix timing leaks.
func (s *Server) authenticate(r *http.Request) (compiledAPIKey, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
		return compiledAPIKey{}, false
	}
	presented := strings.TrimSpace(auth[7:])
	if len(presented) == 0 {
		return compiledAPIKey{}, false
	}
	presentedHash := sha256.Sum256([]byte(presented))
	matchedIdx := -1
	for i, k := range s.keys {
		if subtle.ConstantTimeCompare(presentedHash[:], k.secretHash[:]) == 1 {
			matchedIdx = i
		}
	}
	if matchedIdx < 0 {
		return compiledAPIKey{}, false
	}
	return s.keys[matchedIdx], true
}

func (s *Server) requestScope(r *http.Request, key compiledAPIKey) host.RequestScope {
	reqID := fmt.Sprintf("standalone-%d", s.reqSeq.Add(1))
	cc := strings.ToLower(r.Header.Get("Cache-Control"))
	bypass := strings.Contains(cc, "no-store") || strings.Contains(cc, "no-cache") ||
		strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Dewee-Cache")), "bypass")
	return host.RequestScope{
		TenantID:             key.cfg.ScopeID,
		PrincipalID:          key.cfg.ID,
		RequestID:            reqID,
		PolicyVersion:        s.cfg.PolicyVersion,
		PrivacyPolicyVersion: s.cfg.PolicyVersion,
		CacheBypass:          bypass,
		IdempotencyKey:       strings.TrimSpace(r.Header.Get("Idempotency-Key")),
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"contract_version": contract.ContractVersion,
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	if len(s.routeSeq) == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ready",
		"routes_count": len(s.routeSeq),
		"privacy_mode": s.cfg.PrivacyMode,
	})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	key, ok := s.authenticate(r)
	if !ok {
		writeTypedError(w, &contract.TypedError{Code: contract.ErrUnauthorized, HTTPStatus: http.StatusUnauthorized, Message: "missing or invalid bearer API key"})
		return
	}
	scope := s.requestScope(r, key)
	discoverLive := r.URL.Query().Get("discover") == "1"

	var descriptors []contract.ModelDescriptor
	for _, rc := range s.routeSeq {
		if !key.allowedRoutes[rc.ID] {
			continue
		}
		if discoverLive && rc.supportsOp(contract.OperationModelDiscovery) {
			found, err := s.engine.DiscoverModels(r.Context(), s.bindScope(scope, rc, contract.OperationModelDiscovery), s.toRouteCandidate(rc, contract.OperationModelDiscovery, ""))
			if err != nil {
				writeTypedError(w, err)
				return
			}
			for _, m := range found {
				if containsString(rc.Models, m.ID) {
					descriptors = append(descriptors, m)
				}
			}
			continue
		}
		models := rc.Models
		if len(models) == 0 && rc.DefaultModel != "" {
			models = []string{rc.DefaultModel}
		}
		for _, m := range models {
			descriptors = append(descriptors, contract.ModelDescriptor{
				ID:              m,
				ProviderID:      rc.ProviderID,
				Operations:      append([]contract.OperationKind(nil), rc.Operations...),
				EmbeddingSpace:  rc.EmbeddingSpace,
				Advertised:      true,
				Discovered:      false,
				Entitled:        contract.EntitlementUnknown,
				Implemented:     true,
				Verified:        contract.VerificationUnverified,
				Available:       true,
				DiscoverySource: "standalone_config",
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"object":           "list",
		"contract_version": contract.ContractVersion,
		"data":             descriptors,
	})
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	key, ok := s.authenticate(r)
	if !ok {
		writeTypedError(w, &contract.TypedError{Code: contract.ErrUnauthorized, HTTPStatus: http.StatusUnauthorized, Message: "missing or invalid bearer API key"})
		return
	}
	var wireReq openAIChatRequestWire
	if err := s.decodeBody(w, r, &wireReq); err != nil {
		writeTypedError(w, err)
		return
	}
	req := wireReq.toContract()
	op := contract.OperationChat
	if req.Stream {
		op = contract.OperationChatStream
	}
	plan, err := s.planForRequest(key, op, req.Model, r.Header.Get("X-Dewee-Route"))
	if err != nil {
		writeTypedError(w, err)
		return
	}
	first := plan.Candidates[0]
	scope := s.bindScope(s.requestScope(r, key), s.routes[first.RouteID], first.Operation)
	w.Header().Set("X-Dewee-Source", string(first.Connection.Source))

	if !req.Stream {
		resp, err := s.engine.Chat(r.Context(), scope, plan, req)
		if err != nil {
			writeTypedError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, toOpenAIChatWire(resp))
		return
	}

	// Streaming SSE response.
	flusher, canFlush := w.(http.Flusher)
	headersSent := false
	ensureSSEHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no") // nginx would hold small events back
		w.WriteHeader(http.StatusOK)
	}

	resp, err := s.engine.ChatStream(r.Context(), scope, plan, req, func(ch contract.StreamChunk) {
		if ch.Done {
			return
		}
		delta := make(map[string]any, 2)
		if ch.Content != "" {
			delta["content"] = ch.Content
		}
		if ch.Thinking != "" {
			delta["reasoning_content"] = ch.Thinking
		}
		if len(delta) == 0 {
			return
		}
		ensureSSEHeaders()
		frame := map[string]any{
			"object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0,
				"delta": delta,
			}},
		}
		if b, mErr := json.Marshal(frame); mErr == nil {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			if canFlush {
				flusher.Flush()
			}
		}
	})
	if err != nil {
		if !headersSent {
			writeTypedError(w, err)
			return
		}
		errPayload, _ := json.Marshal(map[string]any{"error": redactErrorPayload(err)})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", errPayload)
		if canFlush {
			flusher.Flush()
		}
		return
	}
	ensureSSEHeaders()
	if len(resp.ToolCalls) > 0 {
		tcs := make([]map[string]any, len(resp.ToolCalls))
		for i, tc := range resp.ToolCalls {
			tType := tc.Type
			if tType == "" {
				tType = "function"
			}
			tcs[i] = map[string]any{
				"index": i,
				"id":    tc.ID,
				"type":  tType,
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
			}
		}
		tcFrame := map[string]any{
			"id":     resp.ID,
			"object": "chat.completion.chunk",
			"model":  resp.Model,
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": tcs,
				},
			}},
		}
		if b, mErr := json.Marshal(tcFrame); mErr == nil {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
	}
	finalFrame := map[string]any{
		"id":     resp.ID,
		"object": "chat.completion.chunk",
		"model":  resp.Model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": resp.FinishReason,
		}},
	}
	if resp.Usage != nil {
		finalFrame["usage"] = resp.Usage
	}
	if b, mErr := json.Marshal(finalFrame); mErr == nil {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if canFlush {
		flusher.Flush()
	}
}

func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	key, ok := s.authenticate(r)
	if !ok {
		writeTypedError(w, &contract.TypedError{Code: contract.ErrUnauthorized, HTTPStatus: http.StatusUnauthorized, Message: "missing or invalid bearer API key"})
		return
	}
	var wire struct {
		Model          string                   `json:"model"`
		Input          any                      `json:"input"`
		Inputs         []string                 `json:"inputs"`
		EncodingFormat string                   `json:"encoding_format,omitempty"`
		ExpectedSpace  *contract.EmbeddingSpace `json:"expected_space,omitempty"`
	}
	if err := s.decodeBody(w, r, &wire); err != nil {
		writeTypedError(w, err)
		return
	}
	inputs := wire.Inputs
	if len(inputs) == 0 && wire.Input != nil {
		switch v := wire.Input.(type) {
		case string:
			inputs = []string{v}
		case []any:
			for _, item := range v {
				str, ok := item.(string)
				if !ok {
					writeTypedError(w, &contract.TypedError{Code: contract.ErrInvalidRequest, HTTPStatus: http.StatusBadRequest, Operation: contract.OperationEmbedding, Message: "embedding input array must contain strings"})
					return
				}
				inputs = append(inputs, str)
			}
		default:
			writeTypedError(w, &contract.TypedError{Code: contract.ErrInvalidRequest, HTTPStatus: http.StatusBadRequest, Operation: contract.OperationEmbedding, Message: "embedding input must be string or array of strings"})
			return
		}
	}

	plan, err := s.planForRequest(key, contract.OperationEmbedding, wire.Model, r.Header.Get("X-Dewee-Route"))
	if err != nil {
		writeTypedError(w, err)
		return
	}
	first := plan.Candidates[0]
	scope := s.bindScope(s.requestScope(r, key), s.routes[first.RouteID], first.Operation)
	w.Header().Set("X-Dewee-Source", string(first.Connection.Source))
	resp, err := s.engine.Embed(r.Context(), scope, plan, contract.EmbeddingRequest{
		Model:          wire.Model,
		Inputs:         inputs,
		EncodingFormat: wire.EncodingFormat,
		ExpectedSpace:  wire.ExpectedSpace,
	})
	if err != nil {
		writeTypedError(w, err)
		return
	}
	data := make([]map[string]any, len(resp.Embeddings))
	for i, vec := range resp.Embeddings {
		data[i] = map[string]any{
			"object":    "embedding",
			"index":     i,
			"embedding": vec,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"model":  resp.Model,
		"space":  resp.Space,
		"data":   data,
		"usage":  resp.Usage,
		"cached": resp.Cached,
	})
}

func (s *Server) handleSystemOne(w http.ResponseWriter, r *http.Request) {
	key, ok := s.authenticate(r)
	if !ok {
		writeTypedError(w, &contract.TypedError{Code: contract.ErrUnauthorized, HTTPStatus: http.StatusUnauthorized, Message: "missing or invalid bearer API key"})
		return
	}
	var req contract.SystemOneRequest
	if err := s.decodeBody(w, r, &req); err != nil {
		writeTypedError(w, err)
		return
	}
	plan, err := s.planForRequest(key, contract.OperationSystemOne, req.Model, r.Header.Get("X-Dewee-Route"))
	if err != nil {
		writeTypedError(w, err)
		return
	}
	first := plan.Candidates[0]
	scope := s.bindScope(s.requestScope(r, key), s.routes[first.RouteID], first.Operation)
	w.Header().Set("X-Dewee-Source", string(first.Connection.Source))
	resp, err := s.engine.EvaluateSystemOne(r.Context(), scope, plan, req)
	if err != nil {
		writeTypedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDiagnosticsUsage(w http.ResponseWriter, r *http.Request) {
	key, ok := s.authenticate(r)
	if !ok {
		writeTypedError(w, &contract.TypedError{Code: contract.ErrUnauthorized, HTTPStatus: http.StatusUnauthorized, Message: "missing or invalid bearer API key"})
		return
	}
	// Strictly isolated to the caller's own ScopeID — never exposes other scopes or secrets.
	writeJSON(w, http.StatusOK, map[string]any{
		"scope_id":     key.cfg.ScopeID,
		"privacy_mode": s.cfg.PrivacyMode,
		"note":         "Standalone mode provides local privacy primitives only; agent contextual restoration requires Dewee Gateway.",
		"usage":        s.usage.snapshot(key.cfg.ScopeID),
	})
}

func (s *Server) planForRequest(key compiledAPIKey, op contract.OperationKind, requestedModel, explicitRoute string) (contract.RoutePlan, error) {
	var candidates []contract.RouteCandidate
	explicitRoute = strings.TrimSpace(explicitRoute)
	if explicitRoute != "" {
		rc, ok := s.routes[explicitRoute]
		if !ok {
			return contract.RoutePlan{}, &contract.TypedError{
				Code:       contract.ErrRouteUnknown,
				HTTPStatus: http.StatusNotFound,
				Operation:  op,
				Message:    "unknown route",
			}
		}
		if !key.allowedRoutes[rc.ID] {
			return contract.RoutePlan{}, &contract.TypedError{
				Code:       contract.ErrForbidden,
				HTTPStatus: http.StatusForbidden,
				Operation:  op,
				Message:    "caller key is not permitted to use requested route",
			}
		}
		if !rc.supportsOp(op) {
			return contract.RoutePlan{}, &contract.TypedError{
				Code:       contract.ErrCapabilityUnsupported,
				HTTPStatus: http.StatusBadRequest,
				Operation:  op,
				Message:    fmt.Sprintf("route %q does not support operation %q", rc.ID, op),
			}
		}
		if !routeAllowsModel(rc, requestedModel) {
			return contract.RoutePlan{}, &contract.TypedError{
				Code:       contract.ErrForbidden,
				HTTPStatus: http.StatusForbidden,
				Operation:  op,
				Message:    "model not allowed on route",
			}
		}
		if rc.Preset == freeroute.Alias {
			return s.freePlan(rc, op), nil
		}
		candidates = append(candidates, s.toRouteCandidate(rc, op, requestedModel))
	} else {
		for _, rc := range s.routeSeq {
			if !key.allowedRoutes[rc.ID] || !rc.supportsOp(op) {
				continue
			}
			if !routeAllowsModel(rc, requestedModel) {
				continue
			}
			if rc.Preset == freeroute.Alias {
				// An omitted model uses the first matching default. Never
				// combine a free plan with generic or paid routes.
				if len(candidates) == 0 {
					return s.freePlan(rc, op), nil
				}
				continue
			}
			candidates = append(candidates, s.toRouteCandidate(rc, op, requestedModel))
			break // one caller-selected connection per request
		}
	}
	if len(candidates) == 0 {
		return contract.RoutePlan{}, &contract.TypedError{
			Code:       contract.ErrCapabilityUnsupported,
			HTTPStatus: http.StatusBadRequest,
			Operation:  op,
			Message:    fmt.Sprintf("no permitted route supports operation %q for requested model", op),
		}
	}
	return contract.RoutePlan{
		Candidates: candidates,
		AllowCache: s.cfg.CacheEnabled && op != contract.OperationChatStream,
	}, nil
}

func (s *Server) freePlan(rc RouteConfig, op contract.OperationKind) contract.RoutePlan {
	models := freeroute.Models()
	if !rc.AllowDynamicFree {
		models = models[:len(models)-1]
	}
	plan := contract.RoutePlan{MaxAttempts: len(models)}
	for _, model := range models {
		c := s.toRouteCandidate(rc, op, model)
		c.FreeOnly = true
		plan.Candidates = append(plan.Candidates, c)
	}
	return plan
}

func (s *Server) toRouteCandidate(rc RouteConfig, op contract.OperationKind, requestedModel string) contract.RouteCandidate {
	model := requestedModel
	if model == "" {
		model = rc.DefaultModel
	}
	return contract.RouteCandidate{
		RouteID: rc.ID,
		Connection: contract.ConnectionSpec{
			Source: rc.Source, OwnerID: rc.OwnerID, AccountID: rc.AccountID,
			ID:                      rc.ID,
			ProviderID:              rc.ProviderID,
			Class:                   rc.Class,
			AdapterFamily:           rc.AdapterFamily,
			APIBase:                 rc.APIBase,
			Headers:                 rc.Headers,
			AllowPrivateHosts:       rc.AllowPrivateHosts,
			LocalProcessingDeclared: rc.LocalProcessingDeclared,
		},
		Model:          model,
		Operation:      op,
		EmbeddingSpace: rc.EmbeddingSpace,
		Timeout:        rc.timeout(),
		NonIdempotent:  rc.NonIdempotent,
	}
}

func (s *Server) decodeBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return &contract.TypedError{
				Code:       contract.ErrInvalidRequest,
				HTTPStatus: http.StatusRequestEntityTooLarge,
				Message:    fmt.Sprintf("request body exceeds %d-byte limit", s.cfg.MaxRequestBodyBytes),
			}
		}
		return &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: http.StatusBadRequest,
			Message:    "invalid JSON request body",
		}
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return &contract.TypedError{
			Code:       contract.ErrInvalidRequest,
			HTTPStatus: http.StatusBadRequest,
			Message:    "unexpected trailing content in JSON request body",
		}
	}
	return nil
}

func toOpenAIChatWire(resp *contract.ChatResponse) map[string]any {
	msg := map[string]any{
		"role":    "assistant",
		"content": resp.Content,
	}
	if resp.Thinking != "" {
		msg["reasoning_content"] = resp.Thinking
	}
	if len(resp.ToolCalls) > 0 {
		tcs := make([]map[string]any, len(resp.ToolCalls))
		for i, tc := range resp.ToolCalls {
			tType := tc.Type
			if tType == "" {
				tType = "function"
			}
			tcs[i] = map[string]any{
				"id":   tc.ID,
				"type": tType,
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
			}
		}
		msg["tool_calls"] = tcs
	}
	out := map[string]any{
		"id":      resp.ID,
		"object":  "chat.completion",
		"model":   resp.Model,
		"route":   resp.RouteID,
		"cached":  resp.Cached,
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": resp.FinishReason}},
	}
	if resp.Usage != nil {
		out["usage"] = resp.Usage
	}
	return out
}

func redactErrorPayload(err error) map[string]any {
	var te *contract.TypedError
	if errors.As(err, &te) {
		payload := map[string]any{
			"source":         te.Source,
			"code":           te.Code,
			"message":        te.Message,
			"operation":      te.Operation,
			"partial_output": te.PartialOutput,
		}
		if te.DoNotRetry {
			payload["do_not_retry"] = true
		}
		return payload
	}
	return map[string]any{
		"code":    contract.ErrInternal,
		"message": "internal router error",
	}
}

func writeTypedError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var te *contract.TypedError
	if errors.As(err, &te) && te.HTTPStatus >= 400 && te.HTTPStatus <= 599 {
		status = te.HTTPStatus
		if te.DoNotRetry {
			w.Header().Set("X-Should-Retry", "false")
		} else if te.RetryAfter > 0 {
			// Do not advertise a shorter wait than a millisecond reset requires.
			secs := 1 + (te.RetryAfter-1)/time.Second
			w.Header().Set("Retry-After", fmt.Sprintf("%d", secs))
		}
	}
	writeJSON(w, status, map[string]any{"error": redactErrorPayload(err)})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func routeAllowsModel(rc RouteConfig, requestedModel string) bool {
	if requestedModel == freeroute.Alias {
		return rc.Preset == freeroute.Alias
	}
	if requestedModel == "" {
		return true
	}
	return containsString(rc.Models, requestedModel) || rc.DefaultModel == requestedModel
}

// openAIChatRequestWire accepts both nested OpenAI tool_calls (`function: {name, arguments}`)
// and flat contract tool_calls (`{name, arguments}`) so multi-turn OpenAI SDK clients round-trip cleanly.
type openAIChatRequestWire struct {
	Model       string                    `json:"model,omitempty"`
	Messages    []openAIMessageWire       `json:"messages"`
	Tools       []contract.ToolDefinition `json:"tools,omitempty"`
	MaxTokens   *int                      `json:"max_tokens,omitempty"`
	Temperature *float64                  `json:"temperature,omitempty"`
	ToolChoice  any                       `json:"tool_choice,omitempty"`
	Stream      bool                      `json:"stream,omitempty"`
	Metadata    map[string]any            `json:"metadata,omitempty"`
}

type openAIMessageWire struct {
	Role       string               `json:"role"`
	Content    string               `json:"content"`
	Thinking   string               `json:"thinking,omitempty"`
	ToolCalls  []openAIToolCallWire `json:"tool_calls,omitempty"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	Name       string               `json:"name,omitempty"`
}

type openAIToolCallWire struct {
	ID        string `json:"id"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Function  *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function,omitempty"`
}

func (w openAIChatRequestWire) toContract() contract.ChatRequest {
	msgs := make([]contract.Message, len(w.Messages))
	for i, m := range w.Messages {
		cm := contract.Message{
			Role:       m.Role,
			Content:    m.Content,
			Thinking:   m.Thinking,
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		}
		for _, tc := range m.ToolCalls {
			name, args := tc.Name, tc.Arguments
			if tc.Function != nil {
				if name == "" {
					name = tc.Function.Name
				}
				if args == "" {
					args = tc.Function.Arguments
				}
			}
			cm.ToolCalls = append(cm.ToolCalls, contract.ToolCall{
				ID:        tc.ID,
				Type:      tc.Type,
				Name:      name,
				Arguments: args,
			})
		}
		msgs[i] = cm
	}
	return contract.ChatRequest{
		Model:       w.Model,
		Messages:    msgs,
		Tools:       w.Tools,
		MaxTokens:   w.MaxTokens,
		Temperature: w.Temperature,
		ToolChoice:  w.ToolChoice,
		Stream:      w.Stream,
		Metadata:    w.Metadata,
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// scopeBudgetAdmitter enforces per-API-key concurrency, per-minute rate, and
// optional cumulative token ceilings.
type scopeBudgetAdmitter struct {
	mu       sync.Mutex
	limits   map[string]APIKeyConfig
	inFlight map[string]int
	windows  map[string][]time.Time
	tokens   map[string]int64
	now      func() time.Time
}

func newScopeBudgetAdmitter(limits map[string]APIKeyConfig) *scopeBudgetAdmitter {
	return &scopeBudgetAdmitter{
		limits:   limits,
		inFlight: make(map[string]int),
		windows:  make(map[string][]time.Time),
		tokens:   make(map[string]int64),
		now:      time.Now,
	}
}

func (b *scopeBudgetAdmitter) Admit(_ context.Context, scope host.RequestScope, _ host.EgressTarget) (host.BudgetReservation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	lim, ok := b.limits[scope.PrincipalID]
	if !ok {
		return host.BudgetReservation{}, errors.New("unknown principal")
	}
	if lim.MaxTokens > 0 && b.tokens[scope.PrincipalID] >= lim.MaxTokens {
		return host.BudgetReservation{}, errors.New("token spend limit exceeded")
	}
	if lim.MaxConcurrent > 0 && b.inFlight[scope.PrincipalID] >= lim.MaxConcurrent {
		return host.BudgetReservation{}, errors.New("max concurrent requests exceeded")
	}
	if lim.RequestsPerMinute > 0 {
		now := b.now()
		cutoff := now.Add(-time.Minute)
		prev := b.windows[scope.PrincipalID]
		kept := prev[:0]
		for _, ts := range prev {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) >= lim.RequestsPerMinute {
			b.windows[scope.PrincipalID] = kept
			return host.BudgetReservation{}, errors.New("requests per minute limit exceeded")
		}
		b.windows[scope.PrincipalID] = append(kept, now)
	}
	b.inFlight[scope.PrincipalID]++
	return host.BudgetReservation{ReservationID: scope.PrincipalID}, nil
}

func (b *scopeBudgetAdmitter) Settle(_ context.Context, _ host.RequestScope, res host.BudgetReservation, usage contract.UsageEvent) error {
	b.mu.Lock()
	if b.inFlight[res.ReservationID] > 0 {
		b.inFlight[res.ReservationID]--
	}
	if !usage.Cached {
		var used int64
		if usage.TotalTokens != nil {
			used = *usage.TotalTokens
		} else {
			if usage.InputTokens != nil {
				used += *usage.InputTokens
			}
			if usage.OutputTokens != nil {
				used += *usage.OutputTokens
			}
		}
		if used > 0 {
			b.tokens[res.ReservationID] += used
		}
	}
	b.mu.Unlock()
	return nil
}

func (b *scopeBudgetAdmitter) Release(_ context.Context, _ host.RequestScope, res host.BudgetReservation, _ string) error {
	b.releaseSlot(res.ReservationID)
	return nil
}

func (b *scopeBudgetAdmitter) releaseSlot(principalID string) {
	b.mu.Lock()
	if b.inFlight[principalID] > 0 {
		b.inFlight[principalID]--
	}
	b.mu.Unlock()
}

// usageDiagnostics aggregates safe redacted usage counters per isolated ScopeID.
type usageDiagnostics struct {
	mu      sync.RWMutex
	byScope map[string]map[string]*usageCounter
}

type usageCounter struct {
	Source       contract.FundingSource `json:"source"`
	RouteID      string                 `json:"route_id"`
	Operation    contract.OperationKind `json:"operation"`
	Outcome      string                 `json:"outcome"`
	Count        int64                  `json:"count"`
	InputTokens  int64                  `json:"input_tokens"`
	OutputTokens int64                  `json:"output_tokens"`
}

func newUsageDiagnostics() *usageDiagnostics {
	return &usageDiagnostics{
		byScope: make(map[string]map[string]*usageCounter),
	}
}

func (u *usageDiagnostics) Record(_ context.Context, ev host.AuditEvent) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byScope[ev.TenantID] == nil {
		u.byScope[ev.TenantID] = make(map[string]*usageCounter)
	}
	key := string(ev.Source) + "|" + ev.RouteID + "|" + string(ev.Operation) + "|" + ev.Outcome
	c, ok := u.byScope[ev.TenantID][key]
	if !ok {
		c = &usageCounter{
			Source:    ev.Source,
			RouteID:   ev.RouteID,
			Operation: ev.Operation,
			Outcome:   ev.Outcome,
		}
		u.byScope[ev.TenantID][key] = c
	}
	c.Count++
	if ev.Usage != nil && !ev.Usage.Cached {
		if ev.Usage.InputTokens != nil {
			c.InputTokens += *ev.Usage.InputTokens
		}
		if ev.Usage.OutputTokens != nil {
			c.OutputTokens += *ev.Usage.OutputTokens
		}
	}
}

func (u *usageDiagnostics) snapshot(scopeID string) []usageCounter {
	u.mu.RLock()
	defer u.mu.RUnlock()
	bucket := u.byScope[scopeID]
	out := make([]usageCounter, 0, len(bucket))
	for _, c := range bucket {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RouteID != out[j].RouteID {
			return out[i].RouteID < out[j].RouteID
		}
		if out[i].Operation != out[j].Operation {
			return out[i].Operation < out[j].Operation
		}
		return out[i].Outcome < out[j].Outcome
	})
	return out
}
