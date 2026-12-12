# Measurement and adaptive routing

**Status:** proposed for the extraction and later Gateway evaluation.

**Context.** Local response-cache hits, provider prefix reads and estimated model prices describe different events. Switching models in long sessions may lose cache value.

**Decision.** OSS reports observed values, nulls, provenance and wrapper benchmarks. Gateway owns replay, shadow, canary and outcome-based evaluation. Carry the chosen policy version and actual attempt identity through existing hooks. Run cache-aware recommendations in shadow at existing permitted switch points.

**Trade-off.** This postpones claims about savings until task outcomes and pricing coverage exist. Synthetic request replay can identify changed decisions but cannot establish answer quality.

**Verification.** Golden tests distinguish omitted usage, explicit zero, provider prefix read/write and full response-cache hit. For Gateway experiments use #2504's accepted outcome, cost, p95 and decision-overhead criteria, explicit consent and existing rollback. See [upstream decision](https://github.com/nextlevelbuilder/dewee/issues/2504).
