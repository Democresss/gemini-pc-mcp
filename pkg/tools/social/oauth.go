package social

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/config"
)

// OAuthAppConfig stores official developer app credentials (one-time setup) in %LOCALAPPDATA%\gemini-pc-mcp\social_oauth.json.
type OAuthAppConfig struct {
	MetaAppID          string `json:"meta_app_id,omitempty"`
	MetaAppSecret      string `json:"meta_app_secret,omitempty"`
	GoogleClientID     string `json:"google_client_id,omitempty"`
	GoogleClientSecret string `json:"google_client_secret,omitempty"`
	TikTokClientKey    string `json:"tiktok_client_key,omitempty"`
	TikTokClientSecret string `json:"tiktok_client_secret,omitempty"`
}

func oauthConfigPath() (string, error) {
	dir, err := config.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "social_oauth.json"), nil
}

func loadOAuthConfig() (OAuthAppConfig, error) {
	p, err := oauthConfigPath()
	if err != nil {
		return OAuthAppConfig{}, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return OAuthAppConfig{}, nil
		}
		return OAuthAppConfig{}, err
	}
	var cfg OAuthAppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return OAuthAppConfig{}, err
	}
	return cfg, nil
}

func saveOAuthConfig(cfg OAuthAppConfig) error {
	p, err := oauthConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o600)
}

type oauthStateEntry struct {
	Provider    string
	RedirectURI string
	ExpiresAt   time.Time
}

var (
	oauthStateMu sync.Mutex
	oauthStates  = map[string]oauthStateEntry{}
)

func createOAuthState(provider, redirectURI string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	st := hex.EncodeToString(b[:])
	now := time.Now()
	oauthStateMu.Lock()
	for k, v := range oauthStates {
		if now.After(v.ExpiresAt) {
			delete(oauthStates, k)
		}
	}
	oauthStates[st] = oauthStateEntry{
		Provider:    provider,
		RedirectURI: redirectURI,
		ExpiresAt:   now.Add(15 * time.Minute),
	}
	oauthStateMu.Unlock()
	return st
}

func consumeOAuthState(state, provider string) (oauthStateEntry, bool) {
	oauthStateMu.Lock()
	defer oauthStateMu.Unlock()
	e, ok := oauthStates[state]
	if !ok || e.Provider != provider || time.Now().After(e.ExpiresAt) {
		delete(oauthStates, state)
		return oauthStateEntry{}, false
	}
	delete(oauthStates, state)
	return e, true
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugifyID(name, fallback string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" {
		return fallback
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func oauthBaseURL(publicURLFunc func() string) string {
	if publicURLFunc != nil {
		if u := strings.TrimRight(strings.TrimSpace(publicURLFunc()), "/"); u != "" {
			return u
		}
	}
	return "http://127.0.0.1:8765"
}

func handleMetaOAuthStart(publicURLFunc func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadOAuthConfig()
		if err != nil || cfg.MetaAppID == "" || cfg.MetaAppSecret == "" {
			http.Error(w, "Configura primero Meta App ID y App Secret en /social", http.StatusBadRequest)
			return
		}
		redir := oauthBaseURL(publicURLFunc) + "/social/oauth/meta/callback"
		state := createOAuthState("meta", redir)
		q := url.Values{}
		q.Set("client_id", cfg.MetaAppID)
		q.Set("redirect_uri", redir)
		q.Set("state", state)
		q.Set("response_type", "code")
		q.Set("scope", "pages_show_list,pages_read_engagement,pages_manage_posts,instagram_basic,instagram_content_publish")
		http.Redirect(w, r, "https://www.facebook.com/v21.0/dialog/oauth?"+q.Encode(), http.StatusFound)
	}
}

func handleMetaOAuthCallback() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if errMsg := r.URL.Query().Get("error_description"); errMsg != "" {
			http.Error(w, "Meta OAuth error: "+errMsg, http.StatusBadRequest)
			return
		}
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		stEntry, ok := consumeOAuthState(state, "meta")
		if !ok || code == "" {
			http.Error(w, "Estado OAuth inválido o expirado. Vuelve a intentar desde http://127.0.0.1:8765/social", http.StatusBadRequest)
			return
		}
		cfg, err := loadOAuthConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		client := &http.Client{Timeout: 30 * time.Second}
		// 1. Exchange code -> short-lived user token.
		tokQ := url.Values{}
		tokQ.Set("client_id", cfg.MetaAppID)
		tokQ.Set("client_secret", cfg.MetaAppSecret)
		tokQ.Set("redirect_uri", stEntry.RedirectURI)
		tokQ.Set("code", code)
		resp, err := client.Get("https://graph.facebook.com/v21.0/oauth/access_token?" + tokQ.Encode())
		if err != nil {
			http.Error(w, "Error intercambiando código Meta: "+err.Error(), http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var shortTok struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.Unmarshal(body, &shortTok); err != nil || shortTok.AccessToken == "" {
			http.Error(w, "Respuesta inesperada de Meta token: "+string(body), http.StatusBadGateway)
			return
		}

		// 2. Exchange short-lived -> 60-day long-lived user token (needed so /me/accounts returns NEVER-expiring Page tokens).
		llQ := url.Values{}
		llQ.Set("grant_type", "fb_exchange_token")
		llQ.Set("client_id", cfg.MetaAppID)
		llQ.Set("client_secret", cfg.MetaAppSecret)
		llQ.Set("fb_exchange_token", shortTok.AccessToken)
		llResp, err := client.Get("https://graph.facebook.com/v21.0/oauth/access_token?" + llQ.Encode())
		userToken := shortTok.AccessToken
		if err == nil {
			llBody, _ := io.ReadAll(llResp.Body)
			llResp.Body.Close()
			var llTok struct {
				AccessToken string `json:"access_token"`
			}
			if json.Unmarshal(llBody, &llTok) == nil && llTok.AccessToken != "" {
				userToken = llTok.AccessToken
			}
		}

		// 3. Fetch ALL authorized Facebook Pages + linked Instagram Business accounts (up to 100).
		pagesURL := fmt.Sprintf("https://graph.facebook.com/v21.0/me/accounts?limit=100&fields=id,name,access_token,instagram_business_account{id,username}&access_token=%s",
			url.QueryEscape(userToken))
		pResp, err := client.Get(pagesURL)
		if err != nil {
			http.Error(w, "Error listando páginas de Facebook: "+err.Error(), http.StatusBadGateway)
			return
		}
		pBody, _ := io.ReadAll(pResp.Body)
		pResp.Body.Close()
		var pagesRes struct {
			Data []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				AccessToken string `json:"access_token"`
				IG          *struct {
					ID       string `json:"id"`
					Username string `json:"username"`
				} `json:"instagram_business_account"`
			} `json:"data"`
		}
		if err := json.Unmarshal(pBody, &pagesRes); err != nil {
			http.Error(w, "Error leyendo páginas: "+string(pBody), http.StatusBadGateway)
			return
		}

		af, _, err := loadAccounts()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		imported := 0
		for _, pg := range pagesRes.Data {
			key := slugifyID(pg.Name, "fb_"+pg.ID)
			if pg.IG != nil && pg.IG.Username != "" {
				key = slugifyID(pg.IG.Username, key)
			}
			acc := af.Accounts[key]
			acc.Label = pg.Name
			acc.FacebookPageID = pg.ID
			acc.MetaAccessToken = pg.AccessToken
			if pg.IG != nil && pg.IG.ID != "" {
				acc.InstagramUserID = pg.IG.ID
			}
			af.Accounts[key] = acc
			imported++
		}
		if _, err := saveAccounts(af); err != nil {
			http.Error(w, "Error guardando cuentas: "+err.Error(), http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, fmt.Sprintf("http://127.0.0.1:8765/social?imported=%d&provider=meta", imported), http.StatusFound)
	}
}

func handleYouTubeOAuthStart(publicURLFunc func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadOAuthConfig()
		if err != nil || cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" {
			http.Error(w, "Configura primero Google Client ID y Client Secret en /social", http.StatusBadRequest)
			return
		}
		redir := oauthBaseURL(publicURLFunc) + "/social/oauth/youtube/callback"
		state := createOAuthState("youtube", redir)
		q := url.Values{}
		q.Set("client_id", cfg.GoogleClientID)
		q.Set("redirect_uri", redir)
		q.Set("response_type", "code")
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
		q.Set("state", state)
		q.Set("scope", "https://www.googleapis.com/auth/youtube.upload https://www.googleapis.com/auth/youtube.readonly")
		http.Redirect(w, r, "https://accounts.google.com/o/oauth2/v2/auth?"+q.Encode(), http.StatusFound)
	}
}

func handleYouTubeOAuthCallback() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		stEntry, ok := consumeOAuthState(state, "youtube")
		if !ok || code == "" {
			http.Error(w, "Estado OAuth YouTube inválido o expirado.", http.StatusBadRequest)
			return
		}
		cfg, err := loadOAuthConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		form := url.Values{}
		form.Set("code", code)
		form.Set("client_id", cfg.GoogleClientID)
		form.Set("client_secret", cfg.GoogleClientSecret)
		form.Set("redirect_uri", stEntry.RedirectURI)
		form.Set("grant_type", "authorization_code")

		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.PostForm("https://oauth2.googleapis.com/token", form)
		if err != nil {
			http.Error(w, "Error obteniendo token Google: "+err.Error(), http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var tok struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int    `json:"expires_in"`
		}
		if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
			http.Error(w, "Respuesta inesperada de Google: "+string(body), http.StatusBadGateway)
			return
		}

		// Fetch channel name.
		chTitle := "YouTube Channel"
		chID := "yt_default"
		req, _ := http.NewRequest(http.MethodGet, "https://www.googleapis.com/youtube/v3/channels?part=snippet&mine=true", nil)
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		if cResp, err := client.Do(req); err == nil {
			cBody, _ := io.ReadAll(cResp.Body)
			cResp.Body.Close()
			var cRes struct {
				Items []struct {
					ID      string `json:"id"`
					Snippet struct {
						Title string `json:"title"`
					} `json:"snippet"`
				} `json:"items"`
			}
			if json.Unmarshal(cBody, &cRes) == nil && len(cRes.Items) > 0 {
				chTitle = cRes.Items[0].Snippet.Title
				chID = slugifyID(chTitle, "yt_"+cRes.Items[0].ID)
			}
		}

		af, _, err := loadAccounts()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		acc := af.Accounts[chID]
		if acc.Label == "" {
			acc.Label = chTitle
		}
		acc.YouTubeAccessToken = tok.AccessToken
		if tok.RefreshToken != "" {
			acc.YouTubeRefreshToken = tok.RefreshToken
		}
		af.Accounts[chID] = acc
		if _, err := saveAccounts(af); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "http://127.0.0.1:8765/social?imported=1&provider=youtube", http.StatusFound)
	}
}

func refreshYouTubeAccessToken(ctx context.Context, accID string, acc *AccountConfig) (string, error) {
	if acc.YouTubeRefreshToken == "" {
		if acc.YouTubeAccessToken != "" {
			return acc.YouTubeAccessToken, nil
		}
		return "", errors.New("youtube_access_token or youtube_refresh_token is required")
	}
	cfg, err := loadOAuthConfig()
	if err != nil || cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" {
		if acc.YouTubeAccessToken != "" {
			return acc.YouTubeAccessToken, nil
		}
		return "", errors.New("Google OAuth client credentials missing in social_oauth.json")
	}
	form := url.Values{}
	form.Set("client_id", cfg.GoogleClientID)
	form.Set("client_secret", cfg.GoogleClientSecret)
	form.Set("refresh_token", acc.YouTubeRefreshToken)
	form.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube refresh HTTP %d: %s", resp.StatusCode, string(body))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", fmt.Errorf("youtube refresh parse error: %s", string(body))
	}
	acc.YouTubeAccessToken = tok.AccessToken
	if af, _, err := loadAccounts(); err == nil {
		if cur, ok := af.Accounts[accID]; ok {
			cur.YouTubeAccessToken = tok.AccessToken
			af.Accounts[accID] = cur
			_, _ = saveAccounts(af)
		}
	}
	return tok.AccessToken, nil
}

func handleTikTokOAuthStart(publicURLFunc func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadOAuthConfig()
		if err != nil || cfg.TikTokClientKey == "" || cfg.TikTokClientSecret == "" {
			http.Error(w, "Configura primero TikTok Client Key y Client Secret en /social", http.StatusBadRequest)
			return
		}
		redir := oauthBaseURL(publicURLFunc) + "/social/oauth/tiktok/callback"
		state := createOAuthState("tiktok", redir)
		q := url.Values{}
		q.Set("client_key", cfg.TikTokClientKey)
		q.Set("redirect_uri", redir)
		q.Set("response_type", "code")
		q.Set("scope", "user.info.basic,video.publish,video.upload")
		q.Set("state", state)
		http.Redirect(w, r, "https://www.tiktok.com/v2/auth/authorize/?"+q.Encode(), http.StatusFound)
	}
}

func handleTikTokOAuthCallback() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		stEntry, ok := consumeOAuthState(state, "tiktok")
		if !ok || code == "" {
			http.Error(w, "Estado OAuth TikTok inválido o expirado.", http.StatusBadRequest)
			return
		}
		cfg, err := loadOAuthConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		form := url.Values{}
		form.Set("client_key", cfg.TikTokClientKey)
		form.Set("client_secret", cfg.TikTokClientSecret)
		form.Set("code", code)
		form.Set("grant_type", "authorization_code")
		form.Set("redirect_uri", stEntry.RedirectURI)

		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.PostForm("https://open.tiktokapis.com/v2/oauth/token/", form)
		if err != nil {
			http.Error(w, "Error obteniendo token TikTok: "+err.Error(), http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var tok struct {
			OpenID       string `json:"open_id"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		}
		if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
			http.Error(w, "Respuesta inesperada de TikTok: "+string(body), http.StatusBadGateway)
			return
		}

		key := slugifyID("tiktok_"+tok.OpenID, "tiktok_account")
		af, _, err := loadAccounts()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		acc := af.Accounts[key]
		if acc.Label == "" {
			acc.Label = "TikTok " + key
		}
		acc.TikTokAccessToken = tok.AccessToken
		acc.TikTokRefreshToken = tok.RefreshToken
		af.Accounts[key] = acc
		if _, err := saveAccounts(af); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "http://127.0.0.1:8765/social?imported=1&provider=tiktok", http.StatusFound)
	}
}
