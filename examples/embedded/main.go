// Command dewee-router-embedded-demo demonstrates embedding Dewee Router OSS
// directly in a standalone third-party Go application with zero dependency on
// Dewee Gateway, no sidecar process, and no Dewee account.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/core"
	"github.com/nextlevelbuilder/dewee-router/host"
	"github.com/nextlevelbuilder/dewee-router/privacy"
)

type envCredResolver struct{ envVar string }

func (r envCredResolver) Resolve(_ context.Context, scope host.RequestScope, conn contract.ConnectionSpec, op contract.OperationKind) (host.Credential, error) {
	if op != contract.OperationChat || conn.CredentialRef != "personal" || scope.Grant == nil || scope.Grant.OwnerID != "demo-user" || conn.APIBase != scope.Grant.APIBase {
		return host.Credential{}, fmt.Errorf("unapproved key or endpoint")
	}
	key := os.Getenv(r.envVar)
	if key == "" {
		return host.Credential{}, fmt.Errorf("missing %s", r.envVar)
	}
	return host.Credential{Ref: "personal", BearerToken: key, Version: "env-v1"}, nil
}

type demoAuthorizer struct{}

func (demoAuthorizer) AuthorizeEgress(_ context.Context, scope host.RequestScope, target host.EgressTarget) (host.EgressDecision, error) {
	return host.EgressDecision{Allowed: scope.Grant != nil && scope.Grant.ExpiresAt.After(time.Now()) &&
		target.Source == contract.FundingPersonal && target.CredentialRef == "personal" &&
		target.Operation == contract.OperationChat && target.EndpointURL == scope.Grant.APIBase && target.Model == "gpt-4o-mini",
		PolicyVersion: "demo-v1"}, nil
}

func runEmbeddedChat(ctx context.Context, apiBase string, allowPrivate bool, cred host.CredentialResolver) (*contract.ChatResponse, error) {
	engine := core.NewEngine(core.Config{
		Credentials: cred,
		Egress:      demoAuthorizer{},
		Privacy:     privacy.NewLocalEnforcer(privacy.LocalConfig{Mode: host.PrivacyModeBalanced}),
	})
	plan := contract.RoutePlan{
		Candidates: []contract.RouteCandidate{{
			RouteID: "openai-byok",
			Connection: contract.ConnectionSpec{
				Source: contract.FundingPersonal, OwnerID: "demo-user", AccountID: "demo-account",
				ID:                "openai-byok",
				ProviderID:        "openai",
				Class:             contract.ProviderClassDirectAPI,
				AdapterFamily:     "openai_compat",
				APIBase:           apiBase,
				AllowPrivateHosts: allowPrivate,
			},
			Model: "gpt-4o-mini",
		}},
	}
	// In a multi-user app these bindings come from verified membership,
	// the user's selection and server-side policy, never the chat payload.
	scope := host.RequestScope{TenantID: "demo-app", PrincipalID: "demo-user", AgentID: "assistant", Purpose: "chat", RequestID: "demo-1"}
	scope.Grant = &host.Grant{
		TenantID: scope.TenantID, PrincipalID: scope.PrincipalID, AgentID: scope.AgentID, Purpose: scope.Purpose,
		Source: contract.FundingPersonal, OwnerID: scope.PrincipalID, AccountID: "demo-account", Revision: "demo-v1",
		ConnectionID: "openai-byok", ProviderID: "openai", APIBase: apiBase,
		Keys: []host.KeyRef{{ID: "personal", Version: "env-v1"}}, Models: []string{"gpt-4o-mini"},
		Operations: []contract.OperationKind{contract.OperationChat}, ExpiresAt: time.Now().Add(time.Minute),
	}
	return engine.Chat(ctx, scope, plan, contract.ChatRequest{
		Messages: []contract.Message{{Role: "user", Content: "Hello from an external Go app!"}},
	})
}

func main() {
	apiBase := os.Getenv("OPENAI_API_BASE")
	if apiBase == "" {
		apiBase = "https://api.openai.com/v1"
	}
	resp, err := runEmbeddedChat(context.Background(), apiBase, false, envCredResolver{envVar: "OPENAI_API_KEY"})
	if err != nil {
		log.Fatalf("chat failed: %v", err)
	}
	fmt.Println(resp.Content)
}
