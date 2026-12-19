# MediaBrief (NSGo Agent)

Cross-platform native desktop MediaBrief rewritten in Go + [NSGo](https://github.com/nsgo-dev/nsgo) for **macOS** and **Windows**, designed around a domain-specialized Media Exploration Agent.

Figma design: `https://www.figma.com/design/USJKuSY4HYmmO03dOdmuUh`

## Architecture

- **Agio Media Exploration Workbench (`apps/mediabrief`, `internal/mediamcp`)**: Paste a video or podcast link, or drop a local audio, video, or subtitle file. MediaBrief runs on [`nsgo-agio`](https://github.com/nsgo-dev/nsgo-agio) (`host.Host` auto-discovering local Coding Agent CLIs including Claude Code, Codex, OpenCode, Pi, CodeBuddy, Grok, Antigravity, Kiro, Muse, and Fx alongside an in-process `agent/builtin` driver supporting OpenAI Chat, OpenAI Responses HTTP and WebSocket, Anthropic Messages, and custom gateways) and NSGo's native `ui/chat` conversation surface customized for media workflows. Each session binds a bearer-authenticated loopback MCP server (`internal/mediamcp`) and embedded domain skill (`SKILL.md`) so any local CLI or built-in model probes subtitles first, downloads audio and runs local ASR when needed, runs `yt-dlp -U` on extractor failures, or pauses with an inline Cookie authorization card until a verified `TranscriptBundle` and summary are saved. When no model or CLI is configured, local files and subtitle-bearing URLs run through a zero-model deterministic fast path.
- **Zero-Python Cross-Platform Media Toolchain (`internal/media`)**: Manages standalone `yt-dlp`, `ffmpeg`, `deno`, and `crispasr` binaries with SHA-256 verification inside the OS-native user data directory, pure-Go VTT/SRT/JSON3 parsing with YouTube rolling-caption deduplication, Windows `HideWindow` subprocess isolation, and process-group cancellation.
- **Platform-Best Local Speech-to-Text (`internal/asr`)**: One Go `Transcriber` interface backed by each platform's native GPU/CPU engine and Silero VAD (`ggml-silero-v6.3.0.bin`):
  - **macOS (Apple Silicon & Intel)**: Zero-Python Metal + Accelerate `crispasr` / `whisper-cli` (`macos-whisper-coreml`, running `SenseVoice Small Q8_0`, `Qwen3-ASR 0.6B Q4_K`, `X-ASR zh-en Q8_0`, `Whisper Large v3 Turbo Q5_0`, and `Whisper Small Q5_1`) plus optional native Apple Silicon MLX (`macos-mlx`).
  - **Windows (x64 / arm64)**: Zero-Python Vulkan GPU + OpenBLAS AVX2 CPU fallback (`windows-whisper-vulkan`), NVIDIA CUDA (`windows-whisper-cuda`), and DirectML ONNX (`windows-onnx-directml`).
  - **Cloud Fallback**: OpenAI-compatible `/audio/transcriptions` (`cloud-openai`), with SHA-256 verified ModelScope and HuggingFace model mirrors.
- **Multi-Provider Web Search & Transcript Proofreading (`internal/search`)**: Defaults to zero-config AnySearch (anonymous out of the box, optional API key for higher quota, vertical domain discovery, parallel batch queries, and URL page extraction) alongside Bocha, Tavily, Exa, Brave Search, Serper, and self-hosted SearXNG. Exposed as `internal/mediamcp` tools (`web_search`, `web_batch_search`, `web_extract`, `search_sub_domains`, `read_transcript`, `apply_transcript_edits`, `save_summary`) for post-transcription proper-noun and homophone correction, bilingual translation proofreading, and verified glossary persistence in `meta.json` rendered inside the Split Reader pane.
- **Deterministic Transcript Formatting & Brief-Compatible Artifacts (`internal/pipeline`)**: Formats timestamped transcript blocks and exports `source.txt`, `segments.json`, `meta.json`, `summary.md`, and `transcript.md` ready for Phase-2 `brief` deep-reading and DualGateQC workflows.
- **Client Reliability & Diagnostics (`internal/runtimekit`, `internal/store`)**: OS-native config and data isolation (`~/Library/Application Support/MediaBrief` on macOS, `%APPDATA%` and `%LOCALAPPDATA%` on Windows, executable-dir write guard), atomic `0600` settings and session persistence, and redacted rolling `DiagJournal` JSONL with support ZIP export.

## Development & Build

Requires Go 1.27.5+ (and Xcode on macOS for `.app` asset catalog packaging).

```sh
GOWORK=off go mod tidy
GOWORK=off go test -count=1 -race ./...
GOWORK=off go tool nsgo check -target macos_arm64,macos_x64,windows_x64,windows_arm64 apps/mediabrief
GOWORK=off go tool nsgo dev apps/mediabrief
GOWORK=off go tool nsgo build -target macos_arm64,windows_x64 -skip-installers macos,windows apps/mediabrief
```
