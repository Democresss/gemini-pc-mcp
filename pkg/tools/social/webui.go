package social

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// RegisterHTTPRoutes mounts the local-only /social dashboard, JSON APIs, and OAuth callbacks.
func RegisterHTTPRoutes(mux *http.ServeMux, loopbackOnly func(http.Handler) http.Handler, publicURLFunc func() string) {
	mux.Handle("/social", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(socialDashboardHTML))
	})))

	mux.Handle("/api/social/videos", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir := strings.TrimSpace(r.URL.Query().Get("dir"))
		vids, resolvedDir, err := findLatestVideos(dir, 20)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(latestVideosOutput{Dir: resolvedDir, Count: len(vids), Videos: vids})
	})))

	mux.Handle("/api/social/accounts", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			af, cfgPath, err := loadAccounts()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var list []accountSummary
			for id, acc := range af.Accounts {
				var plats []string
				if acc.InstagramUserID != "" && acc.MetaAccessToken != "" {
					plats = append(plats, "instagram")
				}
				if acc.FacebookPageID != "" && acc.MetaAccessToken != "" {
					plats = append(plats, "facebook")
				}
				if acc.YouTubeAccessToken != "" || acc.YouTubeRefreshToken != "" {
					plats = append(plats, "youtube")
				}
				if acc.TikTokAccessToken != "" || acc.TikTokHandle != "" {
					plats = append(plats, "tiktok")
				}
				list = append(list, accountSummary{
					ID:           id,
					Label:        acc.Label,
					Tags:         acc.Tags,
					TikTokHandle: acc.TikTokHandle,
					Platforms:    plats,
				})
			}
			sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(listAccountsOutput{ConfigPath: cfgPath, Count: len(list), Accounts: list})

		case http.MethodPost:
			var in upsertAccountInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				http.Error(w, "id is required", http.StatusBadRequest)
				return
			}
			af, _, err := loadAccounts()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			acc := af.Accounts[id]
			if in.Label != "" {
				acc.Label = in.Label
			}
			if len(in.Tags) > 0 {
				acc.Tags = in.Tags
			}
			if in.InstagramUserID != "" {
				acc.InstagramUserID = in.InstagramUserID
			}
			if in.FacebookPageID != "" {
				acc.FacebookPageID = in.FacebookPageID
			}
			if in.MetaAccessToken != "" {
				acc.MetaAccessToken = in.MetaAccessToken
			}
			if in.YouTubeAccessToken != "" {
				acc.YouTubeAccessToken = in.YouTubeAccessToken
			}
			if in.TikTokAccessToken != "" {
				acc.TikTokAccessToken = in.TikTokAccessToken
			}
			if in.TikTokHandle != "" {
				acc.TikTokHandle = in.TikTokHandle
			}
			af.Accounts[id] = acc
			cfgPath, err := saveAccounts(af)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(upsertAccountOutput{Status: "saved", ID: id, ConfigPath: cfgPath, TotalCount: len(af.Accounts)})

		case http.MethodDelete:
			id := strings.TrimSpace(r.URL.Query().Get("id"))
			if id == "" {
				http.Error(w, "id is required", http.StatusBadRequest)
				return
			}
			af, _, err := loadAccounts()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			delete(af.Accounts, id)
			if _, err := saveAccounts(af); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "deleted", "id": id})

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})))

	mux.Handle("/api/social/oauth-config", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			cfg, err := loadOAuthConfig()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			base := oauthBaseURL(publicURLFunc)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta_configured":      cfg.MetaAppID != "" && cfg.MetaAppSecret != "",
				"meta_app_id":          cfg.MetaAppID,
				"google_configured":    cfg.GoogleClientID != "" && cfg.GoogleClientSecret != "",
				"google_client_id":     cfg.GoogleClientID,
				"tiktok_configured":    cfg.TikTokClientKey != "" && cfg.TikTokClientSecret != "",
				"tiktok_client_key":    cfg.TikTokClientKey,
				"meta_redirect_uri":    base + "/social/oauth/meta/callback",
				"youtube_redirect_uri": base + "/social/oauth/youtube/callback",
				"tiktok_redirect_uri":  base + "/social/oauth/tiktok/callback",
			})
		case http.MethodPost:
			var in OAuthAppConfig
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			cur, _ := loadOAuthConfig()
			if in.MetaAppID != "" {
				cur.MetaAppID = strings.TrimSpace(in.MetaAppID)
			}
			if in.MetaAppSecret != "" {
				cur.MetaAppSecret = strings.TrimSpace(in.MetaAppSecret)
			}
			if in.GoogleClientID != "" {
				cur.GoogleClientID = strings.TrimSpace(in.GoogleClientID)
			}
			if in.GoogleClientSecret != "" {
				cur.GoogleClientSecret = strings.TrimSpace(in.GoogleClientSecret)
			}
			if in.TikTokClientKey != "" {
				cur.TikTokClientKey = strings.TrimSpace(in.TikTokClientKey)
			}
			if in.TikTokClientSecret != "" {
				cur.TikTokClientSecret = strings.TrimSpace(in.TikTokClientSecret)
			}
			if err := saveOAuthConfig(cur); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "saved"})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})))

	mux.Handle("/api/social/publish", loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var in publishInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		pubURL := ""
		if publicURLFunc != nil {
			pubURL = strings.TrimRight(strings.TrimSpace(publicURLFunc()), "/")
		}
		out, err := PublishBatch(r.Context(), pubURL, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})))

	// OAuth start routes (loopback-only) + callback routes (CSRF state verified, works over Tailscale HTTPS).
	mux.Handle("/social/oauth/meta/start", loopbackOnly(handleMetaOAuthStart(publicURLFunc)))
	mux.HandleFunc("/social/oauth/meta/callback", handleMetaOAuthCallback())
	mux.Handle("/social/oauth/youtube/start", loopbackOnly(handleYouTubeOAuthStart(publicURLFunc)))
	mux.HandleFunc("/social/oauth/youtube/callback", handleYouTubeOAuthCallback())
	mux.Handle("/social/oauth/tiktok/start", loopbackOnly(handleTikTokOAuthStart(publicURLFunc)))
	mux.HandleFunc("/social/oauth/tiktok/callback", handleTikTokOAuthCallback())
}

const socialDashboardHTML = `<!doctype html>
<html lang="es">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Social Studio · gemini-pc-mcp</title>
<style>
  :root {
    color-scheme: light dark;
    --bg:#f8fafc; --card:#ffffff; --input:#f1f5f9; --fg:#0f172a; --muted:#475569; --line:#e2e8f0;
    --accent:#2563eb; --accent-soft:#dbeafe; --ok:#15803d; --ok-bg:#dcfce7; --err:#b91c1c; --err-bg:#fee2e2;
    --sec-bg:#e2e8f0; --shadow:0 1px 3px rgba(15,23,42,.06);
    --badge-ig-bg:#fce7f3; --badge-ig-fg:#9d174d;
    --badge-fb-bg:#dbeafe; --badge-fb-fg:#1e40af;
    --badge-yt-bg:#fee2e2; --badge-yt-fg:#991b1b;
    --badge-tt-bg:#ccfbf1; --badge-tt-fg:#115e59;
    --sans:"Segoe UI",-apple-system,BlinkMacSystemFont,Arial,sans-serif;
    --mono:"Cascadia Mono",Consolas,ui-monospace,monospace;
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
      --bg:#0f1115; --card:#171a21; --input:#0b0d11; --fg:#f1f5f9; --muted:#94a3b8; --line:#262b36;
      --accent:#3b82f6; --accent-soft:#1e3a8a; --ok:#4ade80; --ok-bg:#14532d; --err:#f87171; --err-bg:#7f1d1d;
      --sec-bg:#232834; --shadow:0 1px 3px rgba(0,0,0,.28);
      --badge-ig-bg:#831843; --badge-ig-fg:#fbcfe8;
      --badge-fb-bg:#1e3a8a; --badge-fb-fg:#bfdbfe;
      --badge-yt-bg:#7f1d1d; --badge-yt-fg:#fecaca;
      --badge-tt-bg:#134e4a; --badge-tt-fg:#99f6e4;
    }
  }
  :root[data-theme="dark"] {
    --bg:#0f1115; --card:#171a21; --input:#0b0d11; --fg:#f1f5f9; --muted:#94a3b8; --line:#262b36;
    --accent:#3b82f6; --accent-soft:#1e3a8a; --ok:#4ade80; --ok-bg:#14532d; --err:#f87171; --err-bg:#7f1d1d;
    --sec-bg:#232834; --shadow:0 1px 3px rgba(0,0,0,.28);
    --badge-ig-bg:#831843; --badge-ig-fg:#fbcfe8;
    --badge-fb-bg:#1e3a8a; --badge-fb-fg:#bfdbfe;
    --badge-yt-bg:#7f1d1d; --badge-yt-fg:#fecaca;
    --badge-tt-bg:#134e4a; --badge-tt-fg:#99f6e4;
  }
  * { box-sizing:border-box; }
  body { margin:0; background:var(--bg); color:var(--fg); font-family:var(--sans); font-size:14px; line-height:1.5; transition:background .15s,color .15s; }
  main { max-width:980px; margin:24px auto; padding:0 20px 64px; }
  header { display:flex; justify-content:space-between; align-items:center; padding-bottom:14px; border-bottom:1px solid var(--line); gap:12px; flex-wrap:wrap; }
  h1 { margin:0; font-size:18px; font-weight:600; }
  .head-actions { display:flex; align-items:center; gap:8px; flex-wrap:wrap; }
  a { color:var(--accent); text-decoration:none; }
  a:hover { text-decoration:underline; }
  .tabs { display:flex; gap:8px; margin:18px 0; border-bottom:1px solid var(--line); padding-bottom:10px; flex-wrap:wrap; }
  .tab { background:transparent; border:1px solid var(--line); color:var(--muted); padding:8px 14px; border-radius:8px; cursor:pointer; font-weight:500; font-size:13.5px; }
  .tab.active { background:var(--accent); color:#fff; border-color:var(--accent); }
  .card { background:var(--card); border:1px solid var(--line); border-radius:12px; padding:18px; margin-bottom:16px; box-shadow:var(--shadow); }
  .divider { display:flex; align-items:center; gap:10px; margin:18px 0 12px; color:var(--muted); font-size:12px; font-weight:600; text-transform:uppercase; letter-spacing:.04em; }
  .divider::before, .divider::after { content:""; flex:1; height:1px; background:var(--line); }
  .divider.left::before { display:none; }
  .group-head { display:flex; align-items:center; gap:10px; margin:16px 0 8px; }
  .group-head .gtitle { font-size:12.5px; font-weight:700; color:var(--muted); text-transform:uppercase; letter-spacing:.04em; white-space:nowrap; }
  .group-head .gline { flex:1; height:1px; background:var(--line); }
  label { display:block; font-size:12.5px; color:var(--muted); margin:10px 0 4px; }
  input[type=text], input[type=password], select, textarea {
    width:100%; background:var(--input); color:var(--fg); border:1px solid var(--line); border-radius:8px; padding:9px 11px; font-family:inherit; font-size:13.5px;
  }
  textarea { min-height:98px; resize:vertical; }
  .row { display:grid; grid-template-columns:1fr 1fr; gap:12px; }
  @media (max-width:720px){ .row{ grid-template-columns:1fr; } }
  .btn { background:var(--accent); color:#fff; border:none; padding:8px 14px; border-radius:8px; cursor:pointer; font-weight:600; font-size:13px; display:inline-flex; align-items:center; gap:6px; text-decoration:none; }
  .btn:hover { opacity:.9; text-decoration:none; }
  .btn.sec { background:var(--sec-bg); color:var(--fg); border:1px solid var(--line); }
  .btn.ok { background:#16a34a; color:#fff; }
  .btn.sm { padding:4px 9px; font-size:12px; }
  .btn.danger { background:#dc2626; color:#fff; padding:5px 10px; font-size:12px; }
  .badge { display:inline-block; padding:2px 8px; border-radius:999px; font-size:11.5px; font-weight:600; margin-right:4px; background:var(--sec-bg); color:var(--fg); }
  .badge.ig { background:var(--badge-ig-bg); color:var(--badge-ig-fg); }
  .badge.fb { background:var(--badge-fb-bg); color:var(--badge-fb-fg); }
  .badge.yt { background:var(--badge-yt-bg); color:var(--badge-yt-fg); }
  .badge.tt { background:var(--badge-tt-bg); color:var(--badge-tt-fg); }
  .checks { display:flex; flex-wrap:wrap; gap:8px; margin-top:6px; }
  .check { display:flex; align-items:center; gap:6px; background:var(--input); border:1px solid var(--line); padding:6px 10px; border-radius:8px; cursor:pointer; font-size:13px; color:var(--fg); margin:0; }
  .banner { padding:10px 14px; border-radius:8px; background:var(--ok-bg); color:var(--ok); margin-bottom:14px; display:none; font-weight:500; }
  table { width:100%; border-collapse:collapse; font-size:13px; }
  th, td { text-align:left; padding:9px 8px; border-bottom:1px solid var(--line); }
  th { color:var(--muted); font-weight:600; }
  code { font-family:var(--mono); font-size:12px; background:var(--input); padding:2px 6px; border-radius:5px; border:1px solid var(--line); }
  .hidden { display:none !important; }
  .empty { text-align:center; padding:28px 16px; color:var(--muted); border:1px dashed var(--line); border-radius:10px; }
  pre { background:var(--input); border:1px solid var(--line); padding:12px; border-radius:8px; overflow:auto; font-size:12px; font-family:var(--mono); }
  .modal-bg { position:fixed; inset:0; background:rgba(15,23,42,.45); display:flex; align-items:center; justify-content:center; padding:16px; z-index:50; }
  .modal { background:var(--card); border:1px solid var(--line); border-radius:14px; padding:20px; width:100%; max-width:540px; box-shadow:0 16px 40px rgba(0,0,0,.22); }
</style>
</head>
<body>
<main>
  <header>
    <div>
      <h1>Social Studio · Dinámico</h1>
      <div style="color:var(--muted);font-size:12.5px;">Panel local (127.0.0.1) · Multicuenta + OAuth Oficial + MCP</div>
    </div>
    <div class="head-actions">
      <button class="btn" onclick="openAddModal()">+ Añadir cuenta</button>
      <button class="btn sec" id="themeBtn" onclick="cycleTheme()">Tema: Auto</button>
      <a class="btn sec" href="/ui">← Dashboard MCP</a>
    </div>
  </header>

  <div id="importBanner" class="banner"></div>

  <div class="tabs">
    <button class="tab active" id="tabBtn-pub" onclick="showTab('pub', this)">Publicar</button>
    <button class="tab" id="tabBtn-accs" onclick="showTab('accs', this)">Cuentas (<span id="accCount">0</span>)</button>
    <button class="tab" id="tabBtn-oauth" onclick="showTab('oauth', this)">Conectar 1-Clic (OAuth)</button>
  </div>

  <!-- TAB 1: PUBLISH -->
  <section id="tab-pub">
    <div class="card">
      <div class="divider left" style="margin-top:0;">1. Origen del video</div>
      <div class="row">
        <div>
          <label>Carpeta a escanear (vacío = Downloads)</label>
          <div style="display:flex;gap:6px;">
            <input type="text" id="dirInput" placeholder="C:\Users\jloor\Downloads">
            <button class="btn sec" onclick="loadVideos()">Escanear</button>
          </div>
        </div>
        <div>
          <label>Video detectado</label>
          <select id="videoSelect"></select>
        </div>
      </div>

      <div class="divider left">2. Descripción y #Hashtags</div>
      <textarea id="captionInput" placeholder="Escribe o pega aquí la descripción y tus #hashtags..."></textarea>
      <label>Título YouTube Shorts (opcional)</label>
      <input type="text" id="ytTitleInput" placeholder="Si queda vacío usa los primeros 90 caracteres">

      <div class="divider left">3. Plataformas y Cuentas destino</div>
      <div class="checks">
        <label class="check"><input type="checkbox" class="plat-chk" value="instagram" checked> Instagram Reels</label>
        <label class="check"><input type="checkbox" class="plat-chk" value="facebook" checked> Facebook Pages</label>
        <label class="check"><input type="checkbox" class="plat-chk" value="youtube"> YouTube Shorts</label>
      </div>

      <div style="display:flex;justify-content:space-between;align-items:center;margin-top:12px;flex-wrap:wrap;gap:8px;">
        <div style="display:flex;gap:6px;flex-wrap:wrap;">
          <button class="btn sec sm" onclick="toggleAllAccs(true)">Marcar todas</button>
          <button class="btn sec sm" onclick="toggleAllAccs(false)">Desmarcar</button>
        </div>
        <button class="btn sm" onclick="openAddModal()">+ Añadir cuenta</button>
      </div>
      <div id="accCheckboxes" style="margin-top:8px;"></div>

      <div class="divider"></div>
      <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap;">
        <button class="btn ok" onclick="publishNow(false)">Publicar ahora</button>
        <button class="btn sec" onclick="publishNow(true)">Probar (Dry Run)</button>
        <span id="pubStatus" style="color:var(--muted);font-size:13px;"></span>
      </div>
      <pre id="pubResult" class="hidden" style="margin-top:14px;"></pre>
    </div>
  </section>

  <!-- TAB 2: ACCOUNTS -->
  <section id="tab-accs" class="hidden">
    <div class="card">
      <div style="display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:10px;">
        <div>
          <h3 style="margin:0;">Tus cuentas (dinámico, sin límites)</h3>
          <div style="color:var(--muted);font-size:12.5px;">Agrupadas automáticamente por divisor / grupo</div>
        </div>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <button class="btn" onclick="openAddModal()">+ Añadir cuenta</button>
          <button class="btn sec" onclick="showTab('oauth', document.getElementById('tabBtn-oauth'))">Importar con OAuth 1-Clic</button>
        </div>
      </div>
      <div id="accGroupsContainer" style="margin-top:14px;"></div>
    </div>
  </section>

  <!-- TAB 3: OAUTH 1-CLICK -->
  <section id="tab-oauth" class="hidden">
    <div class="card">
      <h3 style="margin-top:0;">Conectar con OAuth Oficial (100% automático)</h3>
      <p style="color:var(--muted);margin-top:0;">Configura tus App IDs oficiales una sola vez y conecta con 1 clic. Meta importa todas tus páginas de Facebook e Instagram con tokens que no caducan; YouTube renueva su token solo.</p>

      <div class="divider left">Meta (Facebook Pages + Instagram Reels)</div>
      <div class="row">
        <div><label>Meta App ID</label><input type="text" id="oMetaId" placeholder="developers.facebook.com"></div>
        <div><label>Meta App Secret</label><input type="password" id="oMetaSecret" placeholder="Dejar vacío para mantener"></div>
      </div>
      <div style="margin:6px 0 8px;font-size:12px;color:var(--muted);">Redirect URI: <code id="uriMeta"></code></div>

      <div class="divider left">Google / YouTube Shorts</div>
      <div class="row">
        <div><label>Google Client ID</label><input type="text" id="oGoogleId" placeholder="xxx.apps.googleusercontent.com"></div>
        <div><label>Google Client Secret</label><input type="password" id="oGoogleSecret" placeholder="Dejar vacío para mantener"></div>
      </div>
      <div style="margin:6px 0 8px;font-size:12px;color:var(--muted);">Redirect URI: <code id="uriYT"></code></div>

      <div class="divider left">TikTok (Opcional)</div>
      <div class="row">
        <div><label>TikTok Client Key</label><input type="text" id="oTTKey" placeholder="Client Key"></div>
        <div><label>TikTok Client Secret</label><input type="password" id="oTTSecret" placeholder="Dejar vacío para mantener"></div>
      </div>
      <div style="margin:6px 0 12px;font-size:12px;color:var(--muted);">Redirect URI: <code id="uriTT"></code></div>

      <div class="divider"></div>
      <div style="display:flex;gap:10px;flex-wrap:wrap;align-items:center;">
        <button class="btn" onclick="saveOAuthCfg()">Guardar credenciales</button>
        <a class="btn ok" href="/social/oauth/meta/start">Conectar Facebook &amp; IG (1 clic)</a>
        <a class="btn sec" href="/social/oauth/youtube/start">Conectar YouTube (1 clic)</a>
        <a class="btn sec" href="/social/oauth/tiktok/start">Conectar TikTok (1 clic)</a>
      </div>
      <div id="oauthMsg" style="margin-top:10px;color:var(--ok);font-size:13px;"></div>
    </div>
  </section>
</main>

<!-- MODAL: AÑADIR CUENTA -->
<div id="addModal" class="modal-bg hidden" onclick="if(event.target===this) closeAddModal()">
  <div class="modal">
    <div style="display:flex;justify-content:space-between;align-items:center;">
      <h3 style="margin:0;">+ Añadir cuenta</h3>
      <button class="btn sec sm" onclick="closeAddModal()">Cerrar</button>
    </div>
    <div class="divider left">Opción rápida: OAuth Oficial</div>
    <div style="display:flex;gap:8px;flex-wrap:wrap;">
      <a class="btn ok sm" href="/social/oauth/meta/start">Facebook / IG</a>
      <a class="btn sec sm" href="/social/oauth/youtube/start">YouTube</a>
      <a class="btn sec sm" href="/social/oauth/tiktok/start">TikTok</a>
    </div>
    <div class="divider left">O agregar cuenta / divisor manualmente</div>
    <div class="row">
      <div><label>ID único</label><input type="text" id="fId" placeholder="ej. tienda_norte"></div>
      <div><label>Nombre visible</label><input type="text" id="fLabel" placeholder="ej. Tienda Norte"></div>
    </div>
    <div class="row">
      <div><label>Grupo / Divisor (tags separados por coma)</label><input type="text" id="fTags" placeholder="ej. clientes, quito"></div>
      <div><label>Handle TikTok (opcional)</label><input type="text" id="fTT" placeholder="ej. @tienda_norte"></div>
    </div>
    <div style="margin-top:16px;display:flex;justify-content:flex-end;gap:8px;">
      <button class="btn sec" onclick="closeAddModal()">Cancelar</button>
      <button class="btn" onclick="saveManualAccount()">Guardar cuenta</button>
    </div>
  </div>
</div>

<script>
const themeModes = ['auto','light','dark'];
function applyTheme(mode){
  const root = document.documentElement;
  if(mode === 'auto') root.removeAttribute('data-theme');
  else root.setAttribute('data-theme', mode);
  localStorage.setItem('social_theme', mode);
  const labels = {auto:'Tema: Auto (PC)', light:'Tema: Claro', dark:'Tema: Oscuro'};
  document.getElementById('themeBtn').textContent = labels[mode] || 'Tema: Auto';
}
function cycleTheme(){
  const cur = localStorage.getItem('social_theme') || 'auto';
  const next = themeModes[(themeModes.indexOf(cur)+1) % themeModes.length];
  applyTheme(next);
}
applyTheme(localStorage.getItem('social_theme') || 'auto');

function showTab(name, btn){
  ['pub','accs','oauth'].forEach(t => document.getElementById('tab-'+t).classList.toggle('hidden', t!==name));
  document.querySelectorAll('.tab').forEach(b => b.classList.remove('active'));
  if(btn) btn.classList.add('active');
}
function openAddModal(){ document.getElementById('addModal').classList.remove('hidden'); document.getElementById('fId').focus(); }
function closeAddModal(){ document.getElementById('addModal').classList.add('hidden'); }

async function loadVideos(){
  const dir = document.getElementById('dirInput').value.trim();
  const url = dir ? '/api/social/videos?dir=' + encodeURIComponent(dir) : '/api/social/videos';
  const r = await fetch(url);
  if(!r.ok) return alert('No se pudo leer la carpeta.');
  const d = await r.json();
  if(!dir && d.dir) document.getElementById('dirInput').placeholder = d.dir;
  const sel = document.getElementById('videoSelect');
  sel.innerHTML = '<option value="latest">⚡ Último video en la carpeta (automático)</option>';
  (d.videos||[]).forEach(v => {
    const o = document.createElement('option');
    o.value = v.path;
    o.textContent = v.name + ' (' + v.size_mb.toFixed(1) + ' MB · ' + v.modified.slice(0,16).replace('T',' ') + ')';
    sel.appendChild(o);
  });
}

function groupByTag(list){
  const groups = {};
  list.forEach(a => {
    const g = (a.tags && a.tags.length) ? a.tags[0] : 'Sin grupo';
    if(!groups[g]) groups[g] = [];
    groups[g].push(a);
  });
  return groups;
}

async function loadAccounts(){
  const r = await fetch('/api/social/accounts'); const d = await r.json();
  const list = d.accounts || [];
  document.getElementById('accCount').textContent = list.length;
  const chks = document.getElementById('accCheckboxes');
  const box = document.getElementById('accGroupsContainer');
  chks.innerHTML = ''; box.innerHTML = '';

  if(!list.length){
    const emptyHTML = '<div class="empty">Aún no tienes cuentas agregadas.<br><br><button class="btn" onclick="openAddModal()">+ Añadir primera cuenta</button></div>';
    chks.innerHTML = emptyHTML;
    box.innerHTML = emptyHTML;
    return;
  }

  const groups = groupByTag(list);
  Object.keys(groups).sort().forEach(gName => {
    const items = groups[gName];
    // Publish checkboxes grouped with divider
    const gHead = document.createElement('div');
    gHead.className = 'group-head';
    gHead.innerHTML = '<span class="gtitle">' + gName + ' (' + items.length + ')</span><span class="gline"></span><button class="btn sec sm" onclick="toggleGroup(\''+gName.replace(/'/g,"\\'")+'\', true)">Marcar grupo</button>';
    chks.appendChild(gHead);
    const row = document.createElement('div');
    row.className = 'checks';
    items.forEach(a => {
      const lbl = document.createElement('label');
      lbl.className = 'check';
      lbl.innerHTML = '<input type="checkbox" class="acc-chk" data-group="'+gName+'" value="'+a.id+'"> <span>'+(a.label||a.id)+'</span>';
      row.appendChild(lbl);
    });
    chks.appendChild(row);

    // Accounts table grouped with divider
    const tHead = document.createElement('div');
    tHead.className = 'group-head';
    tHead.innerHTML = '<span class="gtitle">' + gName + ' (' + items.length + ')</span><span class="gline"></span>';
    box.appendChild(tHead);
    const tbl = document.createElement('table');
    tbl.innerHTML = '<thead><tr><th>ID</th><th>Nombre</th><th>Plataformas</th><th>Tags</th><th></th></tr></thead><tbody></tbody>';
    const tb = tbl.querySelector('tbody');
    items.forEach(a => {
      const plats = (a.platforms||[]).map(p => '<span class="badge '+p.slice(0,2)+'">'+p+'</span>').join('');
      const tags = (a.tags||[]).map(t => '<span class="badge">#'+t+'</span>').join('');
      const tr = document.createElement('tr');
      tr.innerHTML = '<td><code>'+a.id+'</code></td><td>'+(a.label||'')+'</td><td>'+(plats||'<span style="color:var(--muted)">Sin conectar</span>')+'</td><td>'+tags+'</td><td><button class="btn danger" onclick="delAcc(\''+a.id+'\')">Borrar</button></td>';
      tb.appendChild(tr);
    });
    box.appendChild(tbl);
  });
}

function toggleAllAccs(val){ document.querySelectorAll('.acc-chk').forEach(c => c.checked = val); }
function toggleGroup(g, val){ document.querySelectorAll('.acc-chk').forEach(c => { if(c.dataset.group === g) c.checked = val; }); }
async function delAcc(id){
  await fetch('/api/social/accounts?id='+encodeURIComponent(id), {method:'DELETE'});
  loadAccounts();
}
async function saveManualAccount(){
  const id = document.getElementById('fId').value.trim();
  if(!id) return alert('Ingresa un ID');
  const tags = document.getElementById('fTags').value.split(',').map(s=>s.trim()).filter(Boolean);
  await fetch('/api/social/accounts', {
    method:'POST', headers:{'Content-Type':'application/json'},
    body: JSON.stringify({id, label:document.getElementById('fLabel').value.trim(), tags, tiktok_handle:document.getElementById('fTT').value.trim()})
  });
  document.getElementById('fId').value=''; document.getElementById('fLabel').value=''; document.getElementById('fTags').value=''; document.getElementById('fTT').value='';
  closeAddModal();
  loadAccounts();
}
async function loadOAuthCfg(){
  const r = await fetch('/api/social/oauth-config'); const d = await r.json();
  document.getElementById('oMetaId').value = d.meta_app_id || '';
  document.getElementById('oGoogleId').value = d.google_client_id || '';
  document.getElementById('oTTKey').value = d.tiktok_client_key || '';
  document.getElementById('uriMeta').textContent = d.meta_redirect_uri;
  document.getElementById('uriYT').textContent = d.youtube_redirect_uri;
  document.getElementById('uriTT').textContent = d.tiktok_redirect_uri;
}
async function saveOAuthCfg(){
  const payload = {
    meta_app_id: document.getElementById('oMetaId').value.trim(),
    meta_app_secret: document.getElementById('oMetaSecret').value.trim(),
    google_client_id: document.getElementById('oGoogleId').value.trim(),
    google_client_secret: document.getElementById('oGoogleSecret').value.trim(),
    tiktok_client_key: document.getElementById('oTTKey').value.trim(),
    tiktok_client_secret: document.getElementById('oTTSecret').value.trim(),
  };
  await fetch('/api/social/oauth-config', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(payload)});
  document.getElementById('oauthMsg').textContent = 'Credenciales guardadas. Ya puedes hacer clic en Conectar.';
  loadOAuthCfg();
}
async function publishNow(dryRun){
  const accounts = [...document.querySelectorAll('.acc-chk:checked')].map(c=>c.value);
  const platforms = [...document.querySelectorAll('.plat-chk:checked')].map(c=>c.value);
  if(!accounts.length) return alert('Marca al menos 1 cuenta.');
  if(!platforms.length) return alert('Marca al menos 1 plataforma.');
  const st = document.getElementById('pubStatus');
  const pre = document.getElementById('pubResult');
  st.textContent = dryRun ? 'Validando...' : 'Publicando videos...';
  pre.classList.add('hidden');
  const r = await fetch('/api/social/publish', {
    method:'POST', headers:{'Content-Type':'application/json'},
    body: JSON.stringify({
      accounts, platforms,
      video_path: document.getElementById('videoSelect').value,
      caption: document.getElementById('captionInput').value,
      title: document.getElementById('ytTitleInput').value,
      dry_run: dryRun
    })
  });
  const txt = await r.text();
  st.textContent = r.ok ? 'Listo.' : 'Error HTTP ' + r.status;
  pre.textContent = txt;
  pre.classList.remove('hidden');
}
const qs = new URLSearchParams(location.search);
if(qs.get('imported')){
  const b = document.getElementById('importBanner');
  b.textContent = '¡Listo! Se importaron ' + qs.get('imported') + ' cuenta(s) oficiales desde ' + (qs.get('provider')||'OAuth') + ' con tokens automáticos.';
  b.style.display = 'block';
}
loadVideos(); loadAccounts(); loadOAuthCfg();
</script>
</body>
</html>
`
