import { bindings, defineConfig, defineContainer, exports } from "cf/config";
import * as entrypoint from "./src/index.ts" with { type: "cf-worker" };

const name = "dewee-router";
const router = defineContainer({
  name,
  schedulingPolicy: "durable-object",
  ssh: { enabled: false },
  images: { base: { dockerfile: "../../Dockerfile", buildContext: "../.." } },
});

export default defineConfig({
  worker: {
    name,
    entrypoint,
    compatibilityDate: "2026-12-30",
    compatibilityFlags: ["enable_request_signal"],
    env: {
      DEWEE_ROUTER_API_KEY: bindings.secret(),
      OPENROUTER_API_KEY: bindings.secret(),
      VERSION: bindings.versionMetadata(),
      ROUTER: bindings.durableObject({ worker: name, exportName: "Router" }),
    },
    exports: {
      // Cloudflare requires this storage backend for Container classes.
      Router: exports.durableObject({ storage: "sqlite", container: router }),
    },
    observability: {
      enabled: true,
      redactQueryString: true,
      logs: { enabled: true, invocationLogs: false },
      traces: { enabled: true, headSamplingRate: 0.01 },
    },
  },
  containers: [router],
});
