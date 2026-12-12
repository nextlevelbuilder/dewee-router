# Safe attempts and capability evidence

**Status:** inherited execution invariants, proposed preflight strengthening.

**Context.** A route advertised by a provider may lack a compatible adapter, entitlement or evidence for the operation. A failed response can still represent paid or partially executed work.

**Decision.** Validate static adapter/operation bindings before serving a config. Keep live entitlement and verification as independent fields. The engine checks final payload and current scope per attempt. Advance only on known safe refusals inside the authorized plan. Embedding replacements must use the same space.

**Trade-off.** Strict checks can reject an optimistic config. Provide a route-specific diagnostic and a reviewable way to add a verified adapter binding. Guessing a provider or escalating to prepaid service can change processor, cost and privacy.

**Verification.** Exercise unsupported operation, safe refusal, revocation before fallback, privacy block, partial stream, ambiguous result and mixed embedding space. Assert upstream call counts and actual route identity.
