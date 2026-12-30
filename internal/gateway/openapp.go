package gateway

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/reasons"
)

// agentApps is the app proxy (proxy.New) for an agent's requests to its
// person's apps.
type agentApps interface {
	ServeAgent(w http.ResponseWriter, r *http.Request, a proxy.AgentRequest)
}

// openApp serves agenthelper.OpenRoute: the chat's agent, with full API
// access, sends a request to an app its person owns. No other caller may, a
// browser session included: an app's page is another origin's or sits under
// /u/, and must not be served from the API's address. apps is asked per
// request, since the app proxy is mounted after the server is built.
func openApp(a *authn.Authenticator, apps func() http.Handler) http.Handler {
	may := func(tok token.Token, caps authn.AgentCaps) bool {
		return caps.Chat && tok.Scope == token.ScopeReadWrite
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := authn.APIToken(r.Context())
		if !ok || !may(tok, authn.AgentCapsOf(r.Context())) {
			problem.Write(w, http.StatusForbidden, reasons.Msg(reasons.MsgAgentAppChatOnly))
			return
		}
		to, ok := apps().(agentApps)
		// The path as it was escaped, which the wildcards are not.
		rest, plain := strings.CutPrefix(r.URL.EscapedPath(), agenthelper.OpenRoute)
		if !ok || !plain {
			problem.Write(w, http.StatusNotFound, reasons.Msg(reasons.MsgNoSuchAddress))
			return
		}
		name := r.PathValue("app")
		_, at, _ := strings.Cut(rest, "/")
		// An upload to an app may take as long as it does in a browser.
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		text, _ := authn.BearerToken(r)
		person := authn.User(r.Context())
		to.ServeAgent(w, r, proxy.AgentRequest{
			Person: person, Via: "token:" + tok.ID, App: name, Path: "/" + at, Base: agenthelper.OpenRoute + name + "/",
			Still: func(ctx context.Context) bool {
				now, owner, caps, err := a.LiveCaller(ctx, text)
				return err == nil && owner.ID == person.ID && may(now, caps)
			},
		})
	})
}
