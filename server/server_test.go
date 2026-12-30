package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
)

func newMockUpstream(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if r.Header.Get("Authorization") != "Bearer upstream-secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"delta\":{\"content\":\"stand\"}}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"delta\":{\"content\":\"alone\"},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c1","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"standalone-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3,"total_tokens":12}}`))
		case "/v1/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"text-embedding-3-small","data":[{"index":0,"embedding":[0.1,0.2,0.3,0.4]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`))
		case "/v1/systemone":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"jev-1","answers":{"needs_reply":{"type":"noul","noul":0.88},"urgency":{"type":"score","score":0.7,"legend":{"0":"low","1":"high"},"probabilities":{"low":0.3,"high":0.7},"confidence":0.85}},"usage":{"input_tokens":30,"output_tokens":6}}`))
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o-mini","name":"GPT-4o mini"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestStandaloneServerEndToEndAuthScopePrivacyRateAndUnsupported(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := newMockUpstream(t, &upstreamHits)
	defer upstream.Close()

	cfg := Config{
		ListenAddr:          "127.0.0.1:0",
		PrivacyMode:         "balanced",
		CacheEnabled:        true,
		CacheTTLSeconds:     60,
		MaxRequestBodyBytes: 4096,
		APIKeys: []APIKeyConfig{
			{
				ID:      "key-a",
				ScopeID: "scope-a", AllowedRoutes: []string{"openai-main", "jev-main"},
				KeyLiteral:        "client-secret-key-a-1234",
				RequestsPerMinute: 20,
				MaxConcurrent:     4,
			},
			{
				ID:                "key-b",
				ScopeID:           "scope-b",
				KeyLiteral:        "client-secret-key-b-5678",
				AllowedRoutes:     []string{"openai-main"},
				RequestsPerMinute: 2,
				MaxConcurrent:     2,
			},
		},
		Routes: []RouteConfig{
			{
				ID:             "openai-main",
				ProviderID:     "openai",
				AdapterFamily:  "openai_compat",
				APIBase:        upstream.URL + "/v1",
				APIKeyLiteral:  "upstream-secret-key",
				DefaultModel:   "gpt-4o-mini",
				Models:         []string{"gpt-4o-mini", "text-embedding-3-small"},
				Operations:     []contract.OperationKind{contract.OperationChat, contract.OperationChatStream, contract.OperationEmbedding, contract.OperationModelDiscovery},
				EmbeddingSpace: &contract.EmbeddingSpace{AdapterFamily: "openai_compat", CanonicalModel: "text-embedding-3-small", Dimensions: 4, Metric: "cosine"},
				Source:         contract.FundingLocal, AllowPrivateHosts: true,
			},
			{
				ID:            "jev-main",
				ProviderID:    "typesafe",
				AdapterFamily: "systemone_jev",
				APIBase:       upstream.URL,
				APIKeyLiteral: "upstream-secret-key",
				DefaultModel:  "jev-1",
				Models:        []string{"jev-1"},
				Operations:    []contract.OperationKind{contract.OperationSystemOne},
				Source:        contract.FundingLocal, AllowPrivateHosts: true,
			},
		},
	}

	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New server failed: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	doReq := func(method, path, token, body string) (*http.Response, string) {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	// 1. Health & readiness endpoints work unauthenticated without a Dewee account.
	if resp, _ := doReq(http.MethodGet, "/healthz", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d", resp.StatusCode)
	}
	if resp, _ := doReq(http.MethodGet, "/readyz", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("/readyz status = %d", resp.StatusCode)
	}

	// 2. Unauthenticated or invalid key rejected with 401.
	if resp, _ := doReq(http.MethodGet, "/v1/models", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}
	if resp, _ := doReq(http.MethodGet, "/v1/models", "wrong-key-9999", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", resp.StatusCode)
	}

	// 3. /v1/models scoped per key (key-b only sees openai-main, not jev-main).
	respModels, bodyModels := doReq(http.MethodGet, "/v1/models", "client-secret-key-b-5678", "")
	if respModels.StatusCode != http.StatusOK || strings.Contains(bodyModels, "jev-1") || !strings.Contains(bodyModels, "gpt-4o-mini") {
		t.Fatalf("unexpected scoped /v1/models response: status=%d body=%s", respModels.StatusCode, bodyModels)
	}

	// 4. Chat completion + scope-isolated cache hit + SSE streaming.
	chatPayload := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Hello router"}]}`
	r1, b1 := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-a-1234", chatPayload)
	if r1.StatusCode != http.StatusOK || !strings.Contains(b1, "standalone-ok") || upstreamHits.Load() != 1 {
		t.Fatalf("chat failed: status=%d body=%s hits=%d", r1.StatusCode, b1, upstreamHits.Load())
	}
	// Repeat with same key -> cache hit (0 extra upstream calls).
	r2, b2 := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-a-1234", chatPayload)
	if r2.StatusCode != http.StatusOK || !strings.Contains(b2, `"cached":true`) || upstreamHits.Load() != 1 {
		t.Fatalf("expected cache hit for same scope: status=%d body=%s hits=%d", r2.StatusCode, b2, upstreamHits.Load())
	}
	// Same payload with key-b -> isolated scope -> cache MISS (upstream hit #2).
	r3, b3 := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-b-5678", chatPayload)
	if r3.StatusCode != http.StatusOK || strings.Contains(b3, `"cached":true`) || upstreamHits.Load() != 2 {
		t.Fatalf("different scope must not share cache: status=%d body=%s hits=%d", r3.StatusCode, b3, upstreamHits.Load())
	}

	// SSE streaming.
	streamPayload := `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"stream me"}]}`
	rStream, bStream := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-a-1234", streamPayload)
	if rStream.StatusCode != http.StatusOK || !strings.Contains(bStream, "stand") || !strings.Contains(bStream, "alone") || !strings.Contains(bStream, "[DONE]") {
		t.Fatalf("SSE stream failed: status=%d body=%s", rStream.StatusCode, bStream)
	}
	if got := rStream.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("SSE stream: X-Accel-Buffering = %q, want no", got)
	}

	// 5. Embeddings & System One.
	rEmb, bEmb := doReq(http.MethodPost, "/v1/embeddings", "client-secret-key-a-1234", `{"model":"text-embedding-3-small","input":["hello"]}`)
	if rEmb.StatusCode != http.StatusOK || !strings.Contains(bEmb, `"embedding":[0.1,0.2,0.3,0.4]`) {
		t.Fatalf("embeddings failed: status=%d body=%s", rEmb.StatusCode, bEmb)
	}
	sysPayload := `{"model":"jev-1","state":"Customer asked for refund","questions":{"needs_reply":{"type":"noul","instructions":"Reply?","criteria":{"true":"yes","false":"no"}},"urgency":{"type":"score","instructions":"Level","criteria":["low","high"]}}}`
	rS1, bS1 := doReq(http.MethodPost, "/v1/systemone", "client-secret-key-a-1234", sysPayload)
	if rS1.StatusCode != http.StatusOK || !strings.Contains(bS1, `"needs_reply"`) {
		t.Fatalf("systemone failed: status=%d body=%s", rS1.StatusCode, bS1)
	}
	// Key-b is NOT allowed on jev-main -> actionable typed error.
	rS1Denied, bS1Denied := doReq(http.MethodPost, "/v1/systemone", "client-secret-key-b-5678", sysPayload)
	if rS1Denied.StatusCode != http.StatusBadRequest || !strings.Contains(bS1Denied, "capability_unsupported") {
		t.Fatalf("expected capability_unsupported for unpermitted route/op: status=%d body=%s", rS1Denied.StatusCode, bS1Denied)
	}

	// 6. Local privacy blocks secret with ZERO upstream calls and ZERO raw secret leakage.
	beforeHits := upstreamHits.Load()
	secret := "sk-proj-StandaloneLocalSecret0123456789abcd"
	rPriv, bPriv := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-a-1234",
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"My key is `+secret+`"}]}`)
	if rPriv.StatusCode != http.StatusForbidden || !strings.Contains(bPriv, "privacy_blocked") || upstreamHits.Load() != beforeHits {
		t.Fatalf("privacy block failed: status=%d body=%s hits=%d/%d", rPriv.StatusCode, bPriv, upstreamHits.Load(), beforeHits)
	}
	if strings.Contains(bPriv, secret) {
		t.Fatal("raw secret leaked in HTTP error response")
	}

	// 7. Oversized request body rejected cleanly (413).
	oversized := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"` + strings.Repeat("x", 5000) + `"}]}`
	rBig, _ := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-a-1234", oversized)
	if rBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", rBig.StatusCode)
	}

	// 8. Per-key rate limit enforced (key-b has RPM=2; already used 1, next succeeds, 3rd hits 429).
	rRateOK, _ := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-b-5678",
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"second call"}]}`)
	if rRateOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 2nd key-b call to succeed, got %d", rRateOK.StatusCode)
	}
	rRate429, bRate429 := doReq(http.MethodPost, "/v1/chat/completions", "client-secret-key-b-5678",
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"third call"}]}`)
	if rRate429.StatusCode != http.StatusTooManyRequests || !strings.Contains(bRate429, "budget_exceeded") {
		t.Fatalf("expected 429 budget_exceeded on 3rd RPM call, got status=%d body=%s", rRate429.StatusCode, bRate429)
	}

	// 9. /v1/diagnostics/usage is strictly isolated per scope and leaks zero secrets.
	rDiagB, bDiagB := doReq(http.MethodGet, "/v1/diagnostics/usage", "client-secret-key-b-5678", "")
	if rDiagB.StatusCode != http.StatusOK || !strings.Contains(bDiagB, `"scope_id":"scope-b"`) || strings.Contains(bDiagB, "jev-main") {
		t.Fatalf("diagnostics isolation failed: status=%d body=%s", rDiagB.StatusCode, bDiagB)
	}
	if strings.Contains(bDiagB, secret) || strings.Contains(bDiagB, "upstream-secret-key") || strings.Contains(bDiagB, "client-secret-key") {
		t.Fatal("secret leaked in diagnostics response")
	}
}

func TestConfigValidationRejectsUnsafeOrBrokenConfigs(t *testing.T) {
	badConfigs := []Config{
		{}, // missing keys and routes
		{ListenAddr: "bad-addr", APIKeys: []APIKeyConfig{{ID: "k", ScopeID: "s", KeyLiteral: "12345678"}}, Routes: []RouteConfig{{ID: "r", ProviderID: "p", AdapterFamily: "openai_compat", APIBase: "https://example.com", Operations: []contract.OperationKind{contract.OperationChat}}}},
		{PrivacyMode: "invalid", APIKeys: []APIKeyConfig{{ID: "k", ScopeID: "s", KeyLiteral: "12345678"}}, Routes: []RouteConfig{{ID: "r", ProviderID: "p", AdapterFamily: "openai_compat", APIBase: "https://example.com", Operations: []contract.OperationKind{contract.OperationChat}}}},
		{APIKeys: []APIKeyConfig{{ID: "k", ScopeID: "s", KeyLiteral: "short"}}, Routes: []RouteConfig{{ID: "r", ProviderID: "p", AdapterFamily: "openai_compat", APIBase: "https://example.com", Operations: []contract.OperationKind{contract.OperationChat}}}},
	}
	for i, c := range badConfigs {
		if err := c.Validate(); err == nil {
			t.Errorf("badConfig[%d] unexpectedly passed Validate()", i)
		}
	}

	// Ensure KeyLiteral and APIKeyLiteral are never serialized in JSON exports.
	c := Config{
		APIKeys: []APIKeyConfig{{ID: "k1", ScopeID: "s1", KeyEnv: "MY_KEY", KeyLiteral: "should-never-marshal"}},
		Routes:  []RouteConfig{{ID: "r1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY", APIKeyLiteral: "should-never-marshal-2", Operations: []contract.OperationKind{contract.OperationChat}}},
	}
	encoded, _ := json.Marshal(c)
	if bytes.Contains(encoded, []byte("should-never-marshal")) {
		t.Fatalf("literal secrets must never be serialized to JSON: %s", encoded)
	}

	// Non-http(s) api_base must fail validation.
	badURLCfg := Config{
		APIKeys: []APIKeyConfig{{ID: "k1", ScopeID: "s1", KeyLiteral: "12345678"}},
		Routes:  []RouteConfig{{ID: "r1", ProviderID: "openai", AdapterFamily: "openai_compat", APIBase: "file:///etc/passwd", Operations: []contract.OperationKind{contract.OperationChat}}},
	}
	if err := badURLCfg.Validate(); err == nil {
		t.Fatal("expected file:// api_base to fail Validate()")
	}
}

func TestQARegressionsSSEThinkingToolCallsMultiTurnRouteAllowlistAndTokenBudget(t *testing.T) {
	var capturedMultiTurnBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"s-tc\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking...\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"s-tc\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_9\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"HCMC\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"s-tc\",\"model\":\"gpt-4o-mini\",\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":5,\"total_tokens\":12}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		capturedMultiTurnBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c-mt","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"Sunny in HCMC"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer upstream.Close()

	srv, err := New(Config{
		ListenAddr:  "127.0.0.1:0",
		PrivacyMode: "balanced",
		APIKeys: []APIKeyConfig{{
			ID:      "k-qa",
			ScopeID: "scope-qa", AllowedRoutes: []string{"openai-strict"},
			KeyLiteral: "qa-secret-key-123456",
			MaxTokens:  20, // enough for 1st stream (12) + 2nd call (15 -> total 27 >= 20), 3rd blocked!
		}},
		Routes: []RouteConfig{{
			ID:            "openai-strict",
			ProviderID:    "openai",
			AdapterFamily: "openai_compat",
			APIBase:       upstream.URL + "/v1",
			APIKeyLiteral: "up-key",
			DefaultModel:  "gpt-4o-mini",
			Models:        []string{"gpt-4o-mini"},
			Operations:    []contract.OperationKind{contract.OperationChat, contract.OperationChatStream},
			Source:        contract.FundingLocal, AllowPrivateHosts: true,
		}},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	doPost := func(routeHeader, body string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer qa-secret-key-123456")
		req.Header.Set("Content-Type", "application/json")
		if routeHeader != "" {
			req.Header.Set("X-Dewee-Route", routeHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	// 1. SSE stream preserves reasoning_content, tool_calls, and usage!
	rSSE, bSSE := doPost("", `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"weather?"}]}`)
	if rSSE.StatusCode != http.StatusOK ||
		!strings.Contains(bSSE, `"reasoning_content":"thinking..."`) ||
		!strings.Contains(bSSE, `"get_weather"`) ||
		!strings.Contains(bSSE, `"total_tokens":12`) ||
		!strings.Contains(bSSE, `[DONE]`) {
		t.Fatalf("SSE missing reasoning_content/tool_calls/usage: status=%d body=%s", rSSE.StatusCode, bSSE)
	}

	// 2. X-Dewee-Route MUST NOT bypass configured route.Models allowlist!
	rBypass, bBypass := doPost("openai-strict", `{"model":"gpt-4o-expensive-unlisted","messages":[{"role":"user","content":"hi"}]}`)
	if rBypass.StatusCode != http.StatusForbidden || !strings.Contains(bBypass, "not allowed on route") {
		t.Fatalf("expected 403 for unlisted model via X-Dewee-Route, got status=%d body=%s", rBypass.StatusCode, bBypass)
	}

	// 3. Multi-turn nested OpenAI tool_calls (`function: {name, arguments}`) round-trip intact to upstream!
	multiTurnBody := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"weather?"},{"role":"assistant","content":"","tool_calls":[{"id":"call_9","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"HCMC\"}"}}]},{"role":"tool","tool_call_id":"call_9","content":"31C sunny"}]}`
	rMT, bMT := doPost("", multiTurnBody)
	if rMT.StatusCode != http.StatusOK || !strings.Contains(bMT, "Sunny in HCMC") {
		t.Fatalf("multi-turn tool call failed: status=%d body=%s", rMT.StatusCode, bMT)
	}
	if !strings.Contains(capturedMultiTurnBody, `"name":"get_weather"`) || !strings.Contains(capturedMultiTurnBody, `HCMC`) {
		t.Fatalf("multi-turn nested tool_call name/arguments lost before upstream: %s", capturedMultiTurnBody)
	}

	// 4. Token spend budget (MaxTokens=20, accumulated 12+15=27 >= 20) blocks subsequent call with 429!
	rOver, bOver := doPost("", `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"one more"}]}`)
	if rOver.StatusCode != http.StatusTooManyRequests || !strings.Contains(bOver, "budget_exceeded") {
		t.Fatalf("expected 429 budget_exceeded after exhausting MaxTokens, got status=%d body=%s", rOver.StatusCode, bOver)
	}
}

func TestFreeLimitRetryGuidance(t *testing.T) {
	e := &contract.TypedError{Code: contract.ErrRateLimited, HTTPStatus: http.StatusTooManyRequests, RetryAfter: 1500 * time.Millisecond}
	w := httptest.NewRecorder()
	writeTypedError(w, e)
	if w.Code != 429 || w.Header().Get("Retry-After") != "2" || strings.Contains(w.Body.String(), "do_not_retry") {
		t.Fatal("unexpected rounded retry guidance")
	}
	e.DoNotRetry = true
	w = httptest.NewRecorder()
	writeTypedError(w, e)
	if w.Code != 429 || w.Header().Get("X-Should-Retry") != "false" || w.Header().Get("Retry-After") != "" ||
		!strings.Contains(w.Body.String(), `"do_not_retry":true`) {
		t.Fatal("explicit no-retry must override wait advice")
	}
}
