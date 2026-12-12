# Implementation roadmap

The design baseline and HTML prototype are available now. Implementation starts from the approved in-tree source and uses the [delivery epic](https://github.com/nextlevelbuilder/dewee-router/issues/1). Milestones are dependency-based. Dates, individual assignees and public license require owner decisions.

| Milestone | Work | Exit evidence |
| --- | --- | --- |
| Independent module | Reviewed export, external embedder, standalone startup and parity | Source revision and allowlist, independently reproducible conformance suite |
| Observable execution | Capability preflight, normalized cache events and request/attempt correlation | Invalid bindings fail locally, known/unknown accounting is preserved, a failed-over request is explainable |
| Operator console | Authenticated management contract followed by all console workflows | Scoped browser integration tests, accessibility review, audited state changes and conflict recovery |
| Release candidate | Package module, binary, container and benchmark evidence | Reproducible artifacts and reviewed release/rollback procedure; license and public release separately authorized |
| Gateway follow-up | Optional cache-aware policy shadow experiment | Outcome and coverage report at permitted switch boundaries; independent of the OSS release |

## Work packages

### Prepare the reviewed Go module export

Extract the staged router subtree using an owner-reviewed allowlist and record its source revision. Preserve attributable notices and independent module path. Review licensing before release.

**Depends on** Owner review and upstream #3526. **Exit evidence** An external Go program builds without importing the monorepo. Dependency and history audits cover every exported artifact. Record the license decision and keep private material outside the release. [Implementation issue #2](https://github.com/nextlevelbuilder/dewee-router/issues/2)

### Qualify the embedded engine and standalone distribution

Exercise the same contract suite through the library and standalone for chat/SSE, embeddings, typed decisions and discovery. Include CLI config validation and container startup.

**Depends on** Module export. **Exit evidence** Golden/race/vet results, independent embedder and loopback binary smoke are reproducible. Cover cancellation, ambiguous outcomes, partial output, per-attempt authorization and mixed embedding spaces. Distinguish fixture from live evidence. [Implementation issue #3](https://github.com/nextlevelbuilder/dewee-router/issues/3)

### Validate adapter-operation bindings and catalog evidence

Share adapter capability declarations between standalone preflight and scoped catalog. Return route-specific validation errors with no network access.

**Depends on** Module export. **Exit evidence** Reject systemone_jev with embedding, duplicate IDs and unknown route references. Accept supported combinations; discovery never promotes fixture verification to live entitlement. [Implementation issue #4](https://github.com/nextlevelbuilder/dewee-router/issues/4)

### Preserve cache usage and cost provenance

Normalize provider-reported prefix read/write counts through JSON and SSE. Carry null, zero and response-cache hit distinctly into usage events and summaries.

**Depends on** Module export. **Exit evidence** Fixtures cover missing detail, explicit zero, positive cached input, final usage frame and response-cache hit. Export price coverage and verify no double counting. [Implementation issue #5](https://github.com/nextlevelbuilder/dewee-router/issues/5)

### Correlate route selection, attempts and terminal outcomes

Connect host plan evidence to actual served route using existing audit and usage hooks. Describe identifiers, retention and bounded redacted lookup.

**Depends on** Engine conformance and usage contract. **Exit evidence** Trace explains A refusing and B serving, a block before dispatch, and a stream stopping at A. Cross-scope lookup is denied and exports omit raw payload and credential values. [Implementation issue #6](https://github.com/nextlevelbuilder/dewee-router/issues/6)

### Implement the operator management contract

Specify and build scoped reader/editor access, revision-checked local config drafts, connection availability and rollback; reuse the existing engine and validators.

**Depends on** Capability validation and audit contract. **Exit evidence** Concurrent edits return conflict. Revocation takes effect before next dispatch. Operator mutations are audited, caller inference keys cannot grant edits and old config survives rejection. [Implementation issue #7](https://github.com/nextlevelbuilder/dewee-router/issues/7)

### Connect all console workflows to operator APIs

Use the offline HTML design for all eleven screens and two detail dialogs. Connect filters, time ranges, validation, dry runs, CSV downloads, diagnostics and availability to authorized APIs.

**Depends on** Operator management contract. **Exit evidence** Exercise empty, denied, stale, failed, loading and successful states. Verify keyboard, focus return, mobile tables and desktop layouts. A simulated request is clearly differentiated from dispatched inference. [Implementation issue #8](https://github.com/nextlevelbuilder/dewee-router/issues/8)

### Qualify releases and publish reproducible operator evidence

Create release CI for the module, binary and container with versioned compatibility evidence. Run authorized synthetic provider smoke separately from fixture tests.

**Depends on** Core conformance, console integration and owner publication decision. **Exit evidence** Record artifact hashes, source revision, Go version, benchmarks and limits. Document upgrade and rollback. Verify clean extraction, license approval and authorized release before public publication. [Implementation issue #9](https://github.com/nextlevelbuilder/dewee-router/issues/9)

### Evaluate cache-aware recommendations in Gateway shadow mode

Coordinate with upstream Gateway owners. Use existing permitted provider-switch boundaries and consent controls. Compare incumbent and challenger with known cache/price coverage.

**Depends on** Usage and trace evidence; upstream Gateway integration. **Exit evidence** Evidence records revision, coverage, task success, all-in cost and p95. Verify shadow never alters live dispatch. Use upstream #2504 thresholds; keep separate from OSS release gates. [Implementation issue #10](https://github.com/nextlevelbuilder/dewee-router/issues/10)

## Rollback and coordination

Pin the last qualified module/binary and configuration revision; restore both if a release changes operator or inference behavior unexpectedly. Gateway keeps its existing feature-flag rollback and consent boundary. Additional media adapters and Router Cloud convergence depend on upstream capability qualification and commercial contracts. They are separate from this standalone release.
