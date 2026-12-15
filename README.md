# gemini-pc-mcp

[![Go Version](https://img.shields.io/badge/go-1.24+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![CI](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml)

`gemini-pc-mcp` is a single-binary Go MCP server that gives the Gemini web and mobile app (and any other remote or local MCP client) full control over your Windows PC: shell, files, screen capture, mouse and keyboard input, Windows UI Automation, window management, clipboard, notifications, and media controls.

It compiles to a ~13 MB static executable using pure Go and Win32 syscalls with no CGo, Python, or Node runtime needed. Windows is fully implemented today; macOS and Linux sit behind the same `internal/platform` interface as stubs ready for PRs.

## How it works

The consumer Gemini app connects to custom MCP servers over remote HTTPS using Streamable HTTP and OAuth 2.1. `gemini-pc-mcp` binds locally to `127.0.0.1:8765`, runs an embedded OAuth 2.1 authorization server (RFC 9728, RFC 8414, RFC 7591 dynamic client registration, CIMD, PKCE S256, RFC 8707 resource binding, and rotating refresh tokens), and exposes `/mcp` through a tunnel you choose.

```mermaid
flowchart LR
    Gemini["Gemini App (Web / Mobile)"] -- "HTTPS + Bearer Token" --> Tunnel["HTTPS Tunnel (Tailscale / ngrok / cloudflared)"]
    Tunnel -- "127.0.0.1:8765" --> Auth["Embedded OAuth 2.1 + Host Allowlist"]
    Local["Local Clients (Gemini CLI / Claude / Cursor)"] -- "Stdio JSON-RPC" --> MCP
    Auth --> Policy["Policy Engine (Kill-Switch / Profiles / Audit Log)"]
    Policy --> MCP["MCP Core (27 Tools + 3 Resources)"]
    MCP --> Win32["Windows Backend (Win32 / GDI / SendInput / UIA / Overlay)"]
    UI["Local Control UI (127.0.0.1:8765/ui)"] -. "Pause / Revoke / Live Log" .-> Policy
```

Every time you start the server without a fixed passphrase, it prints a 6-digit pairing PIN in your terminal. When Gemini opens the OAuth consent page in your browser, you enter that PIN to approve the connection. Registered clients and refresh token hashes are encrypted at rest with Windows DPAPI under `%LOCALAPPDATA%\gemini-pc-mcp\oauth_state.dat`.

## Quick start

### 1. Build or download

Grab a binary from [Releases](https://github.com/Waddah0-0/gemini-pc-mcp/releases), or build from source with Go 1.24+:

```powershell
git clone https://github.com/Waddah0-0/gemini-pc-mcp.git
cd gemini-pc-mcp
go build -ldflags="-s -w" -o bin\gemini-pc-mcp.exe .\cmd\gemini-pc-mcp
```

Run the self-check to confirm DPI awareness, PowerShell, clipboard access, and available tunnel CLIs:

```powershell
.\bin\gemini-pc-mcp.exe doctor
```

### 2. Start with a tunnel

Tailscale Funnel is the cleanest option for daily use because it gives your PC a free permanent HTTPS URL (`https://<pc>.<tailnet>.ts.net/mcp`) with no session timeouts or request limits:

```powershell
.\bin\gemini-pc-mcp.exe start --tunnel tailscale
```

`ngrok` and `cloudflared` work too, or you can point `--public-url` at your own reverse proxy. See [docs/tunnels.md](docs/tunnels.md) for trade-offs.

When the server starts, it prints your MCP URL, pairing PIN, and local dashboard link:

```text
  gemini-pc-mcp 0.1.0 is running
  Policy Profile  : full
  Local Dashboard : http://127.0.0.1:8765/ui
  Public MCP URL  : https://your-pc.your-tailnet.ts.net/mcp
  Pairing PIN     : 853-158  (enter on OAuth consent page)
```

### 3. Connect in Gemini

1. Open [gemini.google.com](https://gemini.google.com), go to **Settings -> Connectors -> + Custom**.
2. Paste `https://your-pc.your-tailnet.ts.net/mcp` and click **Next**.
3. On the consent page, enter the pairing PIN from your terminal and click **Approve Access**.
4. Click **Connect**, then mention `@PC Control` in any Gemini web or mobile chat.

For full walkthroughs and troubleshooting, see [docs/gemini-app-setup.md](docs/gemini-app-setup.md).

## Local clients (stdio mode)

For Gemini CLI, Claude Desktop, Cursor, or Antigravity, run in stdio mode so no tunnel or OAuth flow is involved:

```json
{
  "mcpServers": {
    "pc-control": {
      "command": "C:\\path\\to\\gemini-pc-mcp.exe",
      "args": ["start", "--transport", "stdio"]
    }
  }
}
```

More client examples are in [docs/local-clients.md](docs/local-clients.md).

## Tools and resources

Every tool carries MCP `ToolAnnotations` (`readOnlyHint`, `destructiveHint`, `idempotentHint`). Read-only tools run directly in Gemini, while shell, write, and input tools trigger Gemini's confirmation prompt until you choose "Always allow".

| Area | Tool | What it does |
|---|---|---|
| Shell | `shell_exec` | Run PowerShell, `pwsh`, `cmd`, or `sh` with `cwd`, `env`, timeout, and temp-file spill for large output |
| Shell | `shell_session_start`, `shell_session_send`, `shell_session_close` | Persistent interactive shell sessions that keep `cd`, env vars, virtualenvs, and background processes alive |
| Processes | `process_list`, `process_kill` | List processes sorted by RAM usage (with optional filter) and terminate by PID |
| Files | `fs_read`, `fs_write`, `fs_edit` | Line-numbered range reads or base64 reads, atomic writes, and exact search-and-replace edits |
| Files | `fs_list`, `fs_search`, `fs_manage` | Directory listing with depth limit, glob + regex search, and `mkdir` / `copy` / `move` / `delete` |
| Vision | `screen_info`, `screen_capture` | Monitor bounds with per-monitor DPI scale, plus GDI/`PrintWindow` JPEG screenshots returned as MCP `ImageContent` with coordinate mapping metadata |
| Input | `mouse_action` | Move, click, double-click, right-click, drag, and scroll via smooth eased virtual-desktop `SendInput` (`physical` or `screenshot` coordinate spaces) |
| Input | `keyboard_action` | Unicode `SendInput` typing (handles non-Latin text and symbols cleanly), single keys, and multi-key combos (`["ctrl", "c"]`, `["win", "r"]`) |
| Input | `gui_batch` | Chain up to 50 mouse, `ui_click`, keyboard, and wait steps in a single roundtrip, with optional `capture_after: true` screenshot |
| UI tree | `ui_inspect`, `ui_click` | Warm persistent Windows UI Automation worker with native interactive filtering and `query` search, plus live semantic `ui_click` by element name |
| Windows | `window_list`, `window_manage`, `app_launch` | List visible windows (filtering out cloaked UWP windows), focus/minimize/maximize/move/close, and launch apps, files, or URLs |
| System | `system_info`, `clipboard_get`, `clipboard_set` | CPU, RAM, fixed disks, uptime, local IPs, and Unicode clipboard read/write |
| Desktop | `notify`, `media_control` | Native Windows toast notifications, system volume, mute, and media transport keys |

Read-only MCP resources exposed alongside the tools: `host://system/summary`, `host://windows/open`, and `host://clipboard/text`.

## Screen overlay and smooth mouse

During active GUI computer-use calls (`screen_capture`, `mouse_action`, `keyboard_action`, `gui_batch`, `ui_inspect`, `ui_click`, `window_manage`, `app_launch`), `gemini-pc-mcp` displays a click-through glowing border around the screen edges and a small floating status pill at the top center showing the current step. Background tools (`fs_*`, `shell_*`, `system_info`, `process_*`, `clipboard_*`) stay invisible by default (`ui.overlay_mode: "gui"`), and you can switch to `"all"` in `config.yaml` if you want the border to light up on every call.

Both overlay windows use `WDA_EXCLUDEFROMCAPTURE`, so you see them on your monitor while `screen_capture` does not. Mouse moves glide smoothly along a cubic ease-in-out curve so you can watch the cursor move. Pass `--no-overlay` or `--no-smooth-mouse` (or edit the `ui` section in `config.yaml`) to turn either off.

## Configuration and safety

Generate a config file at `%LOCALAPPDATA%\gemini-pc-mcp\config.yaml`:

```powershell
.\bin\gemini-pc-mcp.exe init
```

You can also see all options in [config.example.yaml](config.example.yaml). Three permission profiles are built in:

- `full` (default): unrestricted access across all tools.
- `balanced`: blocks destructive disk/registry shell patterns and writes into `C:\Windows`.
- `readonly`: permits inspection tools only (screenshots, file reads, process/window lists, UI tree).

Important safety notes because this server exposes full machine control when tunneled:

- The local dashboard at `http://127.0.0.1:8765/ui` rejects any request carrying proxy/tunnel headers (`X-Forwarded-For`, `X-Forwarded-Host`, `CF-Connecting-IP`, etc.) or non-loopback `Host` headers with `403 Forbidden`.
- Open `http://127.0.0.1:8765/ui` at any time to view live tool calls, toggle **Pause Remote Access** (instant kill-switch), or click **Revoke All Tokens**.
- From the CLI, `gemini-pc-mcp revoke` immediately invalidates every paired client and token, and `Ctrl+C` stops the daemon and closes the tunnel.
- Every tool call is logged as JSONL to `%LOCALAPPDATA%\gemini-pc-mcp\audit.jsonl`.

Read [docs/security.md](docs/security.md) and [SECURITY.md](SECURITY.md) before exposing a machine you care about.

## CLI commands

| Command | Description |
|---|---|
| `gemini-pc-mcp start` | Run the server (`--transport http\|stdio`, `--tunnel tailscale\|ngrok\|cloudflared\|none`, `--public-url`, `--port`, `--profile`, `--passphrase`, `--no-overlay`, `--no-smooth-mouse`, `--config`) |
| `gemini-pc-mcp init` | Write a default `config.yaml` |
| `gemini-pc-mcp doctor` | Check DPI awareness, host info, clipboard, shells, tunnel binaries, config, and OAuth store |
| `gemini-pc-mcp revoke` | Revoke all OAuth tokens and dynamically registered clients |
| `gemini-pc-mcp version` | Print build version and Go runtime details |

## Contributing

Contributions are welcome, especially macOS (`darwin`) and Linux (`linux`) implementations of `internal/platform`. See [CONTRIBUTING.md](CONTRIBUTING.md) for the repo layout and test commands.

## License

MIT. See [LICENSE](LICENSE).
