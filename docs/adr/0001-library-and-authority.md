# Library and execution authority

**Status:** inherited from the owner-approved direction in upstream #3526 and the staged ADR-035.

**Context.** Applications and Gateway must embed the engine without operating an additional service. Router Cloud already has commercial contracts.

**Decision.** One stdlib Go engine serves embedder and standalone binary. The host supplies scoped authority and an ordered route plan. Gateway owns task-level selection and Cloud owns settlement. The operator console is optional.

**Trade-off.** Hosts implement their own durable identity and storage. A hosted policy registry or sidecar could centralize these concerns but would increase dependencies and split authority.

**Verification.** Build an external Go example without importing the Dewee monorepo. Run the same protocol fixtures against library and server. Revisit if a concrete consumer requires a new host seam.
