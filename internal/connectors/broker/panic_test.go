package broker

import (
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A panic in one of the calls a broker makes side by side is that call's
// error: out of its goroutine it would end the whole gateway.
func TestAPanicInOneOfManyCallsIsItsError(t *testing.T) {
	t.Parallel()
	n := &narrowing{parallel: 2, call: func(context.Context, json.RawMessage) (*sdk.CallToolResult, error) { panic("an answer it cannot read") }}
	for _, r := range n.ask(context.Background(), make([]window, 3)) {
		if r.err == nil && !r.skipped {
			t.Errorf("a call that panicked answers %+v", r)
		}
	}
	func() {
		defer caught("list tools", nil)
		panic("a list it cannot read")
	}()
}
