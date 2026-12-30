package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
	"github.com/nextlevelbuilder/dewee-router/privacy"
)

type staticCredResolver struct {
	mu      sync.RWMutex
	token   string
	version string
	err     error
	calls   atomic.Int32
}

func (r *staticCredResolver) Resolve(_ context.Context, _ host.RequestScope, _ contract.ConnectionSpec, _ contract.OperationKind) (host.Credential, error) {
	r.calls.Add(1)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.err != nil {
		return host.Credential{}, r.err
	}
	return host.Credential{BearerToken: r.token, Version: r.version}, nil
}

type recordingAuthorizer struct {
	allow   func(target host.EgressTarget) (bool, string)
	mu      sync.Mutex
	targets []host.EgressTarget
}

func (a *recordingAuthorizer) AuthorizeEgress(_ context.Context, _ host.RequestScope, target host.EgressTarget) (host.EgressDecision, error) {
	a.mu.Lock()
	a.targets = append(a.targets, target)
	a.mu.Unlock()
	if a.allow != nil {
		ok, reason := a.allow(target)
		return host.EgressDecision{Allowed: ok, Reason: reason, PolicyVersion: "pol-v1"}, nil
	}
	return host.EgressDecision{Allowed: true, PolicyVersion: "pol-v1"}, nil
}

type recordingAudit struct {
	mu     sync.Mutex
	events []host.AuditEvent
}

func (a *recordingAudit) Record(_ context.Context, ev host.AuditEvent) {
	a.mu.Lock()
	a.events = append(a.events, ev)
	a.mu.Unlock()
}

func loadGolden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", "golden", name))
	if err != nil {
		t.Fatalf("load golden %s: %v", name, err)
	}
	return b
}

func TestGoldenChatStreamEmbedSystemOneAndDiscovery(t *testing.T) {
	chatGolden := loadGolden(t, "chat_completion.json")
	streamGolden := loadGolden(t, "chat_stream.sse")
	jevGolden := loadGolden(t, "systemone_jev.json")
	clefGolden := loadGolden(t, "systemone_clef.json")
	modelsGolden := loadGolden(t, "models_discovery.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-api-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write(streamGolden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(chatGolden)
		case "/v1/embeddings":
			vec := make([]float64, 1536)
			vec[0] = 0.25
			vec[1535] = 0.75
			resp := map[string]any{
				"model": "text-embedding-3-small",
				"data":  []map[string]any{{"index": 0, "embedding": vec}},
				"usage": map[string]any{"prompt_tokens": 5, "total_tokens": 5},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(modelsGolden)
		case "/v1/systemone":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(jevGolden)
		case "/clef":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(clefGolden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	creds := &staticCredResolver{token: "test-api-key", version: "v1"}
	auth := &recordingAuthorizer{}
	audit := &recordingAudit{}
	engine := NewEngine(Config{
		Credentials: creds,
		Egress:      auth,
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced, AllowCacheOnClean: true}),
		Audit:       audit,
	})

	ctx := context.Background()
	scope := host.RequestScope{TenantID: "t-1", PrincipalID: "u-1", RequestID: "req-1", PolicyVersion: "pol-v1"}
	openAIConn := contract.ConnectionSpec{Source: contract.FundingLocal,
		ID:                "conn-1",
		ProviderID:        "openai",
		AdapterFamily:     "openai_compat",
		APIBase:           srv.URL + "/v1",
		AllowPrivateHosts: true,
	}

	// 1. Chat (with tool call)
	chatResp, err := engine.Chat(ctx, scope, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{RouteID: "r-chat", Connection: openAIConn, Model: "gpt-4o-mini"}},
	}, contract.ChatRequest{
		Messages: []contract.Message{{Role: "user", Content: "Check order ORD-42"}},
	})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if chatResp.FinishReason != "tool_calls" || len(chatResp.ToolCalls) != 1 || chatResp.ToolCalls[0].Name != "lookup_order" {
		t.Fatalf("unexpected chat response: %+v", chatResp)
	}
	if chatResp.Usage == nil || chatResp.Usage.InputTokens == nil || *chatResp.Usage.InputTokens != 18 {
		t.Fatalf("unexpected chat usage: %+v", chatResp.Usage)
	}

	// 2. ChatStream (SSE)
	var chunks []string
	streamResp, err := engine.ChatStream(ctx, scope, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{RouteID: "r-stream", Connection: openAIConn, Model: "gpt-4o-mini"}},
	}, contract.ChatRequest{
		Messages: []contract.Message{{Role: "user", Content: "Stream hello"}},
	}, func(c contract.StreamChunk) {
		if c.Content != "" {
			chunks = append(chunks, c.Content)
		}
	})
	if err != nil {
		t.Fatalf("ChatStream failed: %v", err)
	}
	if streamResp.Content != "Hello world!" || len(chunks) != 2 {
		t.Fatalf("unexpected stream content=%q chunks=%v", streamResp.Content, chunks)
	}

	// 3. Embedding (1536-dim space identity preserved)
	space1536 := &contract.EmbeddingSpace{
		AdapterFamily:  "openai_compat",
		CanonicalModel: "text-embedding-3-small",
		Dimensions:     1536,
		Metric:         "cosine",
	}
	embResp, err := engine.Embed(ctx, scope, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{
			RouteID:        "r-embed",
			Connection:     openAIConn,
			Model:          "text-embedding-3-small",
			EmbeddingSpace: space1536,
		}},
	}, contract.EmbeddingRequest{
		Inputs:        []string{"semantic memory chunk"},
		ExpectedSpace: space1536,
	})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if len(embResp.Embeddings) != 1 || len(embResp.Embeddings[0]) != 1536 {
		t.Fatalf("unexpected embedding dims: %d", len(embResp.Embeddings[0]))
	}

	// 4. System One (Jev & Clef framing)
	sysReq := contract.SystemOneRequest{
		Model: "jev-1",
		State: "Customer asking for urgent refund",
		Questions: map[string]contract.SystemOneQuestion{
			"needs_reply": {
				Type:         contract.QuestionNoul,
				Instructions: "Should we reply?",
				Criteria:     contract.NoulCriteria{True: "yes", False: "no"},
			},
			"urgency": {
				Type:         contract.QuestionScore,
				Instructions: "Urgency level",
				Criteria:     []string{"low", "high"},
			},
		},
	}
	jevResp, err := engine.EvaluateSystemOne(ctx, scope, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{
			RouteID: "r-jev",
			Connection: contract.ConnectionSpec{Source: contract.FundingLocal,
				ID:                "conn-jev",
				ProviderID:        "typesafe",
				AdapterFamily:     "systemone_jev",
				APIBase:           srv.URL,
				AllowPrivateHosts: true,
			},
			Model: "jev-1",
		}},
	}, sysReq)
	if err != nil {
		t.Fatalf("EvaluateSystemOne (Jev) failed: %v", err)
	}
	if jevResp.Answers["route_bucket"].Value != "support" {
		t.Fatalf("unexpected jev answer: %+v", jevResp.Answers)
	}

	clefResp, err := engine.EvaluateSystemOne(ctx, scope, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{
			RouteID: "r-clef",
			Connection: contract.ConnectionSpec{Source: contract.FundingLocal,
				ID:                "conn-clef",
				ProviderID:        "cloudflare_workers_ai",
				AdapterFamily:     "systemone_clef",
				APIBase:           srv.URL + "/clef",
				AllowPrivateHosts: true,
			},
			Model: "@cf/typesafe/clef-1",
		}},
	}, sysReq)
	if err != nil {
		t.Fatalf("EvaluateSystemOne (Clef) failed: %v", err)
	}
	if clefResp.Answers["urgency"].Value != "low" {
		t.Fatalf("unexpected clef answer: %+v", clefResp.Answers)
	}

	// 5. Discovery (distinguishes advertised/discovered from entitled=unknown & unverified)
	models, err := engine.DiscoverModels(ctx, scope, contract.RouteCandidate{
		RouteID:    "r-discover",
		Connection: openAIConn,
	})
	if err != nil {
		t.Fatalf("DiscoverModels failed: %v", err)
	}
	if len(models) != 2 || models[0].Entitled != contract.EntitlementUnknown || models[0].Verified != contract.VerificationUnverified {
		t.Fatalf("unexpected discovery descriptors: %+v", models)
	}
}

func TestPrivacyBlockZeroUpstreamZeroFallbackAndZeroLeak(t *testing.T) {
	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	audit := &recordingAudit{}
	engine := NewEngine(Config{
		Credentials: &staticCredResolver{token: "k", version: "v1"},
		Egress:      &recordingAuthorizer{},
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced}),
		Audit:       audit,
	})

	secret := "sk-proj-UltraSensitiveKey0123456789abcdef"
	conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "c1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL, AllowPrivateHosts: true}
	plan := contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "primary", Connection: conn, Model: "gpt-4o-mini"},
			{RouteID: "fallback", Connection: conn, Model: "gpt-4o"},
		},
	}

	_, err := engine.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, plan, contract.ChatRequest{
		Messages: []contract.Message{{Role: "user", Content: "Use key " + secret}},
	})
	var te *contract.TypedError
	if !errors.As(err, &te) || te.Code != contract.ErrPrivacyBlocked {
		t.Fatalf("expected ErrPrivacyBlocked, got %v", err)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("privacy block must cause ZERO upstream HTTP calls, got %d", upstreamHits.Load())
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatal("raw secret leaked in error string")
	}
	auditBytes, _ := json.Marshal(audit.events)
	if strings.Contains(string(auditBytes), secret) {
		t.Fatal("raw secret leaked in audit event")
	}
	if len(audit.events) != 1 || audit.events[0].Outcome != "privacy_blocked" {
		t.Fatalf("expected exactly 1 privacy_blocked audit event (no fallback), got %+v", audit.events)
	}
}

func TestPrivacyRedactSanitizesWirePayloadWithoutMutatingCaller(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		capturedBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	engine := NewEngine(Config{
		Credentials: &staticCredResolver{token: "k", version: "v1"},
		Egress:      &recordingAuthorizer{},
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced, AllowCacheOnClean: true}),
		Cache:       NewMemoryCache(32),
	})

	origContent := "Email customer@private.org about order."
	req := contract.ChatRequest{
		Messages: []contract.Message{{Role: "user", Content: origContent}},
	}
	conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "c1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL, AllowPrivateHosts: true}
	resp, err := engine.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		AllowCache: true,
		Candidates: []contract.RouteCandidate{{RouteID: "r1", Connection: conn, Model: "gpt-4o-mini"}},
	}, req)
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if strings.Contains(capturedBody, "customer@private.org") {
		t.Fatalf("raw email leaked to upstream wire payload: %s", capturedBody)
	}
	if !strings.Contains(capturedBody, "[REDACTED:EMAIL]") {
		t.Fatalf("expected redacted placeholder in wire payload: %s", capturedBody)
	}
	if req.Messages[0].Content != origContent {
		t.Fatal("caller ChatRequest was mutated")
	}
	// Usage unknown when upstream omits usage field (nil != 0).
	if resp.Usage == nil || resp.Usage.InputTokens != nil || resp.Usage.CostProvenance != contract.CostProvenanceUnknown {
		t.Fatalf("expected unknown usage (nil tokens), got %+v", resp.Usage)
	}
}

func TestFallbackOnRefusalVsNoFallbackOnUnknownOutcomeOrPartialStream(t *testing.T) {
	var primaryHits, fallbackHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/p503/chat/completions":
			primaryHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/p502/chat/completions":
			primaryHits.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		case "/pstream-fail/chat/completions":
			primaryHits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"model\":\"m\",\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {corrupt-json}\n\n"))
		case "/fallback/chat/completions":
			fallbackHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ok","model":"gpt-4o","choices":[{"message":{"role":"assistant","content":"from-fallback"},"finish_reason":"stop"}]}`))
		}
	}))
	defer srv.Close()

	auth := &recordingAuthorizer{}
	engine := NewEngine(Config{
		Credentials: &staticCredResolver{token: "k", version: "v1"},
		Egress:      auth,
	})
	mkConn := func(prefix string) contract.ConnectionSpec {
		return contract.ConnectionSpec{Source: contract.FundingLocal, ID: prefix, ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL + "/" + prefix, AllowPrivateHosts: true}
	}

	// 1. Pre-execution 503 refusal falls back and re-checks egress per attempt.
	resp, err := engine.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "r1", Connection: mkConn("p503"), Model: "m1"},
			{RouteID: "r2", Connection: mkConn("fallback"), Model: "m2"},
		},
	}, contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "hi"}}})
	if err != nil || resp.Content != "from-fallback" || len(auth.targets) != 2 {
		t.Fatalf("expected fallback after 503 with 2 egress checks, got resp=%+v err=%v targets=%d", resp, err, len(auth.targets))
	}

	// 2. 502 unknown outcome NEVER falls back.
	fallbackHits.Store(0)
	_, err = engine.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "r1", Connection: mkConn("p502"), Model: "m1"},
			{RouteID: "r2", Connection: mkConn("fallback"), Model: "m2"},
		},
	}, contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "hi"}}})
	var te *contract.TypedError
	if !errors.As(err, &te) || te.Code != contract.ErrUnknownOutcome || fallbackHits.Load() != 0 {
		t.Fatalf("502 must fail with ErrUnknownOutcome and 0 fallback hits, got err=%v fallbackHits=%d", err, fallbackHits.Load())
	}

	// 3. Partial stream failure NEVER falls back.
	fallbackHits.Store(0)
	_, err = engine.ChatStream(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "r1", Connection: mkConn("pstream-fail"), Model: "m1"},
			{RouteID: "r2", Connection: mkConn("fallback"), Model: "m2"},
		},
	}, contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "hi"}}}, nil)
	if !errors.As(err, &te) || !te.PartialOutput || fallbackHits.Load() != 0 {
		t.Fatalf("partial stream failure must set PartialOutput=true and 0 fallback hits, got err=%v fallbackHits=%d", err, fallbackHits.Load())
	}
}

func TestEmbeddingRefusesCrossSpaceFallback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	engine := NewEngine(Config{
		Credentials: &staticCredResolver{token: "k", version: "v1"},
		Egress:      &recordingAuthorizer{},
	})
	conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "c1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL, AllowPrivateHosts: true}
	spaceA := &contract.EmbeddingSpace{AdapterFamily: "openai_compat", CanonicalModel: "text-embedding-3-small", Dimensions: 1536, Metric: "cosine"}
	spaceB := &contract.EmbeddingSpace{AdapterFamily: "openai_compat", CanonicalModel: "text-embedding-3-large", Dimensions: 1536, Metric: "cosine"}

	_, err := engine.Embed(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "primary", Connection: conn, Model: "text-embedding-3-small", EmbeddingSpace: spaceA},
			{RouteID: "incompatible-fb", Connection: conn, Model: "text-embedding-3-large", EmbeddingSpace: spaceB},
		},
	}, contract.EmbeddingRequest{Inputs: []string{"hello"}, ExpectedSpace: spaceA})
	var te *contract.TypedError
	if !errors.As(err, &te) || te.Code != contract.ErrEmbeddingSpaceMismatch {
		t.Fatalf("expected ErrEmbeddingSpaceMismatch on incompatible fallback, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected invalid plan refused before any call, got %d", hits.Load())
	}
}

func TestCacheScopeIsolationInvalidationZeroDoubleBillingAndCredentialRotation(t *testing.T) {
	var hits atomic.Int32
	var lastAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"cached-reply"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()

	cache := NewMemoryCache(64)
	creds := &staticCredResolver{token: "tok-v1", version: "cred-1"}
	engine := NewEngine(Config{
		Credentials: creds,
		Egress:      &recordingAuthorizer{},
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced, AllowCacheOnClean: true}),
		Cache:       cache,
		CacheTTL:    time.Minute,
	})

	conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "conn-1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL, AllowPrivateHosts: true}
	plan := contract.RoutePlan{
		AllowCache: true,
		Candidates: []contract.RouteCandidate{{RouteID: "r1", Connection: conn, Model: "gpt-4o-mini"}},
	}
	req := contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "ping"}}}
	scopeT1 := host.RequestScope{TenantID: "tenant-1", PolicyVersion: "pol-1", CacheEpoch: "ep-1"}

	// First call -> cache miss (1 upstream hit)
	r1, err := engine.Chat(context.Background(), scopeT1, plan, req)
	if err != nil || r1.Cached || hits.Load() != 1 {
		t.Fatalf("first call expected miss: r1=%+v err=%v hits=%d", r1, err, hits.Load())
	}
	if lastAuth.Load() != "Bearer tok-v1" {
		t.Fatalf("unexpected auth header: %v", lastAuth.Load())
	}

	// Second call same scope -> cache HIT, 0 additional upstream call, 0 billed tokens!
	r2, err := engine.Chat(context.Background(), scopeT1, plan, req)
	if err != nil || !r2.Cached || hits.Load() != 1 {
		t.Fatalf("second call expected cache hit: r2=%+v err=%v hits=%d", r2, err, hits.Load())
	}
	if r2.Usage == nil || !r2.Usage.Cached || *r2.Usage.TotalTokens != 0 || r2.Usage.CostProvenance != contract.CostProvenanceCacheHit {
		t.Fatalf("cache hit must report 0 upstream billed tokens: %+v", r2.Usage)
	}

	// Different tenant -> cache MISS (strict tenant isolation!)
	scopeT2 := host.RequestScope{TenantID: "tenant-2", PolicyVersion: "pol-1", CacheEpoch: "ep-1"}
	r3, err := engine.Chat(context.Background(), scopeT2, plan, req)
	if err != nil || r3.Cached || hits.Load() != 2 {
		t.Fatalf("tenant-2 must not hit tenant-1 cache: r3=%+v err=%v hits=%d", r3, err, hits.Load())
	}

	// CacheBypass -> cache MISS
	scopeBypass := scopeT1
	scopeBypass.CacheBypass = true
	r4, err := engine.Chat(context.Background(), scopeBypass, plan, req)
	if err != nil || r4.Cached || hits.Load() != 3 {
		t.Fatalf("CacheBypass must skip cache: r4=%+v err=%v hits=%d", r4, err, hits.Load())
	}

	// Credential rotation -> version changes -> cache MISS & new Bearer token immediately used
	creds.mu.Lock()
	creds.token = "tok-v2"
	creds.version = "cred-2"
	creds.mu.Unlock()
	r5, err := engine.Chat(context.Background(), scopeT1, plan, req)
	if err != nil || r5.Cached || hits.Load() != 4 || lastAuth.Load() != "Bearer tok-v2" {
		t.Fatalf("credential rotation must miss cache and use new token: r5=%+v err=%v hits=%d auth=%v", r5, err, hits.Load(), lastAuth.Load())
	}

	// Explicit scope invalidation -> cache MISS
	cache.InvalidateScope(context.Background(), ScopeKey("tenant-1", "conn-1"))
	r6, err := engine.Chat(context.Background(), scopeT1, plan, req)
	if err != nil || r6.Cached || hits.Load() != 5 {
		t.Fatalf("InvalidateScope must evict cached entry: r6=%+v err=%v hits=%d", r6, err, hits.Load())
	}

	// Credential revocation -> ErrUnauthorized with 0 new upstream calls
	creds.mu.Lock()
	creds.err = errors.New("credential revoked")
	creds.mu.Unlock()
	_, err = engine.Chat(context.Background(), scopeT1, plan, req)
	var te *contract.TypedError
	if !errors.As(err, &te) || te.Code != contract.ErrUnauthorized || hits.Load() != 5 {
		t.Fatalf("revoked credential must fail with ErrUnauthorized and 0 upstream calls: err=%v hits=%d", err, hits.Load())
	}
}

func TestEngineConcurrentCallsAndCacheInvalidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c-par","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	}))
	defer srv.Close()

	cache := NewMemoryCache(128)
	engine := NewEngine(Config{
		Credentials: &staticCredResolver{token: "k", version: "v1"},
		Egress:      &recordingAuthorizer{},
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced, AllowCacheOnClean: true}),
		Cache:       cache,
	})
	conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "c1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL, AllowPrivateHosts: true}
	plan := contract.RoutePlan{
		AllowCache: true,
		Candidates: []contract.RouteCandidate{{RouteID: "r1", Connection: conn, Model: "gpt-4o-mini"}},
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			scope := host.RequestScope{TenantID: "t-par", PolicyVersion: "pol-1"}
			if idx%4 == 0 {
				cache.InvalidateScope(context.Background(), ScopeKey("t-par", "c1"))
			}
			_, err := engine.Chat(context.Background(), scope, plan, contract.ChatRequest{
				Messages: []contract.Message{{Role: "user", Content: "concurrent hello"}},
			})
			if err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent engine call failed: %v", err)
	}
}

type stubPrivacyEnforcer struct {
	decision host.PrivacyDecision
	err      error
}

func (s *stubPrivacyEnforcer) InspectPayload(_ context.Context, _ host.RequestScope, _ host.EgressTarget, _ []byte) (host.PrivacyDecision, error) {
	return s.decision, s.err
}

type recordingBudget struct {
	admitted atomic.Int32
	settled  atomic.Int32
	released atomic.Int32
	admitErr error
}

func (b *recordingBudget) Admit(_ context.Context, _ host.RequestScope, _ host.EgressTarget) (host.BudgetReservation, error) {
	if b.admitErr != nil {
		return host.BudgetReservation{}, b.admitErr
	}
	b.admitted.Add(1)
	return host.BudgetReservation{ReservationID: "res-1"}, nil
}

func (b *recordingBudget) Settle(_ context.Context, _ host.RequestScope, _ host.BudgetReservation, _ contract.UsageEvent) error {
	b.settled.Add(1)
	return nil
}

func (b *recordingBudget) Release(_ context.Context, _ host.RequestScope, _ host.BudgetReservation, _ string) error {
	b.released.Add(1)
	return nil
}

func TestQARegressionsPrivacyFailClosedBudgetSettleEffectiveModelBillingAndCacheCleanup(t *testing.T) {
	embGolden := loadGolden(t, "embedding.json")
	modelsGolden := loadGolden(t, "models_discovery.json")

	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/embeddings":
			_, _ = w.Write(embGolden)
		case "/v1/models":
			_, _ = w.Write(modelsGolden)
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"id":"ok","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
		case "/429/chat/completions":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Fail-closed when PrivacyEnforcer returns Redact with empty SanitizedPayload or unknown action.
	for _, dec := range []host.PrivacyDecision{
		{Mode: host.PrivacyModeBalanced, Action: host.PrivacyActionRedact, SanitizedPayload: nil},
		{Mode: host.PrivacyModeBalanced, Action: host.PrivacyAction("weird_unknown_action")},
	} {
		upstreamHits.Store(0)
		audit := &recordingAudit{}
		eng := NewEngine(Config{
			Privacy: &stubPrivacyEnforcer{decision: dec},
			Audit:   audit,
		})
		conn := contract.ConnectionSpec{Source: contract.FundingLocal, ID: "c1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: srv.URL + "/v1", AllowPrivateHosts: true}
		_, err := eng.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
			Candidates: []contract.RouteCandidate{{RouteID: "r1", Connection: conn, Model: "gpt-4o-mini"}},
		}, contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "hello"}}})
		var te *contract.TypedError
		if !errors.As(err, &te) || te.Code != contract.ErrPrivacyBlocked || upstreamHits.Load() != 0 {
			t.Fatalf("expected ErrPrivacyBlocked with 0 upstream hits for %+v, got err=%v hits=%d", dec, err, upstreamHits.Load())
		}
		if len(audit.events) != 1 || audit.events[0].Outcome != "privacy_blocked" {
			t.Fatalf("expected privacy_blocked audit event, got %+v", audit.events)
		}
	}

	// 2. Effective model resolved from req.Model BEFORE AuthorizeEgress & AuditEvent,
	//    and Budget.Settle is always called even on DiscoverModels (nil adapter usage).
	auth := &recordingAuthorizer{}
	budget := &recordingBudget{}
	audit := &recordingAudit{}
	eng := NewEngine(Config{
		Egress: auth,
		Budget: budget,
		Audit:  audit,
	})
	conn := contract.ConnectionSpec{Source: contract.FundingLocal,
		ID:                      "c1",
		ProviderID:              "openai",
		Class:                   contract.ProviderClassDirectAPI,
		LocalProcessingDeclared: false,
		AdapterFamily:           "openai_compat",
		APIBase:                 srv.URL + "/v1",
		AllowPrivateHosts:       true,
	}
	_, err := eng.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{RouteID: "r-empty-model", Connection: conn}}, // route.Model is empty!
	}, contract.ChatRequest{Model: "gpt-4o-mini", Messages: []contract.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if len(auth.targets) != 1 || auth.targets[0].Model != "gpt-4o-mini" || auth.targets[0].ProviderClass != contract.ProviderClassDirectAPI {
		t.Fatalf("expected effective model and ProviderClass in EgressTarget, got %+v", auth.targets)
	}
	if _, err := eng.DiscoverModels(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RouteCandidate{RouteID: "r-disc", Connection: conn}); err != nil {
		t.Fatalf("DiscoverModels failed: %v", err)
	}
	if budget.admitted.Load() != 2 || budget.settled.Load() != 2 {
		t.Fatalf("expected all admitted budget reservations settled (admitted=%d settled=%d)", budget.admitted.Load(), budget.settled.Load())
	}

	// 3. Golden embedding.json + refusal of embedding fallback missing declared EmbeddingSpace.
	space4 := &contract.EmbeddingSpace{AdapterFamily: "openai_compat", CanonicalModel: "text-embedding-3-small", Dimensions: 4, Metric: "cosine"}
	embResp, err := eng.Embed(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{RouteID: "r-emb", Connection: conn, Model: "text-embedding-3-small", EmbeddingSpace: space4}},
	}, contract.EmbeddingRequest{Inputs: []string{"test"}, ExpectedSpace: space4})
	if err != nil || len(embResp.Embeddings) != 1 || len(embResp.Embeddings[0]) != 4 {
		t.Fatalf("golden embedding failed: resp=%+v err=%v", embResp, err)
	}
	conn429 := conn
	conn429.APIBase = srv.URL + "/429"
	// Fallback without declared EmbeddingSpace must be refused.
	_, err = eng.Embed(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "r-emb-1", Connection: conn429, Model: "text-embedding-3-small", EmbeddingSpace: space4},
			{RouteID: "r-emb-2", Connection: conn, Model: "text-embedding-3-small", EmbeddingSpace: nil},
		},
	}, contract.EmbeddingRequest{Inputs: []string{"test"}, ExpectedSpace: space4})
	var te *contract.TypedError
	if !errors.As(err, &te) || te.Code != contract.ErrEmbeddingSpaceMismatch {
		t.Fatalf("expected ErrEmbeddingSpaceMismatch when fallback omits EmbeddingSpace, got %v", err)
	}

	// 4. Refuse silent fallback from direct_api (BYOK) to cloud_managed (Router Cloud).
	managedConn := conn
	managedConn.ID = "router-cloud"
	managedConn.Class = contract.ProviderClassCloudManaged
	_, err = eng.Chat(context.Background(), host.RequestScope{TenantID: "t1"}, contract.RoutePlan{
		Candidates: []contract.RouteCandidate{
			{RouteID: "byok", Connection: conn429, Model: "gpt-4o-mini"},
			{RouteID: "cloud", Connection: managedConn, Model: "gpt-4o-mini"},
		},
	}, contract.ChatRequest{Messages: []contract.Message{{Role: "user", Content: "hi"}}})
	if !errors.As(err, &te) || te.Code != contract.ErrEgressDenied {
		t.Fatalf("expected ErrEgressDenied for silent BYOK -> cloud_managed fallback, got %v", err)
	}

	// 5. MemoryCache cleans up scopeIndex on expiry & capacity eviction (zero leak).
	mc := NewMemoryCache(2)
	now := time.Now()
	mc.now = func() time.Time { return now }
	mc.Put(context.Background(), "s1", "k1", host.CacheEntry{Body: []byte("1"), ExpiresAt: now.Add(time.Second)})
	mc.Put(context.Background(), "s2", "k2", host.CacheEntry{Body: []byte("2"), ExpiresAt: now.Add(time.Hour)})
	// Advance clock past k1 expiry -> Get must remove k1 from entries AND scopeIndex["s1"].
	now = now.Add(2 * time.Second)
	if _, ok := mc.Get(context.Background(), "k1"); ok {
		t.Fatal("expected k1 expired")
	}
	mc.mu.RLock()
	_, s1Exists := mc.scopeIndex["s1"]
	mc.mu.RUnlock()
	if s1Exists {
		t.Fatal("expected scopeIndex[s1] to be cleaned up when last key expired")
	}
	// Overwriting k2 must not evict other entries; filling beyond capacity cleans scopeIndex.
	mc.Put(context.Background(), "s2", "k2", host.CacheEntry{Body: []byte("2b"), ExpiresAt: now.Add(time.Hour)})
	mc.Put(context.Background(), "s3", "k3", host.CacheEntry{Body: []byte("3"), ExpiresAt: now.Add(time.Hour)})
	mc.Put(context.Background(), "s4", "k4", host.CacheEntry{Body: []byte("4"), ExpiresAt: now.Add(time.Hour)})
	mc.mu.RLock()
	totalIndexed := 0
	for _, bucket := range mc.scopeIndex {
		totalIndexed += len(bucket)
	}
	entryCount := len(mc.entries)
	mc.mu.RUnlock()
	if entryCount != 2 || totalIndexed != 2 {
		t.Fatalf("expected bounded cache entries=2 and scopeIndex keys=2, got entries=%d indexed=%d", entryCount, totalIndexed)
	}
}
