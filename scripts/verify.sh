#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
export GOWORK=off
go build ./...
go vet ./...
go test -race -count=3 ./...
(cd examples/embedded && go build -o /dev/null . && go vet ./... && go test -race ./...)
export DEWEE_ROUTER_API_KEY=synthetic-local-client
export PERSONAL_OPENROUTER_API_KEY=synthetic-personal-provider
export OPENROUTER_API_KEY=synthetic-operator-provider
export OPENAI_API_KEY=synthetic-direct-provider
for file in examples/free.json examples/standalone/*.json; do
  go run ./cmd/dewee-router --config "$file" --validate-config
done
