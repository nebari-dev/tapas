package appcalls

import (
	"net/http"
	"strings"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
)

// Possible is whether apps served at origin may call as the people using
// them: only where each app has an origin of its own. Where an app's page
// shares its origin with the UI, it could act in the UI as whoever opens
// it, a yes included; where it shares one with other apps (paths on an
// apps host), another app's page could fetch it as whoever opens that page
// and read what it called as them.
func Possible(origin authz.Origin) bool { return !origin.Shared && !origin.OneHost }

// Minter gives the app proxy the headers an app gets with a signed-in
// person's request: a call token for that person, their ui session and the
// app (TokenHeader), and where to call (URLHeader). Only an app whose owner
// approved its calls gets them, and only while app calls are on; whether
// the approval still holds, and whether the person agreed to it, is checked
// on each call.
type Minter struct {
	Enabled bool
	Tokens  *Tokens
	// PublicURL is the UI's public address, which Route is under.
	PublicURL string
}

// Headers is what the proxy sets for who, in ui session uiSession, using
// app; nil for none.
func (m *Minter) Headers(app *model.App, who authz.Principal, uiSession string) http.Header {
	if m == nil || !m.Enabled || m.Tokens == nil || app == nil || app.Connectors == nil || who.Anonymous || who.ID == "" || uiSession == "" {
		return nil
	}
	tok, err := m.Tokens.Mint(Claims{Person: who.ID, Session: uiSession, App: app.ID, Plan: app.Connectors.Plan})
	if err != nil {
		return nil
	}
	h := http.Header{}
	h.Set(TokenHeader, tok)
	h.Set(URLHeader, strings.TrimRight(m.PublicURL, "/")+Route)
	return h
}
