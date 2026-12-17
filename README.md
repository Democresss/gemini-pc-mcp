<div align="center">

<img src="docs/assets/icon.svg" width="72" height="72" alt="gemini-pc-mcp icon" />

# gemini-pc-mcp

Control your Windows PC from the Gemini web or mobile app, or from any local MCP client.

[![Go 1.24+](https://img.shields.io/badge/go-1.24+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![CI](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/Waddah0-0/gemini-pc-mcp/actions/workflows/ci.yml)
[![Releases](https://img.shields.io/github/v/release/Waddah0-0/gemini-pc-mcp?color=2563eb)](https://github.com/Waddah0-0/gemini-pc-mcp/releases)
[![Platform: Windows](https://img.shields.io/badge/platform-Windows-0078D4?logo=windows&logoColor=white)](#platform-status--contributing)
[![Gemini PC MCP MCP server – quality and maintenance score on Glama](https://glama.ai/mcp/servers/Waddah0-0/gemini-pc-mcp/badges/score.svg)](https://glama.ai/mcp/servers/Waddah0-0/gemini-pc-mcp)

</div>

`gemini-pc-mcp` is a single ~13 MB Go binary that turns your Windows machine into a connected MCP app for Gemini. No Python, no Node, no Docker, and no third-party relay server.

Ask Gemini from your browser or phone to open apps, look at your screen, click buttons, type text, read or edit local files, run PowerShell commands, or check what is slowing down your laptop.

### Phone to Windows PC (side-by-side)

https://github.com/user-attachments/assets/adea93e0-8f67-4427-93c3-ae07a679bf89

### Desktop multi-app control and glowing screen border

https://github.com/user-attachments/assets/87447992-0320-424f-8d01-abf7d97dbeda

## What you can use it for

- **Control your PC from your phone.** Ask Gemini on mobile to grab a file from your Desktop and summarize it, check if a long script or build finished, kill a frozen app, adjust volume or brightness, or lock your screen.
- **Hands-off multi-app GUI tasks.** Gemini sees your screen via DPI-aware screenshots, reads native Windows UI elements, glides the mouse smoothly across apps, clicks buttons by name or coordinates, and types Unicode text or shortcuts. While Gemini is using your screen, a click-through soft inset glow wraps your monitor with a minimal top pill showing the current step (visible in screenshots and recordings by default, or hidden via `ui.hide_overlay_in_capture: true`).
- **Quiet background work.** File reads, edits, searches, PowerShell, interactive terminal sessions, process checks, and clipboard updates run silently in the background without moving your mouse, stealing focus, or lighting up the screen border.
- **Everyday PC cleanup and dev tasks.** Sort Downloads, search folders for specific docs, inspect local `.png`/`.jpg` images directly, check why RAM is full, or run `git` and build commands remotely.

## Example prompts

Works best in **Gemini Task mode** for long, multi-step computer-use workflows (Task mode gives Gemini a larger step budget and better planning across multiple apps).

<p align="center">
  <img src="docs/assets/demo-gemini.png" width="760" alt="Gemini controlling Calculator, Chrome, and Notepad on Windows via gemini-pc-mcp" />
</p>

Once paired as `@PC Control` in Gemini, just describe the end goal:

```text
@PC Control open my repo in C:\Projects\api-server, run the test suite, inspect
any failing test files, fix the bug, re-run the tests until green, and send me
a desktop notification with a summary of what changed
```

```text
@PC Control open Chrome, check the top 5 Hacker News stories and my open GitHub
notifications, draft a short daily briefing in a new Notion or Notepad window,
and save a backup copy to my Desktop as briefing.md
```

```text
@PC Control look at the error screenshot in my Pictures\Screenshots folder,
find which local service on my PC is causing it, restart the process, and
verify the port is listening again
```

```text
@PC Control set up my work desktop: open VS Code in C:\Projects\app on the
left half of the screen, Chrome with localhost:3000 on the right half, start
the dev server in a persistent terminal session, and tell me when it is live
```

```text
@PC Control audit my Downloads folder, group all PDFs, installers, and images
into clean subfolders, move duplicate installers older than 30 days to the
Recycle Bin, and lock my screen when you finish
```

## Is it secure? Where does your data go?

> [!NOTE]
> **Not against Gemini ToS.** `gemini-pc-mcp` connects through Google's official **Settings -> Connectors -> + Custom** MCP feature over standard Streamable HTTP and OAuth 2.1. It does not scrape browser cookies, reverse-engineer private Gemini APIs, spoof clients, or bypass usage limits. As with any tool, you are still responsible for what you ask Gemini to do on your machine or on third-party sites.

Yes, if you treat it like any remote admin tool on your own machine. Here is what actually happens under the hood:

- **No middleman server and no telemetry.** Traffic goes directly from your PC through the HTTPS tunnel you choose (Tailscale Funnel, ngrok, Cloudflare Tunnel, or your own proxy) straight to your own Gemini account. This project runs zero servers, collects zero analytics, and requires zero sign-ups. The entire codebase is open-source Go that you can audit and compile yourself.
- **Locked behind OAuth 2.1 and a local pairing PIN.** The server binds only to `127.0.0.1:8765`. Even if someone discovers your public tunnel URL, they cannot pair without entering the 6-digit PIN printed in your terminal (or your own passphrase in `config.yaml`). Issued tokens are stored locally as SHA-256 hashes and encrypted at rest with Windows DPAPI.
- **Local-only kill-switch and tray icon.** Run with `--tray` to get a green/red icon in your Windows taskbar (right-click to pause remote access, open the local dashboard, copy your URL/PIN, or quit). The local dashboard at `http://127.0.0.1:8765/ui` rejects any request coming through a tunnel with `403`.
- **Approval prompts, profiles, and Recycle Bin deletes.** Read-only tools run right away, while shell, write, and input tools trigger Gemini's native "Allow once / Always allow" prompt. You can switch to `--profile balanced` or `--profile readonly`, restrict folders with `allowed_paths`/`denied_paths`, and deletes go to the Windows Recycle Bin by default (`use_recycle_bin: true`). Every call is logged locally to `%LOCALAPPDATA%\gemini-pc-mcp\audit.jsonl`.

Honest limits: if you run `--profile full` and click "Always allow" on `shell_exec`, an untrusted webpage or document with prompt injection could trick the model into running commands. Keep confirmations enabled for destructive tools or use `--profile balanced` / `readonly` when browsing untrusted content. Read-only batches use `batch_read` (which runs without prompts and rejects write/exec tools), while write/mixed batches use `batch`. Approving `batch` covers every tool call inside it, and choosing "Always allow" for `batch` skips future prompts for those subcalls too, so prefer "Allow once" for `batch` when you rely on per-action prompts and use `--profile readonly` for untrusted content. Full threat model in [docs/security.md](docs/security.md).

## How to use it (Gemini web and mobile)

### 1. Download or build

Download `gemini-pc-mcp.exe` from [Releases](https://github.com/Waddah0-0/gemini-pc-mcp/releases), or build from source with Go 1.24+:

```powershell
git clone https://github.com/Waddah0-0/gemini-pc-mcp.git
cd gemini-pc-mcp
go build -ldflags="-s -w" -o bin\gemini-pc-mcp.exe .\cmd\gemini-pc-mcp
```

### 2. Start with an HTTPS tunnel

The Gemini app requires a public HTTPS URL for custom connectors. Tailscale Funnel is recommended because it gives your PC a free permanent URL (`https://<your-pc>.<tailnet>.ts.net/mcp`) with no session timeouts:

```powershell
.\bin\gemini-pc-mcp.exe start --tunnel tailscale --tray
```

You can also use `--tunnel ngrok`, `--tunnel cloudflared`, or your own reverse proxy via `--public-url https://...` (see [docs/tunnels.md](docs/tunnels.md)).

Your terminal prints your MCP URL, pairing PIN, and local dashboard link:

```text
  gemini-pc-mcp 0.1.0 is running
  Policy Profile  : full
  Local Dashboard : http://127.0.0.1:8765/ui
  Public MCP URL  : https://your-pc.your-tailnet.ts.net/mcp
  Pairing PIN     : 853-158  (enter on OAuth consent page)
```

### 3. Pair it in Gemini

1. Open [gemini.google.com](https://gemini.google.com) and go to **Settings -> Connectors -> + Custom**.
2. Paste your `https://.../mcp` URL and click **Next**.
3. On your PC's authorization page, enter the 6-digit pairing PIN and click **Approve Access**.
4. Click **Connect**, then mention `@PC Control` in any Gemini web or mobile chat.

The HTTP transport is stateless and tokens are saved locally, so restarting `gemini-pc-mcp` or rebooting your PC keeps Gemini connected without re-pairing. Detailed walkthrough and troubleshooting: [docs/gemini-app-setup.md](docs/gemini-app-setup.md).

### 4. Optional: add the companion Gemini Skill

For faster runs and fewer wasted turns, add [skills/pc-control/SKILL.md](skills/pc-control/SKILL.md) under **Gemini -> Skills** (or drop it into your Gemini CLI / Antigravity skills folder). It teaches Gemini to stay silent on file and terminal work, group reads with `batch_read`, chain GUI actions with `gui_batch`, prefer Windows UI Automation over blind clicks, and notify you when long or scheduled tasks finish.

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

More local client configs in [docs/local-clients.md](docs/local-clients.md).

## Tools included (30 tools + 3 resources)

| Category | Tools | What they do |
|---|---|---|
| Screen & UI | `screen_info`, `screen_capture`, `ui_inspect`, `ui_click` | Monitor DPI info, compressed JPEG screenshots, fast cached Windows UI Automation tree with interactive filtering, and live semantic click by element name |
| Mouse & Keyboard | `mouse_action`, `keyboard_action`, `gui_batch` | Smooth eased mouse movement/clicks/drag/scroll, Unicode typing and hotkeys, plus multi-step `gui_batch` sequences (`ui_click`, `ui_wait`, and optional `capture_after: true`) |
| Automation | `batch_read`, `batch` | Run multiple read-only calls (`batch_read`, no approval prompt) or mixed/write calls (`batch`) in one request, cutting model roundtrips, quota use, and latency |
| Windows & Apps | `window_list`, `window_manage`, `app_launch` | List visible windows, focus/resize/minimize/maximize/close windows, and launch apps, files, or URLs |
| Shell & Processes | `shell_exec`, `shell_session_start`, `shell_session_send`, `shell_session_close`, `process_list`, `process_kill` | One-shot PowerShell/cmd commands, persistent interactive terminal sessions, and process listing/termination |
| Files | `fs_read`, `fs_write`, `fs_edit`, `fs_list`, `fs_search`, `fs_manage` | Line-range text reads, native image viewing (`.png`/`.jpg`/`.webp`), atomic writes, exact edits, directory trees, glob/regex search, and Recycle Bin safe deletes |
| System & Desktop | `system_info`, `clipboard_get`, `clipboard_set`, `notify`, `media_control`, `system_power` | CPU/RAM/disk/IP info, Unicode clipboard, Windows toast notifications, volume/media keys, screen lock, sleep, and laptop brightness |

Read-only MCP resources: `host://system/summary`, `host://windows/open`, `host://clipboard/text`.

## Configuration and CLI

Run `gemini-pc-mcp init` to generate `%LOCALAPPDATA%\gemini-pc-mcp\config.yaml`, or see [config.example.yaml](config.example.yaml) for all options (`ui.overlay_mode: "gui" | "all"`, `ui.hide_overlay_in_capture`, `ui.border_color`, `ui.smooth_mouse`, `ui.tray_enabled`, path rules, and rate limits).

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
    Policy --> MCP["MCP Core (30 Tools + 3 Resources)"]
    MCP --> Win32["Windows Backend (Win32 / GDI / SendInput / UIA / Overlay / Tray)"]
    UI["Local UI (127.0.0.1:8765/ui)"] -. "Pause / Revoke / Live Log" .-> Policy
```

</details>

## Platform status & contributing

Windows is fully implemented using pure Go and Win32 syscalls (no CGo). macOS and Linux sit behind the `Platform` interface in `internal/platform/platform.go` as build-tagged stubs ready for PRs. See [CONTRIBUTING.md](CONTRIBUTING.md) to get started.

## License

MIT ([LICENSE](LICENSE))
