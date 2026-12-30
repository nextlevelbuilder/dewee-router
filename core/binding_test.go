package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

type wireFunc func(*http.Request) (*http.Response, error)

func (f wireFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type keyFunc func(host.RequestScope, contract.ConnectionSpec) (host.Credential, error)

func (f keyFunc) Resolve(_ context.Context, s host.RequestScope, c contract.ConnectionSpec, _ contract.OperationKind) (host.Credential, error) {
	return f(s, c)
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

const completed = `{"model":"actual/model","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`
const successTool = `{"model":"actual/model","choices":[{"message":{"tool_calls":[{"id":"call","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"cost":0}}`

func syntheticBinding(source contract.FundingSource) (host.RequestScope, contract.RoutePlan, contract.ChatRequest) {
	g := &host.Grant{
		TenantID: "workspace", PrincipalID: "user", AgentID: "agent", Purpose: "chat", Source: source, OwnerID: "user", AccountID: "account",
		Revision: "revision", ConnectionID: "project", ProviderID: "openrouter", APIBase: freeroute.APIBase,
		Keys: []host.KeyRef{{ID: "chosen", Version: "v1"}}, Models: freeroute.Models(),
		Operations: []contract.OperationKind{contract.OperationChat, contract.OperationChatStream},
		ExpiresAt:  time.Now().Add(2 * time.Minute), AllowDynamicFree: true,
	}
	if source == contract.FundingWorkspace {
		g.OwnerID = g.TenantID
	}
	if source == contract.FundingStarter || source.Paid() {
		g.OwnerID = "operator"
	}
	s := host.RequestScope{TenantID: g.TenantID, PrincipalID: g.PrincipalID, AgentID: g.AgentID, Purpose: g.Purpose, Grant: g}
	plan := contract.RoutePlan{AllowCache: true}
	req := contract.ChatRequest{Model: freeroute.Alias, Messages: []contract.Message{{Role: "user", Content: "synthetic prompt"}}}
	if source.Paid() {
		g.Models = []string{"model-one", "model-two"}
		g.MaxCostMicrosUSD = 200
		req.Model = g.Models[0]
	}
	for _, model := range g.Models {
		conn := contract.ConnectionSpec{Source: source, OwnerID: g.OwnerID, AccountID: g.AccountID, ID: g.ConnectionID, ProviderID: g.ProviderID,
			Class: contract.ProviderClassAggregator, AdapterFamily: "openai_compat", APIBase: g.APIBase}
		plan.Candidates = append(plan.Candidates, contract.RouteCandidate{RouteID: "inference", Model: model, Connection: conn, FreeOnly: !source.Paid()})
	}
	return s, plan, req
}

// Independent counters observe actual secret reads, outgoing requests, starter
// quota and wallet operations. A caller-visible error alone cannot prove isolation.
type accounting struct {
	starter, holds, settled, released, pending atomic.Int32
	limit                                      int64
	failSettle                                 bool
}

func (a *accounting) Admit(_ context.Context, _ host.RequestScope, t host.EgressTarget) (host.BudgetReservation, error) {
	if t.Source == contract.FundingStarter {
		a.starter.Add(1)
	} else {
		a.holds.Add(1)
	}
	return host.BudgetReservation{ReservationID: "held", MaxCostMicrosUSD: a.limit}, nil
}
func (a *accounting) Settle(context.Context, host.RequestScope, host.BudgetReservation, contract.UsageEvent) error {
	a.settled.Add(1)
	if a.failSettle {
		return errors.New("settlement unavailable")
	}
	return nil
}
func (a *accounting) Release(context.Context, host.RequestScope, host.BudgetReservation, string) error {
	a.released.Add(1)
	return nil
}
func (a *accounting) MarkUnknown(context.Context, host.RequestScope, host.BudgetReservation) error {
	a.pending.Add(1)
	return nil
}

type proof struct {
	keys, managedReads, calls, managedCalls atomic.Int32
	budget                                  accounting
	audit                                   recordingAudit
}

func (p *proof) assertBYOK(t *testing.T, reads, calls int32) {
	t.Helper()
	if p.keys.Load() != reads || p.calls.Load() != calls || p.managedReads.Load() != 0 || p.managedCalls.Load() != 0 ||
		p.budget.starter.Load() != 0 || p.budget.holds.Load() != 0 || p.budget.settled.Load() != 0 || p.budget.pending.Load() != 0 || p.budget.released.Load() != 0 {
		t.Fatalf("observed reads=%d, calls=%d, managed reads=%d, managed calls=%d, starter=%d, holds=%d, settlements=%d", p.keys.Load(), p.calls.Load(), p.managedReads.Load(), p.managedCalls.Load(), p.budget.starter.Load(), p.budget.holds.Load(), p.budget.settled.Load())
	}
}
func (p *proof) config(wire wireFunc) Config {
	return Config{
		Credentials: keyFunc(func(_ host.RequestScope, c contract.ConnectionSpec) (host.Credential, error) {
			p.keys.Add(1)
			token := "user-secret"
			if !c.Source.BYOK() {
				p.managedReads.Add(1)
				token = "operator-secret"
			}
			return host.Credential{Ref: c.CredentialRef, Version: "v1", BearerToken: token}, nil
		}),
		Egress:  &recordingAuthorizer{},
		Privacy: &stubPrivacyEnforcer{decision: host.PrivacyDecision{Action: host.PrivacyActionAllow, AllowCache: true}},
		Budget:  &p.budget, Audit: &p.audit, Cache: NewMemoryCache(4),
		HTTPClientFactory: func(time.Duration, bool) *http.Client {
			return &http.Client{Transport: wireFunc(func(r *http.Request) (*http.Response, error) {
				p.calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer user-secret" {
					p.managedCalls.Add(1)
				}
				return wire(r)
			})}
		},
	}
}

func TestWholePlanRejectedBeforeFirstSecret(t *testing.T) {
	for name, change := range map[string]func(*host.RequestScope, *contract.RoutePlan){
		"nil grant": func(s *host.RequestScope, _ *contract.RoutePlan) { s.Grant = nil },
		"expired":   func(s *host.RequestScope, _ *contract.RoutePlan) { s.Grant.ExpiresAt = time.Now() },
		"workspace": func(s *host.RequestScope, _ *contract.RoutePlan) { s.TenantID = "other" },
		"user":      func(s *host.RequestScope, _ *contract.RoutePlan) { s.PrincipalID = "other" },
		"agent":     func(s *host.RequestScope, _ *contract.RoutePlan) { s.AgentID = "other" },
		"purpose":   func(s *host.RequestScope, _ *contract.RoutePlan) { s.Purpose = "compress" },
		"revision":  func(s *host.RequestScope, _ *contract.RoutePlan) { s.Grant.Revision = "" },
		"operation": func(s *host.RequestScope, _ *contract.RoutePlan) { s.Grant.Operations = nil },
		"model":     func(s *host.RequestScope, _ *contract.RoutePlan) { s.Grant.Models = s.Grant.Models[:3] },
		"unpinned group": func(s *host.RequestScope, _ *contract.RoutePlan) {
			s.Grant.Keys = append(s.Grant.Keys, host.KeyRef{ID: "other", Version: "v1"})
		},
		"duplicate": func(s *host.RequestScope, _ *contract.RoutePlan) {
			s.Grant.GroupID = "x"
			s.Grant.Keys = append(s.Grant.Keys, s.Grant.Keys[0])
		},
		"unavailable pin": func(_ *host.RequestScope, p *contract.RoutePlan) {
			for i := range p.Candidates {
				p.Candidates[i].Connection.CredentialRef = "unknown"
			}
		},
		"account": func(_ *host.RequestScope, p *contract.RoutePlan) { p.Candidates[3].Connection.AccountID = "other" },
		"owner":   func(_ *host.RequestScope, p *contract.RoutePlan) { p.Candidates[3].Connection.OwnerID = "other" },
		"source": func(_ *host.RequestScope, p *contract.RoutePlan) {
			p.Candidates[3].Connection.Source = contract.FundingStarter
		},
		"explicit opt-in": func(_ *host.RequestScope, p *contract.RoutePlan) {
			p.Candidates[2].AllowCrossBillingFallback = true
			p.Candidates[2].Connection.Source = contract.FundingManaged
		},
		"endpoint": func(_ *host.RequestScope, p *contract.RoutePlan) {
			p.Candidates[2].Connection.APIBase = "https://other.example"
		},
		"order":       func(_ *host.RequestScope, p *contract.RoutePlan) { slices.Reverse(p.Candidates) },
		"paid":        func(_ *host.RequestScope, p *contract.RoutePlan) { p.Candidates[1].Model = "premium" },
		"mixed flags": func(_ *host.RequestScope, p *contract.RoutePlan) { p.Candidates[2].FreeOnly = false },
		"static key": func(_ *host.RequestScope, p *contract.RoutePlan) {
			p.Candidates[0].Connection.Headers = map[string]string{"Authorization": "x"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, p, r := syntheticBinding(contract.FundingPersonal)
			change(&s, &p)
			var got proof
			cfg := got.config(func(*http.Request) (*http.Response, error) { return response(200, completed), nil })
			_, err := NewEngine(cfg).Chat(t.Context(), s, p, r)
			if err == nil {
				t.Fatal("accepted unauthorized plan")
			}
			got.assertBYOK(t, 0, 0)
		})
	}
}

const providerRefusal = `{"error":{"code":429,"message":"synthetic prompt user-secret","metadata":{"error_type":"rate_limit_exceeded","provider_code":"rate_limited"}}}`

func TestBYOKFailureMatrix(t *testing.T) {
	for _, source := range []contract.FundingSource{contract.FundingPersonal, contract.FundingWorkspace} {
		for _, tc := range []struct {
			name            string
			status          int
			retry, body     string
			stream, partial bool
			code            contract.ErrorCode
		}{
			{"auth", 401, "", "synthetic prompt user-secret", false, false, contract.ErrUnauthorized},
			{"credit", 402, "", "", false, false, contract.ErrInsufficientCredit},
			{"consent", 403, "", "", false, false, contract.ErrForbidden},
			{"account", 429, "", "{}", false, false, contract.ErrRateLimited},
			{"guardrail", 429, "", strings.Replace(providerRefusal, `"metadata":{`, `"metadata":{"limit_source":"openrouter_guardrail_rate_limit",`, 1), true, false, contract.ErrRateLimited},
			{"do not retry", 429, "", providerRefusal, true, false, contract.ErrRateLimited},
			{"accepted failure", 200, "", providerRefusal, false, false, contract.ErrUnknownOutcome},
			{"sse refusal", 200, "", "data: " + providerRefusal + "\n\n", true, false, contract.ErrUnknownOutcome},
			{"partial then refusal", 200, "", `data: {"choices":[{"delta":{"content":"hi"}}]}` + "\n\ndata: " + providerRefusal + "\n\n", true, true, contract.ErrUnknownOutcome},
			{"wait", 429, "20", `{"error":{"metadata":{"provider_name":"test"}}}`, false, false, contract.ErrRateLimited},
			{"cooldown", 503, "invalid", "", false, false, contract.ErrUpstreamRefused},
			{"ambiguous", 502, "", "", false, false, contract.ErrUnknownOutcome},
			{"timeout", 0, "", "", false, false, contract.ErrTimeout},
			{"lost", 0, "", "", true, false, contract.ErrUnknownOutcome},
			{"empty", 200, "", "{}", false, false, contract.ErrUnknownOutcome},
			{"unexpected spend", 200, "", strings.Replace(successTool, `"cost":0`, `"cost":0.1`, 1), false, false, contract.ErrUnknownOutcome},
			{"partial", 200, "", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n", true, true, contract.ErrUnknownOutcome},
			{"stream error", 200, "", "data: {\"error\":{}}\n\ndata: [DONE]\n\n", true, false, contract.ErrUnknownOutcome},
			{"partial tool", 200, "", "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0}]}}]}\n\n", true, true, contract.ErrUnknownOutcome},
		} {
			t.Run(string(source)+"/"+tc.name, func(t *testing.T) {
				s, p, r := syntheticBinding(source)
				var got proof
				cfg := got.config(func(*http.Request) (*http.Response, error) {
					if tc.name == "timeout" {
						return nil, context.DeadlineExceeded
					}
					if tc.name == "lost" {
						return nil, io.ErrUnexpectedEOF
					}
					resp := response(tc.status, tc.body)
					if tc.name == "do not retry" {
						resp.Header.Set("X-Should-Retry", "false")
					}
					if tc.retry != "" {
						resp.Header.Set("Retry-After", tc.retry)
					}
					return resp, nil
				})
				e := NewEngine(cfg)
				var err error
				if tc.stream {
					_, err = e.ChatStream(t.Context(), s, p, r, nil)
				} else {
					_, err = e.Chat(t.Context(), s, p, r)
				}
				var typed *contract.TypedError
				if !errors.As(err, &typed) || typed.Source != source || typed.Code != tc.code || typed.PartialOutput != tc.partial || typed.AllowsFallback() {
					t.Fatalf("unexpected failure: %v", err)
				}
				if typed.DoNotRetry != (tc.name == "do not retry") {
					t.Fatal("unexpected no-retry guidance")
				}
				if tc.name == "wait" && typed.RetryAfter != 20*time.Second {
					t.Fatal("lost cooldown")
				}
				b, _ := json.Marshal(got.audit.events)
				for _, value := range []string{"synthetic prompt", "user-secret", "operator-secret"} {
					if strings.Contains(string(b)+typed.Error(), value) {
						t.Fatal("sensitive log or error")
					}
				}
				got.assertBYOK(t, 1, 1)
			})
		}
	}
}

func TestOrderedFreeAttemptsShareAuthorizationAndAccount(t *testing.T) {
	for _, source := range []contract.FundingSource{contract.FundingPersonal, contract.FundingWorkspace, contract.FundingStarter} {
		t.Run(string(source), func(t *testing.T) {
			scope, plan, req := syntheticBinding(source)
			scope.Grant.Keys = append(scope.Grant.Keys, host.KeyRef{ID: "second", Version: "v1"})
			scope.Grant.GroupID = "group"
			req.Tools = []contract.ToolDefinition{{Type: "function", Function: contract.ToolFunctionSchema{Name: "lookup"}}}
			var got proof
			cfg := got.config(func(r *http.Request) (*http.Response, error) {
				var body struct {
					Model    string
					Provider map[string]any
					Tools    []contract.ToolDefinition
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.String() != freeroute.APIBase+"/chat/completions" || len(body.Tools) != 1 {
					t.Fatal("unexpected wire request")
				}
				if d, ok := r.Context().Deadline(); !ok || time.Until(d) > time.Minute {
					t.Fatal("unbounded operation")
				}
				gotPrefs, _ := json.Marshal(body.Provider)
				want, _ := json.Marshal(freeroute.Preferences())
				n := got.calls.Load()
				if string(gotPrefs) != string(want) || body.Model != freeroute.Models()[n-1] {
					t.Fatal("wrong model or privacy/price requirements")
				}
				switch n {
				case 1:
					return response(404, ""), nil
				case 2:
					return response(429, `{"error":{"metadata":{"provider_name":"capacity"}}}`), nil
				case 3:
					return response(503, ""), nil
				default:
					return response(200, successTool), nil
				}
			})
			resp, err := NewEngine(cfg).Chat(t.Context(), scope, plan, req)
			if err != nil || len(resp.ToolCalls) != 1 || resp.Usage.Source != source || resp.Usage.ServedModel != "actual/model" || resp.Usage.RequestedModel != freeroute.Alias ||
				resp.Usage.CostMicrosUSD == nil || *resp.Usage.CostMicrosUSD != 0 || resp.Usage.Attempt != 4 || got.calls.Load() != 4 {
				t.Fatalf("unexpected final result: %v", err)
			}
			targets := cfg.Egress.(*recordingAuthorizer).targets
			if len(targets) != 4 || targets[0].CredentialRef == "" {
				t.Fatal("missing key binding")
			}
			for _, target := range targets {
				if target.Source != source || target.CredentialRef != targets[0].CredentialRef {
					t.Fatal("key changed on fallback")
				}
			}
			if source.BYOK() {
				got.assertBYOK(t, 4, 4)
			} else if got.budget.starter.Load() != 4 || got.budget.settled.Load() != 1 || got.budget.released.Load() != 3 {
				t.Fatal("unmetered attempt")
			}
		})
	}
}

func TestFreeKeyRevocationAndPayloadRevalidation(t *testing.T) {
	for _, mode := range []string{"revocation", "empty", "version", "ref", "egress", "privacy", "dynamic disabled", "unsupported tool", "tampered policy", "unauthorized plugin", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			scope, plan, req := syntheticBinding(contract.FundingPersonal)
			var got proof
			cfg := got.config(func(r *http.Request) (*http.Response, error) {
				if mode == "redirect" {
					resp := response(307, "")
					resp.Header.Set("Location", "https://other.example")
					return resp, nil
				}
				return response(503, ""), nil
			})
			reads, calls := int32(1), int32(0)
			switch mode {
			case "revocation", "empty", "version", "ref":
				resolver := cfg.Credentials.(keyFunc)
				cfg.Credentials = keyFunc(func(s host.RequestScope, c contract.ConnectionSpec) (host.Credential, error) {
					key, _ := resolver(s, c)
					switch mode {
					case "empty":
						key.BearerToken = ""
					case "version":
						key.Version = "new"
					case "ref":
						key.Ref = "other"
					case "revocation":
						if got.keys.Load() == 2 {
							return host.Credential{}, errors.New("revoked")
						}
					}
					return key, nil
				})
				if mode == "revocation" {
					reads, calls = 2, 1
				}
			case "egress":
				cfg.Egress = &recordingAuthorizer{allow: func(t host.EgressTarget) (bool, string) { return t.Attempt == 1, "" }}
				calls = 1
			case "privacy":
				cfg.Privacy = &stubPrivacyEnforcer{decision: host.PrivacyDecision{Action: host.PrivacyActionBlock}}
			case "tampered policy", "unauthorized plugin":
				provider := freeroute.Preferences()
				payload := map[string]any{"model": freeroute.Models()[0], "provider": provider}
				if mode == "tampered policy" {
					provider["zdr"] = false
				} else {
					payload["plugins"] = []any{"web"}
				}
				body, _ := json.Marshal(payload)
				cfg.Privacy = &stubPrivacyEnforcer{decision: host.PrivacyDecision{Action: host.PrivacyActionRedact, SanitizedPayload: body}}
			case "dynamic disabled":
				scope.Grant.AllowDynamicFree = false
				reads, calls = 3, 3
			case "unsupported tool":
				req.Tools = []contract.ToolDefinition{{Type: "web_search"}}
			case "redirect":
				calls = 1
			}
			if _, err := NewEngine(cfg).Chat(t.Context(), scope, plan, req); err == nil {
				t.Fatal("expected safe refusal")
			}
			got.assertBYOK(t, reads, calls)
		})
	}
}

func TestPaidReservations(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		holds, calls, settled, released, pending int32
	}{
		{"missing ceiling", 0, 0, 0, 0, 0}, {"empty hold", 1, 0, 0, 1, 0}, {"over ceiling", 1, 0, 0, 1, 0},
		{"exhausted", 1, 1, 0, 1, 0}, {"unknown", 1, 1, 0, 0, 1}, {"exceeds hold", 1, 1, 0, 0, 1}, {"settle failure", 1, 1, 1, 0, 0},
		{"valid prepaid", 1, 1, 1, 0, 0}, {"wrong account", 0, 0, 0, 0, 0}, {"wrong project", 0, 0, 0, 0, 0},
		{"turn limit too large", 0, 0, 0, 0, 0}, {"underfunded", 1, 0, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, plan, req := syntheticBinding(contract.FundingManaged)
			var got proof
			got.budget.limit = 100
			cfg := got.config(func(r *http.Request) (*http.Response, error) {
				switch tc.name {
				case "unknown":
					return nil, context.DeadlineExceeded
				case "exhausted":
					return response(503, ""), nil
				case "exceeds hold":
					return response(200, strings.Replace(successTool, `"cost":0`, `"cost":1`, 1)), nil
				case "valid prepaid":
					if r.Header.Get("X-Dewee-Turn-Limit-Micros") != "100" || r.Header.Get("Idempotency-Key") != "once" {
						t.Fatal("missing prepaid headers")
					}
				}
				return response(200, completed), nil
			})
			switch tc.name {
			case "missing ceiling":
				scope.Grant.MaxCostMicrosUSD = 0
			case "empty hold":
				got.budget.limit = 0
			case "over ceiling":
				got.budget.limit = 201
			case "exhausted":
				got.budget.limit = 200
			case "settle failure":
				got.budget.failSettle = true
			case "valid prepaid", "wrong account", "wrong project", "turn limit too large", "underfunded":
				scope, plan, req = syntheticBinding(contract.FundingPrepaid)
				headers := map[string]string{"X-Dewee-Turn-Limit-Micros": "100", "X-Dewee-Turn-Account": "account", "X-Dewee-Turn-Project": "project", "Idempotency-Key": "once"}
				switch tc.name {
				case "wrong account":
					headers["X-Dewee-Turn-Account"] = "other"
				case "wrong project":
					headers["X-Dewee-Turn-Project"] = "other"
				case "turn limit too large":
					headers["X-Dewee-Turn-Limit-Micros"] = "201"
				case "underfunded":
					got.budget.limit = 99
				}
				resolver := cfg.Credentials.(keyFunc)
				cfg.Credentials = keyFunc(func(s host.RequestScope, c contract.ConnectionSpec) (host.Credential, error) {
					key, _ := resolver(s, c)
					key.ExtraHeaders = headers
					return key, nil
				})
			}
			_, err := NewEngine(cfg).Chat(t.Context(), scope, plan, req)
			if (err == nil) != (tc.name == "valid prepaid") || got.budget.holds.Load() != tc.holds || got.calls.Load() != tc.calls ||
				got.budget.settled.Load() != tc.settled || got.budget.released.Load() != tc.released || got.budget.pending.Load() != tc.pending {
				t.Fatalf("unexpected accounting: holds %d calls %d settled %d released %d pending %d, err %v", got.budget.holds.Load(), got.calls.Load(), got.budget.settled.Load(), got.budget.released.Load(), got.budget.pending.Load(), err)
			}
		})
	}
}

func TestBYOKPinnedKeyAndConcurrentCacheIsolation(t *testing.T) {
	var got proof
	cfg := got.config(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Scope") != "" {
			t.Error("unexpected caller headers")
		}
		return response(200, completed), nil
	})
	resolver := cfg.Credentials.(keyFunc)
	cfg.Credentials = keyFunc(func(s host.RequestScope, c contract.ConnectionSpec) (host.Credential, error) {
		if c.CredentialRef != "pinned-"+s.TenantID || c.OwnerID != s.TenantID {
			t.Error("cross-tenant resolution")
		}
		return resolver(s, c)
	})
	e := NewEngine(cfg)
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			s, p, r := syntheticBinding(contract.FundingWorkspace)
			tenant := []string{"w1", "w2"}[i%2]
			s.TenantID, s.Grant.TenantID, s.Grant.OwnerID = tenant, tenant, tenant
			s.Grant.GroupID = "approved"
			pin := "pinned-" + tenant
			s.Grant.Keys = append(s.Grant.Keys, host.KeyRef{ID: pin, Version: "v1"})
			for i := range p.Candidates {
				p.Candidates[i].Connection.OwnerID = tenant
				p.Candidates[i].Connection.CredentialRef = pin
			}
			resp, err := e.Chat(t.Context(), s, p, r)
			if err != nil || resp.Cached || resp.Usage.CostMicrosUSD != nil || resp.Usage.InputTokens != nil {
				t.Errorf("unexpected cache or estimated cost: %v", err)
			}
		})
	}
	wg.Wait()
	got.assertBYOK(t, 24, 24)
}

func TestPurposeGrantsOnAuxiliaryOperations(t *testing.T) {
	s, p, _ := syntheticBinding(contract.FundingWorkspace)
	var got proof
	e := NewEngine(got.config(func(*http.Request) (*http.Response, error) { return response(200, completed), nil }))
	p.Candidates = p.Candidates[:1]
	p.Candidates[0].FreeOnly = false
	if _, err := e.Embed(t.Context(), s, p, contract.EmbeddingRequest{Inputs: []string{"text"}}); err == nil {
		t.Fatal("chat grant used for embedding")
	}
	if _, err := e.DiscoverModels(t.Context(), s, p.Candidates[0]); err == nil {
		t.Fatal("chat grant used for discovery")
	}
	got.assertBYOK(t, 0, 0)
}

func BenchmarkBindFreePlan(b *testing.B) {
	s, p, r := syntheticBinding(contract.FundingWorkspace)
	var got proof
	e := NewEngine(got.config(nil))
	b.ReportAllocs()
	for b.Loop() {
		plan, _, err := e.bindPlan(s, p, contract.OperationChat, r.Model, nil)
		if err != nil || !reflect.DeepEqual(plan.Candidates[3].Model, freeroute.FinalModel) {
			b.Fatal("bad plan")
		}
	}
}

func TestTypedProviderLimitAdvancesOnceBeforeOutput(t *testing.T) {
	scope, plan, req := syntheticBinding(contract.FundingStarter)
	var got proof
	cfg := got.config(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Model    string
			Provider map[string]any
		}
		n := got.calls.Load()
		if n > 2 || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != freeroute.Models()[n-1] {
			t.Fatal("unexpected model or repeated attempt")
		}
		prefs, _ := json.Marshal(body.Provider)
		expected, _ := json.Marshal(freeroute.Preferences())
		if string(prefs) != string(expected) {
			t.Fatal("free policy changed")
		}
		if n == 1 {
			return response(429, providerRefusal), nil
		}
		return response(200, `data: {"model":"actual/model","choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"cost":0}}`+"\n\ndata: [DONE]\n\n"), nil
	})
	out, err := NewEngine(cfg).ChatStream(t.Context(), scope, plan, req, nil)
	if err != nil || out.Content != "ok" || out.Usage.Attempt != 2 || got.calls.Load() != 2 ||
		got.managedCalls.Load() != 2 || got.budget.starter.Load() != 2 || got.budget.settled.Load() != 1 ||
		got.budget.released.Load() != 1 || got.budget.holds.Load() != 0 {
		t.Fatal("expected a fresh admission for the second candidate only")
	}
	targets := cfg.Egress.(*recordingAuthorizer).targets
	if len(targets) != 2 || targets[0].CredentialRef != targets[1].CredentialRef || targets[0].Source != targets[1].Source {
		t.Fatal("credential or source changed")
	}
	audit, err := json.Marshal(got.audit.events)
	if err != nil || strings.Contains(string(audit), "user-secret") || strings.Contains(string(audit), "synthetic prompt") {
		t.Fatal("upstream error leaked in audit")
	}
}
