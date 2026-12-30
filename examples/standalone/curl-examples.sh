#!/usr/bin/env bash
# Standalone HTTP client examples for Dewee Router OSS (localhost default).
# Sends real chat and embedding requests using config.example.json. Upstream charges may apply.
# Requires: export DEWEE_ROUTER_API_KEY=...
set -euo pipefail

ROUTER_URL="${ROUTER_URL:-http://127.0.0.1:8080}"
: "${DEWEE_ROUTER_API_KEY:?export DEWEE_ROUTER_API_KEY first}"

# 1. Health & readiness
curl -sf "$ROUTER_URL/healthz" && echo
curl -sf "$ROUTER_URL/readyz" && echo

# 2. Scoped model/capability catalog
curl -sf -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  "$ROUTER_URL/v1/models" && echo

# 3. Chat completion (non-streaming)
curl -sf -X POST "$ROUTER_URL/v1/chat/completions" \
  -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Hello from curl"}]}' && echo

# 4. Chat completion (SSE streaming)
curl -sfN -X POST "$ROUTER_URL/v1/chat/completions" \
  -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"Stream a short greeting"}]}' && echo

# 5. Embeddings
curl -sf -X POST "$ROUTER_URL/v1/embeddings" \
  -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"text-embedding-3-small","input":["Dewee Router OSS"]}' && echo

# 6. Caller-scoped redacted usage diagnostics
curl -sf -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  "$ROUTER_URL/v1/diagnostics/usage" && echo
