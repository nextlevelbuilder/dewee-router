import { DurableObject } from "cloudflare:workers";
import { authorize, dispatch, forward, reject } from "./policy.ts";

interface Env {
  DEWEE_ROUTER_API_KEY: string;
  OPENROUTER_API_KEY: string;
  VERSION: { id: string };
  ROUTER: DurableObjectNamespace<Router>;
}

// Only this named object is reachable. Callers never select an instance or
// their own quota bucket. Authenticate before waking the Go container.
export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const denied = authorize(request, env.DEWEE_ROUTER_API_KEY,
      (a, b) => crypto.subtle.timingSafeEqual(a, b));
    if (denied) return denied;
    try {
      return await env.ROUTER.getByName("starter").fetch(forward(request, true));
    } catch {
      return reject(502, "unknown_outcome");
    }
  },
} satisfies ExportedHandler<Env>;

export class Router extends DurableObject<Env> {
  async fetch(request: Request): Promise<Response> {
    const container = this.ctx.container;
    if (!container || !this.env.OPENROUTER_API_KEY) return reject(503, "not_configured");
    const port = container.getTcpPort(8080);
    try {
      const ready = await this.ctx.blockConcurrencyWhile(async () => {
        const revision = this.env.VERSION.id;
        // Stop using stale keys after a deployment, even when the Docker
        // image did not change. No key or key digest enters a label.
        if (container.running && (await container.inspect())?.labels.revision !== revision) {
          await container.destroy();
        }
        if (!container.running) {
          container.start({
            image: container.images.base,
            instance: "lite",
            enableInternet: true,
            labels: { revision },
            env: {
              DEWEE_ROUTER_API_KEY: this.env.DEWEE_ROUTER_API_KEY,
              OPENROUTER_API_KEY: this.env.OPENROUTER_API_KEY,
            },
          });
        }
        await container.setInactivityTimeout(120_000);
        // Only readiness is retried. Never repeat an inference request.
        const deadline = Date.now() + 15_000;
        while (Date.now() < deadline && !request.signal.aborted) {
          try {
            const probe = await port.fetch("http://container/readyz", { signal: AbortSignal.timeout(1000) });
            await probe.body?.cancel();
            if (probe.ok) return true;
          } catch {
            // Container startup is asynchronous.
          }
          await new Promise(resolve => setTimeout(resolve, 150));
        }
        return false;
      });
      if (!ready) return reject(503, "unavailable");
      return await dispatch(request, this.ctx.storage, port);
    } catch {
      return reject(503, "unavailable");
    }
  }
}
