#!/bin/sh
# Exercise the image exactly as shipped. No provider calls, real keys, or
# production credentials are needed. The only HTTP requests target loopback.
set -eu
cd "$(dirname "$0")/.."
image="${1:-dewee-router:check}"
client=synthetic-router-client
provider=synthetic-router-provider

test "$(docker image inspect --format '{{.Config.User}}' "$image")" = nonroot:nonroot
docker run --rm --network none --read-only \
  -e DEWEE_ROUTER_API_KEY="$client" -e OPENROUTER_API_KEY="$provider" \
  "$image" --config /etc/dewee-router/free.json --validate-config

# A checkout can have a restrictive umask. Make only a temporary copy of the
# public example readable by the nonroot container user.
tmp=$(mktemp -d)
cid=
cleanup() {
  if [ -n "$cid" ]; then docker rm -f "$cid" >/dev/null; fi
  rm -f "$tmp/byok.json"
  rmdir "$tmp"
}
trap cleanup EXIT
install -m 0444 examples/standalone/byok.json "$tmp/byok.json"
docker run --rm --network none --read-only \
  -v "$tmp/byok.json:/config.json:ro" \
  -e DEWEE_ROUTER_API_KEY="$client" -e PERSONAL_OPENROUTER_API_KEY="$provider" \
  "$image" --config /config.json --validate-config

cid=$(docker run -d --read-only -p 127.0.0.1::8080 \
  -e DEWEE_ROUTER_API_KEY="$client" -e OPENROUTER_API_KEY="$provider" "$image")
base="http://$(docker port "$cid" 8080/tcp)"
curl --noproxy '*' --max-time 3 --retry 4 --retry-connrefused -fsS "$base/readyz" >/dev/null
status=$(curl --noproxy '*' --max-time 3 -sS -o /dev/null -w '%{http_code}' "$base/v1/models")
test "$status" = 401
models=$(curl --noproxy '*' --max-time 3 -fsS -H "Authorization: Bearer $client" "$base/v1/models")
printf '%s\n' "$models" | grep -q '"id":"dewee/free"'
echo 'Default startup, authenticated model list, anonymous rejection and BYOK config passed.'
