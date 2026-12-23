package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A route that keeps writing (a log that follows a running container) is
// cut after maxResult bytes: the request is cancelled and the tool answers
// an error, instead of the gateway holding the whole stream in memory.
func TestCallStopsAnAnswerThatGrowsPastTheCap(t *testing.T) {
	chunk := []byte(strings.Repeat("y\n", 4096))
	var written int
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for r.Context().Err() == nil && written < 64*maxResult {
			n, err := w.Write(chunk)
			written += n
			if err != nil {
				return
			}
		}
	})
	done := make(chan *sdk.CallToolResult, 1)
	go func() {
		res, err := Config{API: api}.call(context.Background(), &sdk.CallToolRequest{}, http.MethodGet, "/api/jobs/x/runs/1/log", nil)
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	select {
	case res := <-done:
		if res == nil || !res.IsError {
			t.Fatalf("result = %+v, want an error result", res)
		}
		if text := res.Content[0].(*sdk.TextContent).Text; len(text) > 1024 {
			t.Fatalf("error text holds the body: %d bytes", len(text))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call kept reading")
	}
	if written > 2*maxResult {
		t.Fatalf("the route wrote %d bytes after the cap of %d", written, maxResult)
	}
}

// An answer within the cap is returned whole.
func TestCallReturnsAnAnswerWithinTheCap(t *testing.T) {
	body := `{"name":"sales"}`
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	res, err := Config{API: api}.call(context.Background(), &sdk.CallToolRequest{}, http.MethodGet, "/api/workspaces/sales", nil)
	if err != nil || res.IsError || res.Content[0].(*sdk.TextContent).Text != body || res.StructuredContent == nil {
		t.Fatalf("res = %+v, %v", res, err)
	}
}

type ctxKey struct{}

// The context the bearer check recorded for the token is the one each
// tool's API request runs in, so the API learns who an OAuth token's
// person is without reading the token again. Without one the request runs
// in the tool's own context.
func TestCallRunsInTheContextTheBearerCheckRecorded(t *testing.T) {
	var got any
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Context().Value(ctxKey{})
		_, _ = w.Write([]byte(`{}`))
	})
	info := &auth.TokenInfo{}
	SetCallContext(info, func(ctx context.Context) context.Context { return context.WithValue(ctx, ctxKey{}, "alice") })
	req := &sdk.CallToolRequest{Extra: &sdk.RequestExtra{TokenInfo: info, Header: http.Header{}}}
	if _, err := (Config{API: api}).call(context.Background(), req, http.MethodGet, "/api/workspaces", nil); err != nil {
		t.Fatal(err)
	}
	if got != "alice" {
		t.Fatalf("the API request's context holds %v, want the recorded caller", got)
	}
	got = nil
	req = &sdk.CallToolRequest{Extra: &sdk.RequestExtra{TokenInfo: &auth.TokenInfo{}, Header: http.Header{}}}
	if _, err := (Config{API: api}).call(context.Background(), req, http.MethodGet, "/api/workspaces", nil); err != nil || got != nil {
		t.Fatalf("without a recorded context: %v, %v", got, err)
	}
}

// The protected resource metadata names the authorization server only when
// one is given (OAuth sign-in on); with none, clients learn there is no
// sign-in to start and use a personal token.
func TestMetadataNamesTheAuthorizationServerOnlyWhenOn(t *testing.T) {
	read := func(servers []string) map[string]any {
		w := httptest.NewRecorder()
		MetadataHandler("https://tapas.example.com/", "Tapas", servers).ServeHTTP(w, httptest.NewRequest(http.MethodGet, MetadataRoute, nil))
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	off := read(nil)
	if _, ok := off["authorization_servers"]; ok || off["resource"] != "https://tapas.example.com/mcp" {
		t.Fatalf("off: %v", off)
	}
	on := read([]string{"https://idp.example.com/realms/tapas"})
	if s, _ := on["authorization_servers"].([]any); len(s) != 1 || s[0] != "https://idp.example.com/realms/tapas" {
		t.Fatalf("on: %v", on)
	}
}
