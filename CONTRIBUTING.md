# Contributing to Dewee Router OSS

## Hard Architectural Rules

1. **One-way dependency (`Gateway -> Router`):** Nothing in this module may import `github.com/nextlevelbuilder/dewee/...`.
2. **Zero external dependencies in the Go core:** Keep `go.mod` strictly Go standard library so third-party consumers and license audits stay clean.
3. **No secrets or private data:** Use synthetic fixtures only under `testdata/golden/`. Never commit real tokens, internal hostnames, or customer payloads.
4. **Preserve security invariants:** All new adapters must implement the two-phase `Prepare` / `Execute` contract so privacy inspection runs on final serialized wire bytes before transmission.

## Local Verification Checklist

Before opening a pull request:

```bash
gofmt -l .
go build ./...
go vet ./...
go test -race -count=3 ./...
(cd examples/embedded && go build ./... && go vet ./... && go test -race ./...)
```

## Adding an Adapter

1. Implement `adapter.Adapter` for the new wire protocol family.
2. Only return `true` from `Supports(op)` for verified, implemented operations; return `contract.ErrCapabilityUnsupported` for all others.
3. Add golden fixtures in `testdata/golden/` and race-safe unit tests covering auth headers, error classification (refusal vs unknown outcome), streaming cancellation, and privacy enforcement.
