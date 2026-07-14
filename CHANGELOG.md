# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-07-14

### Added
- OpenAI-compatible proxy for z.ai GLM models.
- `POST /v1/chat/completions` (Chat Completions API) with streaming and non-streaming.
- `POST /v1/responses` (Responses API) — translation layer for Codex CLI / new OpenAI SDKs.
- `GET /v1/models` listing the documented GLM text models.
- `GET /health` and `GET /` info endpoints.
- Model aliasing (`MODEL_MAP`) and forced model (`FORCE_MODEL`).
- `temperature`/`top_p` clamping into z.ai's accepted ranges (`CLAMP_PARAMS`).
- Auto-detection of the plan endpoint (standard `/paas/v4` <-> Coding Plan
  `/coding/paas/v4`) on 401/403/429; the working endpoint is cached.
- `reasoning_effort` / `thinking` (GLM-5.x) pass-through.
- Three auth modes: forward (client key forwarded), fixed (`ZAI_API_KEY`),
  gated (`PROXY_API_KEY`).
- Debug mode (`DEBUG=1`) dumps Responses API request/response bodies to
  `$TMPDIR` for troubleshooting.
- Stdlib-only Go implementation (no external dependencies).

### Fixed
- **Responses API: tool calls invisible to some clients** (e.g. DBeaver AI).
  When the upstream returned both text content and `tool_calls`, the proxy
  emitted a `message` output item before the `function_call` item. Clients that
  inspect only the first non-reasoning output item treated the response as
  text-only and never executed the tool. Now, when `tool_calls` are present,
  only `function_call` items are emitted — matching canonical OpenAI behaviour.
- **`reasoning` output item emitted unconditionally.** z.ai returns
  `reasoning_content` even when the client did not request reasoning. The proxy
  now only includes the `reasoning` output item when the request explicitly set
  `reasoning.effort`.
- **Auto-fallback one-shot latch never reset.** If the first request that
  triggered a plan-endpoint fallback used an invalid key (both endpoints
  returned 401/403/429), the `fallbackDone` latch stayed `true` forever,
  disabling auto-fallback for all subsequent requests — even with a valid key.
  The latch now resets when the fallback attempt also fails.

[Unreleased]: https://github.com/skolkin-worker/openai-glm/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/skolkin-worker/openai-glm/releases/tag/v0.1.0
