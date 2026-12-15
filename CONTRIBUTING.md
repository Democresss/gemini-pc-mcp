# Contributing to gemini-pc-mcp

PRs, bug reports, and platform ports are welcome.

## Repository layout

```text
cmd/gemini-pc-mcp/     CLI entrypoint (start, init, doctor, revoke, version)
internal/auth/         Embedded OAuth 2.1 server, DPAPI store, consent UI
internal/config/       YAML config loader, env overrides, validation
internal/platform/     OS abstraction interface (platform.go) + build-tagged backends
internal/policy/       Permission profiles, kill-switch, rate limiter, JSONL audit log
internal/server/       MCP server setup, Streamable HTTP / Stdio transports, local /ui
internal/tunnel/       Tunnel runners (tailscale, ngrok, cloudflared)
pkg/tools/             Modular MCP tool packs (shell, fs, gui, window, system)
```

## Development workflow

Requires Go 1.24+.

```powershell
# Run vet and tests
go vet ./...
go test -v ./...

# Build compact binary
go build -ldflags="-s -w" -o bin\gemini-pc-mcp.exe .\cmd\gemini-pc-mcp
```

## Adding macOS or Linux support

All OS-specific logic lives behind the `Platform` interface in `internal/platform/platform.go`. Right now:

- `windows.go`, `screen_windows.go`, `input_windows.go`, `window_windows.go`, `extra_windows.go` implement Windows natively.
- `other.go` (`//go:build !windows`) provides minimal fallbacks so the module compiles everywhere.

To port to macOS (`//go:build darwin`) or Linux (`//go:build linux`), split `other.go` into `darwin.go` and `linux.go` (and matching `screen_*.go`, `input_*.go`, `window_*.go` files) implementing `Platform`. No changes to `pkg/tools` or `internal/server` should be needed.

## Adding a new tool

1. Keep tools small, focused, and well-typed with `jsonschema` struct tags.
2. Register through `tools.Register` (or `tools.RegisterRaw` for `ImageContent` / custom content) so policy profiles, kill-switch, rate limiting, and audit logging apply automatically.
3. Always set accurate `mcp.ToolAnnotations` (`ReadOnlyHint`, `DestructiveHint`, `IdempotentHint`, `OpenWorldHint`) because clients like the Gemini app rely on them for confirmation prompts.
4. Add or update tests in `internal/server/server_test.go`.
