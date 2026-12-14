package connectorstest_test

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
)

// TestServe serves the fake OAuth connector and its authorization server on
// one in-cluster address, FAKE_PUBLIC (for example
// http://fakeconnector.javo-e2e.svc), listening on FAKE_LISTEN (default
// :8080). It never returns. The e2e suite runs it from a test binary in a
// pod (test/e2e/fakeconnector): the fakes are built on *testing.T and
// httptest, so they cannot run from a main. Without FAKE_PUBLIC it skips, so
// go test ./... is not blocked by it.
//
// Besides echo and post it offers send_message (write) and search_messages
// (read), the names the example email rules know. GET /calls answers the
// calls received so far as JSON, in order: tool and arguments, never the
// bearer.
func TestServe(t *testing.T) {
	pub := os.Getenv("FAKE_PUBLIC")
	if pub == "" {
		t.Skip("FAKE_PUBLIC not set")
	}
	as := connectorstest.NewAuthServer(t)
	c := connectorstest.NewOAuthConnector(t, as)
	c.AddTool("send_message", true)
	c.AddTool("search_messages", false)
	// The fakes listen on loopback; they are reached through the proxy
	// below at pub, so they must name pub, not their loopback URLs.
	asTarget, err := url.Parse(as.URL)
	if err != nil {
		t.Fatal(err)
	}
	cTarget, err := url.Parse(strings.TrimSuffix(c.URL, "/mcp"))
	if err != nil {
		t.Fatal(err)
	}
	as.URL = pub
	c.URL = pub + "/mcp"
	c.Advertise(pub)
	c.HideMetadataHint(true) // the hint would name the loopback address

	proxy := func(u *url.URL) http.Handler {
		return &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(u) }}
	}
	toConn, toAS := proxy(cTarget), proxy(asTarget)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path)
		switch {
		case r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
			toConn.ServeHTTP(w, r)
		case r.URL.Path == "/calls":
			type call struct {
				Tool      string          `json:"tool"`
				Arguments json.RawMessage `json:"arguments"`
			}
			out := []call{}
			for _, k := range c.Calls() {
				out = append(out, call{Tool: k.Tool, Arguments: k.Arguments})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		default:
			toAS.ServeHTTP(w, r)
		}
	})
	addr := os.Getenv("FAKE_LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("fake connector at %s/mcp, listening on %s", pub, addr)
	log.Fatal(http.ListenAndServe(addr, h))
}
