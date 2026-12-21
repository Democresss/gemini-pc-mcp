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

// AccountConfig stores API credentials for one brand/account in local social_accounts.json.
type AccountConfig struct {
	Label              string `json:"label,omitempty"`
	InstagramUserID    string `json:"instagram_user_id,omitempty"`
	FacebookPageID     string `json:"facebook_page_id,omitempty"`
	MetaAccessToken    string `json:"meta_access_token,omitempty"`
	YouTubeAccessToken string `json:"youtube_access_token,omitempty"`
	TikTokAccessToken  string `json:"tiktok_access_token,omitempty"`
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

// Register adds social media publishing and media staging tools to the MCP server.
func Register(srv *mcp.Server, deps tools.Dependencies) {
	registerLatestVideos(srv, deps)
	registerListAccounts(srv, deps)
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

type listAccountsInput struct{}

type accountSummary struct {
	ID        string   `json:"id"`
	Label     string   `json:"label,omitempty"`
	Platforms []string `json:"platforms"`
}

type listAccountsOutput struct {
	ConfigPath string           `json:"config_path"`
	Count      int              `json:"count"`
	Accounts   []accountSummary `json:"accounts"`
}

func registerListAccounts(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_accounts",
		Title:       "List Configured Social Accounts",
		Description: "List configured brand/social media accounts from local social_accounts.json (tokens are masked and never returned).",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Configured Social Accounts",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(_ context.Context, _ listAccountsInput) (listAccountsOutput, error) {
		af, cfgPath, err := loadAccounts()
		if err != nil {
			return listAccountsOutput{}, err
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
			if acc.YouTubeAccessToken != "" {
				plats = append(plats, "youtube")
			}
			if acc.TikTokAccessToken != "" {
				plats = append(plats, "tiktok")
			}
			list = append(list, accountSummary{ID: id, Label: acc.Label, Platforms: plats})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		return listAccountsOutput{ConfigPath: cfgPath, Count: len(list), Accounts: list}, nil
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
	Account   string   `json:"account" jsonschema:"Account ID from social_accounts.json (e.g. 'el_remate_ec')"`
	VideoPath string   `json:"video_path,omitempty" jsonschema:"Absolute path to local .mp4 file, or 'latest' (default) to pick the newest video in Downloads"`
	Platforms []string `json:"platforms" jsonschema:"Target platforms: 'instagram', 'facebook', 'youtube'"`
	Caption   string   `json:"caption" jsonschema:"Post/Reel caption or description (including hashtags)"`
	Title     string   `json:"title,omitempty" jsonschema:"Video title (used for YouTube Shorts; defaults to first 90 chars of caption)"`
	DryRun    bool     `json:"dry_run,omitempty" jsonschema:"If true, validate account/file/URL without calling external social APIs"`
}

type platformPublishResult struct {
	Platform string `json:"platform"`
	Status   string `json:"status"`
	PostID   string `json:"post_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

type publishOutput struct {
	Account   string                  `json:"account"`
	VideoPath string                  `json:"video_path"`
	StagedURL string                  `json:"staged_url,omitempty"`
	DryRun    bool                    `json:"dry_run,omitempty"`
	Results   []platformPublishResult `json:"results"`
}

func registerPublish(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "social_publish",
		Title:       "Publish Video to Social Media",
		Description: "Publish a local video (or the latest video in Downloads) to Instagram Reels, Facebook Pages, and/or YouTube Shorts using configured accounts in social_accounts.json. Automatically stages videos over Tailscale Funnel HTTPS for Instagram Graph API and revokes the temporary link after publishing.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Publish Video to Social Media",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(true),
		},
	}, func(ctx context.Context, in publishInput) (publishOutput, error) {
		if strings.TrimSpace(in.Account) == "" {
			return publishOutput{}, errors.New("account is required")
		}
		if len(in.Platforms) == 0 {
			return publishOutput{}, errors.New("at least one platform is required")
		}
		af, cfgPath, err := loadAccounts()
		if err != nil {
			return publishOutput{}, err
		}
		acc, ok := af.Accounts[in.Account]
		if !ok {
			return publishOutput{}, fmt.Errorf("account %q not found in %s", in.Account, cfgPath)
		}
		vidPath, err := resolveVideoPath(in.VideoPath)
		if err != nil {
			return publishOutput{}, err
		}

		out := publishOutput{
			Account:   in.Account,
			VideoPath: vidPath,
			DryRun:    in.DryRun,
		}

		needPublicURL := false
		for _, p := range in.Platforms {
			if strings.EqualFold(strings.TrimSpace(p), "instagram") {
				needPublicURL = true
			}
		}

		var stagedTok string
		if needPublicURL {
			pub := resolvePublicURL(deps)
			if pub == "" {
				return publishOutput{}, errors.New("Instagram publishing requires an active public HTTPS tunnel (--tunnel tailscale)")
			}
			rel, tok, _, err := media.Default().Stage(vidPath, 15*time.Minute, 20)
			if err != nil {
				return publishOutput{}, fmt.Errorf("staging media: %w", err)
			}
			stagedTok = tok
			out.StagedURL = pub + rel
			defer media.Default().Revoke(stagedTok)
		}

		if in.DryRun {
			for _, p := range in.Platforms {
				out.Results = append(out.Results, platformPublishResult{
					Platform: strings.ToLower(strings.TrimSpace(p)),
					Status:   "dry_run_ok",
				})
			}
			return out, nil
		}

		for _, rawP := range in.Platforms {
			p := strings.ToLower(strings.TrimSpace(rawP))
			switch p {
			case "instagram", "ig":
				id, err := publishInstagramReel(ctx, acc, out.StagedURL, in.Caption)
				res := platformPublishResult{Platform: "instagram", PostID: id}
				if err != nil {
					res.Status = "error"
					res.Error = err.Error()
				} else {
					res.Status = "published"
				}
				out.Results = append(out.Results, res)
			case "facebook", "fb":
				id, err := publishFacebookVideo(ctx, acc, vidPath, in.Caption)
				res := platformPublishResult{Platform: "facebook", PostID: id}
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
				id, err := publishYouTubeShort(ctx, acc, vidPath, title, in.Caption)
				res := platformPublishResult{Platform: "youtube", PostID: id}
				if err != nil {
					res.Status = "error"
					res.Error = err.Error()
				} else {
					res.Status = "published"
				}
				out.Results = append(out.Results, res)
			default:
				out.Results = append(out.Results, platformPublishResult{
					Platform: p,
					Status:   "error",
					Error:    "unsupported platform (use instagram, facebook, or youtube; for TikTok use browser_cdp_eval on TikTok Studio)",
				})
			}
		}

		return out, nil
	})
}

func publishInstagramReel(ctx context.Context, acc AccountConfig, videoURL, caption string) (string, error) {
	if acc.InstagramUserID == "" || acc.MetaAccessToken == "" {
		return "", errors.New("instagram_user_id and meta_access_token are required in social_accounts.json")
	}
	client := &http.Client{Timeout: 45 * time.Second}

	// Step 1: Create REELS container.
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

	// Step 2: Poll container status until FINISHED (max ~3 minutes).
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

	// Step 3: Publish container.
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

func publishYouTubeShort(ctx context.Context, acc AccountConfig, filePath, title, description string) (string, error) {
	if acc.YouTubeAccessToken == "" {
		return "", errors.New("youtube_access_token is required in social_accounts.json")
	}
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
