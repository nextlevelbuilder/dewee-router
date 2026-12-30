package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

func freeConfig(t *testing.T) Config {
	t.Helper()
	t.Setenv(freeroute.KeyEnv, "synthetic-upstream")
	t.Setenv("DEWEE_ROUTER_API_KEY", "synthetic-client")
	cfg, err := LoadConfigFile("../examples/free.json")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestStandaloneFreePlan(t *testing.T) {
	cfg := freeConfig(t)
	// Even a generic route with an earlier priority cannot claim this alias.
	cfg.Routes = append([]RouteConfig{{ID: "other", Source: contract.FundingLocal, AllowPrivateHosts: true, DefaultModel: "local", Models: []string{"local"}, ProviderID: "other", AdapterFamily: "openai_compat", APIBase: "http://127.0.0.1", Operations: []contract.OperationKind{contract.OperationChat}}}, cfg.Routes...)
	cfg.APIKeys = append(cfg.APIKeys, APIKeyConfig{ID: "generic", ScopeID: "other", KeyLiteral: "other-test-key", AllowedRoutes: []string{"other"}})
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	free, other := s.keys[0], s.keys[1]
	for _, req := range []struct{ model, route string }{{"", ""}, {freeroute.Alias, ""}, {freeroute.Alias, "starter"}} {
		plan, err := s.planForRequest(free, contract.OperationChatStream, req.model, req.route)
		if err != nil {
			t.Fatal(err)
		}
		models := []string{}
		for _, c := range plan.Candidates {
			if !c.FreeOnly || c.RouteID != "starter" {
				t.Fatal("unbound free candidate")
			}
			models = append(models, c.Model)
			target := host.EgressTarget{Source: c.Connection.Source, OwnerID: c.Connection.OwnerID, AccountID: c.Connection.AccountID, ProviderID: c.Connection.ProviderID, RouteID: c.RouteID, ConnectionID: c.Connection.ID, EndpointURL: c.Connection.APIBase, Operation: c.Operation, Model: c.Model}
			decision, err := s.AuthorizeEgress(t.Context(), host.RequestScope{PrincipalID: free.cfg.ID, TenantID: free.cfg.ScopeID}, target)
			if err != nil || !decision.Allowed {
				t.Fatal("free model rejected")
			}
			decision, err = s.AuthorizeEgress(t.Context(), host.RequestScope{PrincipalID: other.cfg.ID, TenantID: other.cfg.ScopeID}, target)
			if err != nil || decision.Allowed {
				t.Fatal("wrong caller granted")
			}
		}
		if !slices.Equal(models, freeroute.Models()) || plan.MaxAttempts != 4 || plan.AllowCache {
			t.Fatal("incorrect free plan")
		}
	}
	for _, model := range []string{"paid/model", freeroute.FinalModel, freeroute.Models()[0]} {
		if _, err := s.planForRequest(free, contract.OperationChat, model, ""); err == nil {
			t.Fatal("accepted directly selected upstream")
		}
	}
	if _, err := s.planForRequest(other, contract.OperationChat, freeroute.Alias, ""); err == nil {
		t.Fatal("wildcard captured reserved alias")
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/models?discover=1", nil)
	request.Header.Set("Authorization", "Bearer synthetic-client")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, request)
	var list struct{ Data []contract.ModelDescriptor }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Data) != 1 || list.Data[0].ID != freeroute.Alias || strings.Contains(w.Body.String(), "synthetic") {
		t.Fatal("wrong scoped catalogue")
	}
	t.Setenv(freeroute.KeyEnv, "")
	if cfg.Validate() == nil {
		t.Fatal("empty upstream credential")
	}
}

func TestStandaloneFreeConfigBoundaries(t *testing.T) {
	for name, change := range map[string]func(*RouteConfig){
		"typo":      func(r *RouteConfig) { r.Preset = "free" },
		"missing":   func(r *RouteConfig) { r.Preset = "" },
		"shared":    func(r *RouteConfig) { r.APIKeyEnv = "DEWEE_ROUTER_API_KEY" },
		"wildcard":  func(r *RouteConfig) { r.Models = nil },
		"paid":      func(r *RouteConfig) { r.Models = append(r.Models, "paid/model") },
		"local":     func(r *RouteConfig) { r.AllowPrivateHosts = true },
		"endpoint":  func(r *RouteConfig) { r.APIBase = "https://example.test" },
		"catalogue": func(r *RouteConfig) { r.Operations = append(r.Operations, contract.OperationModelDiscovery) },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := freeConfig(t)
			change(&cfg.Routes[0])
			if _, err := New(cfg); err == nil {
				t.Fatal("invalid preset accepted")
			}
		})
	}
	cfg := freeConfig(t)
	t.Setenv(freeroute.KeyEnv, "synthetic-client")
	if _, err := New(cfg); err == nil {
		t.Fatal("caller uses upstream secret")
	}
}
