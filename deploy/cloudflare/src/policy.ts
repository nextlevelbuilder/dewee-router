// Single-operator example. All model dispatch, credential selection and
// response parsing stay in the same Go binary used by other deployments.
const minute = 60_000;
const day = 24 * 60 * minute;

type Entry = { at: number; digest: string };
type Verdict = "allow" | "replay" | "limit";

export async function admit(storage: DurableObjectStorage, id: string, now: number): Promise<Verdict> {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(id));
  const digest = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, "0")).join("");
  // Charge a request once, before the only POST. A disconnect, ambiguous
  // upstream outcome or container restart must never permit replay.
  return storage.transaction(async txn => {
    const entries = ((await txn.get<Entry[]>("admissions")) ?? []).filter(x => now - x.at < day);
    if (entries.some(x => x.digest === digest)) return "replay";
    if (entries.length >= 12 || entries.filter(x => now - x.at < minute).length >= 3) {
      return "limit";
    }
    entries.push({ at: now, digest });
    await txn.put("admissions", entries);
    return "allow";
  });
}

export function reject(status: number, code: string): Response {
  return Response.json({ error: { code } }, { status, headers: { "Cache-Control": "no-store" } });
}

export function authorize(
  req: Request,
  token: string,
  equal: (a: Uint8Array, b: Uint8Array) => boolean,
): Response | undefined {
  if (!token || token.length < 8 || token.trim() !== token) return reject(503, "not_configured");
  const encoder = new TextEncoder();
  const a = encoder.encode(req.headers.get("Authorization") ?? "");
  const b = encoder.encode("Bearer " + token);
  if (a.length !== b.length || !equal(a, b)) return reject(401, "unauthorized");
  const url = new URL(req.url);
  if (url.search || url.hash) return reject(400, "invalid_request");
  if (req.method === "GET" && url.pathname === "/v1/models") return;
  if (req.method !== "POST" || url.pathname !== "/v1/chat/completions") {
    return reject(404, "route_unknown");
  }
  if (!/^[A-Za-z0-9_.:-]{16,128}$/.test(req.headers.get("Idempotency-Key") ?? "")) {
    return reject(400, "idempotency_key_required");
  }
  if (Number(req.headers.get("Content-Length")) > 1_048_576) return reject(413, "invalid_request");
}

// Do not forward cookies, routing overrides, query strings or caller-supplied
// provider credentials. Pass the incoming body and cancellation signal through.
export function forward(req: Request, includeID: boolean): Request {
  const headers = new Headers();
  for (const name of ["Authorization", "Content-Type", "Accept"]) {
    const value = req.headers.get(name);
    if (value) headers.set(name, value);
  }
  const id = req.headers.get("Idempotency-Key");
  if (includeID && id) headers.set("Idempotency-Key", id);
  return new Request("http://container" + new URL(req.url).pathname, {
    method: req.method,
    headers,
    body: req.body,
    redirect: "manual",
    signal: req.signal,
    // Node's Fetch API needs duplex for a streaming request in local tests.
    duplex: "half",
  } as RequestInit);
}

export async function dispatch(req: Request, storage: DurableObjectStorage, port: Fetcher): Promise<Response> {
  if (req.signal.aborted) return reject(499, "cancelled");
  if (req.method === "POST") {
    const verdict = await admit(storage, req.headers.get("Idempotency-Key")!, Date.now());
    if (verdict === "replay") return reject(409, "already_submitted");
    if (verdict === "limit") return reject(429, "rate_limited");
  }
  if (req.signal.aborted) return reject(499, "cancelled");
  try {
    const res = await port.fetch(forward(req, false));
    // Do not consume or reconstruct SSE frames. Expose only safe response headers.
    const headers = new Headers({ "Cache-Control": "no-store" });
    for (const name of ["Content-Type", "Retry-After", "X-Dewee-Source"]) {
      const value = res.headers.get(name);
      if (value) headers.set(name, value);
    }
    return new Response(res.body, { status: res.status, headers });
  } catch {
    return reject(502, "unknown_outcome");
  }
}
