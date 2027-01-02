package appcalls

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// ConsentRoute is where a person reads what an app asks to call as them,
// and says yes or takes it back: ConsentRoute + "/{id}", "/{id}/consent".
// ConsentsRoute lists the apps they said yes to.
const (
	ConsentRoute  = "/api/app-calls/apps"
	ConsentsRoute = "/api/app-calls/consents"
)

// Connectors names a connector by its short name: the registry.
type Connectors interface {
	BySlug(ctx context.Context, slug string) (connectors.Connector, error)
}

// ConsentAPI is the routes a person agrees to an app's calls with. Each is
// for the person in their browser only: no token reads or gives a yes, and
// the API's same-origin check keeps other sites from sending one. Nothing
// is asked or agreed to while apps share an origin, where an app's own page
// could agree for them.
type ConsentAPI struct {
	Enabled    bool
	DB         *store.Store
	Connectors Connectors
	Roles      config.Roles
	Origin     authz.Origin
	Now        func() time.Time
}

func (a *ConsentAPI) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// Ask is what an app asks of the person: the app and its owner, the calls
// and limits its owner approved, in the plan named, until when, and whether
// the person said yes to that plan.
type Ask struct {
	App      AskApp     `json:"app"`
	Plan     string     `json:"plan" doc:"The approval of the app's calls the person says yes to"`
	Calls    []AskCall  `json:"calls"`
	Rules    []AskRule  `json:"rules"`
	Until    *time.Time `json:"until,omitempty" doc:"When the owner's approval ends"`
	Agreed   bool       `json:"agreed"`
	AgreedAt *time.Time `json:"agreedAt,omitempty"`
	// Unavailable is set only in the list of what the person said yes to.
	Unavailable bool `json:"unavailable,omitempty" doc:"The app cannot call as the person now: they can no longer open it, its owner's approval does not hold, it is gone, or app calls are off. Their yes still counts if that changes, until they take it back"`
}

// AskApp is the app that asks.
type AskApp struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Owner       string `json:"owner" doc:"Identity name of the app's owner"`
	OwnerName   string `json:"ownerName" doc:"The owner's display name"`
}

// AskCall is one call the app may make: the full tool name, its
// connector's short and display names, and read or write.
type AskCall struct {
	Tool          string `json:"tool"`
	Connector     string `json:"connector"`
	ConnectorName string `json:"connectorName,omitempty"`
	Mode          string `json:"mode" enum:"read,write"`
}

// AskRule is one limit on the calls, in the platform's words, with the
// call it limits.
type AskRule struct {
	Tool        string `json:"tool"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type askOutput struct{ Body Ask }

type askInput struct {
	ID string `path:"id" maxLength:"64"`
}

type agreeInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Plan string `json:"plan" maxLength:"128" doc:"The plan read in the ask: a yes is to that list only"`
	}
}

type asksOutput struct{ Body []Ask }

// Register adds the consent routes to api.
func (a *ConsentAPI) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags, op.Security = []string{"app-calls"}, authn.SessionOnly
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getAppCallAsk", Method: http.MethodGet, Path: ConsentRoute + "/{id}",
		Summary:     "What an app asks to call as you",
		Description: "The app, its owner, and the connector calls and limits its owner approved, which the app makes as you, with your own connected accounts, once you agree. Browser session only.",
	}), func(ctx context.Context, in *askInput) (*askOutput, error) {
		ask, err := a.ask(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &askOutput{Body: ask}, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "agreeAppCalls", Method: http.MethodPut, Path: ConsentRoute + "/{id}/consent",
		Summary:     "Let an app call as you",
		Description: "Says yes to the calls in plan, the list the ask showed. A new approval of the app's calls asks again. Browser session only.",
		Errors:      []int{http.StatusConflict},
	}), func(ctx context.Context, in *agreeInput) (*askOutput, error) {
		ask, err := a.ask(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if in.Body.Plan != ask.Plan {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppCallAskChanged))
		}
		u := authn.User(ctx)
		if err := a.DB.AppCallConsents().Agree(ctx, authn.Actor(ctx), store.AppCallConsent{
			Person: u.ID, App: ask.App.ID, AppName: ask.App.DisplayName, AppOwner: ask.App.Owner, Plan: ask.Plan,
		}); err != nil {
			return nil, problem.Internal("keep a yes to an app's calls", err)
		}
		ask, err = a.ask(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &askOutput{Body: ask}, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "withdrawAppCalls", Method: http.MethodDelete, Path: ConsentRoute + "/{id}/consent",
		Summary:       "Stop an app calling as you",
		Description:   "Takes back your yes: the app's next call as you is refused. Works for every app on the list, also one that is unavailable. Browser session only.",
		DefaultStatus: http.StatusNoContent,
	}), func(ctx context.Context, in *askInput) (*struct{}, error) {
		if err := a.mayTakeBack(ctx); err != nil {
			return nil, err
		}
		u := authn.User(ctx)
		if _, err := a.DB.AppCallConsents().Withdraw(ctx, authn.Actor(ctx), u.ID, in.ID); err != nil {
			return nil, problem.Internal("take back a yes to an app's calls", err)
		}
		return nil, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listAppCallConsents", Method: http.MethodGet, Path: ConsentsRoute,
		Summary:     "Apps you let call as you",
		Description: "Each app you said yes to, with what it may call; agreed is false where its owner's approval changed since. One that cannot call as you now is unavailable, with no calls, named as it was when you agreed. Browser session only.",
	}), func(ctx context.Context, _ *struct{}) (*asksOutput, error) {
		if err := a.mayTakeBack(ctx); err != nil {
			return nil, err
		}
		consents, err := a.DB.AppCallConsents().List(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("list a person's yes to apps' calls", err)
		}
		out := make([]Ask, len(consents))
		for i, c := range consents {
			if out[i], err = a.ask(ctx, c.App); err != nil {
				out[i] = a.unavailable(ctx, c)
			}
		}
		return &asksOutput{Body: out}, nil
	})
}

// mayTakeBack refuses a token. What the person said yes to is theirs to see
// and take back also while app calls are off or apps share an origin: it
// counts again once that changes.
func (a *ConsentAPI) mayTakeBack(ctx context.Context) error {
	if err := authn.NoTokens(ctx); err != nil {
		return err
	}
	if a.DB == nil { // a build without app calls
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppCallsOff))
	}
	return nil
}

// unavailable is c, a yes to an app that cannot call as the person now: the
// app as they read it then, and nothing of what it is now.
func (a *ConsentAPI) unavailable(ctx context.Context, c store.AppCallConsent) Ask {
	return Ask{
		App:  AskApp{ID: c.App, Name: c.AppName, DisplayName: c.AppName, Owner: c.AppOwner, OwnerName: personName(ctx, a.DB, c.AppOwner)},
		Plan: c.Plan, Calls: []AskCall{}, Rules: []AskRule{}, Agreed: true, AgreedAt: &c.AgreedAt, Unavailable: true,
	}
}

// mayAsk refuses a token, app calls off, and apps that share an origin.
func (a *ConsentAPI) mayAsk(ctx context.Context) error {
	if err := authn.NoTokens(ctx); err != nil {
		return err
	}
	switch {
	case !a.Enabled:
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppCallsOff))
	case !Possible(a.Origin):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAppCallsNeedAppsHost))
	}
	return nil
}

// ask is what app id asks of the person in ctx; not found when they may
// not open it, and a conflict when its owner's approval does not hold.
func (a *ConsentAPI) ask(ctx context.Context, id string) (Ask, error) {
	if err := a.mayAsk(ctx); err != nil {
		return Ask{}, err
	}
	who := authn.User(ctx)
	app, why := usable(ctx, a.DB, a.Roles, a.Origin, id, who, a.now())
	switch why {
	case none:
	case refusedNoAccess:
		return Ask{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppNotFound))
	case refusedNotApproved:
		return Ask{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppCallNotApproved))
	default:
		return Ask{}, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgServerError))
	}
	g := app.Connectors
	out := Ask{
		App:  AskApp{ID: app.ID, Name: app.Name, DisplayName: appName(app), Owner: app.Owner, OwnerName: personName(ctx, a.DB, app.Owner)},
		Plan: g.Plan, Until: g.Until, Calls: make([]AskCall, len(g.Calls)), Rules: make([]AskRule, len(g.Rules)),
	}
	for i, c := range g.Calls {
		slug, _, _ := strings.Cut(c.Tool, connectors.ToolSeparator)
		out.Calls[i] = AskCall{Tool: c.Tool, Connector: slug, Mode: c.Mode}
		if a.Connectors != nil {
			if conn, err := a.Connectors.BySlug(ctx, slug); err == nil {
				out.Calls[i].ConnectorName = conn.Name
			}
		}
	}
	for i, r := range g.Rules {
		out.Rules[i] = AskRule{Tool: r.Tool()}
		if i < len(g.Described) {
			out.Rules[i].Title, out.Rules[i].Description = g.Described[i].Title, g.Described[i].Description
		}
	}
	c, err := a.DB.AppCallConsents().Get(ctx, who.ID, app.ID)
	if err == nil && c.Plan == g.Plan {
		out.Agreed, out.AgreedAt = true, &c.AgreedAt
	}
	return out, nil
}

// personName is how the person named id is shown: their display name, else
// their username, else id.
func personName(ctx context.Context, db *store.Store, id string) string {
	p, err := db.People(store.IDRange{}).ByName(ctx, id)
	if err != nil {
		return id
	}
	for _, n := range []string{p.DisplayName, p.Username} {
		if n != "" {
			return n
		}
	}
	return id
}
