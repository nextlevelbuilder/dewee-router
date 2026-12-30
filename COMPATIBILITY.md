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
| `tts`, `stt`, `image_generation`, `video_generation`, `audio_generation`, `ocr`, `rerank`, `search`, `moderation`, `realtime` | Reserved (P3) | Returns `capability_unsupported` | Returns `400 capability_unsupported` | Planned |

## Consumers

The [independent Go example](examples/embedded/) has its own module and test suite.
The [HTTP server](examples/standalone/) runs the same engine. Both use synthetic
fixtures for local validation. Provider availability and billing depend on the
upstream account. The offline console is a preview of future operator workflows.
