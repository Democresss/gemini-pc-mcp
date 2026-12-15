package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/auth"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/policy"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools/fs"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools/gui"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools/shell"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools/system"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools/window"
)

// Version is overridden at build time via -ldflags.
var Version = "0.1.0-dev"

// NewMCPServer constructs the MCP server and registers all tool packs and resources.
func NewMCPServer(deps tools.Dependencies) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "gemini-pc-mcp",
		Title:   "PC Control",
		Version: Version,
	}, &mcp.ServerOptions{
		Instructions: "Full-control host computer MCP server. Provides shell execution & interactive sessions, process management, filesystem read/write/edit/search/manage, DPI-aware screen vision, mouse/keyboard input, gui_batch multi-step automation (prefer gui_batch with capture_after=true for multi-click/type workflows to minimize roundtrips), fast Windows UI Automation inspection, window/app management, clipboard, notifications, and media control.",
	})

	shell.Register(srv, deps)
	fs.Register(srv, deps)
	gui.Register(srv, deps)
	window.Register(srv, deps)
	system.Register(srv, deps)
	return srv
}

// RunStdio serves the MCP protocol over stdin/stdout for local clients (Gemini CLI, Claude Desktop, Cursor).
func RunStdio(ctx context.Context, srv *mcp.Server) error {
	return srv.Run(ctx, &mcp.StdioTransport{})
}

// NewHTTPHandler builds the full HTTP router combining OAuth 2.1, Streamable HTTP /mcp, and local-only /ui.
func NewHTTPHandler(mcpSrv *mcp.Server, authSrv *auth.Server, pol *policy.Engine) http.Handler {
	mux := http.NewServeMux()

	// 1. OAuth 2.1 + RFC 9728 / RFC 8414 discovery endpoints.
	authSrv.RegisterRoutes(mux)

	// 2. Streamable HTTP MCP endpoint protected by OAuth 2.1 Bearer verification + strict Host allowlist.
	// DisableLocalhostProtection is set because tunnels (ngrok/cloudflared/tailscale/serveo) deliver
	// requests over loopback with the public tunnel Host header; allowedHostMiddleware enforces
	// DNS-rebinding protection against the configured public URL host and loopback hosts.
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server {
			return mcpSrv
		},
		&mcp.StreamableHTTPOptions{
			Stateless:                  true,
			DisableLocalhostProtection: true,
		},
	)
	mux.Handle("/mcp", allowedHostMiddleware(authSrv, authSrv.RequireBearerMiddleware(mcpHandler)))

	// 3. Health check endpoint.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": Version,
			"paused":  pol.Paused(),
		})
	})

	// 4. Local-only admin dashboard and control APIs (strictly blocked through any tunnel).
	mux.Handle("/ui", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(localDashboardHTML))
	})))

	mux.Handle("/api/status", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pin, isPass := authSrv.PairingSecret()
		if isPass {
			pin = "(custom passphrase configured)"
		}
		clientsCount, accessCount, refreshCount := authSrv.Store().Stats()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":        Version,
			"profile":        pol.Profile(),
			"paused":         pol.Paused(),
			"public_url":     authSrv.PublicURL(),
			"mcp_url":        mcpURLFromPublic(authSrv.PublicURL()),
			"pairing_pin":    pin,
			"clients":        authSrv.Store().ListClients(),
			"clients_count":  clientsCount,
			"access_tokens":  accessCount,
			"refresh_tokens": refreshCount,
			"recent_audit":   pol.RecentAudit(50),
		})
	})))

	mux.Handle("/api/pause", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Paused bool `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		pol.SetPaused(req.Paused)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"paused": pol.Paused()})
	})))

	mux.Handle("/api/revoke", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := authSrv.Store().RevokeAll(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "revoked"})
	})))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if isDirectLoopback(r) {
			http.Redirect(w, r, "/ui", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":    "gemini-pc-mcp",
			"version": Version,
			"mcp":     "/mcp",
		})
	})

	return withRequestLog(mux)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func withRequestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip noisy local dashboard polling logs.
		if r.URL.Path == "/api/status" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		fmt.Fprintf(os.Stderr, "[%s] %s %s -> %d (%s)\n",
			time.Now().Format("15:04:05"),
			r.Method,
			r.URL.Path,
			rec.status,
			time.Since(start).Round(time.Millisecond),
		)
	})
}

func mcpURLFromPublic(pub string) string {
	if pub == "" {
		return ""
	}
	return strings.TrimRight(pub, "/") + "/mcp"
}

// allowedHostMiddleware prevents DNS rebinding while permitting the active HTTPS tunnel host.
func allowedHostMiddleware(authSrv *auth.Server, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqHost := r.Host
		if h, _, err := net.SplitHostPort(reqHost); err == nil {
			reqHost = h
		}
		reqHost = strings.ToLower(strings.Trim(reqHost, "[]"))

		allowed := reqHost == "127.0.0.1" || reqHost == "localhost" || reqHost == "::1"
		if !allowed {
			if pub := authSrv.PublicURL(); pub != "" {
				if u, err := url.Parse(pub); err == nil {
					if strings.EqualFold(reqHost, u.Hostname()) {
						allowed = true
					}
				}
			}
		}
		if !allowed {
			http.Error(w, "forbidden: invalid Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loopbackOnly ensures admin endpoints can NEVER be accessed via ngrok/cloudflared/reverse proxies.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isDirectLoopback(r) {
			http.Error(w, "forbidden: local dashboard is only accessible directly on 127.0.0.1", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isDirectLoopback(r *http.Request) bool {
	// Reject any proxied/tunneled request.
	if r.Header.Get("X-Forwarded-For") != "" ||
		r.Header.Get("X-Forwarded-Host") != "" ||
		r.Header.Get("X-Real-IP") != "" ||
		r.Header.Get("Forwarded") != "" ||
		r.Header.Get("CF-Connecting-IP") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	reqHost := r.Host
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	reqHost = strings.ToLower(strings.Trim(reqHost, "[]"))
	return reqHost == "127.0.0.1" || reqHost == "localhost" || reqHost == "::1"
}

const localDashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>gemini-pc-mcp — Local Control Center</title>
<style>
  :root { color-scheme: dark; }
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; background: #0d1117; color: #e6edf3; margin: 0; padding: 24px; }
  .wrap { max-width: 960px; margin: 0 auto; }
  header { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 12px; margin-bottom: 24px; }
  h1 { margin: 0; font-size: 22px; }
  .pill { padding: 4px 12px; border-radius: 999px; font-size: 12px; font-weight: 600; }
  .ok { background: #23863633; color: #3fb950; border: 1px solid #2ea04366; }
  .paused { background: #da363333; color: #ff7b72; border: 1px solid #f8514966; }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 16px; margin-bottom: 20px; }
  .card { background: #161b22; border: 1px solid #30363d; border-radius: 12px; padding: 18px; }
  .label { color: #8b949e; font-size: 12px; text-transform: uppercase; letter-spacing: 0.05em; margin-bottom: 6px; }
  .val { font-size: 15px; font-weight: 600; word-break: break-all; font-family: ui-monospace, SFMono-Regular, Consolas, monospace; }
  .pin { font-size: 26px; letter-spacing: 0.12em; color: #58a6ff; }
  .actions { display: flex; gap: 10px; flex-wrap: wrap; }
  button { padding: 9px 16px; border-radius: 8px; border: 1px solid #30363d; font-size: 13px; font-weight: 600; cursor: pointer; background: #21262d; color: #e6edf3; }
  button:hover { background: #30363d; }
  button.danger { background: #da3633; border-color: #f85149; color: #fff; }
  button.primary { background: #238636; border-color: #2ea043; color: #fff; }
  table { width: 100%; border-collapse: collapse; font-size: 12.5px; }
  th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid #21262d; vertical-align: top; }
  th { color: #8b949e; font-weight: 600; }
  .mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; word-break: break-word; }
  .err { color: #ff7b72; }
  .good { color: #3fb950; }
</style>
</head>
<body>
<div class="wrap">
  <header>
    <div>
      <h1>gemini-pc-mcp <span id="statusBadge" class="pill ok">ACTIVE</span></h1>
    </div>
    <div class="actions">
      <button id="pauseBtn" onclick="togglePause()">Pause Remote Access</button>
      <button class="danger" onclick="revokeAll()">Revoke All Tokens</button>
    </div>
  </header>

  <div class="grid">
    <div class="card">
      <div class="label">MCP Server URL (Paste into Gemini)</div>
      <div class="val" id="mcpUrl">—</div>
    </div>
    <div class="card">
      <div class="label">Pairing PIN</div>
      <div class="val pin" id="pin">—</div>
    </div>
    <div class="card">
      <div class="label">Policy &amp; Sessions</div>
      <div class="val" id="meta">—</div>
    </div>
  </div>

  <div class="card">
    <div class="label">Live Tool Call Audit Log (Auto-refreshes every 2s)</div>
    <table>
      <thead>
        <tr><th>Time</th><th>Tool</th><th>Client</th><th>Duration</th><th>Status</th><th>Args / Error</th></tr>
      </thead>
      <tbody id="auditBody"><tr><td colspan="6" style="color:#8b949e">No tool calls yet.</td></tr></tbody>
    </table>
  </div>
</div>
<script>
let currentPaused = false;
async function refresh() {
  try {
    const r = await fetch('/api/status');
    const d = await r.json();
    currentPaused = !!d.paused;
    const badge = document.getElementById('statusBadge');
    badge.textContent = currentPaused ? 'PAUSED (KILL-SWITCH)' : 'ACTIVE';
    badge.className = 'pill ' + (currentPaused ? 'paused' : 'ok');
    const pbtn = document.getElementById('pauseBtn');
    pbtn.textContent = currentPaused ? 'Resume Remote Access' : 'Pause Remote Access';
    pbtn.className = currentPaused ? 'primary' : '';
    document.getElementById('mcpUrl').textContent = d.mcp_url || '(no public tunnel URL set)';
    document.getElementById('pin').textContent = d.pairing_pin || '—';
    document.getElementById('meta').textContent = 'Profile: ' + d.profile + ' | Clients: ' + d.clients_count + ' | Active Tokens: ' + d.access_tokens;

    const rows = (d.recent_audit || []).slice().reverse();
    const tbody = document.getElementById('auditBody');
    if (!rows.length) {
      tbody.innerHTML = '<tr><td colspan="6" style="color:#8b949e">No tool calls yet.</td></tr>';
      return;
    }
    tbody.innerHTML = rows.map(ev => {
      const t = new Date(ev.ts).toLocaleTimeString();
      const status = ev.ok ? '<span class="good">OK</span>' : '<span class="err">ERR</span>';
      const detail = ev.error ? '<span class="err">' + esc(ev.error) + '</span>' : esc(ev.args || '');
      return '<tr><td>' + esc(t) + '</td><td class="mono">' + esc(ev.tool) + '</td><td class="mono">' + esc(ev.client_id || '') + '</td><td>' + ev.duration_ms + 'ms</td><td>' + status + '</td><td class="mono">' + detail + '</td></tr>';
    }).join('');
  } catch (e) {}
}
function esc(s) { return String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c])); }
async function togglePause() {
  await fetch('/api/pause', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({ paused: !currentPaused }) });
  refresh();
}
async function revokeAll() {
  if (!confirm('Revoke all paired clients and tokens? Gemini will need to re-authorize.')) return;
  await fetch('/api/revoke', { method: 'POST' });
  refresh();
}
refresh();
setInterval(refresh, 2000);
</script>
</body>
</html>`
