# Operator console and observability

**Status:** proposed. The HTML preview records the interaction design.

**Context.** An inference API key currently grants scoped inference/diagnostics; configuration edits have different authority. Operators need to explain a completed fallback using minimal retained data.

**Decision.** Separate operator read/edit permissions, reuse host audit and usage records, correlate plan and attempt IDs. A local dry run uses metadata and declared evidence. Keep preview data isolated. Live config edits require revision, validation, actor, timestamp and rollback target.

**Trade-off.** A separate management contract adds implementation work. Reusing unrestricted inference credentials would erase the distinction between dispatch and administration.

**Verification.** A read-only operator sees permitted traces and cannot mutate. A conflicting update preserves current config. A trace explains A refusing and B serving. Exports contain no payloads or credentials.
