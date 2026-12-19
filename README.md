# MediaBrief (NSGo Agent)

Cross-platform native desktop MediaBrief rewritten in Go + [NSGo](https://github.com/nsgo-dev/nsgo) for **macOS** and **Windows**, designed around a domain-specialized Media Exploration Agent.

Figma design: `https://www.figma.com/design/USJKuSY4HYmmO03dOdmuUh`

## Architecture

- **Chat-First Media Exploration Agent (`internal/agentloop`, `internal/llm`)**: Paste any video/podcast link or pick a local audio/video/subtitle file. The built-in Go Agent runs on a unified multi-vendor LLM adapter (`internal/llm`, covering 11 built-in domestic and global providers plus custom gateways across OpenAI-compatible, Anthropic Messages, and Google Gemini native APIs, backed by an `ETag`-cached `models.dev` capability catalog for keyless model discovery, dynamic context window and output token sizing, and per-model `reasoning_effort` propagation across `internal/llm`, `internal/agentloop`, and `internal/pipeline`), explores subtitles first, downloads audio when needed, runs `yt-dlp -U` on extractor failures, or pauses cleanly with an inline Cookie / action request card until a verified `TranscriptBundle` is obtained.
- **Zero-Python Cross-Platform Media Toolchain (`internal/media`)**: Manages standalone `yt-dlp`, `ffmpeg`, `deno`, and `crispasr` binaries with SHA-256 verification inside the OS-native user data directory, pure-Go VTT/SRT/JSON3 parsing with YouTube rolling-caption deduplication, Windows `HideWindow` subprocess isolation, and process-group cancellation.
- **Platform-Best Local Speech-to-Text (`internal/asr`)**: One Go `Transcriber` interface backed by each platform's native GPU/CPU engine and Silero VAD (`ggml-silero-v6.3.0.bin`):
  - **macOS (Apple Silicon & Intel)**: Zero-Python Metal + Accelerate `crispasr` / `whisper-cli` (`macos-whisper-coreml`, running `SenseVoice Small Q8_0`, `Qwen3-ASR 0.6B Q4_K`, `X-ASR zh-en Q8_0`, `Whisper Large v3 Turbo Q5_0`, and `Whisper Small Q5_1`) plus optional native Apple Silicon MLX (`macos-mlx`).
  - **Windows (x64 / arm64)**: Zero-Python Vulkan GPU + OpenBLAS AVX2 CPU fallback (`windows-whisper-vulkan`), NVIDIA CUDA (`windows-whisper-cuda`), and DirectML ONNX (`windows-onnx-directml`).
  - **Cloud Fallback**: OpenAI-compatible `/audio/transcriptions` (`cloud-openai`), with SHA-256 verified ModelScope and HuggingFace model mirrors.
- **Multi-Provider Web Search & Transcript Proofreading (`internal/search`)**: Defaults to zero-config AnySearch (anonymous out of the box, optional API key for higher quota, vertical domain discovery, parallel batch queries, and URL page extraction) alongside Bocha, Tavily, Exa, Brave Search, Serper, and self-hosted SearXNG. Integrated into the Agent and summary pipeline (`web_search`, `web_batch_search`, `web_extract`, `read_transcript`, `apply_transcript_edits`) for post-transcription proper-noun and homophone correction, bilingual translation proofreading, and verified glossary persistence in `meta.json`.
- **Summary-First Deterministic Pipeline & Brief-Compatible Artifacts (`internal/pipeline`)**: Streams structured AI summaries first while cleaning timestamped transcripts in parallel, exporting `source.txt`, `segments.json`, `meta.json`, `summary.md`, and `transcript.md` ready for Phase-2 `brief` deep-reading & DualGateQC workflows.
- **Client Reliability & L1 Observability (`internal/runtimekit`, `internal/store`)**: OS-native config/data isolation (`~/Library/Application Support/MediaBrief` on macOS, `%APPDATA%` / `%LOCALAPPDATA%` on Windows, executable-dir write guard), redacted rolling `DiagJournal` JSONL + support ZIP export, five-state `ToolLedger`, HITL `Checkpoint` persistence, and `RunTrace`.

## Development & Build

Requires Go 1.27.5+ (and Xcode on macOS for `.app` asset catalog packaging).

```sh
GOWORK=off go mod tidy
GOWORK=off go test -count=1 -race ./...
GOWORK=off GOOS=windows GOARCH=amd64 go vet ./...
GOWORK=off go tool nsgo check apps/mediabrief
GOWORK=off go tool nsgo dev apps/mediabrief
GOWORK=off go tool nsgo build -target macos_arm64 apps/mediabrief
```
