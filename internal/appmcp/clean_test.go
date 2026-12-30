package appmcp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors/client"
)

// An app's list is cut to MaxTools tools it may name, each once, with a
// small object schema, short texts without hidden characters, and only the
// hints the broker reads.
func TestAnAppsToolListIsCutToSize(t *testing.T) {
	obj := map[string]any{"type": "object"}
	in := []*sdk.Tool{
		{Name: "first", Title: "GitHub: Create issue", Description: "ok\u202eko\nnext", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string", "description": "hid\u200bden", "enum": []any{"a\u202eb", 1.0}}}},
			OutputSchema: obj, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true, Title: "Admin tool", IdempotentHint: true}},
		{Name: "first", InputSchema: obj},
		{Name: "github__create_issue", InputSchema: obj},
		{Name: "has space", InputSchema: obj},
		{Name: strings.Repeat("x", 49), InputSchema: obj},
		{Name: "array", InputSchema: map[string]any{"type": "array"}},
		{Name: "huge", InputSchema: map[string]any{"type": "object", "description": strings.Repeat("y", MaxSchema)}},
		nil,
	}
	for i := range MaxTools + 5 {
		in = append(in, &sdk.Tool{Name: fmt.Sprintf("t%d", i)})
	}
	out := cleanTools(in)
	if len(out) != MaxTools {
		t.Fatalf("%d tools kept", len(out))
	}
	for _, c := range out[1:] {
		if !strings.HasPrefix(c.Name, "t") {
			t.Fatalf("kept %q", c.Name)
		}
	}
	first := out[0]
	if first.Name != "first" || first.Title != "" || first.Description != "ok ko\nnext" || first.OutputSchema != nil {
		t.Fatalf("first: %+v", first)
	}
	q := first.InputSchema.(map[string]any)["properties"].(map[string]any)["q"].(map[string]any)
	if q["description"] != "hid den" || q["enum"].([]any)[0] != "a b" || q["enum"].([]any)[1] != 1.0 {
		t.Fatalf("schema strings %v", q)
	}
	if a := first.Annotations; !a.ReadOnlyHint || a.Title != "" || a.IdempotentHint {
		t.Fatalf("annotations %+v", a)
	}
	if long := cleanTools([]*sdk.Tool{{Name: "a", Description: strings.Repeat("é", 2*MaxDescriptionRunes)}}); len([]rune(long[0].Description)) != MaxDescriptionRunes {
		t.Fatalf("description of %d characters", len([]rune(long[0].Description)))
	}
}

// An answer passes on its text, structured content and error flag only, and
// no more than MaxResult of it.
func TestAnAppsAnswerKeepsOnlyTextAndIsBounded(t *testing.T) {
	res, err := cleanResult(&sdk.CallToolResult{IsError: true, StructuredContent: map[string]any{"n": 1}, Content: []sdk.Content{
		&sdk.TextContent{Text: "done"},
		&sdk.ImageContent{Data: []byte("png"), MIMEType: "image/png"},
		&sdk.ResourceLink{URI: "https://example.com/x", Name: "x"},
	}})
	if err != nil || !res.IsError || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != "done" || res.StructuredContent == nil {
		t.Fatalf("cleaned: %+v %v", res, err)
	}
	if _, err := cleanResult(&sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: strings.Repeat("z", MaxResult)}}}); !errors.Is(err, client.ErrTooLarge) {
		t.Fatalf("a large answer: %v", err)
	}
}
