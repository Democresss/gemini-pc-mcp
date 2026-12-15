# gemini-pc-mcp

[![Go 1.24+](https://img.shields.io/badge/go-1.24+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![CI](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml)

Control your Windows PC directly from the Gemini web or mobile app (or any local MCP client like Gemini CLI, Claude Desktop, or Cursor).

It runs as a single ~13 MB Go binary on your machine with no Python or Node runtime required. You can ask Gemini to open apps, look at your screen, move the mouse, click buttons, type text, edit files, or run PowerShell commands from your browser or phone.

## What it can do

`gemini-pc-mcp` works in two modes depending on what you ask Gemini to do:

1. **Full desktop computer use (visible).** Gemini can take DPI-aware screenshots, read the Windows UI Accessibility tree, launch and focus apps, glide the mouse smoothly across your screen, click buttons by name or coordinates, and type Unicode text or hotkeys. While Gemini is controlling your screen, a click-through glowing border wraps your monitor with a small top status pill showing the live step (invisible to screenshots via `WDA_EXCLUDEFROMCAPTURE`).
2. **Background system control (silent).** File reads/edits/searches, PowerShell and interactive terminal sessions, process management, system stats, and clipboard access run quietly in the background without touching your mouse, stealing focus, or lighting up the screen border.

## Example prompts in Gemini

Once connected as `@PC Control` in Gemini, you just describe the task normally:

```text
@PC Control open Calculator, switch it to Scientific mode, calculate 144 x 25,
then open Notepad, type the result, and save it to my Desktop as calc_test.txt
```

```text
@PC Control open Chrome, go to news.ycombinator.com, grab the top 3 posts,
paste their titles into a fresh Notepad window, and send me a notification
```

```text
@PC Control check what is eating my RAM right now and list the top 5 processes
```

```text
@PC Control search my Downloads folder for invoice PDFs from this month and
move them into C:\Users\Me\Documents\Invoices
```

## Quick start (Gemini web and mobile)

### 1. Get the binary

Download the latest Windows binary from [Releases](https://github.com/Waddah0-0/gemini-pc-mcp/releases), or build it yourself with Go 1.24+:

```powershell
git clone https://github.com/Waddah0-0/gemini-pc-mcp.git
cd gemini-pc-mcp
go build -ldflags="-s -w" -o bin\gemini-pc-mcp.exe .\cmd\gemini-pc-mcp
```

### 2. Start it with an HTTPS tunnel

The Gemini app connects to custom MCP servers over HTTPS. Tailscale Funnel is the easiest option because it gives your PC a free permanent URL (`https://<your-pc>.<tailnet>.ts.net/mcp`) that does not expire or rotate:

```powershell
.\bin\gemini-pc-mcp.exe start --tunnel tailscale
```

You can also use `--tunnel ngrok`, `--tunnel cloudflared`, or your own reverse proxy with `--public-url https://...` (see [docs/tunnels.md](docs/tunnels.md)).

Your terminal will print your MCP URL, a 6-digit pairing PIN, and the local dashboard link:

```text
  gemini-pc-mcp 0.1.0 is running
  Policy Profile  : full
  Local Dashboard : http://127.0.0.1:8765/ui
  Public MCP URL  : https://your-pc.your-tailnet.ts.net/mcp
  Pairing PIN     : 853-158  (enter on OAuth consent page)
```

### 3. Connect it in Gemini

1. Open [gemini.google.com](https://gemini.google.com) and go to **Settings -> Connectors -> + Custom**.
2. Paste your `https://.../mcp` URL and click **Next**.
3. When your PC's authorization page opens in the browser, enter the 6-digit pairing PIN from your terminal and click **Approve Access**.
4. Click **Connect**. Mention `@PC Control` in any web or mobile chat.

Tokens are saved locally (encrypted with Windows DPAPI) and the HTTP transport is stateless, so you can restart `gemini-pc-mcp` or reboot your PC without having to re-pair. Full setup and troubleshooting notes are in [docs/gemini-app-setup.md](docs/gemini-app-setup.md).

## Safety controls

Giving an AI remote access to your PC is serious, so a few guardrails are built in by default:

- **Pairing PIN gate.** Nobody can connect to your tunnel URL without entering the 6-digit PIN printed in your terminal (or your own passphrase in `config.yaml`).
- **Local-only control dashboard.** Open `http://127.0.0.1:8765/ui` on your PC to watch every tool call live, hit **Pause Remote Access** (instant kill-switch), or click **Revoke All Tokens**. Any request to `/ui` coming through the tunnel is rejected with `403`.
- **Gemini approval prompts.** Read-only tools run right away, while shell, file write, and mouse/keyboard tools trigger Gemini's native "Allow once / Always allow" prompt.
- **Permission profiles and audit log.** Switch between `--profile full`, `--profile balanced`, and `--profile readonly`, restrict folders with `allowed_paths`/`denied_paths`, and inspect every call in `%LOCALAPPDATA%\gemini-pc-mcp\audit.jsonl`.

See [docs/security.md](docs/security.md) for the full OAuth 2.1 flow and threat model.

## Tools included (28 tools + 3 resources)

| Category | Tools | What they do |
|---|---|---|
| Screen & UI | `screen_info`, `screen_capture`, `ui_inspect`, `ui_click` | Monitor DPI info, compressed JPEG screenshots, fast cached Windows UI Automation tree with interactive filtering, and live semantic click by element name |
| Mouse & Keyboard | `mouse_action`, `keyboard_action`, `gui_batch` | Smooth eased mouse movement/clicks/drag/scroll, Unicode typing and hotkeys, plus multi-step `gui_batch` sequences (`ui_click`, `ui_wait`, and optional `capture_after: true`) |
| Windows & Apps | `window_list`, `window_manage`, `app_launch` | List visible windows, focus/resize/minimize/maximize/close windows, and launch apps, files, or URLs |
| Shell & Processes | `shell_exec`, `shell_session_start`, `shell_session_send`, `shell_session_close`, `process_list`, `process_kill` | One-shot PowerShell/cmd commands, persistent interactive terminal sessions, and process listing/termination |
| Files | `fs_read`, `fs_write`, `fs_edit`, `fs_list`, `fs_search`, `fs_manage` | Line-range text reads, native image viewing (`.png`/`.jpg`/`.webp`), atomic writes, exact edits, directory trees, glob/regex search, and Recycle Bin safe deletes |
| System & Desktop | `system_info`, `clipboard_get`, `clipboard_set`, `notify`, `media_control`, `system_power` | CPU/RAM/disk/IP info, Unicode clipboard, Windows toast notifications, volume/media keys, screen lock, sleep, and laptop brightness |

Read-only MCP resources: `host://system/summary`, `host://windows/open`, `host://clipboard/text`.

## Local clients (Gemini CLI, Claude Desktop, Cursor)

No tunnel or OAuth needed when running locally. Use `--transport stdio`:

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

See [docs/local-clients.md](docs/local-clients.md) for client-specific paths.

## Configuration and CLI

Generate a config file at `%LOCALAPPDATA%\gemini-pc-mcp\config.yaml` with `gemini-pc-mcp init`, or check [config.example.yaml](config.example.yaml) for all options (including `ui.overlay_mode: "gui" | "all"`, `ui.border_color`, `ui.smooth_mouse`, and path rules).

```text
gemini-pc-mcp start    Run the MCP server (--transport, --tunnel, --public-url, --profile, --tray, --no-overlay, --no-smooth-mouse)
gemini-pc-mcp init     Create default config.yaml
gemini-pc-mcp doctor   Check DPI awareness, clipboard, PowerShell, tunnels, and OAuth state
gemini-pc-mcp revoke   Invalidate all paired OAuth clients and tokens
gemini-pc-mcp version  Show build version
```

<details>
<summary>Architecture overview</summary>

```mermaid
flowchart LR
    Gemini["Gemini App (Web / Mobile)"] -- "HTTPS + Bearer Token" --> Tunnel["Tunnel (Tailscale / ngrok / cloudflared)"]
    Tunnel -- "127.0.0.1:8765" --> Auth["OAuth 2.1 + Host Allowlist"]
    Local["Local Clients (Stdio)"] --> MCP
    Auth --> Policy["Policy Engine (Kill-Switch / Profiles / Audit)"]
    Policy --> MCP["MCP Core (27 Tools + 3 Resources)"]
    MCP --> Win32["Windows Backend (Win32 / GDI / SendInput / UIA / Overlay)"]
    UI["Local UI (127.0.0.1:8765/ui)"] -. "Pause / Revoke / Live Log" .-> Policy
```

</details>

## Platform status & contributing

Windows is fully implemented using pure Go and Win32 syscalls (no CGo). macOS and Linux sit behind the `Platform` interface in `internal/platform/platform.go` as build-tagged stubs ready for PRs. See [CONTRIBUTING.md](CONTRIBUTING.md) to get started.

## License

MIT ([LICENSE](LICENSE))
