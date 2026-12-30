// Package appmcp puts the tools an app serves over MCP on the platform's MCP
// endpoint, for the people who may open the app. Each app whose owner set
// a tools path (model.App.ToolsPath) is one more connector of the
// connectors' broker, behind the three interfaces the broker already uses:
// its connectors (Connectors), the bearer of each call (Tokens) and where
// calls go (Forwarder). The broker's steps then apply as they do to an
// admin's connector: a tool the app does not mark as read only becomes a
// plan its caller approves, the organisation's rules are asked, and every
// call is audited.
//
// An app's code is written by someone who is not the caller, so what it
// sends is untrusted: its tools' names, texts and schemas are cut to size
// and count (clean.go), every name sits under a prefix of the app's own
// that no connector or platform tool can have (Slug), and its answers are
// bounded too. Who may use the tools is the app's sharing as it is at each
// call (mayOpen); the app learns who calls from a short-lived token signed
// for that app alone (identity.go).
package appmcp

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Apps is where apps are read: the store in production.
type Apps interface {
	Get(ctx context.Context, id string) (model.App, error)
	ListAll(ctx context.Context) ([]model.App, error)
}

// Templates is where templates are read: the store in production.
type Templates interface {
	Get(ctx context.Context, name string) (model.Template, error)
}

// Backend is how the app proxy reaches an app: its server's address, the
// path prefix it serves under, whether the template strips that prefix, and
// the template's own headers.
type Backend struct {
	URL         *url.URL
	Prefix      string
	StripPrefix bool
	Headers     http.Header
}

// Config wires the app connectors. Apps, Templates, Resolve, AppURL and
// Identity are required.
type Config struct {
	Apps      Apps
	Templates Templates
	// Resolve is the app's backend, as the app proxy reaches it.
	Resolve func(ctx context.Context, app *model.App, tpl *model.Template) (Backend, error)
	// AppURL is the absolute address people open app at: the audience of
	// the identity an app is sent.
	AppURL func(app *model.App) string
	// Identity signs the token that tells an app who calls.
	Identity *Identity
	// Limit bounds the calls and listings of one person on one app, and
	// AppLimit those of everyone on one app; zero is the default.
	Limit, AppLimit ratelimit.Spec
	// Transport reaches apps; nil is one that dials at most ConnectTimeout,
	// uses no outbound proxy from the environment and keeps no connection
	// to an app open for long.
	Transport http.RoundTripper
}

// Limits of how long an app is waited for and how often it is asked.
const (
	ConnectTimeout = 2 * time.Second
	ListTimeout    = 10 * time.Second
	CallTimeout    = 30 * time.Second
)

var (
	defaultLimit    = ratelimit.Spec{Every: time.Second, Burst: 30}
	defaultAppLimit = ratelimit.Spec{Every: 20 * time.Millisecond, Burst: 200}
)

// Source is the app connectors over c.
type Source struct {
	c       Config
	buckets *ratelimit.Buckets
	apps    *client.Client
}

// New returns the app connectors over c.
func New(c Config) *Source {
	if c.Limit == (ratelimit.Spec{}) {
		c.Limit = defaultLimit
	}
	if c.AppLimit == (ratelimit.Spec{}) {
		c.AppLimit = defaultAppLimit
	}
	s := &Source{c: c, buckets: ratelimit.NewBuckets()}
	tr := c.Transport
	if tr == nil {
		tr = appTransport()
	}
	s.apps = &client.Client{HTTP: &http.Client{Transport: &toApp{s: s, next: tr}}, ConnectTimeout: ConnectTimeout, ListTimeout: ListTimeout, CallTimeout: CallTimeout}
	return s
}

// Identity is what signs the identities apps are sent.
func (s *Source) Identity() *Identity { return s.c.Identity }

// Wrap is conns, tokens and fwd with every app that offers tools added as
// a connector of its own.
func (s *Source) Wrap(conns broker.Connectors, tokens connectors.TokenSource, fwd client.Forwarder) (broker.Connectors, connectors.TokenSource, client.Forwarder) {
	return withApps{base: conns, s: s}, appTokens{base: tokens, s: s}, appForwarder{base: fwd, s: s}
}

// targetScheme marks the address of an app connector: app://<app id><path>.
// The broker passes it to Forwarder as it is; no admin's connector can have
// it (connectors.CheckURL takes http and https only), so only the app
// forwarder ever reaches an app.
const targetScheme = "app"

// connectorIDPrefix starts an app connector's id: "app:<app id>". A plan
// pins it, so an app deleted and made again under the same name is not the
// one a person approved.
const connectorIDPrefix = "app:"

// Slug is the short name of app id's tools on the MCP endpoint:
// connectors.AppSlugPrefix and ten letters and digits from a hash of the
// app's id, which the store makes and its owner cannot choose. A
// connector's slug never holds "-" and a platform tool's name never holds
// connectors.ToolSeparator, so app-<x>__<tool> can be neither.
func Slug(id string) string {
	sum := sha256.Sum256([]byte("app tools\x00" + id))
	return connectors.AppSlugPrefix + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:]))[:connectors.AppSlugLen]
}

// offers reports whether app offers tools now: a valid path, not a
// preview, not being deleted.
func offers(app *model.App) bool {
	return app.ToolsPath != "" && model.ValidToolsPath(app.ToolsPath) && app.ParentID == "" && app.DeletedAt.IsZero()
}

// connectorOf is app as a connector of the broker. Its address names the
// app and the path, so a call is sent there and nowhere else, and a plan
// approved for one path is refused once the owner moves the tools.
func connectorOf(app *model.App) connectors.Connector {
	name := nameOf(app)
	return connectors.Connector{
		ID: connectorIDPrefix + app.ID, Slug: Slug(app.ID), Name: name,
		URL:     targetScheme + "://" + app.ID + app.ToolsPath,
		Enabled: true, AllowedGroups: []string{"*"}, Rev: strconv.FormatInt(app.Version, 10),
		NotConnected: reasons.Msg(reasons.MsgAppToolsStopped, name),
	}
}

// maxNameRunes is the most characters of an app's name a tool shows.
const maxNameRunes = 60

// nameOf is how app's tools name it, before each description, on a plan and
// in the audit log: its name as its owner gave it, cut to size and cleaned,
// with its owner, so it cannot pass for a connector or a platform tool.
func nameOf(app *model.App) string {
	display := oneLine(app.DisplayName, maxNameRunes)
	if display == "" {
		display = app.Name
	}
	return "App " + strconv.Quote(display) + " of " + naming.IdentityReadable(app.Owner)
}

// oneLine is s on one line, without control, format or separator
// characters, at most n characters long.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s)), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return s
}

// isApp reports whether c is an app connector.
func isApp(c connectors.Connector) bool {
	return strings.HasPrefix(c.ID, connectorIDPrefix) && connectors.ValidAppSlug(c.Slug)
}

// errGone is an app that no longer offers the tools a connector named.
var errGone = errors.New("appmcp: the app no longer offers these tools")

// live is the app behind c as it is now, with its template, while it still
// offers its tools at c's address.
func (s *Source) live(ctx context.Context, c connectors.Connector) (*model.App, *model.Template, error) {
	return s.liveAt(ctx, strings.TrimPrefix(c.ID, connectorIDPrefix), c.URL)
}

// liveAt is app id as it is now, with its template, while it offers its
// tools at target (its connector's URL).
func (s *Source) liveAt(ctx context.Context, id, target string) (*model.App, *model.Template, error) {
	app, err := s.c.Apps.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, nil, errGone
	case err != nil:
		return nil, nil, err
	}
	if !offers(&app) || connectorOf(&app).URL != target {
		return nil, nil, errGone
	}
	tpl, err := s.c.Templates.Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, nil, errGone
	case err != nil:
		return nil, nil, err
	}
	return &app, &tpl, nil
}

// mayOpen reports whether caller's person may open app now, by its sharing:
// its owner, or someone it is shared with. A platform admin's right to open
// any app is not a share and gives no tools; nobody signed out gets any,
// a public app's included.
func mayOpen(caller connectors.Caller, app *model.App, tpl *model.Template) bool {
	p := caller.Principal
	if p.Anonymous || p.ID == "" {
		return false
	}
	d := authz.Decide(p, caller.Roles, authz.ActOpenApp, authz.Object{App: app, Template: tpl})
	return d.Allowed && d.Via != "platform-admin"
}

// running reports whether app is up to answer: not stopped, not held after
// a restore, and running.
func running(app *model.App, now time.Time) bool {
	return !app.Paused && !app.Held(now) && app.Status.Phase == "Running"
}

// withApps is the connectors with every app that offers tools after them.
type withApps struct {
	base broker.Connectors
	s    *Source
}

func (w withApps) ListEnabled(ctx context.Context) ([]connectors.Connector, error) {
	conns, err := w.base.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := w.s.c.Apps.ListAll(ctx)
	if err != nil {
		// The admins' connectors still work.
		slog.Error("list the apps that offer tools", "err", err)
		return conns, nil
	}
	for i := range apps {
		if offers(&apps[i]) {
			conns = append(conns, connectorOf(&apps[i]))
		}
	}
	return conns, nil
}

func (w withApps) BySlug(ctx context.Context, slug string) (connectors.Connector, error) {
	if !connectors.ValidAppSlug(slug) {
		return w.base.BySlug(ctx, slug)
	}
	apps, err := w.s.c.Apps.ListAll(ctx)
	if err != nil {
		return connectors.Connector{}, err
	}
	for i := range apps {
		if offers(&apps[i]) && Slug(apps[i].ID) == slug {
			return connectorOf(&apps[i]), nil
		}
	}
	return connectors.Connector{}, store.ErrNotFound
}

// AppTool is one of an app's tools as a person gets it on the MCP endpoint:
// its name there (the app's slug, connectors.ToolSeparator, its own name),
// its title and description as cleaned, and whether the app says it only
// reads (a tool that does not asks for approval).
type AppTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`
}

// Tools are app's tools as caller gets them on the MCP endpoint, asked of
// the app as caller, with the same checks and limits as a listing there:
// connectors.ErrNotForCaller when caller may not use them (or app offers
// none), connectors.ErrNotConnected when app is not running.
func (s *Source) Tools(ctx context.Context, app *model.App, caller connectors.Caller) ([]AppTool, error) {
	if !offers(app) {
		return nil, connectors.ErrNotForCaller
	}
	conn := connectorOf(app)
	bearer, err := appTokens{s: s}.TokenFor(ctx, conn, caller)
	if err != nil {
		return nil, err
	}
	tools, err := appForwarder{s: s}.ListTools(ctx, client.Target{URL: conn.URL}, bearer)
	if err != nil {
		return nil, err
	}
	out := make([]AppTool, len(tools))
	for i, t := range tools {
		out[i] = AppTool{Name: conn.Slug + connectors.ToolSeparator + t.Name, Title: t.Title, Description: t.Description, ReadOnly: t.Annotations.ReadOnlyHint}
	}
	return out, nil
}
