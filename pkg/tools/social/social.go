package social

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/config"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/media"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

// AccountConfig stores API credentials and grouping metadata for one brand/account in local social_accounts.json.
// Supports unlimited accounts (20+ FB pages, 20+ IG accounts, TikTok handles, YouTube channels, etc.).
type AccountConfig struct {
	Label              string   `json:"label,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	InstagramUserID    string   `json:"instagram_user_id,omitempty"`
	FacebookPageID     string   `json:"facebook_page_id,omitempty"`
	MetaAccessToken    string   `json:"meta_access_token,omitempty"`
	YouTubeAccessToken  string   `json:"youtube_access_token,omitempty"`
	YouTubeRefreshToken string   `json:"youtube_refresh_token,omitempty"`
	TikTokAccessToken   string   `json:"tiktok_access_token,omitempty"`
	TikTokRefreshToken  string   `json:"tiktok_refresh_token,omitempty"`
	TikTokHandle        string   `json:"tiktok_handle,omitempty"`
}

// AccountsFile is the JSON schema for %LOCALAPPDATA%\gemini-pc-mcp\social_accounts.json.
type AccountsFile struct {
	Accounts map[string]AccountConfig `json:"accounts"`
}

// AccountsFilePath returns the local path for social_accounts.json.
func AccountsFilePath() (string, error) {
	dir, err := config.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "social_accounts.json"), nil
}

func loadAccounts() (AccountsFile, string, error) {
	p, err := AccountsFilePath()
	if err != nil {
		return AccountsFile{}, "", err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return AccountsFile{Accounts: map[string]AccountConfig{}}, p, nil
		}
		return AccountsFile{}, p, err
	}
	var af AccountsFile
	if err := json.Unmarshal(raw, &af); err != nil {
		return AccountsFile{}, p, fmt.Errorf("parsing %s: %w", p, err)
	}
	if af.Accounts == nil {
		af.Accounts = map[string]AccountConfig{}
	}
	return af, p, nil
}

func saveAccounts(af AccountsFile) (string, error) {
	p, err := AccountsFilePath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(af, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

func resolvePublicURL(deps tools.Dependencies) string {
	if deps.PublicURLFunc != nil {
		if u := strings.TrimRight(strings.TrimSpace(deps.PublicURLFunc()), "/"); u != "" {
			return u
		}
	}
	return strings.TrimRight(strings.TrimSpace(deps.PublicURL), "/")
}

func defaultDownloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, "Downloads")
}

// Register adds social media publishing and multi-account management tools to the MCP server.
func Register(srv *mcp.Server, deps tools.Dependencies) {
	registerLatestVideos(srv, deps)
	registerListAccounts(srv, deps)
	registerUpsertAccount(srv, deps)
	registerStageMedia(srv, deps)
	registerPublish(srv, deps)
}

type latestVideosInput struct {
	Dir   string `json:"dir,omitempty" jsonschema:"Folder to scan for videos (defaults to the user's Downloads folder)"`
	Count int    `json:"count,omitempty" jsonschema:"Maximum number of most-recent videos to return (default 5, max 25)"`
}

type videoFileInfo struct {
	Path     string  `json:"path"`
	Name     string  `json:"name"`
	SizeMB   float64 `json:"size_mb"`
	Modified string  `json:"modified"`
}

type latestVideosOutput struct {
	Dir    string          `json:"dir"`
	Count  int             `json:"count"`
	Videos []videoFileInfo `json:"videos"`
}

func findLatestVideos(dir string, count int) ([]videoFileInfo, string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = defaultDownloadsDir()
	}
	if count <= 0 {
		count = 5
	}
	if count > 25 {
		count = 25
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, dir, err
	}
	type item struct {
		info videoFileInfo
		mod  time.Time
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".mp4" && ext != ".mov" && ext != ".webm" && ext != ".mkv" {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		abs := filepath.Join(dir, e.Name())
		items = append(items, item{
			info: videoFileInfo{
				Path:     abs,
				Name:     e.Name(),
				SizeMB:   float64(fi.Size()) / (1024 * 1024),
				Modified: fi.ModTime().Format(time.RFC3339),
			},
			mod: fi.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].mod.After(items[j].mod)
	})
	if len(items) > count {
		items = items[:count]
	}
	out := make([]videoFileInfo, len(items))
	for i, it := range items {
		out[i] = it.info
	}
	return out, dir, nil
}

func registerLatestVideos(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_latest_videos",
		Title:       "List Latest Downloaded Videos",
		Description: "Scan Downloads (or a custom folder) for the most recently modified video files (.mp4/.mov/.webm/.mkv) ready for social media publishing.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Latest Downloaded Videos",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(_ context.Context, in latestVideosInput) (latestVideosOutput, error) {
		vids, dir, err := findLatestVideos(in.Dir, in.Count)
		if err != nil {
			return latestVideosOutput{}, err
		}
		return latestVideosOutput{Dir: dir, Count: len(vids), Videos: vids}, nil
	})
}

type listAccountsInput struct {
	Tag string `json:"tag,omitempty" jsonschema:"Optional tag filter to list only accounts in a specific group"`
}

type accountSummary struct {
	ID           string   `json:"id"`
	Label        string   `json:"label,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	TikTokHandle string   `json:"tiktok_handle,omitempty"`
	Platforms    []string `json:"platforms"`
}

type listAccountsOutput struct {
	ConfigPath string           `json:"config_path"`
	Count      int              `json:"count"`
	Accounts   []accountSummary `json:"accounts"`
}

func hasTag(tags []string, wanted string) bool {
	w := strings.ToLower(strings.TrimSpace(wanted))
	for _, t := range tags {
		if strings.ToLower(strings.TrimSpace(t)) == w {
			return true
		}
	}
	return false
}

func registerListAccounts(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_accounts",
		Title:       "List Configured Social Accounts",
		Description: "List configured brand/social media accounts (unlimited: 20+ FB/IG/TikTok/YouTube accounts) from local social_accounts.json with optional tag filter. Tokens are masked and never returned.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Configured Social Accounts",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(_ context.Context, in listAccountsInput) (listAccountsOutput, error) {
		af, cfgPath, err := loadAccounts()
		if err != nil {
			return listAccountsOutput{}, err
		}
		filterTag := strings.TrimSpace(in.Tag)
		var list []accountSummary
		for id, acc := range af.Accounts {
			if filterTag != "" && !hasTag(acc.Tags, filterTag) {
				continue
			}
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
			if acc.TikTokAccessToken != "" || acc.TikTokRefreshToken != "" || acc.TikTokHandle != "" {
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
		return listAccountsOutput{ConfigPath: cfgPath, Count: len(list), Accounts: list}, nil
	})
}

type upsertAccountInput struct {
	ID                 string   `json:"id" jsonschema:"Short unique account key (e.g. 'el_remate_ec', 'tienda_norte')"`
	Label              string   `json:"label,omitempty" jsonschema:"Human-readable brand/page name"`
	Tags               []string `json:"tags,omitempty" jsonschema:"Optional group tags (e.g. ['limpieza', 'quito']) for multi-account batch publishing via 'tag:limpieza'"`
	InstagramUserID    string   `json:"instagram_user_id,omitempty" jsonschema:"Instagram Business/Creator account ID"`
	FacebookPageID     string   `json:"facebook_page_id,omitempty" jsonschema:"Facebook Page ID"`
	MetaAccessToken    string   `json:"meta_access_token,omitempty" jsonschema:"Long-lived Meta Graph API Page/User access token"`
	YouTubeAccessToken string   `json:"youtube_access_token,omitempty" jsonschema:"YouTube Data API OAuth access token"`
	TikTokAccessToken  string   `json:"tiktok_access_token,omitempty" jsonschema:"Optional TikTok Content Posting API access token"`
	TikTokHandle       string   `json:"tiktok_handle,omitempty" jsonschema:"TikTok handle (e.g. '@el_remate_ec') for TikTok Studio CDP automation"`
}

type upsertAccountOutput struct {
	Status     string `json:"status"`
	ID         string `json:"id"`
	ConfigPath string `json:"config_path"`
	TotalCount int    `json:"total_accounts"`
}

func registerUpsertAccount(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_upsert_account",
		Title:       "Add or Update Social Account",
		Description: "Add or update a brand/page account in local social_accounts.json (supports unlimited FB/IG/TikTok/YouTube accounts and group tags). Non-empty fields overwrite existing values; omitted fields are preserved.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Add or Update Social Account",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(_ context.Context, in upsertAccountInput) (upsertAccountOutput, error) {
		id := strings.TrimSpace(in.ID)
		if id == "" {
			return upsertAccountOutput{}, errors.New("id is required")
		}
		af, _, err := loadAccounts()
		if err != nil {
			return upsertAccountOutput{}, err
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
			return upsertAccountOutput{}, err
		}
		return upsertAccountOutput{
			Status:     "saved",
			ID:         id,
			ConfigPath: cfgPath,
			TotalCount: len(af.Accounts),
		}, nil
	})
}

type stageMediaInput struct {
	FilePath   string `json:"file_path" jsonschema:"Absolute path to local video/image file, or 'latest' for newest video in Downloads"`
	TTLMinutes int    `json:"ttl_minutes,omitempty" jsonschema:"Minutes before the temporary public URL expires (default 15, max 60)"`
	MaxFetches int    `json:"max_fetches,omitempty" jsonschema:"Maximum GET fetches before auto-revocation (default 10, 0 = unlimited until TTL)"`
}

type stageMediaOutput struct {
	FilePath  string `json:"file_path"`
	PublicURL string `json:"public_url"`
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

func resolveVideoPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "latest") || strings.EqualFold(trimmed, "ultimo") {
		vids, dir, err := findLatestVideos("", 1)
		if err != nil {
			return "", err
		}
		if len(vids) == 0 {
			return "", fmt.Errorf("no video files found in %s", dir)
		}
		return vids[0].Path, nil
	}
	if _, err := os.Stat(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func registerStageMedia(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_stage_media",
		Title:       "Stage Local Media on Temporary HTTPS URL",
		Description: "Temporarily serve a local video/image file over the active Tailscale Funnel HTTPS URL (/media/<random-token>.mp4) with automatic expiration so Meta/Instagram Graph API or external tools can fetch it.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Stage Local Media on Temporary HTTPS URL",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(true),
		},
	}, func(_ context.Context, in stageMediaInput) (stageMediaOutput, error) {
		pub := resolvePublicURL(deps)
		if pub == "" {
			return stageMediaOutput{}, errors.New("public HTTPS tunnel URL is not active; start gemini-pc-mcp with --tunnel tailscale")
		}
		vidPath, err := resolveVideoPath(in.FilePath)
		if err != nil {
			return stageMediaOutput{}, err
		}
		ttlMin := in.TTLMinutes
		if ttlMin <= 0 {
			ttlMin = 15
		}
		maxFetches := in.MaxFetches
		if maxFetches == 0 {
			maxFetches = 10
		}
		rel, tok, exp, err := media.Default().Stage(vidPath, time.Duration(ttlMin)*time.Minute, maxFetches)
		if err != nil {
			return stageMediaOutput{}, err
		}
		return stageMediaOutput{
			FilePath:  vidPath,
			PublicURL: pub + rel,
			Token:     tok,
			ExpiresAt: exp.Format(time.RFC3339),
		}, nil
	})
}

type publishInput struct {
	Account   string   `json:"account,omitempty" jsonschema:"Single account ID from social_accounts.json (or use 'accounts' for multiple accounts / 'tag:<group>')"`
	Accounts  []string `json:"accounts,omitempty" jsonschema:"List of account IDs or 'tag:<group>' selectors to publish to in one call (e.g. ['el_remate_ec', 'tag:limpieza'])"`
	VideoPath string   `json:"video_path,omitempty" jsonschema:"Absolute path to local .mp4 file, or 'latest' (default) to pick the newest video in Downloads"`
	Platforms []string `json:"platforms" jsonschema:"Target platforms: 'instagram', 'facebook', 'youtube'"`
	Caption   string   `json:"caption" jsonschema:"Post/Reel caption or description (including hashtags)"`
	Title     string   `json:"title,omitempty" jsonschema:"Video title (used for YouTube Shorts; defaults to first 90 chars of caption)"`
	DryRun    bool     `json:"dry_run,omitempty" jsonschema:"If true, validate accounts/file/URL without calling external social APIs"`
}

type platformPublishResult struct {
	Account  string `json:"account"`
	Platform string `json:"platform"`
	Status   string `json:"status"`
	PostID   string `json:"post_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

type publishOutput struct {
	Accounts  []string                `json:"accounts"`
	VideoPath string                  `json:"video_path"`
	StagedURL string                  `json:"staged_url,omitempty"`
	DryRun    bool                    `json:"dry_run,omitempty"`
	Results   []platformPublishResult `json:"results"`
}

func expandTargetAccounts(af AccountsFile, single string, list []string) ([]string, error) {
	var selectors []string
	if s := strings.TrimSpace(single); s != "" {
		selectors = append(selectors, s)
	}
	for _, s := range list {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			selectors = append(selectors, trimmed)
		}
	}
	if len(selectors) == 0 {
		return nil, errors.New("account or accounts is required")
	}

	seen := map[string]bool{}
	var resolved []string
	for _, sel := range selectors {
		if strings.HasPrefix(strings.ToLower(sel), "tag:") {
			tag := strings.TrimSpace(sel[4:])
			matched := 0
			for id, acc := range af.Accounts {
				if hasTag(acc.Tags, tag) && !seen[id] {
					seen[id] = true
					resolved = append(resolved, id)
					matched++
				}
			}
			if matched == 0 {
				return nil, fmt.Errorf("no accounts matched %q", sel)
			}
			continue
		}
		if _, ok := af.Accounts[sel]; !ok {
			return nil, fmt.Errorf("account %q not found in social_accounts.json", sel)
		}
		if !seen[sel] {
			seen[sel] = true
			resolved = append(resolved, sel)
		}
	}
	sort.Strings(resolved)
	return resolved, nil
}

func registerPublish(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_publish",
		Title:       "Publish Video to One or Many Social Accounts",
		Description: "Publish a local video (or the latest video in Downloads) to one or multiple Instagram Reels, Facebook Pages, and/or YouTube Shorts accounts (supports 'accounts: [id1, id2, \"tag:group\"]'). Automatically stages videos over Tailscale Funnel HTTPS for Instagram Graph API and revokes the temporary link after publishing.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Publish Video to One or Many Social Accounts",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(true),
		},
	}, func(ctx context.Context, in publishInput) (publishOutput, error) {
		return PublishBatch(ctx, resolvePublicURL(deps), in)
	})
}

// PublishBatch executes a multi-account, multi-platform video publish batch.
// Used by both the social_publish MCP tool and the local /social web dashboard.
func PublishBatch(ctx context.Context, publicURL string, in publishInput) (publishOutput, error) {
	if len(in.Platforms) == 0 {
		return publishOutput{}, errors.New("at least one platform is required")
	}
	af, _, err := loadAccounts()
	if err != nil {
		return publishOutput{}, err
	}
	targetIDs, err := expandTargetAccounts(af, in.Account, in.Accounts)
	if err != nil {
		return publishOutput{}, err
	}
	vidPath, err := resolveVideoPath(in.VideoPath)
	if err != nil {
		return publishOutput{}, err
	}

	out := publishOutput{
		Accounts:  targetIDs,
		VideoPath: vidPath,
		DryRun:    in.DryRun,
	}

	needPublicURL := false
	for _, p := range in.Platforms {
		pl := strings.ToLower(strings.TrimSpace(p))
		if pl == "instagram" || pl == "ig" {
			needPublicURL = true
		}
	}

	if needPublicURL {
		pub := strings.TrimRight(strings.TrimSpace(publicURL), "/")
		if pub == "" {
			return publishOutput{}, errors.New("Instagram publishing requires an active public HTTPS tunnel (--tunnel tailscale or --public-url)")
		}
		// Allow enough fetches for all target accounts + Meta range probes.
		maxFetches := len(targetIDs)*15 + 10
		rel, tok, _, err := media.Default().Stage(vidPath, 30*time.Minute, maxFetches)
		if err != nil {
			return publishOutput{}, fmt.Errorf("staging media: %w", err)
		}
		out.StagedURL = pub + rel
		defer media.Default().Revoke(tok)
	}

	for _, accID := range targetIDs {
		acc := af.Accounts[accID]
		if in.DryRun {
			for _, p := range in.Platforms {
				out.Results = append(out.Results, platformPublishResult{
					Account:  accID,
					Platform: strings.ToLower(strings.TrimSpace(p)),
					Status:   "dry_run_ok",
				})
			}
			continue
		}

		for _, rawP := range in.Platforms {
			p := strings.ToLower(strings.TrimSpace(rawP))
			switch p {
			case "instagram", "ig":
				id, err := publishInstagramReel(ctx, acc, out.StagedURL, in.Caption)
				res := platformPublishResult{Account: accID, Platform: "instagram", PostID: id}
				if err != nil {
					res.Status = "error"
					res.Error = err.Error()
				} else {
					res.Status = "published"
				}
				out.Results = append(out.Results, res)
			case "facebook", "fb":
				id, err := publishFacebookVideo(ctx, acc, vidPath, in.Caption)
				res := platformPublishResult{Account: accID, Platform: "facebook", PostID: id}
				if err != nil {
					res.Status = "error"
					res.Error = err.Error()
				} else {
					res.Status = "published"
				}
				out.Results = append(out.Results, res)
			case "youtube", "yt":
				title := strings.TrimSpace(in.Title)
				if title == "" {
					r := []rune(strings.TrimSpace(in.Caption))
					if len(r) > 90 {
						title = string(r[:90])
					} else {
						title = string(r)
					}
					if title == "" {
						title = filepath.Base(vidPath)
					}
				}
				id, err := publishYouTubeShort(ctx, accID, acc, vidPath, title, in.Caption)
				res := platformPublishResult{Account: accID, Platform: "youtube", PostID: id}
				if err != nil {
					res.Status = "error"
					res.Error = err.Error()
				} else {
					res.Status = "published"
				}
				out.Results = append(out.Results, res)
			default:
				out.Results = append(out.Results, platformPublishResult{
					Account:  accID,
					Platform: p,
					Status:   "error",
					Error:    "unsupported platform (use instagram, facebook, or youtube; for TikTok use browser_cdp_eval on TikTok Studio)",
				})
			}
		}
	}

	return out, nil
}

func publishInstagramReel(ctx context.Context, acc AccountConfig, videoURL, caption string) (string, error) {
	if acc.InstagramUserID == "" || acc.MetaAccessToken == "" {
		return "", errors.New("instagram_user_id and meta_access_token are required in social_accounts.json")
	}
	client := &http.Client{Timeout: 45 * time.Second}

	form := url.Values{}
	form.Set("media_type", "REELS")
	form.Set("video_url", videoURL)
	form.Set("caption", caption)
	form.Set("access_token", acc.MetaAccessToken)

	createURL := fmt.Sprintf("https://graph.facebook.com/v21.0/%s/media", url.PathEscape(acc.InstagramUserID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, createURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("create container HTTP %d: %s", resp.StatusCode, string(body))
	}
	var createRes struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &createRes); err != nil || createRes.ID == "" {
		return "", fmt.Errorf("unexpected create response: %s", string(body))
	}

	statusURL := fmt.Sprintf("https://graph.facebook.com/v21.0/%s?fields=status_code,status&access_token=%s",
		url.PathEscape(createRes.ID), url.QueryEscape(acc.MetaAccessToken))
	deadline := time.Now().Add(180 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(4 * time.Second):
		}
		sReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
		sResp, err := client.Do(sReq)
		if err != nil {
			continue
		}
		sBody, _ := io.ReadAll(sResp.Body)
		sResp.Body.Close()
		var st struct {
			StatusCode string `json:"status_code"`
			Status     string `json:"status"`
		}
		_ = json.Unmarshal(sBody, &st)
		if st.StatusCode == "FINISHED" {
			break
		}
		if st.StatusCode == "ERROR" || st.StatusCode == "EXPIRED" {
			return "", fmt.Errorf("instagram container failed (%s): %s", st.StatusCode, string(sBody))
		}
	}

	pubForm := url.Values{}
	pubForm.Set("creation_id", createRes.ID)
	pubForm.Set("access_token", acc.MetaAccessToken)
	pubURL := fmt.Sprintf("https://graph.facebook.com/v21.0/%s/media_publish", url.PathEscape(acc.InstagramUserID))
	pReq, err := http.NewRequestWithContext(ctx, http.MethodPost, pubURL, strings.NewReader(pubForm.Encode()))
	if err != nil {
		return "", err
	}
	pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pResp, err := client.Do(pReq)
	if err != nil {
		return "", fmt.Errorf("media_publish: %w", err)
	}
	pBody, _ := io.ReadAll(pResp.Body)
	pResp.Body.Close()
	if pResp.StatusCode >= 300 {
		return "", fmt.Errorf("media_publish HTTP %d: %s", pResp.StatusCode, string(pBody))
	}
	var pubRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(pBody, &pubRes)
	return pubRes.ID, nil
}

func publishFacebookVideo(ctx context.Context, acc AccountConfig, filePath, caption string) (string, error) {
	if acc.FacebookPageID == "" || acc.MetaAccessToken == "" {
		return "", errors.New("facebook_page_id and meta_access_token are required in social_accounts.json")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("access_token", acc.MetaAccessToken)
	_ = mw.WriteField("description", caption)
	part, err := mw.CreateFormFile("source", filepath.Base(filePath))
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("https://graph-video.facebook.com/v21.0/%s/videos", url.PathEscape(acc.FacebookPageID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("facebook upload HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	var res struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBody, &res)
	return res.ID, nil
}

func publishYouTubeShort(ctx context.Context, accID string, acc AccountConfig, filePath, title, description string) (string, error) {
	accessToken := acc.YouTubeAccessToken
	if acc.YouTubeRefreshToken != "" {
		if refreshed, err := refreshYouTubeAccessToken(ctx, accID, &acc); err == nil && refreshed != "" {
			accessToken = refreshed
		} else if accessToken == "" {
			return "", err
		}
	}
	if accessToken == "" {
		return "", errors.New("youtube_access_token or youtube_refresh_token is required in social_accounts.json")
	}
	acc.YouTubeAccessToken = accessToken
	vidBytes, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"snippet": map[string]any{
			"title":       title,
			"description": description,
			"categoryId":  "22",
		},
		"status": map[string]any{
			"privacyStatus": "public",
		},
	})

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	metaPart, err := mw.CreatePart(map[string][]string{
		"Content-Type": {"application/json; charset=UTF-8"},
	})
	if err != nil {
		return "", err
	}
	_, _ = metaPart.Write(metaJSON)

	mediaPart, err := mw.CreatePart(map[string][]string{
		"Content-Type": {"video/mp4"},
	})
	if err != nil {
		return "", err
	}
	_, _ = mediaPart.Write(vidBytes)
	if err := mw.Close(); err != nil {
		return "", err
	}

	endpoint := "https://www.googleapis.com/upload/youtube/v3/videos?uploadType=multipart&part=snippet,status"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+acc.YouTubeAccessToken)
	req.Header.Set("Content-Type", "multipart/related; boundary="+mw.Boundary())
	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube upload HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	var res struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBody, &res)
	return res.ID, nil
}
