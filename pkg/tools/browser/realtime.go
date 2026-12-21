package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

type pageSnapshot struct {
	Lines map[string]struct{}
	Title string
	At    time.Time
}

var (
	snapMu    sync.Mutex
	pageSnaps = make(map[uint64]pageSnapshot)
)

func computePageDiff(hwnd uint64, title string, lines []string) (added []string, removed []string, baseline bool) {
	curr := make(map[string]struct{}, len(lines))
	for _, l := range lines {
		curr[l] = struct{}{}
	}
	snapMu.Lock()
	prev, exists := pageSnaps[hwnd]
	pageSnaps[hwnd] = pageSnapshot{Lines: curr, Title: title, At: time.Now()}
	snapMu.Unlock()

	if !exists {
		return lines, nil, true
	}
	for _, l := range lines {
		if _, ok := prev.Lines[l]; !ok {
			added = append(added, l)
		}
	}
	for l := range prev.Lines {
		if _, ok := curr[l]; !ok {
			removed = append(removed, l)
		}
	}
	return added, removed, false
}

// readPageLinesFast performs a lightweight UIA text read of a window (used by ui_watch and chat_send_verify).
func readPageLinesFast(ctx context.Context, plat platform.Platform, hwnd uint64, query string) ([]string, string, error) {
	elems, title, err := plat.InspectUI(ctx, platform.UIInspectOptions{
		WindowHandle:    hwnd,
		MaxElements:     400,
		InteractiveOnly: false,
		Query:           query,
	})
	if err != nil {
		return nil, "", err
	}
	docMinX, docMinY := 0, 0
	for _, el := range elems {
		if strings.EqualFold(el.ControlType, "Document") || strings.EqualFold(el.AutomationID, "RootWebArea") {
			docMinX = el.X
			docMinY = el.Y
			break
		}
	}
	seen := make(map[string]bool)
	var lines []string
	for _, el := range elems {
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
		if name == "" || seen[name] {
			continue
		}
		ct := strings.ToLower(el.ControlType)
		if ct == "text" || ct == "hyperlink" || ct == "button" || ct == "edit" {
			seen[name] = true
			lines = append(lines, name)
		}
	}
	return lines, title, nil
}

type uiWatchInput struct {
	WindowHandle  uint64 `json:"window_handle,omitempty" jsonschema:"Target window handle to watch (defaults to active foreground window)"`
	WaitForText   string `json:"wait_for_text,omitempty" jsonschema:"Return immediately when this case-insensitive substring appears on the page"`
	WaitUntilGone string `json:"wait_until_gone,omitempty" jsonschema:"Return immediately when this case-insensitive substring disappears (e.g. 'Escribiendo...')"`
	WaitForChange bool   `json:"wait_for_change,omitempty" jsonschema:"If true, return immediately when any new text line appears compared to the initial snapshot"`
	IntervalMs    int    `json:"interval_ms,omitempty" jsonschema:"Polling interval in ms (default 350, min 200, max 2000)"`
	TimeoutMs     int    `json:"timeout_ms,omitempty" jsonschema:"Maximum wait time in ms (default 8000, max 25000)"`
}

type uiWatchOutput struct {
	Matched     bool     `json:"matched"`
	Condition   string   `json:"condition"`
	ElapsedMs   int64    `json:"elapsed_ms"`
	WindowTitle string   `json:"window_title,omitempty"`
	AddedLines  []string `json:"added_lines,omitempty"`
	MatchedLine string   `json:"matched_line,omitempty"`
}

func registerUIWatch(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "ui_watch",
		Title:       "Watch UI for Real-Time Changes",
		Description: "Poll a window via Windows UI Automation every ~350ms and return the exact instant wait_for_text appears, wait_until_gone disappears (e.g. typing indicator), or any new text line arrives (wait_for_change=true).",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Watch UI for Real-Time Changes",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in uiWatchInput) (uiWatchOutput, error) {
		waitText := strings.ToLower(strings.TrimSpace(in.WaitForText))
		waitGone := strings.ToLower(strings.TrimSpace(in.WaitUntilGone))
		if waitText == "" && waitGone == "" && !in.WaitForChange {
			in.WaitForChange = true
		}
		interval := in.IntervalMs
		if interval < 200 {
			interval = 350
		}
		if interval > 2000 {
			interval = 2000
		}
		timeout := in.TimeoutMs
		if timeout <= 0 {
			timeout = 8000
		}
		if timeout > 25000 {
			timeout = 25000
		}

		start := time.Now()
		deadline := start.Add(time.Duration(timeout) * time.Millisecond)

		baseLines, title, err := readPageLinesFast(ctx, deps.Platform, in.WindowHandle, "")
		if err != nil {
			return uiWatchOutput{}, err
		}
		baseSet := make(map[string]struct{}, len(baseLines))
		for _, l := range baseLines {
			baseSet[l] = struct{}{}
		}

		check := func(lines []string, curTitle string) (uiWatchOutput, bool) {
			if waitText != "" {
				for _, l := range lines {
					if strings.Contains(strings.ToLower(l), waitText) {
						return uiWatchOutput{
							Matched:     true,
							Condition:   "wait_for_text",
							ElapsedMs:   time.Since(start).Milliseconds(),
							WindowTitle: curTitle,
							MatchedLine: l,
						}, true
					}
				}
			}
			if waitGone != "" {
				stillThere := false
				for _, l := range lines {
					if strings.Contains(strings.ToLower(l), waitGone) {
						stillThere = true
						break
					}
				}
				if !stillThere {
					var added []string
					for _, l := range lines {
						if _, ok := baseSet[l]; !ok {
							added = append(added, l)
						}
					}
					return uiWatchOutput{
						Matched:     true,
						Condition:   "wait_until_gone",
						ElapsedMs:   time.Since(start).Milliseconds(),
						WindowTitle: curTitle,
						AddedLines:  added,
					}, true
				}
			}
			if in.WaitForChange {
				var added []string
				for _, l := range lines {
					if _, ok := baseSet[l]; !ok {
						added = append(added, l)
					}
				}
				if len(added) > 0 {
					return uiWatchOutput{
						Matched:     true,
						Condition:   "wait_for_change",
						ElapsedMs:   time.Since(start).Milliseconds(),
						WindowTitle: curTitle,
						AddedLines:  added,
					}, true
				}
			}
			return uiWatchOutput{}, false
		}

		// Immediate check for wait_for_text / wait_until_gone
		if waitText != "" || waitGone != "" {
			if out, ok := check(baseLines, title); ok {
				return out, nil
			}
		}

		ticker := time.NewTicker(time.Duration(interval) * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return uiWatchOutput{Matched: false, Condition: "cancelled", ElapsedMs: time.Since(start).Milliseconds(), WindowTitle: title}, ctx.Err()
			case <-ticker.C:
				lines, curTitle, err := readPageLinesFast(ctx, deps.Platform, in.WindowHandle, "")
				if err == nil {
					title = curTitle
					if out, ok := check(lines, curTitle); ok {
						return out, nil
					}
				}
				if time.Now().After(deadline) {
					cond := "timeout"
					return uiWatchOutput{
						Matched:     false,
						Condition:   cond,
						ElapsedMs:   time.Since(start).Milliseconds(),
						WindowTitle: title,
					}, nil
				}
			}
		}
	})
}

type chatSendVerifyInput struct {
	WindowHandle    uint64 `json:"window_handle" jsonschema:"Target browser/chat window handle"`
	InputX          int    `json:"input_x" jsonschema:"Physical X coordinate of the message input box"`
	InputY          int    `json:"input_y" jsonschema:"Physical Y coordinate of the message input box"`
	SendX           int    `json:"send_x,omitempty" jsonschema:"Physical X coordinate of the Send button (omit or 0 to press Enter instead)"`
	SendY           int    `json:"send_y,omitempty" jsonschema:"Physical Y coordinate of the Send button"`
	Text            string `json:"text" jsonschema:"UTF-8 message text to paste and send"`
	VerifySubstring string `json:"verify_substring,omitempty" jsonschema:"Optional substring to confirm appeared in UIA after sending (defaults to first 24 chars of text)"`
	TimeoutMs       int    `json:"timeout_ms,omitempty" jsonschema:"Verification timeout in ms (default 3500, max 10000)"`
}

type chatSendVerifyOutput struct {
	Status            string `json:"status"`
	Verified          bool   `json:"verified"`
	ElapsedMs         int64  `json:"elapsed_ms"`
	ActiveWindowTitle string `json:"active_window_title,omitempty"`
	MatchedLine       string `json:"matched_line,omitempty"`
}

func registerChatSendVerify(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "chat_send_verify",
		Title:       "Send Chat Message & Verify Closed-Loop",
		Description: "Atomic closed-loop chat sender: focuses the window, clicks input, pastes UTF-8 text, clicks Send (or presses Enter), and watches UIA until the sent text is confirmed visible on screen in one single roundtrip.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Send Chat Message & Verify Closed-Loop",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in chatSendVerifyInput) (chatSendVerifyOutput, error) {
		msg := strings.TrimSpace(in.Text)
		if msg == "" {
			return chatSendVerifyOutput{}, errors.New("text is required")
		}
		timeout := in.TimeoutMs
		if timeout <= 0 {
			timeout = 3500
		}
		if timeout > 10000 {
			timeout = 10000
		}
		start := time.Now()

		if in.WindowHandle != 0 {
			if _, err := deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
				Action: "focus",
				Handle: in.WindowHandle,
			}); err != nil {
				return chatSendVerifyOutput{}, fmt.Errorf("focusing window: %w", err)
			}
			time.Sleep(80 * time.Millisecond)
		}

		if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
			Action: "click",
			X:      in.InputX,
			Y:      in.InputY,
		}); err != nil {
			return chatSendVerifyOutput{}, fmt.Errorf("clicking input: %w", err)
		}
		time.Sleep(150 * time.Millisecond)

		if err := deps.Platform.ClipboardSet(ctx, msg); err != nil {
			return chatSendVerifyOutput{}, fmt.Errorf("setting clipboard: %w", err)
		}
		time.Sleep(60 * time.Millisecond)

		if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
			Action: "key_combo",
			Keys:   []string{"ctrl", "v"},
		}); err != nil {
			return chatSendVerifyOutput{}, fmt.Errorf("pasting text: %w", err)
		}
		time.Sleep(180 * time.Millisecond)

		if in.SendX > 0 && in.SendY > 0 {
			if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
				Action: "click",
				X:      in.SendX,
				Y:      in.SendY,
			}); err != nil {
				return chatSendVerifyOutput{}, fmt.Errorf("clicking send: %w", err)
			}
		} else {
			if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
				Action: "key_press",
				Key:    "enter",
			}); err != nil {
				return chatSendVerifyOutput{}, fmt.Errorf("pressing enter: %w", err)
			}
		}

		verifySub := strings.TrimSpace(in.VerifySubstring)
		if verifySub == "" {
			r := []rune(msg)
			if len(r) > 24 {
				verifySub = string(r[:24])
			} else {
				verifySub = msg
			}
		}
		verifyLow := strings.ToLower(verifySub)

		deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
		lastTitle := ""
		uiaMinimalCount := 0
		for time.Now().Before(deadline) {
			time.Sleep(350 * time.Millisecond)
			lines, title, err := readPageLinesFast(ctx, deps.Platform, in.WindowHandle, "")
			if err == nil {
				lastTitle = title
				if len(lines) <= 2 {
					uiaMinimalCount++
				}
				for _, l := range lines {
					if strings.Contains(strings.ToLower(l), verifyLow) {
						return chatSendVerifyOutput{
							Status:            "sent_and_verified",
							Verified:          true,
							ElapsedMs:         time.Since(start).Milliseconds(),
							ActiveWindowTitle: title,
							MatchedLine:       l,
						}, nil
					}
				}
			} else {
				uiaMinimalCount++
			}
			// Fallback to WinRT OCR with fuzzy token matching when browser UIA tree is minimal (e.g. Opera GX)
			if uiaMinimalCount >= 1 {
				if capRes, cerr := deps.Platform.CaptureScreen(ctx, platform.ScreenCaptureOptions{
					WindowHandle: in.WindowHandle,
					MaxWidth:     1280,
					Quality:      80,
				}); cerr == nil && capRes != nil {
					if ocrRes, oerr := platform.OCRImageBytes(ctx, capRes.JPEG, capRes.OriginX, capRes.OriginY, capRes.ScaleX, capRes.ScaleY); oerr == nil {
						var allText strings.Builder
						for _, ol := range ocrRes.Lines {
							if ocrFuzzyMatch(ol.Text, verifyLow) {
								return chatSendVerifyOutput{
									Status:            "sent_and_verified_ocr",
									Verified:          true,
									ElapsedMs:         time.Since(start).Milliseconds(),
									ActiveWindowTitle: lastTitle,
									MatchedLine:       ol.Text,
								}, nil
							}
							allText.WriteString(" ")
							allText.WriteString(ol.Text)
						}
						if ocrFuzzyMatch(allText.String(), verifyLow) {
							return chatSendVerifyOutput{
								Status:            "sent_and_verified_ocr",
								Verified:          true,
								ElapsedMs:         time.Since(start).Milliseconds(),
								ActiveWindowTitle: lastTitle,
								MatchedLine:       verifySub,
							}, nil
						}
					}
				}
				uiaMinimalCount = 0
			}
		}

		return chatSendVerifyOutput{
			Status:            "sent_unverified",
			Verified:          false,
			ElapsedMs:         time.Since(start).Milliseconds(),
			ActiveWindowTitle: lastTitle,
		}, nil
	})
}

type cdpTabsInput struct {
	Port int `json:"port,omitempty" jsonschema:"Optional specific CDP port (omit or 0 to auto-scan Opera 9222, Edge 9223, and Comet 9224)"`
}

type cdpTabsOutput struct {
	Available   bool              `json:"available"`
	Port        int               `json:"port,omitempty"`
	ActivePorts []int             `json:"active_ports,omitempty"`
	Count       int               `json:"count"`
	Tabs        []platform.CDPTab `json:"tabs,omitempty"`
	Hint        string            `json:"hint,omitempty"`
}

func registerCDPTabs(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "browser_cdp_tabs",
		Title:       "List Background Browser Tabs (CDP)",
		Description: "List open browser tabs via DevTools Protocol across Opera GX (9222), Edge (9223), and Comet (9224) for 100% background automation without stealing focus, mouse, or keyboard.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Background Browser Tabs (CDP)",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in cdpTabsInput) (cdpTabsOutput, error) {
		if in.Port > 0 {
			tabs, err := platform.ListCDPTabs(ctx, in.Port)
			if err != nil {
				return cdpTabsOutput{
					Available: false,
					Port:      in.Port,
					Hint:      fmt.Sprintf("CDP not open on port %d. Launch browser with --remote-debugging-port=%d.", in.Port, in.Port),
				}, nil
			}
			return cdpTabsOutput{
				Available:   true,
				Port:        in.Port,
				ActivePorts: []int{in.Port},
				Count:       len(tabs),
				Tabs:        tabs,
			}, nil
		}
		tabs, activePorts := platform.ListAllCDPTabs(ctx, platform.DefaultCDPPorts)
		if len(activePorts) == 0 {
			return cdpTabsOutput{
				Available: false,
				Hint:      "No CDP ports active (checked 9222 Opera, 9223 Edge, 9224 Comet). Restart your browser via its updated shortcut to activate CDP.",
			}, nil
		}
		return cdpTabsOutput{
			Available:   true,
			ActivePorts: activePorts,
			Count:       len(tabs),
			Tabs:        tabs,
		}, nil
	})
}

type cdpEvalInput struct {
	Port         int    `json:"port,omitempty" jsonschema:"Optional specific CDP port (omit or 0 to auto-search across Opera 9222, Edge 9223, Comet 9224)"`
	TabID        string `json:"tab_id,omitempty" jsonschema:"Exact CDP tab ID from browser_cdp_tabs"`
	URLContains  string `json:"url_contains,omitempty" jsonschema:"Case-insensitive substring of the tab URL or title (alternative to tab_id)"`
	Expression   string `json:"expression" jsonschema:"JavaScript expression to evaluate in the background tab (supports async IIFE when await_promise=true)"`
	AwaitPromise bool   `json:"await_promise,omitempty" jsonschema:"If true, await returned Promise before returning result"`
}

type cdpEvalOutput struct {
	TabID   string `json:"tab_id"`
	Browser string `json:"browser,omitempty"`
	Port    int    `json:"port,omitempty"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Result  any    `json:"result"`
}

func registerCDPEval(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "browser_cdp_eval",
		Title:       "Run JS in Background Browser Tab (CDP)",
		Description: "Execute JavaScript directly inside a background Opera GX / Edge / Comet tab via DevTools Protocol (Runtime.evaluate) WITHOUT focusing the window, moving the mouse, or interrupting work.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Run JS in Background Browser Tab (CDP)",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(false),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in cdpEvalInput) (cdpEvalOutput, error) {
		if strings.TrimSpace(in.Expression) == "" {
			return cdpEvalOutput{}, errors.New("expression is required")
		}
		var tabs []platform.CDPTab
		if in.Port > 0 {
			var err error
			tabs, err = platform.ListCDPTabs(ctx, in.Port)
			if err != nil {
				return cdpEvalOutput{}, err
			}
		} else {
			var activePorts []int
			tabs, activePorts = platform.ListAllCDPTabs(ctx, platform.DefaultCDPPorts)
			if len(activePorts) == 0 {
				return cdpEvalOutput{}, errors.New("no active CDP browser ports found (checked 9222, 9223, 9224)")
			}
		}
		var target *platform.CDPTab
		q := strings.ToLower(strings.TrimSpace(in.URLContains))
		for i := range tabs {
			t := &tabs[i]
			if in.TabID != "" && t.ID == in.TabID {
				target = t
				break
			}
			if q != "" && (strings.Contains(strings.ToLower(t.URL), q) || strings.Contains(strings.ToLower(t.Title), q)) {
				target = t
				break
			}
		}
		if target == nil {
			return cdpEvalOutput{}, fmt.Errorf("no CDP tab matched tab_id=%q url_contains=%q", in.TabID, in.URLContains)
		}
		val, err := platform.EvalCDP(ctx, target.WebSocketDebuggerURL, in.Expression, in.AwaitPromise)
		if err != nil {
			return cdpEvalOutput{}, err
		}
		return cdpEvalOutput{
			TabID:   target.ID,
			Browser: target.Browser,
			Port:    target.Port,
			Title:   target.Title,
			URL:     target.URL,
			Result:  val,
		}, nil
	})
}

// ocrFuzzyMatch tolerates minor 1-2 character WinRT OCR misreads (e.g. "Strictty" vs "Strictly", "2Skg" vs "25kg").
func ocrFuzzyMatch(haystack, needle string) bool {
	hLow := strings.ToLower(haystack)
	nLow := strings.ToLower(strings.TrimSpace(needle))
	if nLow == "" {
		return false
	}
	if strings.Contains(hLow, nLow) {
		return true
	}
	tokenize := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0xC0)
		})
	}
	nToks := tokenize(nLow)
	if len(nToks) == 0 {
		return false
	}
	hToks := tokenize(hLow)
	matched := 0
	for _, nt := range nToks {
		if len(nt) <= 2 {
			matched++
			continue
		}
		if strings.Contains(hLow, nt) {
			matched++
			continue
		}
		for _, ht := range hToks {
			if absInt(len(ht)-len(nt)) <= 1 && approxTokenEqual(ht, nt) {
				matched++
				break
			}
		}
	}
	return matched*100 >= len(nToks)*60
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func approxTokenEqual(a, b string) bool {
	if a == b {
		return true
	}
	ra, rb := []rune(a), []rune(b)
	if absInt(len(ra)-len(rb)) > 1 {
		return false
	}
	diffs := 0
	i, j := 0, 0
	for i < len(ra) && j < len(rb) {
		if ra[i] == rb[j] {
			i++
			j++
			continue
		}
		diffs++
		if diffs > 1 {
			return false
		}
		if len(ra) > len(rb) {
			i++
		} else if len(rb) > len(ra) {
			j++
		} else {
			i++
			j++
		}
	}
	return diffs <= 1
}
