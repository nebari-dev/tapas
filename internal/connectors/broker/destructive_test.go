package broker

import (
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// As the MCP spec reads the hints: a tool that says it only reads has
// nothing to undo, whatever its mode, and otherwise only an explicit
// destructiveHint false says it can be undone (openteams-ai/powershift#12).
func TestDestructiveFollowsTheSpecsDefaults(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	for _, c := range []struct {
		name string
		a    *sdk.ToolAnnotations
		want bool
	}{
		{"no hints", nil, true},
		{"empty hints", &sdk.ToolAnnotations{}, true},
		{"says destructive", &sdk.ToolAnnotations{DestructiveHint: &yes}, true},
		{"says not destructive", &sdk.ToolAnnotations{DestructiveHint: &no}, false},
		{"says it only reads", &sdk.ToolAnnotations{ReadOnlyHint: true}, false},
		{"says it only reads and is destructive", &sdk.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &yes}, false},
	} {
		if got := destructive(&sdk.Tool{Name: "t", Annotations: c.a}); got != c.want {
			t.Errorf("%s: destructive = %v, want %v", c.name, got, c.want)
		}
	}
}
