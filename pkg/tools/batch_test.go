package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRunBatchSkipsImagesOnErrorSubcall(t *testing.T) {
	reg := NewRegistry()
	reg.add("fail_with_image", true, func(_ context.Context, _ map[string]any) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{
				&mcp.TextContent{Text: "something broke"},
				&mcp.ImageContent{Data: []byte{1, 2, 3}, MIMEType: "image/png"},
			},
		}, nil
	})
	reg.add("ok_with_image", true, func(_ context.Context, _ map[string]any) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: `{"ok":true}`},
				&mcp.ImageContent{Data: []byte{4, 5, 6}, MIMEType: "image/png"},
			},
		}, nil
	})

	res, err := runBatch(context.Background(), reg, batchInput{
		Calls: []batchCallInput{
			{Tool: "fail_with_image"},
			{Tool: "ok_with_image"},
		},
	}, true)
	if err != nil {
		t.Fatalf("runBatch: %v", err)
	}

	var out batchOutput
	if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &out); err != nil {
		t.Fatalf("unmarshal batch output: %v", err)
	}
	if len(out.Results) != 2 || out.Results[0].OK || out.Results[0].Error != "something broke" || !out.Results[1].OK {
		t.Fatalf("unexpected batch results: %+v", out.Results)
	}

	imgCount := 0
	for _, c := range res.Content {
		if img, ok := c.(*mcp.ImageContent); ok {
			imgCount++
			if len(img.Data) != 3 || img.Data[0] != 4 {
				t.Fatalf("forwarded wrong image payload: %v", img.Data)
			}
		}
	}
	if imgCount != 1 {
		t.Fatalf("expected exactly 1 image (from ok_with_image only), got %d", imgCount)
	}
}
