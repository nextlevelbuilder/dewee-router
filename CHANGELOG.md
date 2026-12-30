# Changelog

## Unreleased

### Fixed

- `dewee/free` can advance to the next approved model on a documented OpenRouter provider 429 even when the provider name is absent. Account limits, cooldowns and ambiguous responses stop the plan. Embedded and HTTP callers receive redacted guidance on when to wait or change the request ([#14](https://github.com/nextlevelbuilder/dewee-router/issues/14)).

## v0.1.1

### Fixed

- The nonroot Docker and Cloudflare runtime can read the bundled starter configuration and license files ([#12](https://github.com/nextlevelbuilder/dewee-router/issues/12)).

## v0.1.0

- Scoped BYOK grants, standalone server, embedded example and Docker and Cloudflare deployment options share the same Go engine.

### Added

- The `dewee/free` Go preset defines the ordered free chat models, final OpenRouter pool, provider policy and refusal handling. The standalone example uses separate operator and caller credentials.
