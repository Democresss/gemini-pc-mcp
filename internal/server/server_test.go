package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/auth"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/config"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/policy"
	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

func TestMCPToolsAndLoopbackIsolation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Policy.AuditLogPath = ""

	pol, err := policy.New(cfg.Policy)
	if err != nil {
		t.Fatalf("policy.New: %v", err)
	}
	defer pol.Close()

	mcpSrv := NewMCPServer(tools.Dependencies{
		Policy:    pol,
		Platform:  platform.New(),
		Transport: "http",
	})

	store, _ := auth.NewStore("")
	authSrv, err := auth.NewServer(auth.Options{
		Config:        cfg.Auth,
		PolicyProfile: cfg.Policy.Profile,
		Store:         store,
	})
	if err != nil {
		t.Fatalf("auth.NewServer: %v", err)
	}

	// Verify /ui blocks proxied (tunneled) requests with 403.
	ts := httptest.NewServer(NewHTTPHandler(mcpSrv, authSrv, pol))
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/ui", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /ui proxied: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for proxied /ui, got %d", resp.StatusCode)
	}

	// Direct loopback /ui succeeds.
	resp, err = http.Get(ts.URL + "/ui")
	if err != nil {
		t.Fatalf("GET /ui direct: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for direct loopback /ui, got %d", resp.StatusCode)
	}

	// In-memory MCP client/server session test covering tools & resources.
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := mcpSrv.Connect(ctx, st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer session.Close()

	// List tools (Phase 1 + Phase 2 = 25 tools).
	listRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(listRes.Tools) < 24 {
		t.Fatalf("expected >= 24 Phase 1+2 tools, got %d", len(listRes.Tools))
	}

	// Test screen_info & screen_capture (native Windows GDI JPEG).
	dispRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "screen_info",
		Arguments: map[string]any{},
	})
	if err != nil || dispRes.IsError {
		t.Fatalf("screen_info failed: err=%v res=%+v", err, dispRes)
	}

	capRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "screen_capture",
		Arguments: map[string]any{"max_width": 640, "quality": 60},
	})
	if err != nil || capRes.IsError {
		t.Fatalf("screen_capture failed: err=%v res=%+v", err, capRes)
	}
	if len(capRes.Content) < 2 {
		t.Fatalf("expected ImageContent + TextContent from screen_capture, got %d items", len(capRes.Content))
	}

	// Test window_list.
	winRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "window_list",
		Arguments: map[string]any{},
	})
	if err != nil || winRes.IsError {
		t.Fatalf("window_list failed: err=%v res=%+v", err, winRes)
	}

	// Test interactive shell session lifecycle.
	startRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shell_session_start",
		Arguments: map[string]any{"shell": "cmd"},
	})
	if err != nil || startRes.IsError {
		t.Fatalf("shell_session_start failed: err=%v res=%+v", err, startRes)
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	bStart, _ := json.Marshal(startRes.StructuredContent)
	_ = json.Unmarshal(bStart, &started)
	if started.SessionID == "" {
		t.Fatalf("empty session_id: %s", string(bStart))
	}
	sendRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shell_session_send",
		Arguments: map[string]any{"session_id": started.SessionID, "input": "echo phase2-session-ok", "wait_ms": 600},
	})
	if err != nil || sendRes.IsError {
		t.Fatalf("shell_session_send failed: err=%v res=%+v", err, sendRes)
	}
	bSend, _ := json.Marshal(sendRes.StructuredContent)
	if !strings.Contains(string(bSend), "phase2-session-ok") {
		t.Fatalf("expected phase2-session-ok in session output, got %s", string(bSend))
	}
	if closeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shell_session_close",
		Arguments: map[string]any{"session_id": started.SessionID},
	}); err != nil || closeRes.IsError {
		t.Fatalf("shell_session_close failed: err=%v res=%+v", err, closeRes)
	}

	// Test fs_write -> fs_edit -> fs_read roundtrip.
	tmpFile := filepath.Join(t.TempDir(), "hello.txt")
	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "fs_write",
		Arguments: map[string]any{"path": tmpFile, "content": "hello world\nsecond line\n"},
	}); err != nil || res.IsError {
		t.Fatalf("fs_write failed: err=%v res=%+v", err, res)
	}

	if res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "fs_edit",
		Arguments: map[string]any{"path": tmpFile, "old_text": "world", "new_text": "gemini"},
	}); err != nil || res.IsError {
		t.Fatalf("fs_edit failed: err=%v res=%+v", err, res)
	}

	readRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "fs_read",
		Arguments: map[string]any{"path": tmpFile},
	})
	if err != nil || readRes.IsError {
		t.Fatalf("fs_read failed: err=%v res=%+v", err, readRes)
	}
	raw, _ := json.Marshal(readRes.StructuredContent)
	if !strings.Contains(string(raw), "hello gemini") {
		t.Fatalf("expected edited content, got %s", string(raw))
	}

	// Test fs_read returning native ImageContent for PNG files.
	tmpImg := filepath.Join(t.TempDir(), "dot.png")
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err := os.WriteFile(tmpImg, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}
	imgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "fs_read",
		Arguments: map[string]any{"path": tmpImg},
	})
	if err != nil || imgRes.IsError {
		t.Fatalf("fs_read image failed: err=%v res=%+v", err, imgRes)
	}
	if len(imgRes.Content) < 2 {
		t.Fatalf("expected ImageContent + TextContent from fs_read(png), got %d items", len(imgRes.Content))
	}

	// Test shell_exec.
	shRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shell_exec",
		Arguments: map[string]any{"command": "echo gemini-pc-mcp-ok"},
	})
	if err != nil || shRes.IsError {
		t.Fatalf("shell_exec failed: err=%v res=%+v", err, shRes)
	}
	shRaw, _ := json.Marshal(shRes.StructuredContent)
	if !strings.Contains(string(shRaw), "gemini-pc-mcp-ok") {
		t.Fatalf("unexpected shell_exec output: %s", string(shRaw))
	}

	// Test system_info.
	sysRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "system_info",
		Arguments: map[string]any{},
	})
	if err != nil || sysRes.IsError {
		t.Fatalf("system_info failed: err=%v res=%+v", err, sysRes)
	}
}
