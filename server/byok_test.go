package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/core"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
	"github.com/nextlevelbuilder/dewee-router/privacy"
)

func dualConfig(t *testing.T) Config {
	t.Helper()
	cfg := freeConfig(t)
	byok, err := LoadConfigFile("../examples/standalone/byok.json")
	if err != nil {
		t.Fatal(err)
	}
	byok.APIKeys[0].KeyEnv = "BYOK_CLIENT_TOKEN"
	t.Setenv("BYOK_CLIENT_TOKEN", "personal-caller")
	t.Setenv("PERSONAL_OPENROUTER_API_KEY", "personal-upstream")
	cfg.Routes = append(cfg.Routes, byok.Routes...)
	cfg.APIKeys = append(cfg.APIKeys, byok.APIKeys...)
	return cfg
}

func TestStandaloneDeniesUnboundOrMixedCredentials(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"missing list":        func(c *Config) { c.APIKeys[1].AllowedRoutes = nil },
		"mixed source":        func(c *Config) { c.APIKeys[1].AllowedRoutes = append(c.APIKeys[1].AllowedRoutes, "starter") },
		"owner":               func(c *Config) { c.Routes[1].OwnerID = "other" },
		"workspace":           func(c *Config) { c.Routes[1].Source = contract.FundingWorkspace; c.APIKeys[1].ScopeID = "other" },
		"caller collision":    func(c *Config) { c.APIKeys[1].KeyEnv = c.APIKeys[0].KeyEnv },
		"operator credential": func(c *Config) { c.Routes[1].APIKeyEnv = freeroute.KeyEnv },
		"same value":          func(*Config) { t.Setenv("PERSONAL_OPENROUTER_API_KEY", "synthetic-upstream") },
		"missing credential":  func(c *Config) { c.Routes[1].APIKeyEnv = "" },
		"unapproved group": func(c *Config) {
			r := &c.Routes[1]
			r.Keys = []KeyConfig{{ID: "chosen", Env: r.APIKeyEnv}}
			r.APIKeyEnv = ""
		},
		"wallet": func(c *Config) { c.Routes[1].Source = contract.FundingPrepaid },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := dualConfig(t)
			mutate(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatal("unsafe config accepted")
			}
		})
	}
}

type standaloneTransport func(*http.Request) (*http.Response, error)

func (f standaloneTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type walletSpy struct{ holds, debits, starter int }

func (w *walletSpy) Admit(_ context.Context, _ host.RequestScope, target host.EgressTarget) (host.BudgetReservation, error) {
	if target.Source == contract.FundingStarter {
		w.starter++
	} else {
		w.holds++
	}
	return host.BudgetReservation{ReservationID: "reservation"}, nil
}
func (w *walletSpy) Settle(context.Context, host.RequestScope, host.BudgetReservation, contract.UsageEvent) error {
	w.debits++
	return nil
}
func (w *walletSpy) Release(context.Context, host.RequestScope, host.BudgetReservation, string) error {
	return nil
}

func TestStandaloneBYOKNeverReadsManagedOrTouchesWallet(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		stream                       bool
		upstream, want, reads, calls int
	}{
		{"chat", false, 200, 200, 1, 1}, {"tool", false, 200, 200, 1, 1}, {"stream", true, 200, 200, 1, 1},
		{"stream tool", true, 200, 200, 1, 1}, {"stream interrupted", true, 200, 200, 1, 1},
		{"rejected key", false, 401, 401, 1, 1}, {"credit", false, 402, 402, 1, 1}, {"blocked", true, 403, 403, 1, 1},
		{"limited", false, 429, 429, 1, 1}, {"account wait", true, 429, 429, 1, 1}, {"unknown", true, 502, 502, 1, 1},
		{"exhausted free", false, 503, 503, 4, 4}, {"pool disabled", false, 503, 503, 3, 3},
		{"route override", false, 200, 403, 0, 0}, {"revoked", false, 200, 401, 1, 0}, {"rotated", false, 200, 401, 1, 0},
		{"revoked between attempts", false, 503, 401, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := dualConfig(t)
			cfg.CacheEnabled = true
			if tc.name == "pool disabled" {
				cfg.Routes[1].AllowDynamicFree = false
			}
			s, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var reads, calls, managedReads, managedCalls int
			s.readKey = func(env string) string {
				reads++
				if env != "PERSONAL_OPENROUTER_API_KEY" {
					managedReads++
				}
				if tc.name == "revoked" || (tc.name == "revoked between attempts" && reads == 2) {
					return ""
				}
				if tc.name == "rotated" {
					return "rotated"
				}
				return "personal-upstream"
			}
			wire := standaloneTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Authorization") != "Bearer personal-upstream" {
					managedCalls++
				}
				var body struct {
					Model string
					Tools []contract.ToolDefinition
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != freeroute.Models()[calls-1] || len(body.Tools) != 1 || r.Header.Get("X-Dewee-Route") != "" {
					t.Fatal("invalid outbound request")
				}
				result := `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`
				if tc.stream {
					result = "data: " + `{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
				}
				if tc.name == "tool" {
					result = `{"choices":[{"message":{"tool_calls":[{"id":"id","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
				}
				if tc.name == "stream tool" {
					result = "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"id","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
				}
				if tc.name == "stream interrupted" {
					result = "data: " + `{"choices":[{"delta":{"content":"partial"}}]}` + "\n\n"
				}
				if tc.upstream >= 400 {
					result = "prompt-private personal-upstream"
				}
				resp := &http.Response{StatusCode: tc.upstream, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(result))}
				if tc.name == "account wait" {
					resp.Header.Set("Retry-After", "12")
				}
				return resp, nil
			})
			var wallet walletSpy
			s.engine = core.NewEngine(core.Config{Credentials: s, Egress: s, Limits: s.limiter, Budget: &wallet, Audit: s.usage,
				Privacy:           privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeStrict}),
				HTTPClientFactory: func(time.Duration, bool) *http.Client { return &http.Client{Transport: wire} }})
			body := fmt.Sprintf(`{"model":"dewee/free","stream":%t,"messages":[{"role":"user","content":"prompt-private"}],"tools":[{"type":"function","function":{"name":"lookup"}}],"source":"starter"}`, tc.stream)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer personal-caller")
			if tc.name == "route override" {
				req.Header.Set("X-Dewee-Route", "starter")
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			if w.Code != tc.want || reads != tc.reads || calls != tc.calls || managedReads != 0 || managedCalls != 0 || wallet != (walletSpy{}) || s.limiter.tokens["starter"] != 0 || len(s.limiter.windows["starter"]) != 0 {
				t.Fatalf("status %d reads %d calls %d managed reads %d managed calls %d wallet %+v", w.Code, reads, calls, managedReads, managedCalls, wallet)
			}
			if tc.reads > 0 && w.Header().Get("X-Dewee-Source") != string(contract.FundingPersonal) {
				t.Fatal("missing billing attribution")
			}
			if tc.name == "account wait" && w.Header().Get("Retry-After") != "12" {
				t.Fatal("lost cooldown")
			}
			if tc.name == "stream interrupted" && !strings.Contains(w.Body.String(), "unknown_outcome") {
				t.Fatal("missing partial stream error")
			}
			if strings.Contains(tc.name, "tool") && !strings.Contains(w.Body.String(), "lookup") {
				t.Fatal("missing tool response")
			}
			if strings.Contains(w.Body.String(), "prompt-private") || strings.Contains(w.Body.String(), "personal-upstream") {
				t.Fatal("sensitive error")
			}
		})
	}
}
