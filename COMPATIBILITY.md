# Compatibility Matrix — Dewee Router OSS

## Contract Version

- Current contract version: `v1alpha1` (`contract.ContractVersion`)
- Minimum Go version: `1.26.0`
- External Go module dependencies: **None** (100% Go standard library)

## Supported Operations (MVP P0–P2)

| Operation (`OperationKind`) | Adapter Family | Embedded Go Core | Standalone HTTP Server | Status |
|---|---|---|---|---|
| `chat` | `openai_compat` | Supported | `POST /v1/chat/completions` | Fixture-verified |
| `chat_stream` (SSE) | `openai_compat` | Supported | `POST /v1/chat/completions` (`stream: true`) | Fixture-verified |
| `embedding` | `openai_compat` | Supported (strict `EmbeddingSpace`) | `POST /v1/embeddings` | Fixture-verified |
| `system_one` (`noul`, `choice`, `score`) | `systemone_jev`, `systemone_clef` | Supported | `POST /v1/systemone` | Fixture-verified |
| `model_discovery` | `openai_compat` | Supported | `GET /v1/models` (`?discover=1`) | Fixture-verified |
| `tts`, `stt`, `image_generation`, `video_generation`, `audio_generation`, `ocr`, `rerank`, `search`, `moderation`, `realtime` | Reserved (P3) | Returns `capability_unsupported` | Returns `400 capability_unsupported` | Planned (coordinate with `#3509`) |

## Consumer Compatibility

- **Dewee Gateway (`internal/routerbridge`):** Embedded directly in-process behind dark system feature flag `router_oss_core` (`DEWEE_ROUTER_OSS_CORE_ENABLED=1`, instant rollback via `DEWEE_ROUTER_OSS_CORE_KILL`). Preserves all 32 existing Gateway provider types and legacy paths untouched when off.
- **Dewee Router Cloud (`apps/dewee-router`):** Commercial Cloudflare Worker contracts, prepaid credit ledger, and customer APIs remain independent and unchanged in P0–P2.
- **External Go apps:** Verified via [`examples/embedded/`](examples/embedded/) without importing `github.com/nextlevelbuilder/dewee`.
