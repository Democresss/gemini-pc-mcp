package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/internal/config"
)

const maxBatchCalls = 20

type batchCallInput struct {
	Tool string         `json:"tool" jsonschema:"Tool name to call"`
	Args map[string]any `json:"args,omitempty" jsonschema:"Arguments object for that tool"`
}

type batchInput struct {
	Calls       []batchCallInput `json:"calls" jsonschema:"Ordered list of tool calls to run in one request (max 20); never include batch itself"`
	StopOnError bool             `json:"stop_on_error,omitempty" jsonschema:"Stop at the first failed call instead of continuing"`
}

type batchCallResult struct {
	Tool   string          `json:"tool"`
	OK     bool            `json:"ok"`
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type batchOutput struct {
	Results []batchCallResult `json:"results"`
}

// RegisterBatch adds the batch meta-tool that runs multiple registered tool calls in one MCP request,
// collapsing several model roundtrips (and their repeated context cost) into one.
func RegisterBatch(srv *mcp.Server, deps Dependencies) {
	// In readonly mode every callable sub-tool is read-only (enforced per subcall), so expose batch
	// as read-only there. In other profiles it stays a write tool so approval prompts still fire.
	readOnlyMode := deps.Policy != nil && deps.Policy.Profile() == config.ProfileReadOnly
	RegisterRaw(srv, deps, &mcp.Tool{
		Name:  "batch",
		Title: "Run Multiple Tools in One Call",
		Description: "Run several tool calls sequentially in one request and return each result. " +
			"Use this to combine independent steps (for example fs_list + fs_read, window_list + ui_inspect, " +
			"or several file edits) into one turn instead of separate model roundtrips, which saves quota and latency. " +
			"Each entry is {\"tool\": \"<name>\", \"args\": {...}} matching that tool's input schema. " +
			"Failures are reported per call unless stop_on_error=true. Do not nest batch inside batch.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    readOnlyMode,
			DestructiveHint: BoolPtr(!readOnlyMode),
			OpenWorldHint:   BoolPtr(true),
		},
	}, func(ctx context.Context, in batchInput) (*mcp.CallToolResult, error) {
		if len(in.Calls) == 0 {
			return nil, errors.New("calls list must not be empty")
		}
		if len(in.Calls) > maxBatchCalls {
			return nil, fmt.Errorf("calls list exceeds maximum of %d calls", maxBatchCalls)
		}
		// Validate every entry before running any of them so malformed trailing entries
		// never discard the results of earlier side-effecting calls.
		for i, call := range in.Calls {
			name := strings.TrimSpace(call.Tool)
			if name == "" {
				return nil, fmt.Errorf("call %d needs a tool name", i+1)
			}
			if name == "batch" {
				return nil, errors.New("batch cannot be nested inside batch")
			}
		}

		out := batchOutput{Results: make([]batchCallResult, 0, len(in.Calls))}
		var images []mcp.Content

		for _, call := range in.Calls {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}

			name := strings.TrimSpace(call.Tool)

			res, found, err := deps.Registry.invoke(ctx, name, call.Args)
			if !found {
				err = fmt.Errorf("unknown or unavailable tool %q", name)
			}

			item := batchCallResult{Tool: name}
			if err != nil {
				item.Error = err.Error()
			} else {
				item.OK = true
				var texts []string
				if res != nil {
					for _, c := range res.Content {
						switch tc := c.(type) {
						case *mcp.TextContent:
							texts = append(texts, tc.Text)
						case *mcp.ImageContent:
							cp := *tc
							images = append(images, &cp)
						}
					}
				}
				if res != nil && res.IsError {
					item.OK = false
					item.Error = strings.Join(texts, "\n")
				}
				switch {
				case !item.OK:
				case len(texts) == 1 && json.Valid([]byte(texts[0])):
					item.Output = json.RawMessage(texts[0])
				case len(texts) > 0:
					if b, mErr := json.Marshal(strings.Join(texts, "\n")); mErr == nil {
						item.Output = b
					}
				}
			}

			out.Results = append(out.Results, item)
			if !item.OK && in.StopOnError {
				break
			}
		}

		b, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		content := []mcp.Content{&mcp.TextContent{Text: string(b)}}
		content = append(content, images...)
		return &mcp.CallToolResult{
			Content:           content,
			StructuredContent: json.RawMessage(b),
		}, nil
	})
}
