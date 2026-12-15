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
	Policy    *policy.Engine
	Platform  platform.Platform
	Transport string // "http" or "stdio"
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
