package proxy

import (
	"net/http"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
)

// setViewer tells the app who is viewing it: the signed-in person opening
// it, who need not be its owner (a shared app, a preview), with
// model.SetViewerHeaders. It first drops every header and trailer under
// model.ViewerHeaderPrefix, from the client or a template, so the app can
// trust what it gets; nobody signed in gets none.
func setViewer(out *http.Request, who authz.Principal) {
	for _, h := range []http.Header{out.Header, out.Trailer} {
		for k := range h {
			if model.IsViewerHeader(k) {
				delete(h, k)
			}
		}
	}
	if who.Anonymous {
		return
	}
	model.SetViewerHeaders(out.Header, who.ID, who.Username, who.Email, who.DisplayName, who.Groups)
}
