# Architecture

## Runtime topology

```text
Application or Dewee Gateway        Local standalone host + operator console
        | approved plan, scope             | config, scope and adapters
        +------------------+---------------+
                           v
                      core.Engine
                           |
      per-attempt host hooks + final-payload privacy check
                           |
                  protocol adapter + transport
                           |
                     approved upstream
                           |
       normalized response, redacted audit and usage to host
```

Both consumers import the same Go module. The standalone host supplies local implementations. Gateway supplies tenant grants, credential lookup, budgets and policy. Router Cloud is a separately authorized commercial destination with its own ledger. Provider-family affinity, task success and adaptive ranking belong to the host. The core has no dependency on Gateway, hosted registry, Postgres or Python.

## Module map

| Boundary | Inputs | Outputs and owner |
| --- | --- | --- |
| contract | Operation, ordered RoutePlan, connection, declared capabilities | Versioned response, optional usage, typed errors |
| host | RequestScope and candidate | Credential, egress decision, budget admission, privacy decision, audit and optional response cache |
| adapter | Operation and resolved target | Prepared outbound request, normalized stream/results and observed usage |
| core | Host-approved plan and request | Bounded attempt sequence subject to policy and outcome guards |
| server / CLI | Local config, scoped bearer caller | HTTP representation, rate/concurrency ceilings, validation and diagnostics |
| console (proposed) | Authorized management reader or deliberate local edit | Scoped summaries, trace details, validated drafts and auditable mutations |

## One request

1. Host resolves caller, applies its current grants and fixes the allowed candidate order and attempt ceiling.
2. Engine checks cancellation, operation compatibility and per-attempt host authority. Resolve credentials for the current candidate. Prepare the payload and inspect its final serialized form and destination before the provider sees it.
3. Respect the budget, privacy decision and scope-isolated response-cache policy. A permitted cache hit yields an audit/usage event. Streaming bypasses full-response caching.
4. Execute using the guarded HTTP client. A known pre-execution refusal may advance the plan within its ceiling. Privacy blocks, ambiguous completion and visible partial output are terminal.
5. Correlate the logical request and each attempt to the route actually served. Store/export redacted metadata only. The host owns durable storage, policy version lifecycle and retention.

## Operational failure handling

| Failure | Behavior |
| --- | --- |
| Unsupported binding in draft | Static validation returns route ID, operation and a stable reason. Current accepted config continues serving. |
| Provider unavailable or revoked | Recheck authority. Only dispatch eligible host-approved candidates within the budget. |
| Missing price/cache telemetry | Preserve null and provenance. Never infer cash savings from a successful request count. |
| Diagnostics unavailable | Show stale or unavailable state and timestamp. Readiness must test its declared dependencies. |
| Concurrent config edits (proposed) | Compare expected revision, reject stale writes, show conflict and allow reloading. |

## Deployment and data boundaries

The first release targets one standalone process or one in-process embedder. Multiple replicas need host-coordinated quotas, revocation and audit if those guarantees are offered. Bind locally by default. A live dashboard needs explicit operator identity, scoped reads, secret-reference-only configuration, CSRF protection for cookie-backed mutations, bounded queries and redacted export. The preview uses in-memory fixtures without credentials, storage or network access. The public export must start from an approved allowlist and exclude private history and service infrastructure.
