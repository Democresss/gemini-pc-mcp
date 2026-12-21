package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/platform"
	"github.com/Waddah0-0/gemini-pc-mcp/internal/policy"
)

// Dependencies bundles shared runtime services injected into every tool pack.
type Dependencies struct {
	Policy        *policy.Engine
	Platform      platform.Platform
	Transport     string        // "http" or "stdio"
	PublicURL     string        // optional external HTTPS base URL (used for icon URLs)
	PublicURLFunc func() string // optional live getter updated when tunnel starts
	OnActivity    func(toolName, label string)
	Registry      *Registry // populated by Register, used by the batch tool
}

// ToolInvoker executes a registered tool with decoded JSON-style arguments.
type ToolInvoker func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error)

type registeredTool struct {
	invoker  ToolInvoker
	readOnly bool
}

// Registry maps tool names to their policy-wrapped invokers so meta-tools can dispatch calls.
type Registry struct {
	mu       sync.RWMutex
	invokers map[string]registeredTool
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{invokers: make(map[string]registeredTool)}
}

func (r *Registry) add(name string, readOnly bool, inv ToolInvoker) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.invokers[name] = registeredTool{invoker: inv, readOnly: readOnly}
	r.mu.Unlock()
}

// invoke runs a registered tool by name. found is false when the tool is not registered
// (unknown name or hidden by the active policy profile). When readOnlyOnly is true,
// non-read-only tools are rejected before execution.
func (r *Registry) invoke(ctx context.Context, name string, args map[string]any, readOnlyOnly bool) (res *mcp.CallToolResult, found bool, err error) {
	if r == nil {
		return nil, false, nil
	}
	r.mu.RLock()
	entry, ok := r.invokers[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	if readOnlyOnly && !entry.readOnly {
		return nil, true, fmt.Errorf("tool %q is not read-only; use batch for write or exec tools", name)
	}
	res, err = entry.invoker(ctx, args)
	return res, true, err
}

// guiSeqMu serializes all GUI/browser tool calls so parallel client calls never race.
var guiSeqMu sync.Mutex

// completionChimeMu debounces a crisp water-drop sound so it plays once when a burst of MCP tool calls finishes.
var (
	completionChimeMu    sync.Mutex
	completionChimeTimer *time.Timer
)

func scheduleCompletionWaterDrop(toolName string) {
	if testing.Testing() || toolName == "sound_play" {
		return
	}
	completionChimeMu.Lock()
	defer completionChimeMu.Unlock()
	if completionChimeTimer != nil {
		completionChimeTimer.Stop()
	}
	completionChimeTimer = time.AfterFunc(2200*time.Millisecond, func() {
		_ = platform.PlaySoundEffect("double_drop")
	})
}

// IsActiveInputTool reports whether a tool moves the cursor, sends keystrokes, or steals window focus.
func IsActiveInputTool(name string) bool {
	switch name {
	case "mouse_action", "keyboard_action", "gui_batch", "ui_click", "chat_send_verify", "browser_switch_tab", "browser_navigate":
		return true
	default:
		return false
	}
}

// IsGUITool reports whether a tool performs active screen/GUI computer use.
func IsGUITool(name string) bool {
	switch name {
	case "screen_capture", "mouse_action", "keyboard_action", "gui_batch",
		"ui_inspect", "ui_click", "ui_watch", "chat_send_verify", "window_manage", "app_launch", "browser_tabs", "browser_switch_tab", "page_read", "browser_navigate":
		return true
	default:
		return false
	}
}

func truncLabel(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

func detailedActivityLabel(tool *mcp.Tool, argsJSON string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(argsJSON), &m)
	str := func(k string) string {
		if v, ok := m[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	switch tool.Name {
	case "shell_exec":
		return "Gemini · Ejecutando comando"
	case "shell_session_start", "shell_session_send", "shell_session_close":
		return "Gemini · Terminal interactiva"
	case "fs_read":
		if p := str("path"); p != "" {
			return "Gemini · Leyendo " + filepath.Base(p)
		}
		return "Gemini · Leyendo archivo"
	case "fs_write":
		if p := str("path"); p != "" {
			return "Gemini · Guardando " + filepath.Base(p)
		}
		return "Gemini · Guardando archivo"
	case "fs_edit":
		if p := str("path"); p != "" {
			return "Gemini · Editando " + filepath.Base(p)
		}
		return "Gemini · Editando archivo"
	case "fs_list", "fs_search":
		return "Gemini · Buscando archivos"
	case "fs_manage":
		return "Gemini · Organizando archivos"
	case "browser_tabs":
		return "Gemini · Revisando pestañas"
	case "browser_switch_tab":
		if t := str("title_contains"); t != "" {
			return "Gemini · Pestaña: " + truncLabel(t, 22)
		}
		return "Gemini · Cambiando pestaña"
	case "page_read":
		return "Gemini · Leyendo página"
	case "ui_watch":
		return "Gemini · Observando cambios en vivo"
	case "chat_send_verify":
		return "Gemini · Enviando y verificando chat"
	case "browser_cdp_tabs", "browser_cdp_eval":
		return "Gemini · Segundo plano (CDP)"
	case "social_latest_videos":
		return "Gemini · Buscando últimos videos"
	case "social_accounts":
		return "Gemini · Revisando cuentas sociales"
	case "social_stage_media":
		return "Gemini · Preparando enlace temporal"
	case "social_publish":
		return "Gemini · Publicando en redes"
	case "project_map", "code_outline", "git_summary":
		return "Gemini · Analizando código local"
	case "browser_navigate":
		return "Gemini · Abriendo página"
	case "ui_click":
		return "Gemini · Haciendo clic"
	case "gui_batch":
		if arr, ok := m["actions"].([]any); ok {
			return fmt.Sprintf("Gemini · Automatizando (%d pasos)", len(arr))
		}
		return "Gemini · Automatizando interfaz"
	case "window_list", "window_manage":
		return "Gemini · Gestionando ventanas"
	case "app_launch":
		return "Gemini · Abriendo aplicación"
	case "screen_capture":
		return "Gemini · Viendo pantalla"
	case "ui_inspect":
		return "Gemini · Analizando ventana"
	case "keyboard_action":
		return "Gemini · Escribiendo"
	case "mouse_action":
		return "Gemini · Moviendo cursor"
	case "system_info":
		return "Gemini · Revisando sistema"
	case "sound_play":
		return "Gemini · Sonido de aviso"
	default:
		return "Gemini · Trabajando"
	}
}

func activityLabel(tool *mcp.Tool) string {
	switch tool.Name {
	case "screen_capture":
		return "Viendo pantalla..."
	case "screen_info":
		return "Revisando monitores..."
	case "mouse_action":
		return "Moviendo mouse..."
	case "keyboard_action":
		return "Escribiendo..."
	case "gui_batch":
		return "Ejecutando acciones..."
	case "batch":
		return "Ejecutando lote..."
	case "batch_read":
		return "Leyendo datos..."
	case "ui_inspect":
		return "Inspeccionando UI..."
	case "ui_click":
		return "Haciendo clic..."
	case "window_list":
		return "Revisando ventanas..."
	case "window_manage":
		return "Organizando ventana..."
	case "browser_tabs":
		return "Revisando pestañas..."
	case "browser_switch_tab":
		return "Cambiando pestaña..."
	case "page_read":
		return "Leyendo página..."
	case "browser_navigate":
		return "Navegando..."
	case "chat_send_verify":
		return "Enviando mensaje..."
	case "app_launch":
		return "Abriendo app..."
	case "shell_exec":
		return "Ejecutando comando..."
	case "shell_session_start", "shell_session_send", "shell_session_close":
		return "Terminal activa..."
	case "fs_read", "fs_write", "fs_edit", "fs_list", "fs_search", "fs_manage":
		return "Editando archivos..."
	case "clipboard_get", "clipboard_set":
		return "Usando portapapeles..."
	case "notify":
		return "Notificación..."
	case "media_control":
		return "Controlando audio..."
	default:
		if tool.Title != "" {
			return tool.Title
		}
		return tool.Name
	}
}

// BoolPtr returns a pointer to b (convenience for ToolAnnotations.DestructiveHint / OpenWorldHint).
func BoolPtr(b bool) *bool { return &b }

// stripDuplicateTitle removes the duplicated annotations.title (top-level Tool.Title wins per MCP spec)
// so tools/list carries every label once.
func stripDuplicateTitle(tool *mcp.Tool) *mcp.Tool {
	t := *tool
	if t.Annotations != nil {
		a := *t.Annotations
		a.Title = ""
		t.Annotations = &a
	}
	return &t
}

func clientIDFromContext(ctx context.Context) string {
	if ti := mcpauth.TokenInfoFromContext(ctx); ti != nil && ti.UserID != "" {
		return ti.UserID
	}
	return "local-stdio"
}

// decodeInvoker adapts a typed handler to raw map arguments for Registry dispatch.
// It mirrors the MCP SDK's typed input path (including JSON Schema validation of required
// fields) so subcalls dispatched by batch reject invalid arguments the same way direct calls do.
func decodeInvoker[In any](name string, run func(context.Context, In) (*mcp.CallToolResult, error)) ToolInvoker {
	rt := reflect.TypeFor[In]()
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	var resolved *jsonschema.Resolved
	var schemaErr error
	if rt != reflect.TypeFor[any]() {
		var schema *jsonschema.Schema
		schema, schemaErr = jsonschema.ForType(rt, &jsonschema.ForOptions{})
		if schemaErr == nil && schema != nil {
			resolved, schemaErr = schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
		}
	}

	return func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
		if schemaErr != nil {
			return nil, fmt.Errorf("invalid schema for %s: %w", name, schemaErr)
		}
		if args == nil {
			args = map[string]any{}
		}
		b, err := json.Marshal(args)
		if err != nil {
			return nil, fmt.Errorf("encode arguments for %s: %w", name, err)
		}
		if resolved != nil {
			var normalized any
			if err := json.Unmarshal(b, &normalized); err != nil {
				return nil, fmt.Errorf("invalid arguments for %s: %w", name, err)
			}
			if err := resolved.Validate(normalized); err != nil {
				return nil, fmt.Errorf("validating arguments for %s: %w", name, err)
			}
		}
		var input In
		if len(args) > 0 {
			if err := json.Unmarshal(b, &input); err != nil {
				return nil, fmt.Errorf("invalid arguments for %s: %w", name, err)
			}
		}
		return run(ctx, input)
	}
}

// Register adds a typed MCP tool wrapped with policy enforcement and structured audit logging.
// It omits outputSchema from tools/list (Gemini never uses it) and still returns both text JSON
// content and structured content.
func Register[In, Out any](
	srv *mcp.Server,
	deps Dependencies,
	tool *mcp.Tool,
	handler func(ctx context.Context, input In) (Out, error),
) {
	readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
	if deps.Policy != nil && !deps.Policy.ToolAllowed(tool.Name, readOnly) {
		return
	}

	invoke := func(ctx context.Context, input In) (*mcp.CallToolResult, error) {
		start := time.Now()
		clientID := clientIDFromContext(ctx)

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
			return nil, err
		}

		if IsGUITool(tool.Name) {
			guiSeqMu.Lock()
			defer guiSeqMu.Unlock()
			if IsActiveInputTool(tool.Name) {
				if waited, stillActive := platform.WaitForUserIdle(ctx, 1200, 3500); waited > 0 {
					fmt.Printf("[%s] [IDLE-GUARD] Esperó %dms a usuario (activo=%v) antes de %s\n", time.Now().Format("15:04:05"), waited, stillActive, tool.Name)
				}
			}
		}

		lbl := detailedActivityLabel(tool, argsSummary)
		if deps.OnActivity != nil {
			fmt.Printf("[%s] [INICIO] %s\n", time.Now().Format("15:04:05"), lbl)
			deps.OnActivity(tool.Name, lbl)
		}

		out, err := handler(ctx, input)
		if deps.OnActivity != nil {
			if err != nil {
				fmt.Printf("[%s] [ERROR %dms] %s\n", time.Now().Format("15:04:05"), time.Since(start).Milliseconds(), lbl)
			} else {
				fmt.Printf("[%s] [OK %dms] %s\n", time.Now().Format("15:04:05"), time.Since(start).Milliseconds(), lbl)
			}
		}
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
		if err != nil {
			return nil, err
		}
		scheduleCompletionWaterDrop(tool.Name)

		b, err := json.Marshal(out)
		if err != nil {
			return nil, fmt.Errorf("marshaling output: %w", err)
		}
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: string(b)}},
			StructuredContent: json.RawMessage(b),
		}, nil
	}

	deps.Registry.add(tool.Name, readOnly, decodeInvoker(tool.Name, invoke))

	mcp.AddTool(srv, stripDuplicateTitle(tool), func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
		res, err := invoke(ctx, input)
		return res, nil, err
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
	if deps.Policy != nil && !deps.Policy.ToolAllowed(tool.Name, readOnly) {
		return
	}

	invoke := func(ctx context.Context, input In) (*mcp.CallToolResult, error) {
		start := time.Now()
		clientID := clientIDFromContext(ctx)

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
			return nil, err
		}

		if IsGUITool(tool.Name) {
			guiSeqMu.Lock()
			defer guiSeqMu.Unlock()
			if IsActiveInputTool(tool.Name) {
				if waited, stillActive := platform.WaitForUserIdle(ctx, 1200, 3500); waited > 0 {
					fmt.Printf("[%s] [IDLE-GUARD] Esperó %dms a usuario (activo=%v) antes de %s\n", time.Now().Format("15:04:05"), waited, stillActive, tool.Name)
				}
			}
		}

		lbl := detailedActivityLabel(tool, argsSummary)
		if deps.OnActivity != nil {
			fmt.Printf("[%s] [INICIO] %s\n", time.Now().Format("15:04:05"), lbl)
			deps.OnActivity(tool.Name, lbl)
		}

		res, err := handler(ctx, input)
		if deps.OnActivity != nil {
			if err != nil {
				fmt.Printf("[%s] [ERROR %dms] %s\n", time.Now().Format("15:04:05"), time.Since(start).Milliseconds(), lbl)
			} else {
				fmt.Printf("[%s] [OK %dms] %s\n", time.Now().Format("15:04:05"), time.Since(start).Milliseconds(), lbl)
			}
		}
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
		if err == nil {
			scheduleCompletionWaterDrop(tool.Name)
		}
		return res, err
	}

	deps.Registry.add(tool.Name, readOnly, decodeInvoker(tool.Name, invoke))

	mcp.AddTool(srv, stripDuplicateTitle(tool), func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
		res, err := invoke(ctx, input)
		return res, nil, err
	})
}
