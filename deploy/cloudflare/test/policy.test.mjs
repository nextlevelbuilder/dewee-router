import assert from "node:assert/strict";
import { timingSafeEqual } from "node:crypto";
import test from "node:test";
import { admit, authorize, dispatch, forward } from "../src/policy.ts";

const token = "test-caller";
// Exercise the same persisted values across fresh storage handles.
function storage() {
  const data = new Map();
  let turn = Promise.resolve();
  return {
    data,
    open: () => ({
      transaction(fn) {
        const call = turn.then(() => fn({
          get: async key => structuredClone(data.get(key)),
          put: async (key, value) => data.set(key, structuredClone(value)),
        }));
        turn = call.catch(() => {});
        return call;
      },
    }),
  };
}

function chat(signal, key = "test-idempotency-0001") {
  return new Request("https://example.test/v1/chat/completions", {
    method: "POST",
    headers: {
      Authorization: "Bearer " + token,
      "Content-Type": "application/json",
      "X-Dewee-Route": "foreign",
      Cookie: "test-value",
      "Idempotency-Key": key,
    },
    body: JSON.stringify({ model: "dewee/free", messages: [{ role: "user", content: "question" }] }),
    signal,
  });
}

test("rejects unknown endpoints and unauthenticated or unkeyed requests before dispatch", () => {
  const req = chat();
  assert.equal(authorize(req, token, timingSafeEqual), undefined);
  assert.equal(authorize(req, "wrong-token", timingSafeEqual).status, 401);
  assert.equal(authorize(req, "", timingSafeEqual).status, 503);
  req.headers.delete("Idempotency-Key");
  assert.equal(authorize(req, token, timingSafeEqual).status, 400);
  for (const [path, status] of [["/v1/models",undefined],["/readyz",404],["/v1/models?discover=1",400]]) {
    const request = new Request("https://example.test" + path, { headers: req.headers });
    assert.equal(authorize(request, token, timingSafeEqual)?.status, status);
  }
});

test("preserves SSE delivery, cancels on disconnect, strips unapproved headers", async () => {
  const store = storage();
  const controller = new AbortController();
  let captured;
  let writer;
  const stream = new ReadableStream({ start(c) { writer = c; } });
  const res = await dispatch(forward(chat(controller.signal), true), store.open(), {
    async fetch(req) {
      captured = req;
      assert.equal(req.headers.get("Authorization"), "Bearer " + token);
      assert.equal(req.headers.get("Idempotency-Key"), null);
      assert.equal(req.headers.get("X-Dewee-Route"), null);
      assert.equal(req.headers.get("Cookie"), null);
      assert.equal((await req.json()).model, "dewee/free");
      return new Response(stream, { headers: { "Content-Type": "text/event-stream", "Set-Cookie": "test" } });
    },
  });
  assert.equal(res.status, 200);
  assert.equal(res.headers.get("Set-Cookie"), null);
  assert.equal(res.headers.get("Content-Type"), "text/event-stream");
  writer.enqueue(new TextEncoder().encode("data: first\n\n"));
  const reader = res.body.getReader();
  assert.equal(new TextDecoder().decode((await reader.read()).value), "data: first\n\n");
  controller.abort();
  assert.equal(captured.signal.aborted, true);
  await reader.cancel();
  const stored = JSON.stringify([...store.data.values()]);
  assert.doesNotMatch(stored, /question|test-idempotency|test-caller/);
});

test("preserves admission after ambiguous failure and object restart", async () => {
  const store = storage();
  let calls = 0;
  const port = { async fetch() { calls++; throw new Error("connection lost"); } };
  const results = await Promise.all(Array.from({ length: 6 }, () => dispatch(chat(), store.open(), port)));
  assert.equal(calls, 1);
  assert.equal(results.filter(r => r.status === 502).length, 1);
  assert.equal(results.filter(r => r.status === 409).length, 5);
  assert.equal((await dispatch(chat(), store.open(), port)).status, 409);
  assert.equal(calls, 1);
});

test("rolling request limits and replay protection survive container restarts", async () => {
  const store = storage();
  for (let i = 0; i < 12; i++) {
    const now = Math.floor(i / 3) * 60_000;
    assert.equal(await admit(store.open(), String(i), now), "allow");
    if (i === 2) assert.equal(await admit(store.open(), "fourth", now), "limit");
  }
  assert.equal(await admit(store.open(), "thirteenth", 240_000), "limit");
  assert.equal(await admit(store.open(), "0", 240_000), "replay");
  assert.equal(await admit(store.open(), "0", 86_400_000), "allow");
});
