package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

type captureState struct {
	mu   sync.RWMutex
	last *platform.ScreenCaptureResult
}

func (c *captureState) set(r *platform.ScreenCaptureResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *r
	cp.JPEG = nil
	c.last = &cp
}

func (c *captureState) mapScreenshotCoord(x, y int) (int, int, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.last == nil {
		return 0, 0, errors.New("no previous screen_capture available for coord_space=screenshot; call screen_capture first or use coord_space=physical")
	}
	px := c.last.OriginX + int(math.Round(float64(x)*c.last.ScaleX))
	py := c.last.OriginY + int(math.Round(float64(y)*c.last.ScaleY))
	return px, py, nil
}

// Register adds all screen vision, mouse, keyboard, batch automation, and UI automation tools.
func Register(srv *mcp.Server, deps tools.Dependencies) {
	state := &captureState{}
	registerScreenInfo(srv, deps)
	registerScreenCapture(srv, deps, state)
	registerMouseAction(srv, deps, state)
	registerKeyboardAction(srv, deps)
	registerGUIBatch(srv, deps, state)
	registerUIInspect(srv, deps)
	registerUIClick(srv, deps)
}

type emptyInput struct{}

type screenInfoOutput struct {
	Displays []platform.DisplayInfo `json:"displays"`
}

func registerScreenInfo(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "screen_info",
		Title:       "Get Screen & Monitor Info",
		Description: "List all connected monitors with their physical pixel bounds, DPI scale factor, and primary flag.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Get Screen & Monitor Info",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, _ emptyInput) (screenInfoOutput, error) {
		displays, err := deps.Platform.ListDisplays(ctx)
		if err != nil {
			return screenInfoOutput{}, err
		}
		return screenInfoOutput{Displays: displays}, nil
	})
}

type screenCaptureInput struct {
	DisplayIndex *int   `json:"display_index,omitempty" jsonschema:"Monitor index (0 = primary monitor default; -1 = full virtual desktop across all monitors)"`
	WindowHandle uint64 `json:"window_handle,omitempty" jsonschema:"Optional specific window handle (from window_list) to capture"`
	RegionX      int    `json:"region_x,omitempty" jsonschema:"Optional crop region X in physical pixels"`
	RegionY      int    `json:"region_y,omitempty" jsonschema:"Optional crop region Y in physical pixels"`
	RegionW      int    `json:"region_w,omitempty" jsonschema:"Optional crop region width in physical pixels"`
	RegionH      int    `json:"region_h,omitempty" jsonschema:"Optional crop region height in physical pixels"`
	MaxWidth     int    `json:"max_width,omitempty" jsonschema:"Max image width in pixels (default 1280, max 3840)"`
	Quality      int    `json:"quality,omitempty" jsonschema:"JPEG quality 1-95 (default 75)"`
}

func registerScreenCapture(srv *mcp.Server, deps tools.Dependencies, state *captureState) {
	tools.RegisterRaw(srv, deps, &mcp.Tool{
		Name:        "screen_capture",
		Title:       "Capture Screen Screenshot",
		Description: "Capture a JPEG screenshot of a monitor, the full virtual desktop, a specific window, or a crop region, returning the image plus exact coordinate-mapping metadata for mouse_action.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Capture Screen Screenshot",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in screenCaptureInput) (*mcp.CallToolResult, error) {
		displayIdx := 0
		if in.DisplayIndex != nil {
			displayIdx = *in.DisplayIndex
		}
		res, err := deps.Platform.CaptureScreen(ctx, platform.ScreenCaptureOptions{
			DisplayIndex: displayIdx,
			WindowHandle: in.WindowHandle,
			RegionX:      in.RegionX,
			RegionY:      in.RegionY,
			RegionW:      in.RegionW,
			RegionH:      in.RegionH,
			MaxWidth:     in.MaxWidth,
			Quality:      in.Quality,
		})
		if err != nil {
			return nil, err
		}
		state.set(res)

		wt, wh, wp := activeWindowSnapshot(ctx, deps.Platform)
		metaMap := map[string]any{
			"image_width":          res.ImageWidth,
			"image_height":         res.ImageHeight,
			"origin_x":             res.OriginX,
			"origin_y":             res.OriginY,
			"scale_x":              res.ScaleX,
			"scale_y":              res.ScaleY,
			"active_window_title":  wt,
			"active_window_handle": wh,
			"active_process":       wp,
		}
		if ocrRes, oerr := platform.OCRImageBytes(ctx, res.JPEG, res.OriginX, res.OriginY, res.ScaleX, res.ScaleY); oerr == nil {
			metaMap["theme"] = ocrRes.Theme
			var vis []string
			for i, l := range ocrRes.Lines {
				if i >= 80 {
					break
				}
				vis = append(vis, fmt.Sprintf("[%s @ %d,%d] %s", l.Region, l.X, l.Y, l.Text))
			}
			metaMap["visual_map"] = vis
		}
		metaBytes, _ := json.Marshal(metaMap)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.ImageContent{
					Data:     res.JPEG,
					MIMEType: res.MIMEType,
				},
				&mcp.TextContent{
					Text: string(metaBytes),
				},
			},
		}, nil
	})
}

type mouseActionInput struct {
	Action     string `json:"action" jsonschema:"Mouse action: move, click, double_click, right_click, middle_click, down, up, drag, or scroll"`
	X          int    `json:"x,omitempty" jsonschema:"Target X coordinate"`
	Y          int    `json:"y,omitempty" jsonschema:"Target Y coordinate"`
	EndX       int    `json:"end_x,omitempty" jsonschema:"End X coordinate (for drag)"`
	EndY       int    `json:"end_y,omitempty" jsonschema:"End Y coordinate (for drag)"`
	Button     string `json:"button,omitempty" jsonschema:"Mouse button for down/up/drag: left (default), right, or middle"`
	Delta      int    `json:"delta,omitempty" jsonschema:"Wheel scroll notches (positive = scroll up, negative = scroll down, default -3)"`
	CoordSpace string `json:"coord_space,omitempty" jsonschema:"Coordinate space: physical (default, matches ui_inspect) or screenshot (auto-mapped from last screen_capture)"`
}

func activeWindowSnapshot(ctx context.Context, plat platform.Platform) (title string, handle uint64, proc string) {
	if wins, err := plat.ListWindows(ctx, ""); err == nil {
		for _, w := range wins {
			if w.Active {
				return w.Title, w.Handle, w.Process
			}
		}
	}
	return "", 0, ""
}

type mouseActionOutput struct {
	Action             string `json:"action"`
	PhysicalX          int    `json:"physical_x"`
	PhysicalY          int    `json:"physical_y"`
	Status             string `json:"status"`
	ActiveWindowTitle  string `json:"active_window_title,omitempty"`
	ActiveWindowHandle uint64 `json:"active_window_handle,omitempty"`
	ActiveProcess      string `json:"active_process,omitempty"`
}

func registerMouseAction(srv *mcp.Server, deps tools.Dependencies, state *captureState) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "mouse_action",
		Title:       "Perform Mouse Action",
		Description: "Move the mouse, click, double-click, right-click, drag, or scroll on the host desktop. Use coord_space=physical for ui_inspect coordinates or coord_space=screenshot for coordinates read from the last screen_capture.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Perform Mouse Action",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(true),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in mouseActionInput) (mouseActionOutput, error) {
		px, py := in.X, in.Y
		endX, endY := in.EndX, in.EndY
		if strings.EqualFold(strings.TrimSpace(in.CoordSpace), "screenshot") {
			var err error
			px, py, err = state.mapScreenshotCoord(in.X, in.Y)
			if err != nil {
				return mouseActionOutput{}, err
			}
			if strings.EqualFold(in.Action, "drag") {
				endX, endY, err = state.mapScreenshotCoord(in.EndX, in.EndY)
				if err != nil {
					return mouseActionOutput{}, err
				}
			}
		}

		err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
			Action: in.Action,
			X:      px,
			Y:      py,
			EndX:   endX,
			EndY:   endY,
			Button: in.Button,
			Delta:  in.Delta,
		})
		if err != nil {
			return mouseActionOutput{}, err
		}
		wt, wh, wp := activeWindowSnapshot(ctx, deps.Platform)
		return mouseActionOutput{
			Action:             in.Action,
			PhysicalX:          px,
			PhysicalY:          py,
			Status:             "done",
			ActiveWindowTitle:  wt,
			ActiveWindowHandle: wh,
			ActiveProcess:      wp,
		}, nil
	})
}

type keyboardActionInput struct {
	Action string   `json:"action" jsonschema:"Keyboard action: type_text, key_press, key_combo, key_down, or key_up"`
	Text   string   `json:"text,omitempty" jsonschema:"Unicode text to type (for type_text)"`
	Key    string   `json:"key,omitempty" jsonschema:"Single key name (for key_press/key_down/key_up, e.g. enter, tab, esc, f5, a)"`
	Keys   []string `json:"keys,omitempty" jsonschema:"Simultaneous key combo (for key_combo, e.g. [\"ctrl\", \"c\"] or [\"win\", \"r\"])"`
}

type keyboardActionOutput struct {
	Action             string `json:"action"`
	Status             string `json:"status"`
	ActiveWindowTitle  string `json:"active_window_title,omitempty"`
	ActiveWindowHandle uint64 `json:"active_window_handle,omitempty"`
	ActiveProcess      string `json:"active_process,omitempty"`
}

func registerKeyboardAction(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "keyboard_action",
		Title:       "Perform Keyboard Action",
		Description: "Type Unicode text (supports English, Arabic, symbols, emoji) or send key presses and keyboard shortcuts (e.g. Ctrl+C, Alt+Tab, Win+R).",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Perform Keyboard Action",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(true),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in keyboardActionInput) (keyboardActionOutput, error) {
		err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
			Action: in.Action,
			Text:   in.Text,
			Key:    in.Key,
			Keys:   in.Keys,
		})
		if err != nil {
			return keyboardActionOutput{}, err
		}
		wt, wh, wp := activeWindowSnapshot(ctx, deps.Platform)
		return keyboardActionOutput{Action: in.Action, Status: "done", ActiveWindowTitle: wt, ActiveWindowHandle: wh, ActiveProcess: wp}, nil
	})
}

type batchStep struct {
	Type         string   `json:"type" jsonschema:"Step type: move, click, double_click, right_click, drag, scroll, ui_click, ui_wait, focus_window, type_text, paste_text, key_press, key_combo, or sleep"`
	X            int      `json:"x,omitempty" jsonschema:"X coordinate (for mouse steps)"`
	Y            int      `json:"y,omitempty" jsonschema:"Y coordinate (for mouse steps)"`
	EndX         int      `json:"end_x,omitempty" jsonschema:"End X coordinate (for drag)"`
	EndY         int      `json:"end_y,omitempty" jsonschema:"End Y coordinate (for drag)"`
	Delta        int      `json:"delta,omitempty" jsonschema:"Scroll wheel delta (for scroll)"`
	CoordSpace   string   `json:"coord_space,omitempty" jsonschema:"physical (default) or screenshot"`
	Name         string   `json:"name,omitempty" jsonschema:"Element name or automation_id to find (for ui_click and ui_wait)"`
	ControlType  string   `json:"control_type,omitempty" jsonschema:"Optional UIA control type filter for ui_click/ui_wait (e.g. Button, Edit, MenuItem, TabItem)"`
	WindowHandle uint64   `json:"window_handle,omitempty" jsonschema:"Optional target window handle for ui_click/ui_wait"`
	Text         string   `json:"text,omitempty" jsonschema:"Text to type (for type_text)"`
	Key          string   `json:"key,omitempty" jsonschema:"Key name (for key_press)"`
	Keys         []string `json:"keys,omitempty" jsonschema:"Key combination (for key_combo)"`
	Ms           int      `json:"ms,omitempty" jsonschema:"Milliseconds to wait (for sleep max 10000; for ui_wait timeout default 5000 max 15000)"`
}

type guiBatchInput struct {
	Actions      []batchStep `json:"actions" jsonschema:"Ordered list of GUI actions to execute in one roundtrip (max 100 steps)"`
	StepDelayMs  int         `json:"step_delay_ms,omitempty" jsonschema:"Optional pause in milliseconds between steps (default 80, max 2000)"`
	CaptureAfter bool        `json:"capture_after,omitempty" jsonschema:"If true, capture and return a screenshot after the batch finishes (defaults to the active window's monitor)"`
	WindowHandle uint64      `json:"window_handle,omitempty" jsonschema:"Optional window handle to capture when capture_after=true"`
	FocusWindowHandle uint64 `json:"focus_window_handle,omitempty" jsonschema:"Optional window handle to focus before executing batch steps (prevents clicks/typing from landing in the wrong window)"`
	DisplayIndex *int        `json:"display_index,omitempty" jsonschema:"Optional monitor index when capture_after=true (0=primary, -1=all monitors; omit to capture the active window's monitor)"`
	MaxWidth     int         `json:"max_width,omitempty" jsonschema:"Optional screenshot width cap when capture_after=true (default 1280)"`
}

func registerGUIBatch(srv *mcp.Server, deps tools.Dependencies, state *captureState) {
	tools.RegisterRaw(srv, deps, &mcp.Tool{
		Name:        "gui_batch",
		Title:       "Execute Multi-Step GUI Batch",
		Description: "Execute a sequence of mouse clicks, ui_click (live semantic lookup by element name), typing, key combos, and short sleeps in one fast tool call, optionally returning a screenshot (capture_after=true). Only batch fixed-coordinate clicks when layout won't shift; use ui_click or end the batch with capture_after=true whenever an action opens a new dialog, menu, or page.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Execute Multi-Step GUI Batch",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(true),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in guiBatchInput) (*mcp.CallToolResult, error) {
		if len(in.Actions) == 0 {
			return nil, errors.New("actions list must not be empty")
		}
		if len(in.Actions) > 100 {
			return nil, errors.New("actions list exceeds maximum of 100 steps")
		}
		stepDelay := in.StepDelayMs
		if stepDelay <= 0 {
			stepDelay = 35
		}
		if stepDelay > 2000 {
			stepDelay = 2000
		}

		if in.FocusWindowHandle != 0 {
			if _, err := deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
				Action: "focus",
				Handle: in.FocusWindowHandle,
			}); err != nil {
				return nil, fmt.Errorf("focus_window_handle %d: %w", in.FocusWindowHandle, err)
			}
			time.Sleep(25 * time.Millisecond)
		}

		for idx, step := range in.Actions {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}

			kind := strings.ToLower(strings.TrimSpace(step.Type))
			switch kind {
			case "sleep", "wait":
				ms := step.Ms
				if ms <= 0 {
					ms = 250
				}
				if ms > 10000 {
					ms = 10000
				}
				select {
				case <-time.After(time.Duration(ms) * time.Millisecond):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			case "move", "click", "double_click", "right_click", "middle_click", "drag", "scroll":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel(kind, step.Name, step.Key))
				}
				px, py := step.X, step.Y
				endX, endY := step.EndX, step.EndY
				if strings.EqualFold(strings.TrimSpace(step.CoordSpace), "screenshot") {
					var err error
					px, py, err = state.mapScreenshotCoord(step.X, step.Y)
					if err != nil {
						return nil, fmt.Errorf("step %d: %w", idx+1, err)
					}
					if kind == "drag" {
						endX, endY, err = state.mapScreenshotCoord(step.EndX, step.EndY)
						if err != nil {
							return nil, fmt.Errorf("step %d: %w", idx+1, err)
						}
					}
				}
				if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
					Action: kind,
					X:      px,
					Y:      py,
					EndX:   endX,
					EndY:   endY,
					Delta:  step.Delta,
				}); err != nil {
					return nil, fmt.Errorf("step %d (%s): %w", idx+1, kind, err)
				}
			case "ui_click":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel("ui_click", step.Name, ""))
				}
				el, err := findUIElement(ctx, deps.Platform, step.WindowHandle, step.Name, step.ControlType)
				if err != nil {
					return nil, fmt.Errorf("step %d (ui_click %q): %w", idx+1, step.Name, err)
				}
				if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
					Action: "click",
					X:      el.CenterX,
					Y:      el.CenterY,
				}); err != nil {
					return nil, fmt.Errorf("step %d (ui_click %q): %w", idx+1, step.Name, err)
				}
			case "ui_wait":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel("ui_wait", step.Name, ""))
				}
				timeoutMs := step.Ms
				if timeoutMs <= 0 {
					timeoutMs = 5000
				}
				if timeoutMs > 15000 {
					timeoutMs = 15000
				}
				deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
				var found bool
				for time.Now().Before(deadline) {
					if _, err := findUIElement(ctx, deps.Platform, step.WindowHandle, step.Name, step.ControlType); err == nil {
						found = true
						break
					}
					select {
					case <-time.After(150 * time.Millisecond):
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				if !found {
					return nil, fmt.Errorf("step %d (ui_wait %q): timed out after %dms waiting for element", idx+1, step.Name, timeoutMs)
				}
			case "focus_window":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel("focus_window", step.Name, ""))
				}
				if _, err := deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
					Action:        "focus",
					Handle:        step.WindowHandle,
					TitleContains: step.Name,
				}); err != nil {
					return nil, fmt.Errorf("step %d (focus_window): %w", idx+1, err)
				}
				time.Sleep(25 * time.Millisecond)
			case "paste_text":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel("paste_text", "", ""))
				}
				if err := deps.Platform.ClipboardSet(ctx, step.Text); err != nil {
					return nil, fmt.Errorf("step %d (paste_text clipboard): %w", idx+1, err)
				}
				time.Sleep(25 * time.Millisecond)
				if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
					Action: "key_combo",
					Keys:   []string{"ctrl", "v"},
				}); err != nil {
					return nil, fmt.Errorf("step %d (paste_text ctrl+v): %w", idx+1, err)
				}
			case "type_text", "key_press", "key_combo", "key_down", "key_up":
				if deps.OnActivity != nil {
					deps.OnActivity("gui_batch", guiStepLabel(kind, step.Name, step.Key))
				}
				if err := deps.Platform.KeyboardAction(ctx, platform.KeyboardActionRequest{
					Action: kind,
					Text:   step.Text,
					Key:    step.Key,
					Keys:   step.Keys,
				}); err != nil {
					return nil, fmt.Errorf("step %d (%s): %w", idx+1, kind, err)
				}
			default:
				return nil, fmt.Errorf("step %d: unsupported action type %q", idx+1, step.Type)
			}

			if idx < len(in.Actions)-1 && kind != "sleep" && kind != "wait" {
				time.Sleep(time.Duration(stepDelay) * time.Millisecond)
			}
		}

		lastAction := ""
		if len(in.Actions) > 0 {
			lastAction = strings.ToLower(strings.TrimSpace(in.Actions[len(in.Actions)-1].Type))
		}
		summary := map[string]any{
			"steps_executed": len(in.Actions),
			"status":         "done",
			"last_action":    lastAction,
		}
		if wins, werr := deps.Platform.ListWindows(ctx, ""); werr == nil {
			for _, w := range wins {
				if w.Active {
					summary["active_window_title"] = w.Title
					summary["active_window_handle"] = w.Handle
					summary["active_process"] = w.Process
					if in.FocusWindowHandle != 0 {
						summary["focus_preserved"] = (w.Handle == in.FocusWindowHandle)
					} else {
						summary["focus_preserved"] = true
					}
					break
				}
			}
		}
		var content []mcp.Content

		if in.CaptureAfter {
			time.Sleep(60 * time.Millisecond)
			displayIdx := -2 // Active foreground window's monitor by default.
			if in.DisplayIndex != nil {
				displayIdx = *in.DisplayIndex
			}
			res, err := deps.Platform.CaptureScreen(ctx, platform.ScreenCaptureOptions{
				DisplayIndex: displayIdx,
				WindowHandle: in.WindowHandle,
				MaxWidth:     in.MaxWidth,
				Quality:      75,
			})
			if err == nil {
				state.set(res)
				content = append(content, &mcp.ImageContent{
					Data:     res.JPEG,
					MIMEType: res.MIMEType,
				})
				summary["capture"] = res
			}
		}

		b, _ := json.Marshal(summary)
		content = append(content, &mcp.TextContent{Text: string(b)})
		return &mcp.CallToolResult{Content: content}, nil
	})
}

type uiInspectInput struct {
	WindowHandle    uint64 `json:"window_handle,omitempty" jsonschema:"Optional window handle to inspect (default: currently active foreground window)"`
	InteractiveOnly *bool  `json:"interactive_only,omitempty" jsonschema:"Filter to interactive clickable/editable controls natively in UIA (default true; prevents layout containers from crowding out buttons on Chrome/Electron apps)"`
	Query           string `json:"query,omitempty" jsonschema:"Optional case-insensitive substring filter on element name or automation_id"`
	MaxElements     int    `json:"max_elements,omitempty" jsonschema:"Maximum elements to return (default 150, max 400)"`
}

type uiInspectOutput struct {
	WindowTitle string               `json:"window_title"`
	Count       int                  `json:"count"`
	Elements    []platform.UIElement `json:"elements"`
}

func registerUIInspect(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "ui_inspect",
		Title:       "Inspect UI Accessibility Tree",
		Description: "Fast Windows UI Automation inspection of the active or target window, returning interactive UI controls (buttons, inputs, menus, tabs, links) with their names, roles, and exact physical center_x/center_y coordinates. Use query to filter for specific labels.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Inspect UI Accessibility Tree",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in uiInspectInput) (uiInspectOutput, error) {
		interOnly := true
		if in.InteractiveOnly != nil {
			interOnly = *in.InteractiveOnly
		}
		elems, title, err := deps.Platform.InspectUI(ctx, platform.UIInspectOptions{
			WindowHandle:    in.WindowHandle,
			MaxElements:     in.MaxElements,
			InteractiveOnly: interOnly,
			Query:           in.Query,
		})
		if err != nil {
			return uiInspectOutput{}, err
		}
		return uiInspectOutput{
			WindowTitle: title,
			Count:       len(elems),
			Elements:    elems,
		}, nil
	})
}

type uiClickInput struct {
	Name         string `json:"name" jsonschema:"Visible label, name, or automation_id of the UI element to click (case-insensitive)"`
	ControlType  string `json:"control_type,omitempty" jsonschema:"Optional control type filter (e.g. Button, Edit, MenuItem, TabItem, Hyperlink)"`
	Action       string `json:"action,omitempty" jsonschema:"Click type: click (default), double_click, or right_click"`
	WindowHandle uint64 `json:"window_handle,omitempty" jsonschema:"Optional target window handle (default: active foreground window)"`
}

type uiClickOutput struct {
	Element            platform.UIElement `json:"element"`
	Action             string             `json:"action"`
	Status             string             `json:"status"`
	ActiveWindowTitle  string             `json:"active_window_title,omitempty"`
	ActiveWindowHandle uint64             `json:"active_window_handle,omitempty"`
	ActiveProcess      string             `json:"active_process,omitempty"`
}

func registerUIClick(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "ui_click",
		Title:       "Click UI Element by Name",
		Description: "Find a UI element live by its name or automation_id via Windows UI Automation, smoothly move the mouse to its current center, and click it. Resilient to layout shifts and unexpected popups.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Click UI Element by Name",
			ReadOnlyHint:    false,
			DestructiveHint: tools.BoolPtr(true),
			OpenWorldHint:   tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in uiClickInput) (uiClickOutput, error) {
		if strings.TrimSpace(in.Name) == "" {
			return uiClickOutput{}, errors.New("name is required")
		}
		if in.WindowHandle != 0 {
			_, _ = deps.Platform.ManageWindow(ctx, platform.WindowManageRequest{
				Action: "focus",
				Handle: in.WindowHandle,
			})
			time.Sleep(60 * time.Millisecond)
		}
		el, err := findUIElement(ctx, deps.Platform, in.WindowHandle, in.Name, in.ControlType)
		if err != nil {
			return uiClickOutput{}, err
		}
		act := strings.ToLower(strings.TrimSpace(in.Action))
		if act == "" {
			act = "click"
		}
		switch act {
		case "click", "double_click", "right_click":
		default:
			return uiClickOutput{}, fmt.Errorf("unsupported ui_click action %q (use click, double_click, or right_click)", in.Action)
		}
		if err := deps.Platform.MouseAction(ctx, platform.MouseActionRequest{
			Action: act,
			X:      el.CenterX,
			Y:      el.CenterY,
		}); err != nil {
			return uiClickOutput{}, err
		}
		wt, wh, wp := activeWindowSnapshot(ctx, deps.Platform)
		return uiClickOutput{Element: el, Action: act, Status: "done", ActiveWindowTitle: wt, ActiveWindowHandle: wh, ActiveProcess: wp}, nil
	})
}

func findUIElement(ctx context.Context, plat platform.Platform, hwnd uint64, name, controlType string) (platform.UIElement, error) {
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return platform.UIElement{}, errors.New("element name is required")
	}
	ctype := strings.ToLower(strings.TrimSpace(controlType))

	// First search interactive controls (fast and high signal), then fall back to all controls.
	for _, interOnly := range []bool{true, false} {
		elems, _, err := plat.InspectUI(ctx, platform.UIInspectOptions{
			WindowHandle:    hwnd,
			MaxElements:     80,
			InteractiveOnly: interOnly,
			Query:           name,
		})
		if err != nil {
			return platform.UIElement{}, err
		}
		bestScore := -1
		var best platform.UIElement
		for _, el := range elems {
			if ctype != "" && !strings.EqualFold(el.ControlType, ctype) {
				continue
			}
			score := 0
			nLow := strings.ToLower(strings.TrimSpace(el.Name))
			aLow := strings.ToLower(strings.TrimSpace(el.AutomationID))
			if nLow == target || aLow == target {
				score += 100
			} else if strings.HasPrefix(nLow, target) || strings.HasPrefix(aLow, target) {
				score += 50
			} else {
				score += 10
			}
			if el.Enabled {
				score += 20
			}
			if score > bestScore {
				bestScore = score
				best = el
			}
		}
		if bestScore >= 0 {
			return best, nil
		}
	}
	return platform.UIElement{}, fmt.Errorf("no UI element found matching %q", name)
}


func guiStepLabel(kind, name, key string) string {
	switch kind {
	case "move":
		return "Moviendo cursor..."
	case "click":
		return "Haciendo clic..."
	case "double_click":
		return "Doble clic..."
	case "right_click":
		return "Clic derecho..."
	case "middle_click":
		return "Clic central..."
	case "drag":
		return "Arrastrando..."
	case "scroll":
		return "Haciendo scroll..."
	case "ui_click":
		if strings.TrimSpace(name) != "" {
			return "Clic en " + strings.TrimSpace(name)
		}
		return "Haciendo clic..."
	case "ui_wait":
		if strings.TrimSpace(name) != "" {
			return "Esperando " + strings.TrimSpace(name)
		}
		return "Esperando..."
	case "focus_window":
		return "Enfocando ventana..."
	case "paste_text":
		return "Pegando texto..."
	case "type_text":
		return "Escribiendo..."
	case "key_press":
		if strings.TrimSpace(key) != "" {
			return "Tecla " + strings.TrimSpace(key)
		}
		return "Presionando tecla..."
	case "key_combo":
		return "Atajo de teclado..."
	default:
		return "Ejecutando " + kind + "..."
	}
}