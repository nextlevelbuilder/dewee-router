# Run the Go router on Cloudflare Containers

This example serves one operator's `dewee/free` preset. A Worker checks the caller's bearer token before waking one named Durable Object. The object starts the [same image](../../Dockerfile) as the Docker quickstart, applies an additional request limit and streams the response. Only Go selects credentials, applies the privacy policy and chooses models.

Cloudflare requires [Workers Paid and Container capacity](https://developers.cloudflare.com/containers/platform/pricing/). CPU, memory, disk, storage, requests and data transfer can incur charges even when the model costs zero. Use a dedicated OpenRouter account with the required privacy settings. Confirm that the selected models have capacity under those settings. Do not put a customer's personal key in this shared deployment. For multi-user BYOK, embed the engine in a host that authenticates the principal and supplies scoped keys on each attempt.

## Verify locally

From `deploy/cloudflare`, use Node.js 24.19 or later, npm and a running Linux Docker daemon. The pinned Cloudflare CLI and Vite plugin build the Worker and local image together.

```sh
npm ci
npm run check
npm test
npm run build
npx cf deploy --dry-run --prebuilt
```

The tests use a simulated provider and storage. They cover authorization, replay after a restart, rolling admission limits, cancellation and incremental SSE delivery. A dry run builds locally and performs deployment checks. It does not test a live provider.

## Configure secrets and deploy

In a protected directory **outside the checkout**, create a private JSON secrets file with these two fields. Put the values into the file using your secret manager. Never send this file to the browser, commit it, or use a Docker build argument for a key.

| Secret | Purpose |
| --- | --- |
| `DEWEE_ROUTER_API_KEY` | A new random token for trusted callers of this Router. Use at least 32 random bytes. |
| `OPENROUTER_API_KEY` | The operator's separate upstream API key from [OpenRouter](https://openrouter.ai/settings/keys). Only the Go process sends it upstream. |

If your account already has a Worker or Container named `dewee-router`, choose a unique `name` in [cloudflare.config.ts](cloudflare.config.ts) and build again. Review account selection, placement and billing before proceeding. The command below deploys to your Cloudflare account.

```sh
npx cf auth login
npx cf deploy --prebuilt --secrets-file /secure/path/router-secrets.json
```

Use the HTTPS endpoint reported by the CLI. To rotate a key, deploy a new Worker version with the new secret file. The object replaces a running container on version change. Drain requests first because a replacement can interrupt active streams. To stop traffic, disable the Worker route and revoke both credentials. Removing the Durable Object namespace also discards its admission history.

## Check the endpoint

Set `ROUTER_URL` to the HTTPS endpoint and supply only the caller token to your client. This read-only request returns the configured alias and makes no inference request.

```sh
curl --fail-with-body -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" "$ROUTER_URL/v1/models"
```

Only send the next request after approving a real request to OpenRouter and the selected free provider. Use a distinct opaque idempotency key for each intended chat request. A duplicate returns HTTP 409 for 24 hours. A dropped stream can represent a completed upstream call. Do not automatically resubmit it with a new key.

```sh
request_id="$(node -p 'crypto.randomUUID()')"
curl --fail-with-body --no-buffer "$ROUTER_URL/v1/chat/completions" \
  -H "Authorization: Bearer $DEWEE_ROUTER_API_KEY" \
  -H "Idempotency-Key: $request_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"dewee/free","stream":true,"messages":[{"role":"user","content":"Give one tip for a short meeting."}]}'
```

## Operating limits

- Only `GET /v1/models` and `POST /v1/chat/completions` are exposed. Calls require authentication. Configure an upstream access policy and edge rate limiting for untrusted traffic.
- All callers use the same named object, one `lite` instance and one shared admission window. Three chat requests per rolling minute and twelve per rolling 24 hours allow at most twelve and forty-eight upstream attempts respectively when all four models are tried. Requests that fail after admission still count. Quotas consumed elsewhere on the same account remain outside this limiter.
- Cloudflare requires its SQLite-backed Durable Object class for Containers. This example uses only the transactional key-value API. It stores a bounded list of timestamps and idempotency key digests. The Go server's own in-memory rate and token counters restart with the container. No customer account, wallet or billing database is included.
- A cold start allows up to 15 seconds for the Go readiness endpoint. Only this probe is retried. A warm instance sleeps after two idle minutes. Confirm cold starts, idle recovery, streaming cancellation and key rotation in your own staging account before routing users.
- The image needs outbound HTTPS access to OpenRouter. The Go preset pins the endpoint, requires zero provider prices and zero data retention, and refuses redirects. OpenRouter can still return no eligible endpoint. A provider key linked inside OpenRouter can have its own fallback and fees. Check [OpenRouter's BYOK settings](https://openrouter.ai/docs/guides/overview/auth/byok) separately.

See the [Containers guide](https://developers.cloudflare.com/containers/get-started/) and [Durable Object Container API](https://developers.cloudflare.com/containers/api/durable-object-container/).
