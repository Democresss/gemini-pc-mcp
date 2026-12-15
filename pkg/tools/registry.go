package tools

import (
	"context"
	"encoding/json"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/policy"
)

// Dependencies bundles shared runtime services injected into every tool pack.
type Dependencies struct {
	Policy     *policy.Engine
	Platform   platform.Platform
	Transport  string // "http" or "stdio"
	PublicURL  string // optional external HTTPS base URL (used for icon URLs)
	OnActivity func(toolName, label string)
}

// IsGUITool reports whether a tool performs active screen/GUI computer use.
func IsGUITool(name string) bool {
	switch name {
	case "screen_capture", "mouse_action", "keyboard_action", "gui_batch",
		"ui_inspect", "ui_click", "window_manage", "app_launch":
		return true
	default:
		return false
	}
}

func activityLabel(tool *mcp.Tool) string {
	switch tool.Name {
	case "screen_capture":
		return "Gemini · Viewing screen"
	case "screen_info":
		return "Gemini · Checking displays"
	case "mouse_action":
		return "Gemini · Moving mouse"
	case "keyboard_action":
		return "Gemini · Typing / key input"
	case "gui_batch":
		return "Gemini · Running GUI sequence"
	case "ui_inspect":
		return "Gemini · Inspecting UI"
	case "ui_click":
		return "Gemini · Clicking UI element"
	case "window_list":
		return "Gemini · Checking windows"
	case "window_manage":
		return "Gemini · Managing window"
	case "app_launch":
		return "Gemini · Opening app"
	case "shell_exec":
		return "Gemini · Running command"
	case "shell_session_start", "shell_session_send", "shell_session_close":
		return "Gemini · Interactive terminal"
	case "fs_read", "fs_write", "fs_edit", "fs_list", "fs_search", "fs_manage":
		return "Gemini · Working with files"
	case "clipboard_get", "clipboard_set":
		return "Gemini · Using clipboard"
	case "notify":
		return "Gemini · Sending notification"
	case "media_control":
		return "Gemini · Adjusting media"
	default:
		if tool.Title != "" {
			return "Gemini · " + tool.Title
		}
		return "Gemini · " + tool.Name
	}
}

// BoolPtr returns a pointer to b (convenience for ToolAnnotations.DestructiveHint / OpenWorldHint).
func BoolPtr(b bool) *bool { return &b }

// Register adds a typed MCP tool wrapped with policy enforcement and structured audit logging.
func Register[In, Out any](
	srv *mcp.Server,
	deps Dependencies,
	tool *mcp.Tool,
	handler func(ctx context.Context, input In) (Out, error),
) {
	readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint

	mcp.AddTool(srv, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		start := time.Now()

		clientID := "local-stdio"
		if ti := mcpauth.TokenInfoFromContext(ctx); ti != nil && ti.UserID != "" {
			clientID = ti.UserID
		}

		argsSummary := ""
		if b, err := json.Marshal(input); err == nil {
			argsSummary = string(b)
		}

		if err := deps.Policy.CheckTool(tool.Name, readOnly); err != nil {
			deps.Policy.RecordAudit(policy.AuditEvent{
				ClientID:   clientID,
				Transport:  deps.Transport,
				Tool:       tool.Name,
				Args:       argsSummary,
				DurationMs: time.Since(start).Milliseconds(),
				OK:         false,
				Error:      err.Error(),
			})
			return nil, zero, err
		}

		if deps.OnActivity != nil {
			deps.OnActivity(tool.Name, activityLabel(tool))
		}

		out, err := handler(ctx, input)
		ev := policy.AuditEvent{
			ClientID:   clientID,
			Transport:  deps.Transport,
			Tool:       tool.Name,
			Args:       argsSummary,
			DurationMs: time.Since(start).Milliseconds(),
			OK:         err == nil,
		}
		if err != nil {
			ev.Error = err.Error()
		}
		deps.Policy.RecordAudit(ev)
		return nil, out, err
	})
}

// RegisterRaw adds a typed MCP tool that returns a full *mcp.CallToolResult (e.g. ImageContent + TextContent),
// still wrapped with policy enforcement, kill-switch, rate limiting, and audit logging.
func RegisterRaw[In any](
	srv *mcp.Server,
	deps Dependencies,
	tool *mcp.Tool,
	handler func(ctx context.Context, input In) (*mcp.CallToolResult, error),
) {
	readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint

	mcp.AddTool(srv, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
		start := time.Now()

		clientID := "local-stdio"
		if ti := mcpauth.TokenInfoFromContext(ctx); ti != nil && ti.UserID != "" {
			clientID = ti.UserID
		}

		argsSummary := ""
		if b, err := json.Marshal(input); err == nil {
			argsSummary = string(b)
		}

		if err := deps.Policy.CheckTool(tool.Name, readOnly); err != nil {
			deps.Policy.RecordAudit(policy.AuditEvent{
				ClientID:   clientID,
				Transport:  deps.Transport,
				Tool:       tool.Name,
				Args:       argsSummary,
				DurationMs: time.Since(start).Milliseconds(),
				OK:         false,
				Error:      err.Error(),
			})
			return nil, nil, err
		}

		if deps.OnActivity != nil {
			deps.OnActivity(tool.Name, activityLabel(tool))
		}

		res, err := handler(ctx, input)
		ev := policy.AuditEvent{
			ClientID:   clientID,
			Transport:  deps.Transport,
			Tool:       tool.Name,
			Args:       argsSummary,
			DurationMs: time.Since(start).Milliseconds(),
			OK:         err == nil,
		}
		if err != nil {
			ev.Error = err.Error()
		}
		deps.Policy.RecordAudit(ev)
		return res, nil, err
	})
}
