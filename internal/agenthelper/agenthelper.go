// Package agenthelper is the credential helper of a coding-agent app: a
// small reverse proxy in a sidecar of the app's pod that holds the app's API
// token and its model key, so the agent's own container never has them. The
// agent calls the helper without credentials (javo-api on a unix socket, the
// agent's model client on a local TCP address); the helper drops whatever
// credentials the request carries (but the cookies on OpenRoute, which are an
// app's) and adds its own. It reaches only the
// Tapas API (paths under /api/, and MCPPath, where the agent finds its
// owner's connectors and the organization's Frames) and the model's base URL
// (under ModelPrefix), nothing else, so it is no open proxy. Under OpenRoute
// the gateway passes a request on to an app. A job's helper
// also names the run on MCPPath and RunRoute (RunHeader, AttemptHeader); the client can
// never set those headers on any route. It refuses what a web page of another
// site sends it. It logs each request's method and
// path, never a header or a body.
package agenthelper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ModelPrefix is where the helper serves the model: a request for
// ModelPrefix/x goes to the model's base URL + /x.
const ModelPrefix = "/model"

const apiPrefix = "/api/"

// MCPPath is the gateway's MCP endpoint, served with the app's token.
const MCPPath = "/mcp"

// RunRoute is where a job's run reaches its own API routes (asking people,
// its state, what started it): the route and every path under it. The
// helper names the run there as on MCPPath. It is token.RunRoute, written
// here so the helper does not import the token store.
const RunRoute = "/api/run"

// OpenRoute is where the chat's agent reaches the apps its person owns: an
// app's short name and the path in it follow. A request under it keeps its
// cookies, which are the app's, and its path as it was escaped.
const OpenRoute = "/api/open/"

// The headers a job's helper sends on MCPPath: the run's row id and the
// attempt (the run's pod name). The gateway counts and records the job's
// connector calls against them, so only the helper may set them.
const (
	RunHeader     = "Tapas-Run"
	AttemptHeader = "Tapas-Run-Attempt"
)

// PodNameEnv is the variable through which a job run's pod gives its helper
// the pod's own name (the downward API): the helper's Attempt.
const PodNameEnv = "TAPAS_POD_NAME"

// Config is what the helper forwards to and with which credentials.
type Config struct {
	// API is the Tapas gateway's origin; Token is the app's API token.
	API   *url.URL
	Token string
	// Model is the model's OpenAI-compatible base URL (nil: no model
	// route), called with ModelKey.
	Model    *url.URL
	ModelKey string
	// Run is the run's row id of a job's helper ("" for an app's), and
	// Attempt its pod's name; with Run set both go on MCPPath calls.
	Run     string
	Attempt string
	Log     *slog.Logger
}

// ConfigFromEnv reads the helper's container variables: the gateway at
// JAVO_API_URL (its address inside the cluster) or else JAVO_URL, the token
// JAVO_TOKEN, and the model at JAVO_AGENT_BASE_URL (none when empty) with
// the key JAVO_AGENT_KEY. Its Log is slog's default.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	c := Config{Token: getenv("JAVO_TOKEN"), ModelKey: getenv("JAVO_AGENT_KEY"), Log: slog.Default()}
	api := getenv("JAVO_API_URL")
	if api == "" {
		api = getenv("JAVO_URL")
	}
	var err error
	if c.API, err = absURL("the Tapas API", api); err != nil {
		return Config{}, err
	}
	if m := getenv("JAVO_AGENT_BASE_URL"); m != "" {
		if c.Model, err = absURL("the agent model", m); err != nil {
			return Config{}, err
		}
	}
	return c, nil
}

func absURL(what, s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s: %q is not an http(s) URL", what, s)
	}
	return u, nil
}

type routeKey struct{}

type route struct {
	target *url.URL
	key    string
	path   string
	// raw is the path as it was escaped, for a route that keeps it.
	raw string
	// run is whether the route carries the run headers.
	run bool
	// cookies is whether the route keeps the client's cookies.
	cookies bool
}

// Handler serves the helper's routes and refuses everything else.
func Handler(c Config) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			rt := pr.In.Context().Value(routeKey{}).(route)
			pr.Out.URL.Path, pr.Out.URL.RawPath = rt.path, rt.raw
			pr.SetURL(rt.target)
			for _, h := range []string{"Authorization", "Proxy-Authorization"} {
				pr.Out.Header.Del(h)
			}
			if !rt.cookies {
				pr.Out.Header.Del("Cookie")
			}
			pr.Out.Header.Set("Authorization", "Bearer "+rt.key)
			for k := range pr.Out.Header {
				if isRunHeader(k) {
					delete(pr.Out.Header, k)
				}
			}
			if rt.run {
				pr.Out.Header.Set(RunHeader, c.Run)
				pr.Out.Header.Set(AttemptHeader, c.Attempt)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			c.Log.Warn("upstream failed", "method", r.Method, "path", r.URL.Path, "error", err)
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fromAnotherSite(r) {
			c.Log.Warn("refused a request from another site", "method", r.Method, "path", r.URL.Path)
			http.Error(w, "Requests from web pages of other sites are refused.", http.StatusForbidden)
			return
		}
		rt, ok := c.routeOf(r.URL)
		c.Log.Info("request", "method", r.Method, "path", r.URL.Path, "allowed", ok)
		if !ok {
			http.NotFound(w, r)
			return
		}
		rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), routeKey{}, rt)))
	})
}

// fromAnotherSite is whether a browser sent r for a page that is not at the
// helper's own address, or by a name of someone else's that leads to it (DNS
// rebinding). The agent's own clients send no Origin or Sec-Fetch-Site. No
// browser opens a unix socket, so there any host is good: javo-api names one
// of its own.
func fromAnotherSite(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" && s != "none" {
		return true
	}
	if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, "http://"+r.Host) {
		return true
	}
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if _, ok := local.(*net.UnixAddr); ok {
		return false
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, strings.ToLower(host)) {
		return true
	}
	at, ok := local.(*net.TCPAddr)
	return ok && port != strconv.Itoa(at.Port)
}

// isRunHeader is whether k names RunHeader or AttemptHeader in any case,
// and with "_" for "-": a header map built in-process need not be
// canonical, each key goes out as it is, and a proxy in front of the
// gateway may read "_" as "-".
func isRunHeader(k string) bool {
	n := strings.ReplaceAll(k, "_", "-")
	return strings.EqualFold(n, RunHeader) || strings.EqualFold(n, AttemptHeader)
}

// routeOf is where the request for u goes, if anywhere.
func (c Config) routeOf(u *url.URL) (route, bool) {
	p := u.Path
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return route{}, false
		}
	}
	switch {
	case c.Token != "" && strings.HasPrefix(p, OpenRoute):
		// Written plainly up to the app, so the gateway reads the same route.
		raw := u.EscapedPath()
		return route{target: origin(c.API), key: c.Token, path: p, raw: raw, cookies: true}, strings.HasPrefix(raw, OpenRoute)
	case c.Token != "" && (strings.HasPrefix(p, apiPrefix) || p == MCPPath):
		return route{target: origin(c.API), key: c.Token, path: p, run: namesRun(p) && c.Run != ""}, true
	case c.Model != nil && (p == ModelPrefix || strings.HasPrefix(p, ModelPrefix+"/")):
		return route{target: c.Model, key: c.ModelKey, path: strings.TrimPrefix(p, ModelPrefix)}, true
	}
	return route{}, false
}

// namesRun is whether the helper names its run on a request for path p:
// MCPPath, RunRoute and the paths under it.
func namesRun(p string) bool {
	return p == MCPPath || p == RunRoute || strings.HasPrefix(p, RunRoute+"/")
}

// origin is u without its path: API paths are the gateway's own.
func origin(u *url.URL) *url.URL {
	return &url.URL{Scheme: u.Scheme, Host: u.Host}
}

// Run serves Handler(c) on the unix socket sock (one left by an earlier run
// is replaced) and on the TCP address addr until ctx ends.
func Run(ctx context.Context, c Config, sock, addr string) error {
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	unix, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp", addr)
	if err != nil {
		unix.Close()
		return err
	}
	srv := &http.Server{Handler: Handler(c), ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, 2)
	for _, ln := range []net.Listener{unix, tcp} {
		go func() { errs <- srv.Serve(ln) }()
	}
	c.Log.Info("serving", "socket", sock, "address", addr)
	select {
	case err := <-errs:
		srv.Close()
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// Ready reports whether a helper answers on the socket sock.
func Ready(sock string) error {
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return err
	}
	return conn.Close()
}
