package appcalls

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// CallLimit is how often one app may call as one person: a page that loops
// on its calls is slowed, and every other person and app keeps theirs.
var CallLimit = ratelimit.Spec{Every: time.Second, Burst: 20}

// maxBody bounds a call's body: the arguments the broker takes and room
// for the tool's name.
const maxBody = broker.MaxArguments + 4<<10

// auditTimeout bounds writing a refused call's audit row, which outlives
// the request.
const auditTimeout = 10 * time.Second

// consentPath and connectionsPath are the pages a person agrees to an app's
// calls at, and connects their accounts at.
const (
	connectionsPath = "/settings/connections"
	consentPath     = connectionsPath + "?app="
)

// Caller makes an app's call through the broker, and plans its write for
// the person.
type Caller interface {
	AppCall(ctx context.Context, caller connectors.Caller, name string, args json.RawMessage) (*sdk.CallToolResult, broker.AppAnswer)
}

// Planner plans an app's write for the person using it (CallAction.PlanFor).
type Planner interface {
	PlanFor(ctx context.Context, caller connectors.Caller, p actions.Proposal) (actions.Planned, error)
}

// Revalidator asks the identity provider about a ui session when it is
// due, as every other request of the person does (authn.Revalidator).
type Revalidator interface {
	Due(s session.Session) bool
	Check(ctx context.Context, id string, s session.Session) (session.Session, time.Time, error)
}

// Handler is POST Route: an app's call, as the person whose request gave it
// the call token, of one tool on its owner's approved list. It takes only a
// call token, from a server: no platform token, no session cookie and
// nothing a browser sends. Every call is decided afresh: the token, the
// person's session, their access to the app, the owner's approval, the
// person's yes to it and the calls made so far.
type Handler struct {
	Enabled     bool
	Tokens      *Tokens
	DB          *store.Store
	Sessions    session.Store
	Revalidator Revalidator
	Roles       config.Roles
	// Origin is where apps are served, for whether the person may still
	// open the app (authz.OpenOn).
	Origin  authz.Origin
	Broker  Caller
	Planner Planner
	Plans   *plans.Service
	Limiter *ratelimit.Buckets
	// PublicURL is where people reach the UI, for the links an answer gives.
	PublicURL string
	Now       func() time.Time
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// Answer is the body of every answer: how the call ended, the message to
// show the person, the page that puts a refusal right, and the
// connector's result or the plan a write became.
type Answer struct {
	Outcome    string              `json:"outcome"`
	Message    string              `json:"message,omitempty"`
	FixURL     string              `json:"fixUrl,omitempty"`
	Result     *sdk.CallToolResult `json:"result,omitempty"`
	PlanID     string              `json:"planId,omitempty"`
	ApproveURL string              `json:"approveUrl,omitempty"`
}

// The outcomes of Answer.
const (
	OutcomeOK               = "ok"
	OutcomeAwaitingApproval = "awaiting_approval"
	OutcomeOff              = "off"
	OutcomeBadRequest       = "bad_request"
	OutcomeFromBrowser      = "from_browser"
	OutcomeInvalidToken     = "invalid_token"
	OutcomeNoAccess         = "no_access"
	OutcomeNotApproved      = "not_approved"
	OutcomeNotAgreed        = "not_agreed"
	OutcomeNotConnected     = "not_connected"
	OutcomeRefused          = "refused"
	OutcomeTooMany          = "too_many"
	OutcomeUnavailable      = "unavailable"
	OutcomeSharedOrigin     = "shared_origin"
)

// request is a call's body: the tool, slug__tool as on the app's list, and
// its arguments, a JSON object.
type request struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled || h.Tokens == nil {
		h.answer(w, http.StatusNotFound, Answer{Outcome: OutcomeOff, Message: reasons.Msg(reasons.MsgAppCallsOff)})
		return
	}
	if !Possible(h.Origin) {
		h.answer(w, http.StatusForbidden, Answer{Outcome: OutcomeSharedOrigin, Message: reasons.Msg(reasons.MsgAppCallsNeedAppsHost)})
		return
	}
	if fromBrowser(r) {
		h.answer(w, http.StatusForbidden, Answer{Outcome: OutcomeFromBrowser, Message: reasons.Msg(reasons.MsgAppCallFromBrowser)})
		return
	}
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, err := h.Tokens.Open(raw)
	if err != nil {
		h.answer(w, http.StatusUnauthorized, Answer{Outcome: OutcomeInvalidToken, Message: reasons.Msg(reasons.MsgAppCallTokenInvalid)})
		return
	}
	var in request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.More() || in.Tool == "" {
		h.answer(w, http.StatusBadRequest, Answer{Outcome: OutcomeBadRequest, Message: reasons.Msg(reasons.MsgAppCallBodyInvalid)})
		return
	}
	// Before anything is read for it: a token names one app and person,
	// so its calls, refused ones included, are limited as theirs.
	if wait, ok := h.Limiter.Take(ratelimit.Bucket{Key: "app-call:" + claims.App + "|" + claims.Person, Spec: CallLimit}); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		h.answer(w, http.StatusTooManyRequests, Answer{Outcome: OutcomeTooMany, Message: reasons.Msg(reasons.MsgAppCallTooOften)})
		return
	}
	ctx := r.Context()
	who, ok := h.person(ctx, claims)
	if !ok {
		h.refuse(ctx, w, claims, nil, in.Tool, http.StatusUnauthorized, Answer{Outcome: OutcomeInvalidToken, Message: reasons.Msg(reasons.MsgAppCallTokenInvalid)})
		return
	}
	app, status, a := h.app(ctx, claims, who)
	if status != 0 {
		h.refuse(ctx, w, claims, &app, in.Tool, status, a)
		return
	}
	caller := connectors.Caller{
		Principal: who, Roles: authz.RolesOf(who, h.Roles), Client: "app",
		App: &connectors.AppCaller{ID: app.ID, Name: app.Name, Object: app.ObjectName(), DisplayName: app.DisplayName, Owner: app.Owner, Grant: *app.Connectors},
	}
	caller.Propose = h.proposer(caller, app)
	args := in.Arguments
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	res, end := h.Broker.AppCall(ctx, caller, in.Tool, args)
	h.answerCall(w, res, end)
}

// refuse answers a call refused before it reached the broker, for a token
// that opened, and audits it as app.call.refuse: the token's person, the
// app (app, when it was read) and the tool asked for, with the outcome. The
// broker audits every call it gets as connector.call. A row that cannot be
// written is logged; the call stays refused.
func (h *Handler) refuse(ctx context.Context, w http.ResponseWriter, claims Claims, app *model.App, tool string, status int, a Answer) {
	who, via := store.ActorStrings(model.Actor{Person: claims.Person})
	e := store.AuditEvent{Actor: who, Via: via, Action: "app.call.refuse", ObjectKind: "app", ObjectID: claims.App}
	if app != nil && app.ID == claims.App {
		e.ObjectName, e.ObjectNamespace, e.ObjectOwner = app.Name, app.Namespace, app.Owner
	}
	e.Detail, _ = json.Marshal(map[string]string{"tool": tool, "outcome": a.Outcome, "plan": claims.Plan})
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := h.DB.Audit().Append(actx, e); err != nil {
		slog.Error("audit a refused app call", "app", claims.App, "outcome", a.Outcome, "err", err)
	}
	h.answer(w, status, a)
}

// fromBrowser is true for a request a browser sent: it names an origin or
// a fetch site, or carries a cookie. A call token is for the app's server;
// a page that was handed one cannot use it from the person's browser, with
// or without their cookies, nor can another site make the person's browser
// send it.
func fromBrowser(r *http.Request) bool {
	return r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" || r.Header.Get("Sec-Fetch-Mode") != "" ||
		r.Header.Get("Cookie") != ""
}

// person is the person claims names as they are now: their ui session must
// still be live and theirs, and is asked about at the identity provider
// when that is due. false when it is not.
func (h *Handler) person(ctx context.Context, claims Claims) (authz.Principal, bool) {
	sess, err := h.Sessions.GetByID(ctx, claims.Session)
	if err != nil {
		if !errors.Is(err, session.ErrSessionNotFound) && !errors.Is(err, session.ErrSessionExpired) {
			slog.Error("read the session of an app's call", "err", err)
		}
		return authz.Principal{}, false
	}
	if sess.Kind != session.KindUI || sess.Principal.ID != claims.Person || sess.Principal.Anonymous {
		return authz.Principal{}, false
	}
	if h.Revalidator == nil {
		slog.Error("app calls have no Revalidator")
		return authz.Principal{}, false
	}
	if h.Revalidator.Due(sess) {
		fresh, _, err := h.Revalidator.Check(ctx, claims.Session, sess)
		if err != nil || fresh.Principal.ID != claims.Person {
			return authz.Principal{}, false
		}
		sess = fresh
	}
	return sess.Principal, true
}

// app is the app claims names, as it is now, when who may still open it,
// its owner's approval of its calls holds and is the one in claims, and who
// said yes to that approval. Otherwise it is the status and answer to
// refuse with.
func (h *Handler) app(ctx context.Context, claims Claims, who authz.Principal) (model.App, int, Answer) {
	app, why := usable(ctx, h.DB, h.Roles, h.Origin, claims.App, who, h.now())
	switch {
	case why == refusedNoAccess:
		return app, http.StatusForbidden, Answer{Outcome: OutcomeNoAccess, Message: reasons.Msg(reasons.MsgAppCallNoAccess)}
	case why == refusedNotApproved || why == none && app.Connectors.Plan != claims.Plan:
		return app, http.StatusForbidden, Answer{Outcome: OutcomeNotApproved, Message: reasons.Msg(reasons.MsgAppCallNotApproved)}
	case why != none:
		return app, http.StatusServiceUnavailable, Answer{Outcome: OutcomeUnavailable, Message: reasons.Msg(reasons.MsgServerError)}
	}
	agreed, err := agreedTo(ctx, h.DB, who.ID, app)
	switch {
	case err != nil:
		return app, http.StatusServiceUnavailable, Answer{Outcome: OutcomeUnavailable, Message: reasons.Msg(reasons.MsgServerError)}
	case !agreed:
		return app, http.StatusForbidden, Answer{Outcome: OutcomeNotAgreed, Message: reasons.Msg(reasons.MsgAppCallNotAgreed, appName(app)),
			FixURL: h.link(consentPath + url.QueryEscape(app.ID))}
	}
	return app, 0, Answer{}
}

// refused is why an app may not call as a person now.
type refused int

const (
	none               refused = iota
	refusedNoAccess            // gone, or the person may not open it
	refusedNotApproved         // no approval of its calls, or a void one
	refusedFailed              // it could not be checked
)

// usable is the app id names as it is now, and none when who may still
// open it and its owner's approval of its calls holds; else why not.
func usable(ctx context.Context, db *store.Store, roles config.Roles, origin authz.Origin, id string, who authz.Principal, now time.Time) (model.App, refused) {
	app, err := db.Apps().Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !app.DeletedAt.IsZero():
		return app, refusedNoAccess
	case err != nil:
		slog.Error("read an app that calls connectors", "app", id, "err", err)
		return app, refusedFailed
	}
	var tpl *model.Template
	if t, err := db.Templates().Get(ctx, app.Template); err == nil {
		tpl = &t
	}
	parent, err := db.Apps().ParentOf(ctx, &app)
	if err != nil {
		slog.Error("read the parent of an app that calls connectors", "app", app.ID, "err", err)
		return app, refusedFailed
	}
	d, refusal := authz.OpenOn(who, authz.RolesOf(who, roles), authz.Object{App: &app, Parent: parent, Template: tpl}, origin)
	if !d.Allowed || refusal != "" {
		return app, refusedNoAccess
	}
	if app.Connectors == nil {
		return app, refusedNotApproved
	}
	void, err := GrantVoid(ctx, db, &app, now)
	switch {
	case err != nil:
		slog.Error("check an app's grant", "app", app.ID, "err", err)
		return app, refusedFailed
	case void != "":
		return app, refusedNotApproved
	}
	return app, none
}

// agreedTo is whether person said yes to app's calls as its owner approved
// them now.
func agreedTo(ctx context.Context, db *store.Store, person string, app model.App) (bool, error) {
	c, err := db.AppCallConsents().Get(ctx, person, app.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		slog.Error("read a person's yes to an app's calls", "app", app.ID, "err", err)
		return false, err
	}
	return c.Plan == app.Connectors.Plan, nil
}

// proposer stores the write the broker planned for the person using app as
// their own plan, naming the app and its owner.
func (h *Handler) proposer(caller connectors.Caller, app model.App) func(context.Context, actions.Proposal) (connectors.Proposed, error) {
	return func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
		ctx = plans.Proposing(ctx)
		pl, err := h.Planner.PlanFor(ctx, caller, p)
		var refused *broker.Refusal
		switch {
		case errors.As(err, &refused):
			return connectors.Proposed{}, &connectors.ProposalRefused{Text: refused.Message}
		case err != nil:
			return connectors.Proposed{}, err
		}
		stored, err := h.Plans.Create(ctx, caller.Principal.ID, plans.SourceApp,
			plans.Requester{App: app.Name, AppName: appName(app), AppOwner: app.Owner}, pl)
		if err != nil {
			return connectors.Proposed{}, err
		}
		return connectors.Proposed{ID: stored.ID, ApproveURL: h.link("/approvals/" + stored.ID)}, nil
	}
}

// answerCall answers with how the broker ended the call.
func (h *Handler) answerCall(w http.ResponseWriter, res *sdk.CallToolResult, end broker.AppAnswer) {
	text := ""
	if res != nil && len(res.Content) == 1 {
		if t, ok := res.Content[0].(*sdk.TextContent); ok {
			text = t.Text
		}
	}
	switch end {
	case broker.AppDone:
		h.answer(w, http.StatusOK, Answer{Outcome: OutcomeOK, Result: res})
	case broker.AppProposed:
		out, _ := res.StructuredContent.(map[string]any)
		id, _ := out["planId"].(string)
		approve, _ := out["approveUrl"].(string)
		h.answer(w, http.StatusAccepted, Answer{Outcome: OutcomeAwaitingApproval, Message: reasons.Msg(reasons.MsgAppCallAwaitingApproval),
			PlanID: id, ApproveURL: approve, FixURL: approve})
	case broker.AppNotConnected:
		h.answer(w, http.StatusConflict, Answer{Outcome: OutcomeNotConnected, Message: text, FixURL: h.link(connectionsPath)})
	case broker.AppRefused:
		h.answer(w, http.StatusForbidden, Answer{Outcome: OutcomeRefused, Message: text})
	default:
		h.answer(w, http.StatusBadGateway, Answer{Outcome: OutcomeUnavailable, Message: text})
	}
}

func (h *Handler) answer(w http.ResponseWriter, status int, a Answer) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(a)
}

// link is path on the UI's public address.
func (h *Handler) link(path string) string {
	return strings.TrimRight(h.PublicURL, "/") + path
}

// appName is how an app is named to people: its display name, else its
// short name.
func appName(app model.App) string {
	if app.DisplayName != "" {
		return app.DisplayName
	}
	return app.Name
}
