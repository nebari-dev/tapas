// Package connectorstest holds fakes for testing connectors without a
// network beyond httptest: an MCP connector that records every call with
// the bearer it was made with, and the OAuth authorization server its
// tokens come from.
package connectorstest

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
)

// Call is one tool call the connector answered: the tool, the bearer it
// came with (the Authorization header without "Bearer "), the key it came
// with in the header AcceptKey named, and its arguments exactly as received.
type Call struct {
	Tool      string
	Bearer    string
	Key       string
	Arguments json.RawMessage
}

// Connector is a fake MCP server behind bearer auth. It has a read tool
// echo, which answers its arguments as text, and a write tool post, which
// answers "posted" and says it is destructive. Knobs make it answer 401,
// hang, return oversized results or answer tool errors.
type Connector struct {
	// URL is its MCP endpoint (plain http on a loopback address).
	URL string

	mu         sync.Mutex
	as         *AuthServer
	advertised string
	hideHint   bool
	hintPath   string
	// metadata are the RFC 9728 documents it serves, by path, each naming
	// the resource given; nil serves one at metadataPath naming URL.
	metadata map[string]string
	// broken are the metadata paths that answer 500.
	broken       map[string]bool
	bearers      []string
	calls        []Call
	lists        int
	requests     int
	unauthorized bool
	hang         bool
	oversize     int
	toolError    bool
	release      chan struct{}
	server       *sdk.Server
	echoes       map[string]bool
	answers      map[string]string
	results      map[string]*sdk.CallToolResult
	// keyHeader and key are a key it also accepts, in that header, in
	// place of a bearer (AcceptKey).
	keyHeader, key string
}

// NewConnector starts a connector that accepts the bearers given. It stops
// when the test ends.
func NewConnector(t *testing.T, bearers ...string) *Connector {
	t.Helper()
	c := &Connector{bearers: bearers}
	c.start(t, nil)
	return c
}

// NewOAuthConnector starts a connector that accepts the access tokens as
// issued for its URL, and publishes RFC 9728 metadata naming as as its
// authorization server. It stops when the test ends.
func NewOAuthConnector(t *testing.T, as *AuthServer) *Connector {
	t.Helper()
	c := &Connector{as: as, advertised: as.URL}
	c.start(t, as)
	return c
}

// metadataPath is where an OAuth connector publishes its RFC 9728 metadata
// unless told otherwise: the well-known path with its MCP path appended.
const metadataPath = "/.well-known/oauth-protected-resource/mcp"

// RootMetadataPath is the RFC 9728 well-known path at the root of a host.
const RootMetadataPath = "/.well-known/oauth-protected-resource"

func (c *Connector) start(t *testing.T, as *AuthServer) {
	t.Helper()
	c.release = make(chan struct{})
	server := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	c.server = server
	server.AddTool(&sdk.Tool{
		Name: "echo", Description: "Answers its arguments",
		InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}, c.handle("echo"))
	server.AddTool(&sdk.Tool{
		Name: "post", Description: "Posts a message",
		InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{DestructiveHint: &destructive},
	}, c.handle("post"))
	server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/list" {
				c.mu.Lock()
				c.lists++
				c.mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
	mux := http.NewServeMux()
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	opts := &auth.RequireBearerTokenOptions{AllowMissingExpiration: true}
	var base string
	if as != nil {
		serve := func(w http.ResponseWriter, r *http.Request) {
			c.mu.Lock()
			advertised := c.advertised
			resource, ok := c.documents()[r.URL.Path]
			broken := c.broken[r.URL.Path]
			c.mu.Unlock()
			if broken {
				http.Error(w, "broken", http.StatusInternalServerError)
				return
			}
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": resource, "authorization_servers": []string{advertised}})
		}
		mux.HandleFunc("GET "+RootMetadataPath, serve)
		mux.HandleFunc("GET "+RootMetadataPath+"/", serve)
	}
	authed := func(w http.ResponseWriter, r *http.Request) {
		o := *opts
		c.mu.Lock()
		if as != nil && !c.hideHint {
			o.ResourceMetadataURL = base + c.hintPath
		}
		c.mu.Unlock()
		auth.RequireBearerToken(c.verify, &o)(h).ServeHTTP(w, r)
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.requests++
		refuse := c.unauthorized
		c.mu.Unlock()
		if refuse {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if c.keyed(r) {
			h.ServeHTTP(w, r)
			return
		}
		authed(w, r)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(func() {
		close(c.release)
		s.Close()
	})
	base = s.URL
	c.mu.Lock()
	c.URL, c.hintPath = s.URL+"/mcp", metadataPath
	c.mu.Unlock()
}

// documents are the RFC 9728 documents it serves now, by path. Call with
// c.mu held.
func (c *Connector) documents() map[string]string {
	if c.metadata == nil {
		return map[string]string{metadataPath: c.URL}
	}
	return c.metadata
}

func (c *Connector) verify(_ context.Context, raw string, _ *http.Request) (*auth.TokenInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.as != nil {
		valid := false
		for _, resource := range c.documents() {
			valid = valid || c.as.Valid(raw, resource)
		}
		if !valid {
			return nil, auth.ErrInvalidToken
		}
	} else if !slices.Contains(c.bearers, raw) {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: raw}, nil
}

// keyed reports whether r carries the key AcceptKey set, in its header,
// and no Authorization header.
func (c *Connector) keyed(r *http.Request) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keyHeader != "" && r.Header.Get(c.keyHeader) == c.key && r.Header.Get("Authorization") == ""
}

// AcceptKey makes the connector also accept key sent in header, without a
// bearer, as a service that takes an API key does.
func (c *Connector) AcceptKey(header, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keyHeader, c.key = header, key
}

// Accept makes the connector also accept bearer.
func (c *Connector) Accept(bearer string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bearers = append(c.bearers, bearer)
}

func (c *Connector) handle(name string) sdk.ToolHandler {
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		bearer, key := "", ""
		c.mu.Lock()
		keyHeader := c.keyHeader
		c.mu.Unlock()
		if req.Extra != nil {
			bearer = strings.TrimPrefix(req.Extra.Header.Get("Authorization"), "Bearer ")
			if keyHeader != "" {
				key = req.Extra.Header.Get(keyHeader)
			}
		}
		c.mu.Lock()
		c.calls = append(c.calls, Call{Tool: name, Bearer: bearer, Key: key, Arguments: slices.Clone(req.Params.Arguments)})
		hang, oversize, toolError, echoes := c.hang, c.oversize, c.toolError, c.echoes[name]
		answer, answers := c.answers[name]
		result := c.results[name]
		c.mu.Unlock()
		if hang {
			select {
			case <-ctx.Done():
			case <-c.release:
			}
			return nil, ctx.Err()
		}
		if toolError {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "channel not found"}}}, nil
		}
		if result != nil {
			return result, nil
		}
		text := "posted"
		switch {
		case oversize > 0:
			text = strings.Repeat("x", oversize)
		case answers:
			text = answer
		case name == "echo" || echoes:
			text = string(req.Params.Arguments)
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil
	}
}

// AddTool offers one more tool, called name, before the connector is used.
// A write tool answers "posted" and says it is destructive, like post; a
// read tool answers its arguments, like echo.
func (c *Connector) AddTool(name string, write bool) {
	tool := &sdk.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}
	if write {
		tool.Description = "Writes a message"
		tool.Annotations = &sdk.ToolAnnotations{DestructiveHint: &destructive}
	} else {
		tool.Description = "Answers its arguments"
		tool.Annotations = &sdk.ToolAnnotations{ReadOnlyHint: true}
		c.mu.Lock()
		if c.echoes == nil {
			c.echoes = map[string]bool{}
		}
		c.echoes[name] = true
		c.mu.Unlock()
	}
	c.server.AddTool(tool, c.handle(name))
}

// AddAnswer offers one more read tool, called name, that answers text
// whatever it is asked, before the connector is used.
func (c *Connector) AddAnswer(name, text string) {
	c.mu.Lock()
	if c.answers == nil {
		c.answers = map[string]string{}
	}
	c.answers[name] = text
	c.mu.Unlock()
	tool := &sdk.Tool{Name: name, Description: "Answers what it was given", InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}
	c.server.AddTool(tool, c.handle(name))
}

// AddResult offers one more read tool, called name, that answers res
// whatever it is asked, before the connector is used.
func (c *Connector) AddResult(name string, res *sdk.CallToolResult) {
	c.mu.Lock()
	if c.results == nil {
		c.results = map[string]*sdk.CallToolResult{}
	}
	c.results[name] = res
	c.mu.Unlock()
	tool := &sdk.Tool{Name: name, Description: "Answers what it was given", InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}
	c.server.AddTool(tool, c.handle(name))
}

// Calls are the tool calls answered so far, in order.
func (c *Connector) Calls() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

// Lists is how many tools/list requests it answered.
func (c *Connector) Lists() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lists
}

// Requests is how many HTTP requests reached it.
func (c *Connector) Requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

// Unauthorized makes it answer every request with 401 while on.
func (c *Connector) Unauthorized(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unauthorized = on
}

// HideMetadataHint leaves the metadata address out of its 401 answers
// while on, so a client has to find the metadata at the well-known path.
func (c *Connector) HideMetadataHint(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hideHint = on
}

// Origin is the scheme, host and port of its address, with no path.
func (c *Connector) Origin() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSuffix(c.URL, "/mcp")
}

// PublishMetadata makes it serve, from now on, an RFC 9728 document at path
// naming resource as the protected resource, or no document there when
// resource is empty. It accepts the tokens issued for any resource its
// documents name.
func (c *Connector) PublishMetadata(path, resource string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.metadata = maps.Clone(c.documents())
	if resource == "" {
		delete(c.metadata, path)
	} else {
		c.metadata[path] = resource
	}
}

// BreakMetadata makes the metadata at path answer 500 from now on.
func (c *Connector) BreakMetadata(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken == nil {
		c.broken = map[string]bool{}
	}
	c.broken[path] = true
}

// HintMetadata makes its 401 answers name the metadata at path on its own
// host from now on.
func (c *Connector) HintMetadata(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hintPath = path
}

// Advertise makes its metadata name the authorization server at issuer
// from now on; the tokens it accepts stay the ones its own server issued.
func (c *Connector) Advertise(issuer string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.advertised = issuer
}

// Hang makes its tools never answer while on, until the caller gives up.
func (c *Connector) Hang(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hang = on
}

// Oversize makes its tools answer n bytes of text; 0 answers normally.
func (c *Connector) Oversize(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.oversize = n
}

// ToolError makes its tools answer a tool error (isError) while on.
func (c *Connector) ToolError(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.toolError = on
}

// destructive is post's destructiveHint: a message once posted cannot be
// taken back.
var destructive = true

// StaticToken is a token source that gives every connector and person the
// same bearer; empty means nobody connected.
type StaticToken string

func (s StaticToken) Token(_ context.Context, _ connectors.Connector, _ string) (string, error) {
	if s == "" {
		return "", connectors.ErrNotConnected
	}
	return string(s), nil
}
