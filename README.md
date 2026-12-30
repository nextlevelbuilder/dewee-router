# Dewee Router

An Apache-2.0 Go library and OpenAI-compatible server. Choose a provider, use
your own key and bound each model attempt to its authorized account. The Go
core uses the standard library. No Dewee login or database is required.

**A BYOK failure stops at your account boundary.** Invalid, revoked or exhausted
credentials never authorize switching to an operator key, a trial or a paid
wallet. An application can offer a separate, explicitly authorized request.

## 1. Run with Docker

Start from a checkout. Use two different secret values in your local shell.
The first authenticates clients to this server. The second belongs to the
OpenRouter account you want to use. Do not paste a key in a command or image.

```bash
read -rs -p "Local client key: " DEWEE_ROUTER_API_KEY
read -rs -p "Personal OpenRouter key: " PERSONAL_OPENROUTER_API_KEY
export DEWEE_ROUTER_API_KEY PERSONAL_OPENROUTER_API_KEY
docker build -t dewee-router:local .
docker run --rm -p 127.0.0.1:8080:8080 \
  -e DEWEE_ROUTER_API_KEY -e PERSONAL_OPENROUTER_API_KEY \
  -v "$PWD/examples/standalone/byok.json:/config.json:ro" \
  dewee-router:local --config /config.json --listen 0.0.0.0:8080
```

Use a fresh high-entropy client secret from a password manager. From a client
with the local secret available, send an authenticated chat request.

```bash
curl --fail-with-body http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"dewee/free","messages":[{"role":"user","content":"Write a short welcome."}]}'
```

The free preset tries a [curated list](docs/free-chat.md) in order with
`openrouter/free` last. Free upstream capacity can run out. An aggregator
can have [its own BYOK billing and fallback settings](https://openrouter.ai/docs/guides/overview/auth/byok).
Review them before use. A direct paid model can bill your provider account.

## 2. Run a standalone binary

With Go 1.26 or later and the same environment as above, build and validate
the personal BYOK sample. Validation does not call a model.

```bash
go build -trimpath -o dewee-router ./cmd/dewee-router
./dewee-router --config examples/standalone/byok.json --validate-config
./dewee-router --config examples/standalone/byok.json
```

For a service that explicitly sponsors trial requests, see
[examples/free.json](examples/free.json). Only this sample uses the operator
secret `OPENROUTER_API_KEY`. Never share that secret with a browser or client.
Use separate configurations and scoped credentials for separate payers.

## 3. Embed in Go

Import `github.com/nextlevelbuilder/dewee-router/core` and supply verified
authority, a scoped secret reader and privacy checks. The [Go example](examples/embedded/main.go)
shows a personal BYOK provider. Its live run can incur provider fees. Build it offline
with `(cd examples/embedded && go build -o /dev/null .)`.

The host grants a set of opaque references for a specific principal, destination,
operation, model and account. The engine checks the full plan, chooses a key and
rechecks permissions before dispatch. Supply the selected key only for the current
attempt. Never populate grants from user JSON or model output.

## 4. Deploy on Cloudflare

Follow the [Cloudflare Containers guide](deploy/cloudflare/README.md) to serve the
same Go binary behind a Worker. Cloudflare infrastructure is billed separately.
Keep caller and upstream credentials in distinct secrets. Configure instance and
usage limits before accepting traffic.

## Contribute

See the [compatibility matrix](COMPATIBILITY.md), [verification steps](CONTRIBUTING.md),
[security policy](SECURITY.md), [architecture and offline preview](docs/README.md)
and [open issues](https://github.com/nextlevelbuilder/dewee-router/issues).
See [LICENSE](LICENSE) and [third-party notices](NOTICE).
