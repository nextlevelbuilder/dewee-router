# Security Policy — Dewee Router OSS

## Security Invariants

1. **Host-supplied authority:** Caller-supplied tenant/project/model/credential fields or model outputs never grant access. Every outbound attempt (including retries and fallbacks) re-runs `host.EgressAuthorizer` and `host.CredentialResolver`.
2. **Secret isolation:** Secrets are referenced by environment variable name or opaque `CredentialRef`, never embedded in config exports, JSON error responses, audit events, logs, or sample fixtures.
3. **Final-payload privacy enforcement:** `host.PrivacyEnforcer.InspectPayload` runs on the exact serialized outbound bytes before any network I/O. A `block` verdict (or any fail-closed error/empty sanitization) produces **zero upstream HTTP calls** and **zero fallback attempts**.
4. **SSRF & redirect protection:** Outbound HTTP connections enforce dial-time private/loopback/link-local/metadata/NAT64/6to4 CIDR blocking (`net.Dialer.Control`) unless explicitly opted in per connection (`AllowPrivateHosts`), and refuse cross-origin redirects so `Authorization` headers cannot leak across hosts.
5. **Loopback default bind:** The standalone server defaults to `127.0.0.1:8080` and requires constant-time bearer API key authentication on all inference and diagnostics routes.
6. **Side-effect & billing safety:** Unknown outcomes (`502`, timeout, transport EOF, oversized bodies) and streams that already emitted output (`partial_output`) never blindly retry or fall back. Non-`cloud_managed` routes never silently fall back to `cloud_managed` billing sources.

## Reporting a Vulnerability

Do not open public issues for suspected security vulnerabilities. Report privately to the NextLevelBuilder / Dewee maintainers with:
- Affected package/file and commit SHA
- Minimal synthetic reproduction steps (never include real customer credentials or live keys)
- Impact assessment and suggested remediation, if known
