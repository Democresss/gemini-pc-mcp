package gui

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"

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

// Register adds all screen vision, mouse, keyboard, and UI automation tools.
func Register(srv *mcp.Server, deps tools.Dependencies) {
	state := &captureState{}
	registerScreenInfo(srv, deps)
	registerScreenCapture(srv, deps, state)
	registerMouseAction(srv, deps, state)
	registerKeyboardAction(srv, deps)
	registerUIInspect(srv, deps)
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

		metaBytes, _ := json.Marshal(res)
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

type mouseActionOutput struct {
	Action    string `json:"action"`
	PhysicalX int    `json:"physical_x"`
	PhysicalY int    `json:"physical_y"`
	Status    string `json:"status"`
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
		return mouseActionOutput{
			Action:    in.Action,
			PhysicalX: px,
			PhysicalY: py,
			Status:    "ok",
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
	Action string `json:"action"`
	Status string `json:"status"`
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
		return keyboardActionOutput{Action: in.Action, Status: "ok"}, nil
	})
}

type uiInspectInput struct {
	WindowHandle uint64 `json:"window_handle,omitempty" jsonschema:"Optional window handle to inspect (default: currently active foreground window)"`
	MaxDepth     int    `json:"max_depth,omitempty" jsonschema:"Maximum accessibility tree depth (default 4, max 8)"`
	MaxElements  int    `json:"max_elements,omitempty" jsonschema:"Maximum elements to return (default 120, max 300)"`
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
		Description: "Inspect the Windows UI Automation accessibility tree of the active or target window, returning interactive UI elements (buttons, inputs, menus, tabs) with their names, roles, and exact physical center_x/center_y coordinates for accurate clicking.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Inspect UI Accessibility Tree",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in uiInspectInput) (uiInspectOutput, error) {
		elems, title, err := deps.Platform.InspectUI(ctx, in.WindowHandle, in.MaxDepth, in.MaxElements)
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
