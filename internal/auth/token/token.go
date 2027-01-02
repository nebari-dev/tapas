// Package token implements personal API tokens stored in the database, the
// way sessions are (internal/auth/session).
//
// A token reads javo_<id>_<secret>. The id (10 random bytes, base32) is the
// row's id and is shown in lists; the secret (32 random bytes, base64url) is
// shown once, at creation, and never stored. The row keeps the SHA-256 of the
// whole token: a token is 256 bits from
// crypto/rand, so a fast hash is enough (OWASP Password Storage Cheat Sheet:
// slow hashes are for low-entropy secrets), and the comparison is constant
// time (crypto/subtle), so the lookup by id cannot become a timing oracle for
// the secret. Clients send the token as an RFC 6750 bearer token.
package token

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Prefix starts every token, so people and secret scanners recognise one.
const Prefix = model.ProductName + "_"

// Scope is what a token may do.
type Scope string

const (
	// ScopeRead allows GET and HEAD only.
	ScopeRead Scope = "read"
	// ScopePropose allows GET and HEAD, and storing a proposed change
	// (POST /api/plans) that a person then approves in the browser: the
	// token an agent gets over MCP, which cannot make a change itself.
	ScopePropose Scope = "propose"
	// ScopeReadWrite allows everything its owner may do through the API as a
	// member: an admin's roles stay out of it.
	ScopeReadWrite Scope = "read-write"
	// ScopeAdmin is ScopeReadWrite with the owner's admin roles too. Only an
	// admin can make one, in the browser, and only with an expiry of at most
	// AdminMaxLifetime.
	ScopeAdmin Scope = "admin"
	// ScopeConnectors is the run token a job with an approved call list,
	// or a workflow job, gets, which only the jobs controller mints. Under
	// /api/ it may use only its run's own routes (RunRoute), and no person
	// may pick it (Personal is false).
	ScopeConnectors Scope = "connectors"
	// ScopeChannel is the token of the app that works for a Slack channel,
	// whose answers everyone there reads. Only the workspace controller
	// makes one. It may use ChannelRoutes and nothing else, so a gateway of
	// a version that does not know it refuses it everywhere.
	ScopeChannel Scope = "channel"
	// ScopeModel is the token of an app without API access whose owner
	// turned model access on. Only the workspace controller makes one. It
	// may use ModelRoute and nothing else, reads included, so a gateway of a
	// version that does not know it refuses it everywhere.
	ScopeModel Scope = "model"
)

// ChannelRoutes are what a ScopeChannel token may use, as http.ServeMux
// patterns: nothing they answer is the person's.
var ChannelRoutes = []string{
	ModelRoute + "/",
	"GET /api/branding",
	"GET /api/engines",
	"GET /api/idle-stop",
	"GET /api/info",
	"GET /api/openapi.json",
	"GET /api/sizes",
	"GET /api/templates",
	// Only the apps made for the channel are there (apps.Workspaces.byName).
	"GET /api/workspaces",
	"POST /api/workspaces",
	"GET /api/workspaces/{name}",
	"GET /api/workspaces/{name}/diagnosis",
	"GET /api/workspaces/{name}/events",
	"GET /api/workspaces/{name}/logs",
	"GET /api/workspaces/{name}/steps/{step}/log",
	"POST /api/workspaces/{name}/restart",
	"POST /api/workspaces/{name}/start",
	"POST /api/workspaces/{name}/stop",
	"PUT /api/workspaces/{name}/env",
	"PUT /api/workspaces/{name}/idle-stop",
	"PUT /api/workspaces/{name}/launch",
	"PUT /api/workspaces/{name}/size",
	"PUT /api/workspaces/{name}/thumbnail",
}

// channelNever are the routes that a pattern of ChannelRoutes covers and a
// ScopeChannel token may not use all the same.
var channelNever = []string{"GET /api/workspaces/export"}

var channelMux = func() *http.ServeMux {
	mux := http.NewServeMux()
	for _, route := range slices.Concat(ChannelRoutes, channelNever) {
		mux.Handle(route, http.NotFoundHandler())
	}
	return mux
}()

// AdminMaxLifetime is the longest an admin token may live.
const AdminMaxLifetime = 30 * 24 * time.Hour

// PlansRoute is the one route a propose token may write to.
const PlansRoute = "/api/plans"

// RunRoute is where a job's run reaches Tapas with its run token: the
// route itself and every path under it, and nothing else under /api/.
const RunRoute = "/api/run"

// ModelRoute is the gateway's model endpoint (agentproxy.Route), which a
// run token may also call: the gateway admits it there only for a run of
// an installed workflow whose owner accepted that it uses a model.
const ModelRoute = "/api/ai/openai/v1"

// ScopeFor is the scope of the token an app with access (model.APIAccess*)
// gets; "" for None or an unknown value.
func ScopeFor(access string) Scope {
	switch access {
	case model.APIAccessRead:
		return ScopeRead
	case model.APIAccessReadWrite:
		return ScopeReadWrite
	case model.APIAccessModel:
		return ScopeModel
	}
	return ""
}

// ScopeOf is the scope of the token app a from template t gets; "" for none.
// One of a channel never has its owner's API access.
func ScopeOf(a *model.App, t *model.Template) Scope {
	scope := ScopeFor(model.TokenAccessOf(a, t))
	if scope != "" && scope != ScopeModel && a.Channel != "" {
		return ScopeChannel
	}
	return scope
}

// Valid reports whether s is a known scope, so the store may make and read
// it. A person may pick only a Personal one.
func (s Scope) Valid() bool {
	return s.Personal() || s == ScopeConnectors || s == ScopeChannel || s == ScopeModel
}

// Personal reports whether s is one of the scopes a person may pick: read,
// propose, read-write and admin. ScopeConnectors, ScopeChannel and
// ScopeModel are not.
func (s Scope) Personal() bool {
	return s == ScopeRead || s == ScopePropose || s == ScopeReadWrite || s == ScopeAdmin
}

// Allows reports whether a token of this scope may make a request with
// method to the URL path p.
func (s Scope) Allows(method, p string) bool {
	switch s {
	case ScopeConnectors:
		return under(RunRoute, p) || under(ModelRoute, p)
	case ScopeModel:
		return under(ModelRoute, p)
	}
	if s == ScopeChannel {
		if p == "" || path.Clean(p) != p {
			return false
		}
		_, pattern := channelMux.Handler(&http.Request{Method: method, URL: &url.URL{Path: p}})
		return pattern != "" && !slices.Contains(channelNever, pattern)
	}
	if method == http.MethodGet || method == http.MethodHead {
		return s.Valid()
	}
	switch s {
	case ScopeReadWrite, ScopeAdmin:
		return true
	case ScopePropose:
		return method == http.MethodPost && path.Clean("/"+p) == PlansRoute
	}
	return false
}

// under reports whether the URL path p, written without "..", is route or
// below it.
func under(route, p string) bool {
	return path.Clean("/"+p) == p && (p == route || strings.HasPrefix(p, route+"/"))
}

// Elevated reports whether a token of this scope acts with its owner's admin
// roles.
func (s Scope) Elevated() bool { return s == ScopeAdmin }

// AtLeast reports whether s is the same as min or above it, in the order
// read, propose, read-write, admin. It is false when either is unknown or
// one of the others, which are not in that order.
func (s Scope) AtLeast(min Scope) bool {
	order := []Scope{ScopeRead, ScopePropose, ScopeReadWrite, ScopeAdmin}
	i, j := slices.Index(order, s), slices.Index(order, min)
	return i >= 0 && j >= 0 && i >= j
}

// lastUseEvery is how often a token's last use is written at most.
const lastUseEvery = time.Minute

const (
	idBytes     = 10
	secretBytes = 32
)

var (
	// ErrInvalid is any token that does not authenticate: malformed,
	// unknown, revoked, wrong secret or expired. Callers answer them alike.
	ErrInvalid = errors.New("invalid token")
	// ErrNotFound is a token id that is not one of the owner's tokens.
	ErrNotFound = errors.New("token not found")
)

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

var (
	idLen     = idEncoding.EncodedLen(idBytes)
	secretLen = base64.RawURLEncoding.EncodedLen(secretBytes)
)

// Pattern matches a token's text inside other text, so a secret scanner can
// hide every token whatever surrounds it.
var Pattern = regexp.MustCompile(regexp.QuoteMeta(Prefix) + fmt.Sprintf(`[a-z2-7]{%d}_[A-Za-z0-9_-]{%d}`, idLen, secretLen))

// App is the app a token was made for. Name is the name of the app's Pod and
// Service (its object name); Short is the name people see.
type App struct {
	Namespace string
	Name      string
	Short     string
}

// Token is a token's record, never its secret.
type Token struct {
	ID    string
	Name  string
	Owner string // the person's name
	Scope Scope
	// CreatedAt is set by Create.
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	// App is set on a token made for one app; it ends with the app.
	App *App
	// Job is the row id of the job a token was made for; it ends with the job.
	Job string
}

// Workload reports whether t was made for an app or a job rather than by a
// person: it lives where others can make it act, so it is kept from its
// owner's secrets.
func (t Token) Workload() bool { return t.App != nil || t.Job != "" }

// Prefix is the part of the token text that is safe to show: the product
// prefix and the id.
func (t Token) Prefix() string { return Prefix + t.ID + "_" }

// generate returns a new token text and its id.
func generate() (text, id string, err error) {
	raw := make([]byte, idBytes+secretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate token: %w", err)
	}
	id = strings.ToLower(idEncoding.EncodeToString(raw[:idBytes]))
	return Prefix + id + "_" + base64.RawURLEncoding.EncodeToString(raw[idBytes:]), id, nil
}

// parse returns the id of a well-formed token text.
func parse(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, Prefix)
	if !ok || len(rest) != idLen+1+secretLen || rest[idLen] != '_' {
		return "", false
	}
	id, secret := rest[:idLen], rest[idLen+1:]
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '2' && r <= '7') {
			return "", false
		}
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(secret); err != nil {
		return "", false
	}
	return id, true
}

func digest(text string) []byte {
	sum := sha256.Sum256([]byte(text))
	return sum[:]
}

// DBStore keeps tokens in the api_tokens table.
type DBStore struct {
	Tokens *store.Tokens
	Now    func() time.Time // nil means time.Now
}

func (s *DBStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Create stores a new token for t.Owner, who must be a known person, and
// returns its text, the only time the text exists outside the caller. ID and
// CreatedAt are filled in. The creation is audited under actor.
func (s *DBStore) Create(ctx context.Context, actor model.Actor, t Token) (string, Token, error) {
	if t.Owner == "" || !t.Scope.Valid() {
		return "", Token{}, fmt.Errorf("create token: owner %q, scope %q", t.Owner, t.Scope)
	}
	text, id, err := generate()
	if err != nil {
		return "", Token{}, err
	}
	t.ID, t.CreatedAt, t.LastUsedAt = id, s.now().UTC().Truncate(time.Second), nil
	row := store.APIToken{
		ID: id, Owner: t.Owner, Name: t.Name, Scope: string(t.Scope), Hash: hex.EncodeToString(digest(text)),
		Prefix: t.Prefix(), CreatedAt: t.CreatedAt, Job: t.Job,
	}
	if t.ExpiresAt != nil {
		row.ExpiresAt = *t.ExpiresAt
	}
	if t.App != nil {
		row.App = &store.TokenApp{ObjectName: t.App.Name}
	}
	if _, err := s.Tokens.Create(ctx, actor, row); err != nil {
		return "", Token{}, fmt.Errorf("create token: %w", err)
	}
	return text, t, nil
}

// tokenOf reads a row; a row with a scope this code does not know is not a token.
func tokenOf(r store.APIToken) (Token, bool) {
	t := Token{ID: r.ID, Name: r.Name, Owner: r.Owner, Scope: Scope(r.Scope), CreatedAt: r.CreatedAt, Job: r.Job}
	if !t.Scope.Valid() {
		return Token{}, false
	}
	if !r.ExpiresAt.IsZero() {
		at := r.ExpiresAt
		t.ExpiresAt = &at
	}
	if !r.LastUsedAt.IsZero() {
		at := r.LastUsedAt
		t.LastUsedAt = &at
	}
	if r.App != nil {
		t.App = &App{Namespace: r.App.Namespace, Name: r.App.ObjectName, Short: r.App.Name}
	}
	return t, true
}

func (s *DBStore) expired(t Token) bool {
	return t.ExpiresAt != nil && !s.now().Before(*t.ExpiresAt)
}

// Authenticate returns the record of a live token, or ErrInvalid.
func (s *DBStore) Authenticate(ctx context.Context, text string) (Token, error) {
	id, ok := parse(text)
	if !ok {
		return Token{}, ErrInvalid
	}
	row, err := s.Tokens.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return Token{}, ErrInvalid
	}
	if err != nil {
		return Token{}, fmt.Errorf("read token: %w", err)
	}
	want, err := hex.DecodeString(row.Hash)
	if err != nil || subtle.ConstantTimeCompare(want, digest(text)) != 1 {
		return Token{}, ErrInvalid
	}
	t, ok := tokenOf(row)
	if !ok || s.expired(t) {
		return Token{}, ErrInvalid
	}
	return t, nil
}

// Get returns the record of the token with this id, live or expired, or
// ErrNotFound.
func (s *DBStore) Get(ctx context.Context, id string) (Token, error) {
	row, err := s.Tokens.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("read token: %w", err)
	}
	if t, ok := tokenOf(row); ok {
		return t, nil
	}
	return Token{}, ErrNotFound
}

// Exists reports whether a token with this id has a row.
func (s *DBStore) Exists(ctx context.Context, id string) (bool, error) {
	_, err := s.Tokens.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Touch records that t was used now, unless it was already recorded less than
// a minute ago. Failures are logged: a missed last-use time never fails a request.
func (s *DBStore) Touch(ctx context.Context, t Token) {
	now := s.now()
	if t.LastUsedAt != nil && now.Sub(*t.LastUsedAt) < lastUseEvery {
		return
	}
	if err := s.Tokens.Touch(ctx, t.ID, now, lastUseEvery); err != nil {
		slog.Warn("record token use", "err", err)
	}
}

// List returns owner's tokens, newest first, expired ones included until the
// janitor removes them.
func (s *DBStore) List(ctx context.Context, owner string) ([]Token, error) {
	rows, err := s.Tokens.List(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	out := make([]Token, 0, len(rows))
	for _, r := range rows {
		if t, ok := tokenOf(r); ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// Revoke deletes owner's token id and returns its record; a token of someone
// else, or none, is ErrNotFound. It is audited under actor.
func (s *DBStore) Revoke(ctx context.Context, actor model.Actor, owner, id string) (Token, error) {
	row, err := s.Tokens.Revoke(ctx, actor, owner, id)
	if errors.Is(err, store.ErrNotFound) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("revoke token: %w", err)
	}
	t, _ := tokenOf(row)
	return t, nil
}

// RevokeForApp deletes the tokens made for the app with row id appID,
// except those of scope keep; keep "" deletes them all.
func (s *DBStore) RevokeForApp(ctx context.Context, actor model.Actor, appID string, keep Scope) (int64, error) {
	return s.Tokens.RevokeForApp(ctx, actor, appID, string(keep))
}

// AppCheck reports whether a token of scope made for app a is still
// wanted: the app exists and has API access of that scope.
type AppCheck func(ctx context.Context, a App, scope Scope) (bool, error)

// JobCheck reports whether a token of scope made for the job with row id job
// is still wanted (the job exists, is not deleted, and its template gives its
// runs a token of that scope), and the template the job runs on.
type JobCheck func(ctx context.Context, job string, scope Scope) (template string, wanted bool, err error)

// DeleteFor deletes every token of owner: for example when the local account
// is removed.
func (s *DBStore) DeleteFor(ctx context.Context, actor model.Actor, owner string) (int64, error) {
	return s.Tokens.DeleteFor(ctx, actor, owner)
}

// Sweep deletes expired tokens, tokens of apps marked deleted and app tokens
// their app no longer wants (wanted reports false: its API access changed),
// and returns how many. Every replica of the gateway runs it, so the
// unwanted ones are revoked, and audited, as model.SystemGateway.
func (s *DBStore) Sweep(ctx context.Context, wanted AppCheck) (int64, error) {
	n, err := s.Tokens.Sweep(ctx, s.now())
	if err != nil {
		return n, err
	}
	rows, err := s.Tokens.ListForApps(ctx)
	if err != nil {
		return n, fmt.Errorf("list app tokens: %w", err)
	}
	var errs []error
	for _, r := range rows {
		t, ok := tokenOf(r)
		keep := false
		if ok {
			if keep, err = wanted(ctx, *t.App, t.Scope); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if keep {
			continue
		}
		switch _, err := s.Tokens.Revoke(ctx, model.Actor{System: model.SystemGateway}, r.Owner, r.ID); {
		case err == nil:
			n++
		case !errors.Is(err, store.ErrNotFound):
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// RunJanitor calls Sweep every interval until ctx is done. Every gateway
// replica runs it; deletes are idempotent.
func (s *DBStore) RunJanitor(ctx context.Context, every time.Duration, wanted AppCheck) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.Sweep(ctx, wanted); err != nil {
				slog.Error("sweep tokens", "err", err)
			}
		}
	}
}
