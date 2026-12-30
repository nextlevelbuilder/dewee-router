# Changelog

## Unreleased

### Fixed

- The nonroot Docker and Cloudflare runtime can read the bundled starter configuration and license files ([#12](https://github.com/nextlevelbuilder/dewee-router/issues/12)).

## v0.1.0

- Scoped BYOK grants, standalone server, embedded example and Docker and Cloudflare deployment options share the same Go engine.

### Added

- The `dewee/free` Go preset defines the ordered free chat models, final OpenRouter pool, provider policy and refusal handling. The standalone example uses separate operator and caller credentials.
