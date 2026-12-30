# Try chat with a free model

Use `dewee/free` as the local model ID for chat, streaming and function tools.
The host resolves it to one OpenRouter model per attempt. The default order is

1. `z-ai/glm-5.3:free`
2. `nvidia/nemotron-3.5-lightning:free`
3. `google/gemma-4-31b-it:free`
4. `openrouter/free`

The [last target](https://openrouter.ai/docs/guides/routing/routers/free-router)
randomly chooses a compatible available free model. It can pick a model that
appeared earlier. Its response model can change across requests.

## Configure the operator's server

Use the matching Dewee Router standalone binary with preset support.
The [example](../examples/free.json) references two different environment
variables. Supply both through the server's private environment or secret manager.

* `OPENROUTER_API_KEY` belongs to a dedicated OpenRouter account or project.
  Set its [privacy controls](https://openrouter.ai/settings/privacy) to
  **ZDR only** and disable paid add-ons and automatic model substitution.
  The per-request ZDR filter can still admit Safety Retention endpoints if
  the account allows them.
* `DEWEE_ROUTER_API_KEY` authenticates the local caller. Give the caller
  only this scoped credential. Never put the upstream key in the JSON,
  a browser, a prompt, a log or a distributed binary.

Validate before starting the loopback listener.

```sh
dewee-router --config examples/free.json --validate-config
dewee-router --config examples/free.json
```

Send a JSON request to `POST /v1/chat/completions` with bearer authentication.

```json
{"model":"dewee/free","messages":[{"role":"user","content":"Draft a short welcome note."}],"stream":true}
```

An embedded host can use `freeroute.Models()` and narrow the list with
`freeroute.ValidatePlan`. Bind the approved target and
`provider: freeroute.Preferences()` on each serialized request. The host
retains control of credentials, final-payload privacy, permission to use
OpenRouter, timeouts, quota and cancellation. The policy package performs
no network or secret access.

## What happens if a call fails

Only advance on a clear route refusal (404 or 503) or provider-specific
429 without a cooldown. Stop on an account limit, Retry-After, a permission
or budget denial, timeout, uncertain outcome or partial output. There is
no automatic paid route. The four candidates share the operator's account
limits. Each attempt uses quota. A user turn that calls tools can take more
than one completion, so enforce a turn budget at the host too.

For HTTP 429, the router checks the [provider error metadata](https://openrouter.ai/docs/api_reference/errors-and-debugging)
before any output. A named upstream provider or the exact pair
`error_type=rate_limit_exceeded` and `provider_code=rate_limited` can
identify a provider refusal. `error_type` alone is shared with account
limits. The router ignores message text and stops on conflicting, unknown,
malformed or truncated evidence. An error inside HTTP 200 or an SSE stream
never advances the plan, even before the first token.

Use the following guidance for [rate limits](https://openrouter.ai/docs/api_reference/limits#handling-429-errors).

* `TypedError.DoNotRetry` means the upstream said to change the request
  before trying again. The standalone server sets `error.do_not_retry` and
  `X-Should-Retry: false`. This takes precedence over wait advice.
* `TypedError.RetryAfter` carries a positive delay from `Retry-After` or the
  free account's `X-RateLimit-Reset` Unix timestamp in milliseconds. The
  server rounds the delay up to whole seconds in `Retry-After`.
* Missing guidance does not authorize a replay. The router never sleeps
  and retries the same candidate. Each permitted next attempt goes through
  the host's authorization and budget checks again.

Every attempt requests compatible parameters, zero prompt, completion,
request and image prices, no provider fallback, no data collection and ZDR.
See [OpenRouter provider settings](https://openrouter.ai/docs/guides/routing/provider-selection).
The models catalogue advertises capabilities. A qualifying endpoint can
still be unavailable. Keep the privacy and price policy intact, ask the
caller to try again later or explicitly switch providers.
