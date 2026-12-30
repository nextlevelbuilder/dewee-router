package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

type staticKey string

func (k staticKey) Resolve(_ context.Context, _ host.RequestScope, _ contract.ConnectionSpec, _ contract.OperationKind) (host.Credential, error) {
	return host.Credential{Ref: "personal", BearerToken: string(k), Version: "env-v1"}, nil
}

func TestEmbeddedExternalGoAppWorksWithoutDewee(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer demo-key" {
			http.Error(w, "bad request", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"demo-1","model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"hello from standalone core"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":4,"total_tokens":11}}`))
	}))
	defer srv.Close()

	resp, err := runEmbeddedChat(context.Background(), srv.URL+"/v1", true, staticKey("demo-key"))
	if err != nil {
		t.Fatalf("runEmbeddedChat failed: %v", err)
	}
	if resp.Content != "hello from standalone core" {
		t.Fatalf("unexpected response content: %q", resp.Content)
	}
}
