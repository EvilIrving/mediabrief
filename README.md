# MediaBrief (NSGo Agent)

Cross-platform native desktop MediaBrief rewritten in Go + [NSGo](https://github.com/nsgo-dev/nsgo) for **macOS** and **Windows**, designed around a domain-specialized Media Exploration Agent.

Figma design: `https://www.figma.com/design/USJKuSY4HYmmO03dOdmuUh`

## Architecture

- **Chat-First Media Exploration Agent (`internal/agentloop`)**: Paste any video/podcast link or pick a local audio/video/subtitle file. The built-in Go Agent (OpenAI-compatible & Anthropic streaming tool-calling, plus optional external CLI bridge) explores subtitles first, downloads audio when needed, runs `yt-dlp -U` on extractor failures, or pauses cleanly with an inline Cookie / action request card until a verified `TranscriptBundle` is obtained.
- **Zero-Python Cross-Platform Media Toolchain (`internal/media`)**: Manages standalone `yt-dlp`, `ffmpeg`, and `deno` binaries with SHA-256 verification inside the OS-native user data directory, pure-Go VTT/SRT/JSON3 parsing with YouTube rolling-caption deduplication, Windows `HideWindow` subprocess isolation, and process-group cancellation.
- **Platform-Best Local Speech-to-Text (`internal/asr`)**: One Go `Transcriber` interface backed by each platform's highest-quality native engine rather than a lowest-common-denominator compromise:
  - **macOS (Apple Silicon)**: Native Apple Silicon MLX / SenseVoice / Parakeet (`macos-mlx`) and zero-Python CoreML + Metal `whisper-cli` (`macos-whisper-coreml`).
  - **Windows (x64 / arm64)**: NVIDIA CUDA (`windows-whisper-cuda`), Vulkan GPU (`windows-whisper-vulkan` with AVX2 CPU fallback), and DirectML ONNX (`windows-onnx-directml` for SenseVoice / Paraformer).
  - **Cloud Fallback**: OpenAI-compatible `/audio/transcriptions` (`cloud-openai`), with ModelScope-first + HuggingFace fallback model mirrors.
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
