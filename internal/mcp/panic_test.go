package mcp_test

import (
	"context"
	"net/http"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/reasons"
)

// panicking is a broker whose calls panic.
type panicking struct{ fakeBroker }

func (*panicking) Tools(context.Context, connectors.Caller) []*sdk.Tool { panic("a list that panics") }

// A tool that panics answers its caller with an error and nothing else: the
// server goes on serving the same session.
func TestAPanicInAToolEndsOnlyItsCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cs := serveWith(t, &panicking{}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("a route that panics") }), "")
	for range 2 {
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "propose_plan", Arguments: map[string]any{"action": "stop", "target": "sales"}})
		if err != nil || !res.IsError || res.Content[0].(*sdk.TextContent).Text != reasons.Msg(reasons.MsgServerError) {
			t.Fatalf("the call answers %+v, %v", res, err)
		}
	}
	if _, err := cs.ListTools(ctx, nil); err == nil {
		t.Error("a list that panics answers no error")
	}
	if err := cs.Ping(ctx, nil); err != nil {
		t.Errorf("the session ended: %v", err)
	}
}
