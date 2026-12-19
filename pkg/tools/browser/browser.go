package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

// Register adds smart browser tab management and zero-screenshot page reading tools.
func Register(srv *mcp.Server, deps tools.Dependencies) {
	registerBrowserTabs(srv, deps)
	registerBrowserSwitchTab(srv, deps)
	registerPageRead(srv, deps)
	registerBrowserNavigate(srv, deps)
	registerUIWatch(srv, deps)
	registerChatSendVerify(srv, deps)
	registerCDPTabs(srv, deps)
	registerCDPEval(srv, deps)
}

func isBrowserProcess(proc string) bool {
	p := strings.ToLower(strings.TrimSpace(proc))
	switch p {
	case "opera.exe", "chrome.exe", "msedge.exe", "brave.exe", "firefox.exe", "vivaldi.exe", "arc.exe":
		return true
	default:
		return strings.Contains(p, "opera") || strings.Contains(p, "chrome") || strings.Contains(p, "edge") || strings.Contains(p, "brave")
	}
}

type browserTabsInput struct {
	Browser string `json:"browser,omitempty" jsonschema:"Optional browser filter (e.g. opera, chrome, edge, brave). Omit to list tabs across all open browsers."`
	Query   string `json:"query,omitempty" jsonschema:"Optional case-insensitive substring filter on tab title."`
}

type tabInfo struct {
	WindowHandle uint64 `json:"window_handle"`
	Browser      string `json:"browser"`
	WindowActive bool   `json:"window_active"`
	Title        string `json:"title"`
	CenterX      int    `json:"center_x"`
	CenterY      int    `json:"center_y"`
}

type browserTabsOutput struct {
	Count int       `json:"count"`
	Tabs  []tabInfo `json:"tabs"`
}

func collectBrowserTabs(ctx context.Context, plat platform.Platform, browserFilter, query string) ([]tabInfo, error) {
	wins, err := plat.ListWindows(ctx, "")
	if err != nil {
		return nil, err
	}
	bFilter := strings.ToLower(strings.TrimSpace(browserFilter))
	qLow := strings.ToLower(strings.TrimSpace(query))

	var tabs []tabInfo
	for _, w := range wins {
		if !isBrowserProcess(w.Process) {
			continue
		}
		if bFilter != "" && !strings.Contains(strings.ToLower(w.Process), bFilter) && !strings.Contains(strings.ToLower(w.Title), bFilter) {
			continue
		}
		elems, _, err := plat.InspectUI(ctx, platform.UIInspectOptions{
			WindowHandle:    w.Handle,
			MaxElements:     200,
			InteractiveOnly: true,
		})
		if err != nil {
			continue
		}
		seen := make(map[string]bool)
		for _, el := range elems {
			if !strings.EqualFold(el.ControlType, "TabItem") {
				continue
			}
			name := strings.TrimSpace(el.Name)
			if name == "" {
				continue
			}
			if qLow != "" && !strings.Contains(strings.ToLower(name), qLow) {
				continue
			}
			key := fmt.Sprintf("%d:%s:%d", w.Handle, name, el.CenterX)
			if seen[key] {
				continue
			}
			seen[key] = true
			tabs = append(tabs, tabInfo{
				WindowHandle: w.Handle,
				Browser:      w.Process,
				WindowActive: w.Active,
				Title:        name,
				CenterX:      el.CenterX,
				CenterY:      el.CenterY,
			})
		}
	}
	return tabs, nil
}

func registerBrowserTabs(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "browser_tabs",
		Title:       "List Browser Tabs (No Screenshot)",
		Description: "List all open browser tabs across Opera, Chrome, Edge, Brave, and other browsers via Windows UI Automation without taking screenshots. Fast and token-efficient.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Browser Tabs (No Screenshot)",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in browserTabsInput) (browserTabsOutput, error) {
		tabs, err := collectBrowserTabs(ctx, deps.Platform, in.Browser, in.Query)
		if err != nil {
			return browserTabsOutput{}, err
		}
		return browserTabsOutput{Count: len(tabs), Tabs: tabs}, nil
	})
}

type browserSwitchTabInput struct {
	TitleContains string `json:"title_contains" jsonschema:"Case-insensitive substring of the tab title to switch to (e.g. TikTok, Alibaba, Gmail, GitHub)"`
	Browser       string `json:"browser,omitempty" jsonschema:"Optional browser filter (e.g. opera, chrome, edge)"`
	OpenURL       string `json:"open_url,omitempty" jsonschema:"Optional fallback URL to open in the browser if no matching tab is currently open"`
}

type browserSwitchTabOutput struct {
	Status       string `json:"status"`
	Action       string `json:"action"`
	WindowHandle uint64 `json:"window_handle,omitempty"`
	Browser      string `json:"browser,omitempty"`
	TabTitle     string `json:"tab_title,omitempty"`
	ActiveTitle  string `json:"active_title,omitempty"`
}

func registerBrowserSwitchTab(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "browser_switch_tab",
		Title:       "Switch Browser Tab by Title",
		Description: "Smartly focus a browser window and switch to an open tab matching title_contains without hardcoded coordinates. Optionally opens open_url if no matching tab exists.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Switch Browser Tab by Title",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in browserSwitchTabInput) (browserSwitchTabOutput, error) {
		q := strings.TrimSpace(in.TitleContains)
		if q == "" && strings.TrimSpace(in.OpenURL) == "" {
			return browserSwitchTabOutput{}, errors.New("title_contains (or open_url) is required")
		}

		tabs, err := collectBrowserTabs(ctx, deps.Platform, in.Browser, q)
		if err != nil {
			return browserSwitchTabOutput{}, err
		}

		// Fallback for compressed/truncated tab titles in Opera/Chrome (e.g. "TikTok" -> "TikT", "Alibaba" -> "Alib")
		if len(tabs) == 0 && len([]rune(q)) >= 5 {
			shortQ := string([]rune(q)[:4])
			if shortTabs, serr := collectBrowserTabs(ctx, deps.Platform, in.Browser, shortQ); serr == nil && len(shortTabs) > 0 {
				tabs = shortTabs
			}
		}

		// Check if an open browser window already has this tab active in its title before opening a duplicate
		if len(tabs) == 0 && q != "" {
			if wins, werr := deps.Platform.ListWindows(ctx, ""); werr == nil {
				qLow := strings.ToLower(q)
				for _, w := range wins {
					if strings.Contains(strings.ToLower(w.Title), qLow) && isBrowserProcess(w.Process) {
						_, _ = deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{Action: "focus", Handle: w.Handle})
						return browserSwitchTabOutput{
							Status:       "ok",
							Action:       "focused_active_tab",
							WindowHandle: w.Handle,
							Browser:      w.Process,
							TabTitle:     w.Title,
							ActiveTitle:  w.Title,
						}, nil
					}
				}
			}
		}

		if len(tabs) > 0 {
			best := tabs[0]
			qLow := strings.ToLower(q)
			for _, t := range tabs {
				if strings.EqualFold(t.Title, q) || strings.HasPrefix(strings.ToLower(t.Title), qLow) {
					best = t
					break
				}
			}
			if _, err := deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
				Action: "focus",
				Handle: best.WindowHandle,
			}); err != nil {
				return browserSwitchTabOutput{}, fmt.Errorf("focusing browser window: %w", err)
			}
			time.Sleep(60 * time.Millisecond)

			if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
				Action: "click",
				X:      best.CenterX,
				Y:      best.CenterY,
			}); err != nil {
				return browserSwitchTabOutput{}, fmt.Errorf("clicking tab %q: %w", best.Title, err)
			}
			time.Sleep(120 * time.Millisecond)

			activeTitle := best.Title
			if wins, err := deps.Platform.ListWindows(ctx, ""); err == nil {
				for _, w := range wins {
					if w.Handle == best.WindowHandle {
						activeTitle = w.Title
						break
					}
				}
			}
			return browserSwitchTabOutput{
				Status:       "ok",
				Action:       "switched",
				WindowHandle: best.WindowHandle,
				Browser:      best.Browser,
				TabTitle:     best.Title,
				ActiveTitle:  activeTitle,
			}, nil
		}

		if strings.TrimSpace(in.OpenURL) != "" {
			if err := deps.Platform.LaunchApp(ctx, in.OpenURL, "", ""); err != nil {
				return browserSwitchTabOutput{}, fmt.Errorf("opening fallback URL %q: %w", in.OpenURL, err)
			}
			return browserSwitchTabOutput{
				Status:   "ok",
				Action:   "opened_url",
				TabTitle: in.OpenURL,
			}, nil
		}

		return browserSwitchTabOutput{}, fmt.Errorf("no open browser tab found matching %q", in.TitleContains)
	})
}

type pageReadInput struct {
	WindowHandle    uint64 `json:"window_handle,omitempty" jsonschema:"Optional window handle to read (defaults to active foreground window)"`
	Query           string `json:"query,omitempty" jsonschema:"Optional case-insensitive filter to only return matching text lines and controls"`
	MaxChars        int    `json:"max_chars,omitempty" jsonschema:"Maximum total characters of page text to return (default 6000, max 20000)"`
	MaxControls     int    `json:"max_controls,omitempty" jsonschema:"Maximum interactive controls to return (default 80, max 200)"`
	IncludeControls *bool  `json:"include_controls,omitempty" jsonschema:"Whether to include clickable controls with coordinates (default true)"`
	DiffOnly        bool   `json:"diff_only,omitempty" jsonschema:"If true, compare against the previous page_read of this window_handle and return only added_lines/removed_lines (fast real-time monitoring)"`
}

type compactControl struct {
	Name string `json:"name"`
	Type string `json:"type"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

type pageReadOutput struct {
	WindowTitle   string           `json:"window_title"`
	Source        string           `json:"source,omitempty"`
	TextLines     []string         `json:"text_lines,omitempty"`
	Controls      []compactControl `json:"controls,omitempty"`
	TextTruncated bool             `json:"text_truncated,omitempty"`
	DiffMode      bool             `json:"diff_mode,omitempty"`
	Baseline      bool             `json:"baseline,omitempty"`
	HasChanges    bool             `json:"has_changes,omitempty"`
	AddedLines    []string         `json:"added_lines,omitempty"`
	RemovedLines  []string         `json:"removed_lines,omitempty"`
}

func registerPageRead(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "page_read",
		Title:       "Read Page Content (Zero-Screenshot)",
		Description: "Read visible text and clickable controls directly from a browser tab or app window via Windows UI Automation WITHOUT taking a screenshot. Strips browser chrome (tab bar, toolbar, sidebar) to save tokens and quota.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Read Page Content (Zero-Screenshot)",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in pageReadInput) (pageReadOutput, error) {
		maxChars := in.MaxChars
		if maxChars <= 0 {
			maxChars = 6000
		}
		if maxChars > 20000 {
			maxChars = 20000
		}
		maxControls := in.MaxControls
		if maxControls <= 0 {
			maxControls = 80
		}
		if maxControls > 200 {
			maxControls = 200
		}
		incControls := true
		if in.IncludeControls != nil {
			incControls = *in.IncludeControls
		}

		elems, title, err := deps.Platform.InspectUI(ctx, platform.UIInspectOptions{
			WindowHandle:    in.WindowHandle,
			MaxElements:     400,
			InteractiveOnly: false,
			Query:           in.Query,
		})
		if err != nil {
			return pageReadOutput{}, err
		}

		// Detect web document bounds if present so we skip browser tabs, address bar, and Opera sidebar.
		docMinX, docMinY := 0, 0
		for _, el := range elems {
			if strings.EqualFold(el.ControlType, "Document") || strings.EqualFold(el.AutomationID, "RootWebArea") {
				docMinX = el.X
				docMinY = el.Y
				break
			}
		}

		seenText := make(map[string]bool)
		seenCtrl := make(map[string]bool)
		var lines []string
		var controls []compactControl
		totalChars := 0
		truncated := false

		for _, el := range elems {
			// Skip browser chrome outside the document viewport when a Document area was found.
			if docMinY > 0 && el.CenterY < docMinY {
				continue
			}
			if docMinX > 0 && el.CenterX < docMinX {
				continue
			}
			if strings.EqualFold(el.ControlType, "TabItem") || strings.EqualFold(el.ControlType, "ToolBar") {
				continue
			}

			name := strings.TrimSpace(el.Name)
			if name == "" {
				continue
			}

			ct := strings.ToLower(el.ControlType)
			isInteractive := ct == "button" || ct == "hyperlink" || ct == "edit" || ct == "combobox" || ct == "checkbox" || ct == "menuitem" || ct == "listitem"

			if incControls && isInteractive && el.Enabled && len(controls) < maxControls {
				ckey := fmt.Sprintf("%s:%s:%d:%d", ct, name, el.CenterX/8, el.CenterY/8)
				if !seenCtrl[ckey] {
					seenCtrl[ckey] = true
					controls = append(controls, compactControl{
						Name: name,
						Type: el.ControlType,
						X:    el.CenterX,
						Y:    el.CenterY,
					})
				}
			}

			if ct == "text" || ct == "hyperlink" || ct == "button" || ct == "edit" {
				if seenText[name] {
					continue
				}
				if totalChars+len(name)+1 > maxChars {
					truncated = true
					continue
				}
				seenText[name] = true
				lines = append(lines, name)
				totalChars += len(name) + 1
			}
		}

		// Automatic Windows Native OCR fallback when UIA returns empty or minimal chrome (e.g. Opera GX, Alibaba iframes, canvas apps, PDFs).
		if len(lines) <= 2 {
			ocrLines, ocrCtrls, ocrErr := ocrWindowFallback(ctx, deps.Platform, in.WindowHandle, in.Query, maxChars, maxControls)
			if ocrErr != nil || len(ocrLines) == 0 {
				// Brief settle retry during fast tab/page transitions
				time.Sleep(250 * time.Millisecond)
				ocrLines, ocrCtrls, ocrErr = ocrWindowFallback(ctx, deps.Platform, in.WindowHandle, in.Query, maxChars, maxControls)
			}
			if ocrErr == nil && len(ocrLines) > 0 {
				if in.DiffOnly {
					added, removed, baseline := computePageDiff(in.WindowHandle, title, ocrLines)
					return pageReadOutput{
						WindowTitle:  title,
						Source:       "ocr",
						DiffMode:     true,
						Baseline:     baseline,
						HasChanges:   len(added) > 0 || len(removed) > 0,
						AddedLines:   added,
						RemovedLines: removed,
					}, nil
				}
				_, _, _ = computePageDiff(in.WindowHandle, title, ocrLines)
				return pageReadOutput{
					WindowTitle: title,
					Source:      "ocr",
					TextLines:   ocrLines,
					Controls:    ocrCtrls,
				}, nil
			}
		}

		if in.DiffOnly {
			added, removed, baseline := computePageDiff(in.WindowHandle, title, lines)
			return pageReadOutput{
				WindowTitle:  title,
				Source:       "uia",
				DiffMode:     true,
				Baseline:     baseline,
				HasChanges:   len(added) > 0 || len(removed) > 0,
				AddedLines:   added,
				RemovedLines: removed,
			}, nil
		}
		// Keep snapshot warm even on full reads so a subsequent diff_only=true call sees exact changes.
		_, _, _ = computePageDiff(in.WindowHandle, title, lines)

		return pageReadOutput{
			WindowTitle:   title,
			Source:        "uia",
			TextLines:     lines,
			Controls:      controls,
			TextTruncated: truncated,
		}, nil
	})
}

type browserNavigateInput struct {
	URL          string `json:"url" jsonschema:"Full URL to navigate to (e.g. https://www.alibaba.com)"`
	WindowHandle uint64 `json:"window_handle,omitempty" jsonschema:"Optional browser window handle to navigate inside (uses Ctrl+L + paste + Enter when provided or when reuse_tab=true)"`
	ReuseTab     bool   `json:"reuse_tab,omitempty" jsonschema:"If true, navigate in the current active tab using Ctrl+L + paste + Enter instead of opening a new tab"`
}

type browserNavigateOutput struct {
	Status string `json:"status"`
	URL    string `json:"url"`
	Mode   string `json:"mode"`
}

func registerBrowserNavigate(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "browser_navigate",
		Title:       "Navigate Browser to URL",
		Description: "Open a URL in the default browser or navigate directly inside an existing browser window using Ctrl+L + clipboard paste + Enter.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Navigate Browser to URL",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(true),
		},
	}, func(ctx context.Context, in browserNavigateInput) (browserNavigateOutput, error) {
		targetURL := strings.TrimSpace(in.URL)
		if targetURL == "" {
			return browserNavigateOutput{}, errors.New("url is required")
		}

		if in.WindowHandle != 0 || in.ReuseTab {
			if in.WindowHandle != 0 {
				if _, err := deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
					Action: "focus",
					Handle: in.WindowHandle,
				}); err != nil {
					return browserNavigateOutput{}, fmt.Errorf("focusing browser window: %w", err)
				}
				time.Sleep(60 * time.Millisecond)
			}
			if !in.ReuseTab {
				_ = deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
					Action: "key_combo",
					Keys:   []string{"ctrl", "t"},
				})
				time.Sleep(120 * time.Millisecond)
			} else {
				_ = deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
					Action: "key_combo",
					Keys:   []string{"ctrl", "l"},
				})
				time.Sleep(60 * time.Millisecond)
			}
			if err := deps.Platform.ClipboardSet(ctx, targetURL); err != nil {
				return browserNavigateOutput{}, fmt.Errorf("setting clipboard URL: %w", err)
			}
			time.Sleep(50 * time.Millisecond)
			if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
				Action: "key_combo",
				Keys:   []string{"ctrl", "v"},
			}); err != nil {
				return browserNavigateOutput{}, err
			}
			time.Sleep(80 * time.Millisecond)
			if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
				Action: "key_press",
				Key:    "enter",
			}); err != nil {
				return browserNavigateOutput{}, err
			}
			mode := "new_tab"
			if in.ReuseTab {
				mode = "reuse_tab"
			}
			return browserNavigateOutput{Status: "ok", URL: targetURL, Mode: mode}, nil
		}

		if err := deps.Platform.LaunchApp(ctx, targetURL, "", ""); err != nil {
			return browserNavigateOutput{}, err
		}
		return browserNavigateOutput{Status: "ok", URL: targetURL, Mode: "launch"}, nil
	})
}
func ocrWindowFallback(ctx context.Context, plat platform.Platform, hwnd uint64, query string, maxChars, maxControls int) ([]string, []compactControl, error) {
	capRes, err := plat.CaptureScreen(ctx, platform.ScreenCaptureOptions{
		WindowHandle: hwnd,
		MaxWidth:     1366,
		Quality:      90,
	})
	if err != nil || capRes == nil || len(capRes.JPEG) == 0 {
		return nil, nil, fmt.Errorf("ocr capture failed: %w", err)
	}
	ocrRes, err := platform.OCRImageBytes(ctx, capRes.JPEG, capRes.OriginX, capRes.OriginY, capRes.ScaleX, capRes.ScaleY)
	if err != nil {
		return nil, nil, err
	}
	qLow := strings.ToLower(strings.TrimSpace(query))
	var lines []string
	var ctrls []compactControl
	totalChars := 0
	for _, it := range ocrRes.Lines {
		if qLow != "" && !strings.Contains(strings.ToLower(it.Text), qLow) {
			continue
		}
		tagged := it.Text
		if it.Region != "" {
			tagged = fmt.Sprintf("[%s] %s", it.Region, it.Text)
		}
		if totalChars+len(tagged)+1 <= maxChars {
			lines = append(lines, tagged)
			totalChars += len(tagged) + 1
		}
		if len(ctrls) < maxControls {
			ctrls = append(ctrls, compactControl{
				Name: it.Text,
				Type: "OCRText:" + it.Region,
				X:    it.X,
				Y:    it.Y,
			})
		}
	}
	return lines, ctrls, nil
}
