//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"sigs.k8s.io/controller-runtime/pkg/client"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
)

// The fake connector of the job connector tests (scripts/dev/up.sh,
// kind only): internal/connectors/connectorstest served in namespace
// javo-e2e (test/e2e/fakeconnector) as an OAuth connector with its own
// authorization server. It offers send_message (write) and search_messages
// (read) and records every tools/call it answers, which a test reads with
// calls. It is registered as the catalogue's Gmail connector (catalog id
// google-gmail, slug gmail) with the fake's own address and OAuth endpoints, so
// the example email rules (deploy/policy/examples/email.rego) and the job rule
// templates that name that catalogue entry apply to it.
const (
	fakeConnectorSlug    = "gmail"
	fakeConnectorCatalog = "google-gmail"
	// fakeConnectorHost is the address Tapas, the person's browser and the
	// connector's own metadata name; it only resolves in the cluster.
	fakeConnectorHost = "fakeconnector.javo-e2e.svc"
)

// fakeCall is one tool call the fake answered: its tool (without the slug
// prefix) and the arguments exactly as received.
type fakeCall struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// fakeConnector is the fake as one test reaches it: through a port-forward.
type fakeConnector struct {
	addr string
	// ID is the connector's id in Tapas.
	ID string
}

// fakeConnectorRegistration makes admins register the connector once at a
// time: tests run in parallel and the slug is the same for all of them.
var fakeConnectorRegistration sync.Mutex

// requireFakeConnector fails the test on kind when the fake is not running
// (every kind make up deploys it) and skips it elsewhere when it is not there.
func requireFakeConnector(t *testing.T) {
	t.Helper()
	var d appsv1.Deployment
	err := kube(t).Get(context.Background(), client.ObjectKey{Namespace: e2eNS, Name: "fakeconnector"}, &d)
	switch {
	case err == nil:
	case onKind():
		t.Fatalf("no fake connector in namespace %s: run JAVO_CLUSTER=kind make up (%v)", e2eNS, err)
	case apierrors.IsNotFound(err):
		t.Skipf("no fake connector in namespace %s (%v)", e2eNS, err)
	default:
		t.Fatalf("look for the fake connector in namespace %s: %v", e2eNS, err)
	}
}

// registerFakeConnector makes sure the platform has the fake connector, as
// an admin in the browser (API tokens cannot change connectors), and returns
// its id. Tapas registers its own OAuth client at the fake (RFC 7591).
func registerFakeConnector(t *testing.T) string {
	t.Helper()
	fakeConnectorRegistration.Lock()
	defer fakeConnectorRegistration.Unlock()
	admin := adminSession(t)
	var list struct {
		Items []struct{ ID, Slug, CatalogID, URL string }
	}
	admin.json(http.MethodGet, "/api/admin/connectors", nil, http.StatusOK, &list)
	const fakeURL = "http://" + fakeConnectorHost + "/mcp"
	for _, c := range list.Items {
		if c.Slug != fakeConnectorSlug {
			continue
		}
		if c.CatalogID != fakeConnectorCatalog || c.URL != fakeURL {
			t.Fatalf("connector %s (id %s) is not the fake: catalog %q, url %q, want %q and %q; delete it (DELETE /api/admin/connectors/%s as an admin) and rerun",
				fakeConnectorSlug, c.ID, c.CatalogID, c.URL, fakeConnectorCatalog, fakeURL, c.ID)
		}
		return c.ID
	}
	// The catalogue entry fills what the body leaves out, and its Google
	// endpoints with it, so the fake's own endpoints and OAuth client are
	// given in full.
	const base = "http://" + fakeConnectorHost
	var created struct{ ID string }
	admin.json(http.MethodPost, "/api/admin/connectors", map[string]any{
		"catalogId": fakeConnectorCatalog, "slug": fakeConnectorSlug, "name": "Fake mail", "url": fakeURL, "enabled": true,
		"oauth": map[string]string{
			"clientId": connectorstest.ClientID, "clientSecret": connectorstest.ClientSecret,
			"authorizeUrl": base + "/authorize", "tokenUrl": base + "/token", "revokeUrl": base + "/revoke",
		},
		"allowedGroups": []string{"*"},
		"toolModes":     map[string]string{"search_messages": "read", "send_message": "write"},
	}, http.StatusCreated, &created)
	return created.ID
}

// connectFake connects person to the fake connector by the OAuth flow a
// browser would take, and returns the fake for reading its calls. The
// connector is registered first when it is not yet.
func connectFake(t *testing.T, person *session) *fakeConnector {
	t.Helper()
	requireFakeConnector(t)
	f := &fakeConnector{addr: portForward(t, "deploy/fakeconnector", 8080)}
	f.ID = registerFakeConnector(t)

	// 1. Start: Tapas answers the address to send the person's browser to.
	var start struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	person.json(http.MethodPost, "/api/connectors/"+f.ID+"/connect", nil, http.StatusOK, &start)

	// 2. Play the browser: the fake's /authorize redirects at once with the
	// code, the state and the issuer. Its host is in-cluster only, so the
	// request is dialled to the port-forward.
	hc := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, fakeConnectorHost+":") {
				addr = f.addr
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}},
	}
	resp, err := hc.Get(start.AuthorizeURL)
	if err != nil {
		t.Fatalf("authorize at the fake connector: %v", err)
	}
	resp.Body.Close()
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || back.Query().Get("code") == "" {
		t.Fatalf("the fake connector's authorize answered %d, location %q: %v", resp.StatusCode, resp.Header.Get("Location"), err)
	}
	q := back.Query()

	// 3. Finish with what came back.
	var done struct {
		Connector struct {
			Slug      string
			Connected bool
			Status    string
		}
	}
	person.json(http.MethodPost, "/api/connectors/oauth/complete",
		map[string]string{"slug": fakeConnectorSlug, "state": q.Get("state"), "code": q.Get("code"), "iss": q.Get("iss")},
		http.StatusOK, &done)
	if !done.Connector.Connected {
		t.Fatalf("connecting %s: %+v", fakeConnectorSlug, done.Connector)
	}
	return f
}

// calls are the tool calls the fake answered so far, in order, from every
// test that uses it; t is the test that asks.
func (f *fakeConnector) calls(t *testing.T) []fakeCall {
	t.Helper()
	hc := &http.Client{Timeout: 30 * time.Second}
	resp, err := hc.Get("http://" + f.addr + "/calls")
	if err != nil {
		t.Fatalf("GET /calls on the fake connector: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /calls on the fake connector: %d %s %v", resp.StatusCode, body, err)
	}
	var out []fakeCall
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("GET /calls on the fake connector: %v: %s", err, body)
	}
	return out
}

// callsWith are the recorded calls whose arguments contain marker, a value
// unique to the test (several tests share the fake and run in parallel), in
// order.
func (f *fakeConnector) callsWith(t *testing.T, marker string) []fakeCall {
	t.Helper()
	var out []fakeCall
	for _, c := range f.calls(t) {
		if strings.Contains(string(c.Arguments), marker) {
			out = append(out, c)
		}
	}
	return out
}

// A connected person's /mcp lists the fake's tools, and a call to its read
// tool reaches the fake and is recorded there.
func TestFakeConnector(t *testing.T) {
	t.Parallel()
	person := newUser(t)
	fake := connectFake(t, person)

	t.Run("Smoke", func(t *testing.T) {
		tok := person.newAPIToken("e2e fake connector", "read")
		hc := newClient(t)
		hc.Jar = nil
		hc.Transport = tokenTransport{token: tok.Token, next: hc.Transport}
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e-fake", Version: "1"}, nil).
			Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: uiBase() + "/mcp", HTTPClient: hc, MaxRetries: -1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		tools := map[string]bool{}
		for tool, err := range cs.Tools(context.Background(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			tools[tool.Name] = true
		}
		for _, want := range []string{fakeConnectorSlug + "__send_message", fakeConnectorSlug + "__search_messages"} {
			if !tools[want] {
				t.Errorf("/mcp does not list %s; it lists %v", want, tools)
			}
		}
		marker := "smoke-" + userName(t.Name())
		res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{
			Name: fakeConnectorSlug + "__search_messages", Arguments: map[string]any{"query": marker}})
		if err != nil || res.IsError {
			t.Fatalf("search_messages: %v %+v", err, res)
		}
		got := fake.callsWith(t, marker)
		if len(got) != 1 || got[0].Tool != "search_messages" || string(got[0].Arguments) != `{"query":"`+marker+`"}` {
			t.Fatalf("the fake recorded %+v for %q", got, marker)
		}
	})

	t.Run("Registration", func(t *testing.T) {
		var list struct {
			Items []struct{ ID, CatalogID, URL string }
		}
		adminSession(t).json(http.MethodGet, "/api/admin/connectors", nil, http.StatusOK, &list)
		for _, c := range list.Items {
			if c.ID == fake.ID {
				if c.CatalogID != fakeConnectorCatalog || c.URL != "http://"+fakeConnectorHost+"/mcp" {
					t.Fatalf("the fake is registered as catalog %q at %q", c.CatalogID, c.URL)
				}
				return
			}
		}
		t.Fatalf("connector %s is not in the admin list", fake.ID)
	})
}
