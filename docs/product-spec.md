# Product specification

## Users and success criteria

A Go application author embeds the engine, injects credentials and policy, and receives normalised results without a database or a network hop to Dewee. A local operator runs the same engine as a service, validates the configuration before restart, scopes access and follows a failed request to the exact stopping condition. A Gateway integrator correlates the host's route choice to the actual provider attempt. The private preview is a design reference for the last two workflows.

## Execution contract

| Entry | Input and output | Acceptance |
| --- | --- | --- |
| Chat and streamed chat | Approved ordered candidates, messages and optional tools. Return normalized text/tool results or SSE frames. | Cancellation interrupts dispatch. Once output is visible, an error is terminal and the caller receives partial-output status. |
| Embedding | Text and a declared adapter/model/dimensions/metric space. | Verify candidate space before dispatch and dimensions on return. Reject incompatible fallback. |
| System One | Typed choice, score or noul question and bounded state. | Preserve question/answer types. Unsupported combinations fail validation. |
| Discovery | Caller-scoped connection and operation. Return separate advertised, discovered, entitled, implemented, verified and available evidence. | Discovery alone cannot authorize egress or paid usage. |
| Usage | Per-attempt optional counts, cost in integer micros and provenance. | Unknown survives JSON conversion. Cached responses indicate zero upstream usage. Prefix-cache reads can still incur provider charges. |

## Standalone interface

Baseline paths are GET /healthz, GET /readyz, authenticated GET /v1/models, POST /v1/chat/completions, POST /v1/embeddings, POST /v1/systemone and GET /v1/diagnostics/usage. Existing clients keep their v1alpha1 wire behavior. The operator console is a proposed separate, same-origin management surface. Connection availability, scope inspection, config validation, trace detail and exports require a reviewed operator authorization contract before live implementation. Caller inference keys alone do not confer configuration rights.

## Acceptance scenarios

1. A plan orders A then B. A refuses before execution and budget allows another attempt. B succeeds. Link both attempts to the logical request, attribute actual usage once and show the fallback reason.
2. Privacy blocks the final serialized payload. A trace records a redacted reason with zero dispatches. A budget or grant revoked between attempts must prevent dispatch on the next candidate.
3. An upstream completion is ambiguous, or an SSE client already observed output. Stop and report the terminal reason. Commercial settlement, where applicable, belongs to Router Cloud.
4. Static validation rejects an unsupported adapter/operation pair and identifies the route. Fixture verification and vendor entitlement are independently visible.
5. A provider omits cache usage or cost. Charts and exports retain an unknown value and disclose price coverage. Empty windows show an explicit empty state.
6. Two scopes with different routes request the same operation. Their model lists, traces, usage, exports and cache entries remain isolated. A denied operator action changes nothing.
7. Operator pauses a connection in the proposed live console. Only newly admitted attempts are affected. Resume rechecks availability. Persist changes through an authenticated host-owned config transaction with revision conflict detection and audit.
8. Draft config validation performs static checks with zero provider calls. Apply is a separate proposed privileged action with diff, validation and rollback to the last accepted revision. The preview supports validation only.

## Operational acceptance

Use the upstream compatibility matrix as extraction input. Verify a clean Go module build, independent embedder, standalone startup, loopback default, Go race/vet, golden protocol compatibility and smoke against an explicitly authorized vendor before claiming live support. Record revision, machine, payload class, added latency and allocations for wrapper benchmarks. Upstream targets are ≤50 µs median added overhead and ≤16 KiB added allocations per representative mocked operation. A dashboard preview pass establishes UI behavior only.
