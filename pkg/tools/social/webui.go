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
		vids, dir, err := findLatestVideos("", 20)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(latestVideosOutput{Dir: dir, Count: len(vids), Videos: vids})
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
    --bg:#0f1115; --card:#171a21; --fg:#f1f5f9; --muted:#94a3b8; --line:#262b36;
    --accent:#3b82f6; --ok:#22c55e; --err:#ef4444; --warn:#f59e0b;
    --sans:"Segoe UI",-apple-system,BlinkMacSystemFont,Arial,sans-serif;
    --mono:"Cascadia Mono",Consolas,ui-monospace,monospace;
  }
  * { box-sizing:border-box; }
  body { margin:0; background:var(--bg); color:var(--fg); font-family:var(--sans); font-size:14px; line-height:1.5; }
  main { max-width:980px; margin:28px auto; padding:0 20px 60px; }
  header { display:flex; justify-content:space-between; align-items:center; padding-bottom:14px; border-bottom:1px solid var(--line); gap:12px; flex-wrap:wrap; }
  h1 { margin:0; font-size:18px; font-weight:600; }
  a { color:var(--accent); text-decoration:none; }
  a:hover { text-decoration:underline; }
  .tabs { display:flex; gap:8px; margin:18px 0; border-bottom:1px solid var(--line); padding-bottom:10px; }
  .tab { background:transparent; border:1px solid var(--line); color:var(--muted); padding:8px 14px; border-radius:8px; cursor:pointer; font-weight:500; }
  .tab.active { background:var(--accent); color:#fff; border-color:var(--accent); }
  .card { background:var(--card); border:1px solid var(--line); border-radius:12px; padding:18px; margin-bottom:16px; }
  label { display:block; font-size:12.5px; color:var(--muted); margin:10px 0 4px; }
  input[type=text], input[type=password], select, textarea {
    width:100%; background:#0b0d11; color:var(--fg); border:1px solid var(--line); border-radius:8px; padding:9px 11px; font-family:inherit; font-size:13.5px;
  }
  textarea { min-height:105px; resize:vertical; }
  .row { display:grid; grid-template-columns:1fr 1fr; gap:12px; }
  @media (max-width:720px){ .row{ grid-template-columns:1fr; } }
  .btn { background:var(--accent); color:#fff; border:none; padding:9px 16px; border-radius:8px; cursor:pointer; font-weight:600; font-size:13.5px; }
  .btn:hover { opacity:0.9; }
  .btn.sec { background:#232834; color:var(--fg); border:1px solid var(--line); }
  .btn.ok { background:#16a34a; }
  .btn.danger { background:#dc2626; padding:5px 10px; font-size:12px; }
  .badge { display:inline-block; padding:2px 8px; border-radius:999px; font-size:11.5px; font-weight:600; margin-right:4px; background:#232834; color:var(--fg); }
  .badge.ig { background:#831843; color:#fbcfe8; }
  .badge.fb { background:#1e3a8a; color:#bfdbfe; }
  .badge.yt { background:#7f1d1d; color:#fecaca; }
  .badge.tt { background:#134e4a; color:#99f6e4; }
  .badge.ok { background:#14532d; color:#bbf7d0; }
  .badge.err { background:#7f1d1d; color:#fecaca; }
  .checks { display:flex; flex-wrap:wrap; gap:10px; margin-top:6px; }
  .check { display:flex; align-items:center; gap:6px; background:#0b0d11; border:1px solid var(--line); padding:6px 10px; border-radius:8px; cursor:pointer; }
  .banner { padding:10px 14px; border-radius:8px; background:#14532d; color:#bbf7d0; margin-bottom:14px; display:none; }
  table { width:100%; border-collapse:collapse; font-size:13px; }
  th, td { text-align:left; padding:9px 8px; border-bottom:1px solid var(--line); }
  th { color:var(--muted); font-weight:600; }
  code { font-family:var(--mono); font-size:12px; background:#0b0d11; padding:2px 6px; border-radius:5px; }
  .hidden { display:none; }
  pre { background:#0b0d11; padding:12px; border-radius:8px; overflow:auto; font-size:12px; font-family:var(--mono); }
</style>
</head>
<body>
<main>
  <header>
    <div>
      <h1>Social Studio · Publicación Multicuenta</h1>
      <div style="color:var(--muted);font-size:12.5px;">Panel local seguro (solo 127.0.0.1) · OAuth oficial + Tailscale Funnel</div>
    </div>
    <div><a href="/ui">← Volver al Dashboard MCP</a></div>
  </header>

  <div id="importBanner" class="banner"></div>

  <div class="tabs">
    <button class="tab active" onclick="showTab('pub', this)">Publicar Video</button>
    <button class="tab" onclick="showTab('accs', this)">Cuentas (<span id="accCount">0</span>)</button>
    <button class="tab" onclick="showTab('oauth', this)">Conectar 1-Clic (OAuth Oficial)</button>
  </div>

  <!-- TAB 1: PUBLISH -->
  <section id="tab-pub">
    <div class="card">
      <div style="display:flex;justify-content:space-between;align-items:center;">
        <h3 style="margin:0;">1. Video de Downloads y Copy</h3>
        <button class="btn sec" onclick="loadVideos()">Actualizar Downloads</button>
      </div>
      <label>Video (.mp4 / .mov más recientes en tu PC)</label>
      <select id="videoSelect"></select>

      <label>Descripción + #Hashtags</label>
      <textarea id="captionInput" placeholder="Escribe o pega aquí la descripción y tus #hashtags..."></textarea>

      <label>Título para YouTube Shorts (opcional, toma los primeros 90 caracteres si se deja vacío)</label>
      <input type="text" id="ytTitleInput" placeholder="Ej: Ahorra con combos de 40L #shorts">

      <label>Plataformas destino</label>
      <div class="checks">
        <label class="check"><input type="checkbox" class="plat-chk" value="instagram" checked> Instagram Reels</label>
        <label class="check"><input type="checkbox" class="plat-chk" value="facebook" checked> Facebook Pages</label>
        <label class="check"><input type="checkbox" class="plat-chk" value="youtube"> YouTube Shorts</label>
      </div>

      <label>Cuentas destino (marca 1, 20 o usa un grupo)</label>
      <div style="display:flex;gap:8px;margin-bottom:8px;">
        <button class="btn sec" onclick="toggleAllAccs(true)">Marcar todas</button>
        <button class="btn sec" onclick="toggleAllAccs(false)">Desmarcar todas</button>
      </div>
      <div id="accCheckboxes" class="checks"></div>

      <div style="margin-top:16px;display:flex;gap:12px;align-items:center;flex-wrap:wrap;">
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
      <h3 style="margin-top:0;">Cuentas conectadas (ilimitadas)</h3>
      <table>
        <thead><tr><th>ID</th><th>Nombre</th><th>Plataformas</th><th>Tags</th><th></th></tr></thead>
        <tbody id="accTableBody"></tbody>
      </table>
    </div>
    <div class="card">
      <h3 style="margin-top:0;">Agregar / Editar cuenta o tags manualmente</h3>
      <div class="row">
        <div><label>ID único (ej. el_remate_ec)</label><input type="text" id="fId"></div>
        <div><label>Nombre visible</label><input type="text" id="fLabel"></div>
      </div>
      <div class="row">
        <div><label>Tags separados por coma (ej. limpieza, quito)</label><input type="text" id="fTags"></div>
        <div><label>Handle TikTok (para CDP, ej. @el_remate_ec)</label><input type="text" id="fTT"></div>
      </div>
      <div style="margin-top:12px;"><button class="btn" onclick="saveManualAccount()">Guardar cuenta</button></div>
    </div>
  </section>

  <!-- TAB 3: OAUTH 1-CLICK -->
  <section id="tab-oauth" class="hidden">
    <div class="card">
      <h3 style="margin-top:0;">Conectar con OAuth Oficial (sin generar tokens a mano)</h3>
      <p style="color:var(--muted);margin-top:0;">Guarda tus credenciales de App una sola vez y haz clic en Conectar. Meta importa automáticamente todas tus páginas de Facebook e Instagram Business con tokens que no caducan; YouTube guarda refresh_token automático.</p>

      <div class="row">
        <div>
          <label>Meta App ID (developers.facebook.com)</label>
          <input type="text" id="oMetaId" placeholder="App ID">
        </div>
        <div>
          <label>Meta App Secret</label>
          <input type="password" id="oMetaSecret" placeholder="Dejar vacío para mantener el actual">
        </div>
      </div>
      <div style="margin:6px 0 14px;font-size:12px;color:var(--muted);">Redirect URI Meta: <code id="uriMeta"></code></div>

      <div class="row">
        <div>
          <label>Google Cloud Client ID (YouTube)</label>
          <input type="text" id="oGoogleId" placeholder="xxx.apps.googleusercontent.com">
        </div>
        <div>
          <label>Google Client Secret</label>
          <input type="password" id="oGoogleSecret" placeholder="Dejar vacío para mantener el actual">
        </div>
      </div>
      <div style="margin:6px 0 14px;font-size:12px;color:var(--muted);">Redirect URI YouTube: <code id="uriYT"></code></div>

      <div class="row">
        <div>
          <label>TikTok Client Key (opcional)</label>
          <input type="text" id="oTTKey" placeholder="Client Key">
        </div>
        <div>
          <label>TikTok Client Secret</label>
          <input type="password" id="oTTSecret" placeholder="Dejar vacío para mantener el actual">
        </div>
      </div>
      <div style="margin:6px 0 16px;font-size:12px;color:var(--muted);">Redirect URI TikTok: <code id="uriTT"></code></div>

      <div style="display:flex;gap:10px;flex-wrap:wrap;align-items:center;">
        <button class="btn" onclick="saveOAuthCfg()">Guardar credenciales</button>
        <a class="btn ok" href="/social/oauth/meta/start">Conectar Facebook &amp; Instagram (1 clic)</a>
        <a class="btn sec" href="/social/oauth/youtube/start">Conectar YouTube (1 clic)</a>
        <a class="btn sec" href="/social/oauth/tiktok/start">Conectar TikTok (1 clic)</a>
      </div>
      <div id="oauthMsg" style="margin-top:10px;color:var(--ok);font-size:13px;"></div>
    </div>
  </section>
</main>
<script>
function showTab(name, btn){
  ['pub','accs','oauth'].forEach(t => document.getElementById('tab-'+t).classList.toggle('hidden', t!==name));
  document.querySelectorAll('.tab').forEach(b => b.classList.remove('active'));
  if(btn) btn.classList.add('active');
}
async function loadVideos(){
  const r = await fetch('/api/social/videos'); const d = await r.json();
  const sel = document.getElementById('videoSelect');
  sel.innerHTML = '<option value="latest">⚡ Último video en Downloads (automático)</option>';
  (d.videos||[]).forEach(v => {
    const o = document.createElement('option');
    o.value = v.path;
    o.textContent = v.name + ' (' + v.size_mb.toFixed(1) + ' MB · ' + v.modified.slice(0,16).replace('T',' ') + ')';
    sel.appendChild(o);
  });
}
async function loadAccounts(){
  const r = await fetch('/api/social/accounts'); const d = await r.json();
  const list = d.accounts || [];
  document.getElementById('accCount').textContent = list.length;
  const chks = document.getElementById('accCheckboxes');
  const tbody = document.getElementById('accTableBody');
  chks.innerHTML = ''; tbody.innerHTML = '';
  list.forEach(a => {
    const lbl = document.createElement('label');
    lbl.className = 'check';
    lbl.innerHTML = '<input type="checkbox" class="acc-chk" value="'+a.id+'"> <span>'+(a.label||a.id)+'</span>';
    chks.appendChild(lbl);

    const plats = (a.platforms||[]).map(p => '<span class="badge '+p.slice(0,2)+'">'+p+'</span>').join('');
    const tags = (a.tags||[]).map(t => '<span class="badge">#'+t+'</span>').join('');
    const tr = document.createElement('tr');
    tr.innerHTML = '<td><code>'+a.id+'</code></td><td>'+(a.label||'')+'</td><td>'+(plats||'<span style="color:var(--muted)">Sin conectar</span>')+'</td><td>'+tags+'</td><td><button class="btn danger" onclick="delAcc(\''+a.id+'\')">Borrar</button></td>';
    tbody.appendChild(tr);
  });
}
function toggleAllAccs(val){ document.querySelectorAll('.acc-chk').forEach(c => c.checked = val); }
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
