package authn_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestMeShowsGroupsAndRolesFromConfig(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	me := apitest.Decode[struct {
		ID, Username  string
		Groups, Roles []string
	}](t, f.Do("GET", "/api/me", "", c))
	if me.ID != local.UserID("alice") || me.Username != "alice" {
		t.Fatalf("me %+v", me)
	}
	if len(me.Groups) != 1 || me.Groups[0] != "javo-admins" {
		t.Fatalf("groups %v", me.Groups)
	}
	sort.Strings(me.Roles)
	if len(me.Roles) != 2 || me.Roles[0] != "member" || me.Roles[1] != "platform-admin" {
		t.Fatalf("roles %v", me.Roles)
	}
}

func TestLoginCreatesThePersonTheSessionNames(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	f.LoginAlice()
	p, err := f.People.ByName(context.Background(), local.UserID("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Subjects) != 1 || p.Subjects[0].Issuer != "local" || p.Subjects[0].Subject != "alice" {
		t.Fatalf("subjects %+v", p.Subjects)
	}
	if len(p.Groups) != 1 || p.Groups[0] != "javo-admins" {
		t.Fatalf("groups %+v", p.Groups)
	}
}

func TestOptionsListLocalOnlyWhenEnabled(t *testing.T) {
	t.Parallel()
	on := apitest.New(t, apitest.Options{})
	w := on.Do("GET", "/api/auth/options", "", nil) // public: no cookie
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	got := apitest.Decode[[]authprovider.LoginOption](t, w)
	if len(got) != 1 || got[0].ID != "local" || got[0].Kind != "password" {
		t.Fatalf("options %+v", got)
	}

	off := apitest.New(t, apitest.Options{NoLocal: true})
	if got := apitest.Decode[[]authprovider.LoginOption](t, off.Do("GET", "/api/auth/options", "", nil)); len(got) != 0 {
		t.Fatalf("options with local disabled: %+v", got)
	}
	if w := off.Do("POST", "/api/auth/local/login", `{"username":"alice","password":"alice-password"}`, nil); w.Code != http.StatusNotFound {
		t.Fatalf("login with local disabled: %d", w.Code)
	}
}

func TestDeletedLocalAccountEndsSessionAtNextRevalidation(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusOK {
		t.Fatalf("before revalidation: %d", w.Code)
	}
	users := &local.DBUsers{Accounts: f.Db.LocalAccounts()}
	if err := users.Remove(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	// Until RevalidateAt passes the session is still good.
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusOK {
		t.Fatalf("before RevalidateAt: %d", w.Code)
	}
	f.ExpireRevalidation(c)
	w := f.Do("GET", "/api/me", "", c)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("after revalidation: %d", w.Code)
	}
	if p := apitest.Decode[apitest.Problem](t, w); p.Title != "Your session ended. Sign in again." || p.Title != reasons.Msg(reasons.MsgSessionEnded) {
		t.Fatalf("title %q", p.Title)
	}
	if _, err := f.Store.Get(context.Background(), c.Value); err == nil {
		t.Fatal("revoked session still stored")
	}
}

func TestRevalidationPicksUpChangedGroups(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	users := &local.DBUsers{Accounts: f.Db.LocalAccounts()}
	h, _ := local.HashPassword("alice-password")
	if err := users.Add(context.Background(), "alice", h, []string{"javo-viewers"}, true); err != nil {
		t.Fatal(err)
	}
	f.ExpireRevalidation(c)
	me := apitest.Decode[struct{ Groups, Roles []string }](t, f.Do("GET", "/api/me", "", c))
	if len(me.Groups) != 1 || me.Groups[0] != "javo-viewers" || len(me.Roles) != 1 || me.Roles[0] != "member" {
		t.Fatalf("me %+v", me)
	}
}

func TestUnreachableProviderKeepsSessionUntilGraceEnds(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	clock := now
	f := apitest.New(t, apitest.Options{Extra: []authprovider.Provider{apitest.StubProvider{Err: authprovider.ErrUnavailable}}, Now: func() time.Time { return clock }})
	tok, err := f.Store.Create(context.Background(), session.Session{
		Principal: apitest.PrincipalFor("bob-1"), Provider: "stub", Kind: session.KindUI,
		Expires: now.Add(24 * time.Hour), RevalidateAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := f.Cookie(tok)

	w := f.Do("GET", "/api/me", "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("inside grace: %d", w.Code)
	}
	want := now.Add(-time.Minute).Add(15 * time.Minute).Format(time.RFC3339)
	if got := w.Header().Get(authn.IdpUnreachableHeader); got != want {
		t.Fatalf("%s = %q, want %q", authn.IdpUnreachableHeader, got, want)
	}
	wantText := reasons.Msg(reasons.MsgIdpOutageBanner, "12:14 UTC")
	if got := w.Header().Get(authn.IdpUnreachableMessageHeader); got != wantText {
		t.Fatalf("%s = %q, want %q", authn.IdpUnreachableMessageHeader, got, wantText)
	}

	clock = now.Add(15 * time.Minute) // RevalidateAt + grace has passed
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusUnauthorized {
		t.Fatalf("after grace: %d", w.Code)
	}
}

func TestSessionOfASwitchedOffProviderEnds(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	tok, err := f.Store.Create(context.Background(), session.Session{
		Principal: apitest.PrincipalFor("bob-1"), Provider: "gone", Kind: session.KindUI,
		RevalidateAt: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := f.Do("GET", "/api/me", "", f.Cookie(tok)); w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}

func TestSessionWithoutRevalidateAtIsCheckedAndEndsForDeletedAccount(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	ctx := context.Background()
	s, err := f.Store.Get(ctx, c.Value)
	if err != nil {
		t.Fatal(err)
	}
	s.RevalidateAt = time.Time{}
	if err := f.Store.Update(ctx, c.Value, s); err != nil {
		t.Fatal(err)
	}
	users := &local.DBUsers{Accounts: f.Db.LocalAccounts()}
	if err := users.Remove(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusUnauthorized {
		t.Fatalf("deleted account with zero RevalidateAt: %d", w.Code)
	}
}

func TestLoginAndRevalidationLogsHoldNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	f.Do("POST", "/api/auth/local/login", `{"username":"alice","password":"wrong-password-xyz"}`, nil)
	f.ExpireRevalidation(c)
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusOK {
		t.Fatalf("revalidation: %d", w.Code)
	}
	for _, secret := range []string{"alice-password", "wrong-password-xyz", c.Value} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("log output contains a secret %q:\n%s", secret, buf.String())
		}
	}
}

func TestReasonCopyIsPublicAndComesFromTheCatalog(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	w := f.Do("GET", "/api/reasons?code=SignInLinkExpired", "", nil) // no cookie
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	want, _ := reasons.Lookup(reasons.SignInLinkExpired)
	got := apitest.Decode[struct{ Title, What, Todo string }](t, w)
	if got.Title != want.Title || got.What != want.What || got.Todo != want.Todo {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if w := f.Do("GET", "/api/reasons?code=NoSuchReason", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown code: %d", w.Code)
	}
}

// Over TLS the session cookie carries the __Host- prefix, so the browser
// refuses one of that name from a sibling host; a plain-named cookie, which a
// sibling host can set for the parent domain, is never read.
func TestSecureSessionCookieIsHostOnly(t *testing.T) {
	f := apitest.New(t, apitest.Options{Secure: true})
	w := f.Do("POST", "/api/auth/local/login", `{"username":"alice","password":"alice-password"}`, nil)
	var c *http.Cookie
	for _, k := range w.Result().Cookies() {
		if k.Name == "__Host-javo_session" {
			c = k
		}
	}
	if c == nil || !c.Secure || c.Path != "/" || c.Domain != "" {
		t.Fatalf("session cookie %+v in %v", c, w.Result().Cookies())
	}
	if w := f.Do("GET", "/api/me", "", c); w.Code != http.StatusOK {
		t.Fatalf("host cookie: %d", w.Code)
	}
	if w := f.Do("GET", "/api/me", "", &http.Cookie{Name: "javo_session", Value: c.Value}); w.Code != http.StatusUnauthorized {
		t.Fatalf("plain-named cookie: %d", w.Code)
	}
}

// A browser drops a __Host- cookie that is not Secure, so over plain http
// the session cookie keeps its plain name.
func TestPlainHTTPSessionCookieKeepsItsName(t *testing.T) {
	f := apitest.New(t, apitest.Options{Urls: config.URLs{Scheme: "http"}})
	w := f.Do("POST", "/api/auth/local/login", `{"username":"alice","password":"alice-password"}`, nil)
	cs := w.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != "javo_session" || cs[0].Secure {
		t.Fatalf("cookies %v", cs)
	}
	if w := f.Do("GET", "/api/me", "", cs[0]); w.Code != http.StatusOK {
		t.Fatalf("me: %d", w.Code)
	}
}

func TestAppAndTicketSessionsCannotUseTheAPI(t *testing.T) {
	f := apitest.New(t, apitest.Options{})
	ui := f.LoginAlice()
	for _, kind := range []string{session.KindApp, session.KindTicket} {
		tok, err := f.Store.Create(context.Background(), session.Session{
			Principal: apitest.PrincipalFor(local.UserID("alice")), Provider: "local", Kind: kind,
			Parent: session.ID(ui.Value), Workspace: "javo-apps/sales", Expires: time.Now().Add(time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if w := f.Do("GET", "/api/me", "", &http.Cookie{Name: ui.Name, Value: tok}); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s session: %d", kind, w.Code)
		}
	}
}

// The plan decision routes are recognised in any spelling the mux could
// route to them, as the token routes are.
func TestIsPlanDecisionCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/plans/x/approve", "/api/plans/x/reject", "/api/plans/x/./approve", "/api//plans/x/approve", "/api/plans/y/../x/reject", "/api/plans/x/approve/"} {
		if !authn.IsPlanDecision(p) {
			t.Errorf("%s is a plan decision", p)
		}
	}
	for _, p := range []string{"/api/plans", "/api/plans/x", "/api/plans/x/approvex", "/api/plans/x/approve/more"} {
		if authn.IsPlanDecision(p) {
			t.Errorf("%s is not a plan decision", p)
		}
	}
}

// The decision route of an app's approval request is recognised in any
// spelling the mux could route to it.
func TestIsApprovalDecisionCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/approval-requests/x/decide", "/api//approval-requests/x/decide", "/api/approval-requests/y/../x/decide", "/api/approval-requests/x/./decide/", "/api/approval-requests/{id}/decide"} {
		if !authn.IsApprovalDecision(p) {
			t.Errorf("%s is an approval decision", p)
		}
	}
	for _, p := range []string{"/api/approval-requests", "/api/approval-requests/x", "/api/approval-requests/x/cancel", "/api/approval-requests/x/decide/more", "/api/approval-requests//decide"} {
		if authn.IsApprovalDecision(p) {
			t.Errorf("%s is not an approval decision", p)
		}
	}
}

func TestIsFoldersChangeCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/workspaces/pi/folders", "/api/workspaces//pi/folders", "/api/workspaces/x/../pi/folders", "api/workspaces/pi/folders/"} {
		if !authn.IsFoldersChange(p) {
			t.Errorf("%q is not a change of an agent's folders", p)
		}
	}
	for _, p := range []string{"/api/workspaces/folders", "/api/workspaces/pi/folder", "/api/workspaces/pi/folders/x", "/api/jobs/pi/folders"} {
		if authn.IsFoldersChange(p) {
			t.Errorf("%q is a change of an agent's folders", p)
		}
	}
}

func TestIsConnectorSignInCleansThePath(t *testing.T) {
	for _, p := range []string{
		"/api/connectors/c-1/connect", "/api/connectors/c-1/connection", "/api/connectors/c-1/use", "/api/connectors/oauth/complete", "/api//connectors/oauth/complete/",
		"/api/connectors/x/../c-1/connect", "/api/connectors/{id}/connect",
	} {
		if !authn.IsConnectorSignIn(p) {
			t.Errorf("%q is not a connector sign-in", p)
		}
	}
	for _, p := range []string{
		"/api/connectors", "/api/connectors/c-1", "/api/connectors/c-1/connect/x", "/api/admin/connectors/c-1",
		"/api/admin/connectors/c-1/connect", "/api/admin/connectors/c-1/connection",
		"/api/admin/connectors/c-1/tools/refresh", "/api/connectors//connect", "/api/workspaces/c-1/connect",
	} {
		if authn.IsConnectorSignIn(p) {
			t.Errorf("%q is a connector sign-in", p)
		}
	}
}

func TestIsConnectorChangeIsEveryWriteUnderTheAdminConnectors(t *testing.T) {
	for _, r := range [][2]string{
		{"POST", "/api/admin/connectors"}, {"PUT", "/api/admin/connectors/c-1"}, {"DELETE", "/api/admin/connectors/{id}"},
		{"POST", "/api/admin/connectors/c-1/tools/refresh"}, {"PUT", "/api/admin//connectors/x/../c-1/"},
	} {
		if !authn.IsConnectorChange(r[0], r[1]) {
			t.Errorf("%s %s is not a connector change", r[0], r[1])
		}
	}
	for _, r := range [][2]string{
		{"GET", "/api/admin/connectors"}, {"GET", "/api/admin/connectors/c-1"}, {"HEAD", "/api/admin/connectors/catalog"},
		{"POST", "/api/admin/connectorsx"}, {"POST", "/api/connectors/c-1/connect"}, {"PUT", "/api/admin/ai"},
	} {
		if authn.IsConnectorChange(r[0], r[1]) {
			t.Errorf("%s %s is a connector change", r[0], r[1])
		}
	}
}

func TestIsTrustChangeCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/workspaces/pi/trust", "/api/workspaces//pi/trust", "/api/workspaces/x/../pi/trust", "api/workspaces/pi/trust/"} {
		if !authn.IsTrustChange(p) {
			t.Errorf("%q is not a trust change", p)
		}
	}
	for _, p := range []string{"/api/workspaces/trust", "/api/workspaces/pi/trusted", "/api/workspaces/pi/trust/x", "/api/jobs/pi/trust"} {
		if authn.IsTrustChange(p) {
			t.Errorf("%q is a trust change", p)
		}
	}
}

// hostCatcher is a provider that keeps the host it is mounted on, so a test
// can call the real mounter.
type hostCatcher struct{ host authprovider.Mounter }

func (*hostCatcher) ID() string                       { return "catcher" }
func (*hostCatcher) Option() authprovider.LoginOption { return authprovider.LoginOption{ID: "catcher"} }
func (h *hostCatcher) Mount(m authprovider.Mounter)   { h.host = m }
func (*hostCatcher) Revalidate(_ context.Context, s session.Session) (identity.Claims, session.Session, error) {
	return identity.Claims{}, s, nil
}

// keptToken is one Keep call a recordingKeeper heard.
type keptToken struct{ person, offline string }

// recordingKeeper is the agent token broker as the host sees it: it
// records who it was asked about and answers what the test set.
type recordingKeeper struct {
	wanted    bool
	err       error
	askedFor  []string
	keptCalls []keptToken
}

func (k *recordingKeeper) Wanted(_ context.Context, person string) (bool, error) {
	k.askedFor = append(k.askedFor, person)
	return k.wanted, k.err
}

func (k *recordingKeeper) Keep(_ context.Context, person, offline string) error {
	k.keptCalls = append(k.keptCalls, keptToken{person, offline})
	return k.err
}

// offlineHost is a real Authenticator over a real people table with keeper
// as its OfflineTokens (nil: none), and the mounter providers see.
func offlineHost(t *testing.T, keeper authn.OfflineKeeper) (authprovider.Mounter, authn.People) {
	t.Helper()
	db := storetest.New(t)
	people := db.People(store.IDRange{})
	catcher := &hostCatcher{}
	providers := registry.New[authprovider.Provider]()
	providers.Register(catcher)
	a := &authn.Authenticator{
		Providers: providers, People: people,
		Sessions: &session.DBStore{Sessions: db.Sessions()}, OfflineTokens: keeper,
	}
	_, api := humatest.New(t)
	a.Register(api, http.NewServeMux())
	if catcher.host == nil {
		t.Fatal("the provider was not mounted")
	}
	return catcher.host, people
}

var bobClaims = identity.Claims{Issuer: "https://idp.example.com", Subject: "u-bob", Username: "bob"}

// signIn completes bob's sign-in through the host and returns his person's name.
func signIn(t *testing.T, host authprovider.Mounter) string {
	t.Helper()
	signed, err := host.Complete(context.Background(), bobClaims,
		session.Session{Provider: "catcher", Kind: session.KindUI, RevalidateAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return signed.Me.ID
}

// Host to people: BySubject finds the person Complete just made.
func TestBySubjectFindsThePersonCompleteMade(t *testing.T) {
	t.Parallel()
	host, people := offlineHost(t, nil)
	name := signIn(t, host)
	p, err := people.BySubject(context.Background(), bobClaims.Issuer, bobClaims.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != name {
		t.Fatalf("BySubject found %q, Complete made %q", p.Name, name)
	}
	if _, err := people.BySubject(context.Background(), bobClaims.Issuer, "u-nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown subject: %v, want store.ErrNotFound", err)
	}
}

// errAny in wantErr means any error.
var errAny = errors.New("any error")

// checkSentinel fails unless err is the authprovider sentinel want, and no
// other one (want nil: neither).
func checkSentinel(t *testing.T, err, want error) {
	t.Helper()
	for _, s := range []error{authprovider.ErrPersonUnknown, authprovider.ErrBlocked} {
		if errors.Is(err, s) != (s == want) {
			t.Fatalf("error %v: errors.Is(%v) = %v", err, s, errors.Is(err, s))
		}
	}
}

// Host to broker, collection: WantsOfflineToken asks the keeper about the
// person of the subject, refuses an unknown subject, and is false with no
// keeper.
func TestWantsOfflineTokenAsksTheKeeperForTheSubjectsPerson(t *testing.T) {
	t.Parallel()
	keeperErr := errors.New("keeper down")
	tests := []struct {
		name      string
		keeper    *recordingKeeper // nil: no keeper
		subject   string
		want      bool
		wantErr   error // nil: no error
		sentinel  error // the authprovider sentinel it wraps (nil: neither ErrPersonUnknown nor ErrBlocked)
		wantAsked bool
	}{
		{name: "known person, wanted", keeper: &recordingKeeper{wanted: true}, subject: "u-bob", want: true, wantAsked: true},
		{name: "known person, blocked", keeper: &recordingKeeper{wanted: false}, subject: "u-bob", want: false, wantAsked: true},
		{name: "unknown subject is refused", keeper: &recordingKeeper{wanted: true}, subject: "u-nobody", wantErr: store.ErrNotFound, sentinel: authprovider.ErrPersonUnknown},
		{name: "keeper error is passed on", keeper: &recordingKeeper{wanted: true, err: keeperErr}, subject: "u-bob", wantErr: keeperErr, wantAsked: true},
		{name: "no keeper", subject: "u-bob", want: false},
		{name: "no keeper, unknown subject", subject: "u-nobody", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var keeper authn.OfflineKeeper
			if tt.keeper != nil {
				keeper = tt.keeper
			}
			host, _ := offlineHost(t, keeper)
			name := signIn(t, host)
			c := bobClaims
			c.Subject = tt.subject
			got, err := host.WantsOfflineToken(context.Background(), c)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("error %v", err)
			}
			if tt.wantErr != nil && tt.wantErr != errAny && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == errAny && err == nil {
				t.Fatal("no error")
			}
			checkSentinel(t, err, tt.sentinel)
			if got != tt.want {
				t.Fatalf("wanted %v, want %v", got, tt.want)
			}
			if tt.keeper == nil {
				return
			}
			var wantAsked []string
			if tt.wantAsked {
				wantAsked = []string{name}
			}
			if strings.Join(tt.keeper.askedFor, ",") != strings.Join(wantAsked, ",") {
				t.Fatalf("keeper asked for %q, want %q", tt.keeper.askedFor, wantAsked)
			}
			if len(tt.keeper.keptCalls) != 0 {
				t.Fatalf("keeper kept %d tokens", len(tt.keeper.keptCalls))
			}
		})
	}
}

// Host to broker, collection: KeepOfflineToken hands the token to the keeper
// for the person of the subject, refuses an unknown subject, and names no
// token in an error.
func TestKeepOfflineTokenKeepsItForTheSubjectsPerson(t *testing.T) {
	t.Parallel()
	const offline = "offline-token-secret"
	tests := []struct {
		name     string
		keeper   *recordingKeeper // nil: no keeper
		subject  string
		wantErr  error // nil: no error
		sentinel error // the authprovider sentinel it wraps (nil: neither ErrPersonUnknown nor ErrBlocked)
		wantKept bool
	}{
		{name: "known person", keeper: &recordingKeeper{}, subject: "u-bob", wantKept: true},
		{name: "unknown subject is refused", keeper: &recordingKeeper{}, subject: "u-nobody", wantErr: store.ErrNotFound, sentinel: authprovider.ErrPersonUnknown},
		{name: "blocked after the host asked", keeper: &recordingKeeper{err: agenttoken.ErrBlocked}, subject: "u-bob", wantErr: agenttoken.ErrBlocked, sentinel: authprovider.ErrBlocked, wantKept: true},
		{name: "keeper store failure is neither sentinel", keeper: &recordingKeeper{err: errors.New("database is down")}, subject: "u-bob", wantErr: errAny, wantKept: true},
		{name: "no keeper is off", subject: "u-bob", wantErr: agenttoken.ErrOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var keeper authn.OfflineKeeper
			if tt.keeper != nil {
				keeper = tt.keeper
			}
			host, _ := offlineHost(t, keeper)
			name := signIn(t, host)
			c := bobClaims
			c.Subject = tt.subject
			err := host.KeepOfflineToken(context.Background(), c, offline)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("error %v", err)
			}
			if tt.wantErr != nil && tt.wantErr != errAny && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == errAny && err == nil {
				t.Fatal("no error")
			}
			checkSentinel(t, err, tt.sentinel)
			if err != nil && strings.Contains(err.Error(), offline) {
				t.Fatalf("error %q names the token", err)
			}
			if tt.keeper == nil {
				return
			}
			var want []keptToken
			if tt.wantKept {
				want = []keptToken{{name, offline}}
			}
			if len(tt.keeper.keptCalls) != len(want) || (len(want) == 1 && tt.keeper.keptCalls[0] != want[0]) {
				t.Fatalf("keeper kept %+v, want %+v", tt.keeper.keptCalls, want)
			}
			if len(tt.keeper.askedFor) != 0 {
				t.Fatalf("keeper asked %d times", len(tt.keeper.askedFor))
			}
		})
	}
}

func TestIsMemoryDeleteCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/memories/a-1", "/api/memories//a-1", "/api/memories/x/../a-1", "api/memories/a-1/", "/api/memories/{id}"} {
		if !authn.IsMemoryDelete(p) {
			t.Errorf("%q is not a memory delete", p)
		}
	}
	for _, p := range []string{"/api/memories", "/api/memories/", "/api/memories/a-1/x", "/api/memory/a-1", "/api/workspaces/memories/a-1"} {
		if authn.IsMemoryDelete(p) {
			t.Errorf("%q is a memory delete", p)
		}
	}
}

func TestIsGapReportSendCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/gaps", "/api/gaps/", "api/gaps", "/api//gaps", "/api/x/../gaps"} {
		if !authn.IsGapReportSend("POST", p) {
			t.Errorf("POST %q is not sending a report", p)
		}
	}
	if !authn.IsGapReportSend("PUT", "/api/gaps//files") {
		t.Error("PUT /api/gaps//files is not sending a picture")
	}
	for _, c := range [][2]string{{"GET", "/api/gaps"}, {"POST", "/api/gaps/status"}, {"POST", "/api/gaps/r1"}, {"POST", "/api/gap"}, {"GET", "/api/gaps/files"}, {"PUT", "/api/gaps/r1/files"}} {
		if authn.IsGapReportSend(c[0], c[1]) {
			t.Errorf("%s %q is sending a report", c[0], c[1])
		}
	}
}

func TestIsCalendarReadCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/calendar/events", "/api/calendar//events", "/api/calendar/x/../events", "api/calendar/events/"} {
		if !authn.IsCalendarRead(p) {
			t.Errorf("%q is not a calendar read", p)
		}
	}
	for _, p := range []string{"/api/calendar", "/api/calendar/events/x", "/api/calendars/events", "/api/workspaces/calendar/events"} {
		if authn.IsCalendarRead(p) {
			t.Errorf("%q is a calendar read", p)
		}
	}
}

func TestIsFramesReadCleansThePath(t *testing.T) {
	for _, p := range []string{"/api/frames", "/api/frames/", "/api/frames/brand-voice", "/api//frames/brand-voice", "/api/x/../frames", "api/frames/style/"} {
		if !authn.IsFramesRead(p) {
			t.Errorf("%q is not a Frames read", p)
		}
	}
	for _, p := range []string{"/api/framesx", "/api/frames/a/b", "/api/frame/style", "/api/workspaces/frames/style", "/frames/mcp"} {
		if authn.IsFramesRead(p) {
			t.Errorf("%q is a Frames read", p)
		}
	}
}

// liveCallerHost is a real Authenticator over a real store whose clock is
// later than now by ahead, with bob signed in now, bob's job "nightly", and
// a read token of bob's and the connectors token of the job. The job is
// wanted while jobWanted.
func liveCallerHost(t *testing.T, ahead time.Duration, jobWanted bool) (a *authn.Authenticator, personal, jobToken token.Token, personalText, jobText string) {
	t.Helper()
	ctx := context.Background()
	db := storetest.New(t)
	people := db.People(store.IDRange{First: 100000, Last: 199999})
	bob, err := people.Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "u-bob", Username: "bob", Email: "bob@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	job, err := db.Jobs().Create(ctx, model.Actor{Person: bob.Name}, &model.Job{
		Namespace: "javo-apps", Name: "nightly", Owner: bob.Name,
		Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"true"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens := &token.DBStore{Tokens: db.Tokens()}
	controller := model.Actor{System: model.SystemController}
	if personalText, personal, err = tokens.Create(ctx, controller, token.Token{Name: "mine", Owner: bob.Name, Scope: token.ScopeRead}); err != nil {
		t.Fatal(err)
	}
	if jobText, jobToken, err = tokens.Create(ctx, controller, token.Token{Name: "nightly", Owner: bob.Name, Scope: token.ScopeConnectors, Job: job.ID}); err != nil {
		t.Fatal(err)
	}
	a = &authn.Authenticator{
		People: people, Tokens: tokens, GroupsMaxAge: 30 * 24 * time.Hour,
		Clock: func() time.Time { return time.Now().Add(ahead) },
		Jobs:  func(context.Context, string, token.Scope) (string, bool, error) { return "lab", jobWanted, nil },
	}
	return a, personal, jobToken, personalText, jobText
}

// LiveCaller tells a token paused by its owner's sign-in age from every
// other refusal: that one error is both token.ErrInvalid, so /mcp still
// answers 401, and ErrSignInAgain, and it comes with the token's record, so
// a job's run can be told why. Every other refusal is token.ErrInvalid
// alone, with no record.
func TestLiveCallerTellsATokenPausedBySignInAgeFromOtherRefusals(t *testing.T) {
	t.Parallel()
	const month = 31 * 24 * time.Hour
	for _, tc := range []struct {
		name      string
		ahead     time.Duration
		jobWanted bool
		// use picks the token text to try, and the record a paused one
		// comes back with.
		use         func(personal, job token.Token, personalText, jobText string) (string, token.Token)
		wantInvalid bool
		wantSignIn  bool
	}{
		{"a live token", 0, true, func(p, _ token.Token, pt, _ string) (string, token.Token) { return pt, p }, false, false},
		{"a personal token paused by sign-in age", month, true, func(p, _ token.Token, pt, _ string) (string, token.Token) { return pt, p }, true, true},
		{"a job's connectors token paused by sign-in age", month, true, func(_, j token.Token, _, jt string) (string, token.Token) { return jt, j }, true, true},
		{"a token no store has", 0, true, func(token.Token, token.Token, string, string) (string, token.Token) {
			return "javo_notarealtoken", token.Token{}
		}, true, false},
		{"a job token its job no longer wants", 0, false, func(_, _ token.Token, _, jt string) (string, token.Token) { return jt, token.Token{} }, true, false},
		{"a job token its job no longer wants, also paused", month, false, func(_, _ token.Token, _, jt string) (string, token.Token) {
			return jt, token.Token{}
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, personal, job, pt, jt := liveCallerHost(t, tc.ahead, tc.jobWanted)
			text, want := tc.use(personal, job, pt, jt)
			got, _, _, err := a.LiveCaller(context.Background(), text)
			if errors.Is(err, token.ErrInvalid) != tc.wantInvalid || errors.Is(err, authn.ErrSignInAgain) != tc.wantSignIn {
				t.Fatalf("err = %v, want invalid %v, sign in again %v", err, tc.wantInvalid, tc.wantSignIn)
			}
			if tc.wantInvalid && got.ID != want.ID {
				t.Errorf("record = %+v, want %+v", got, want)
			}
		})
	}
}

// An app's token for the model alone is nobody for MCP, connectors and
// Frames, which ask here and not by path.
func TestLiveCallerRefusesATokenForTheModelAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.New(t)
	people := db.People(store.IDRange{First: 100000, Last: 199999})
	bob, err := people.Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "u-bob", Username: "bob", Email: "bob@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := db.Apps().Create(ctx, model.Actor{Person: bob.Name}, &model.App{Namespace: "javo-apps", Name: "form", Owner: bob.Name, Template: "streamlit"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := &token.DBStore{Tokens: db.Tokens()}
	for scope, refused := range map[token.Scope]bool{token.ScopeRead: false, token.ScopeModel: true} {
		text, _, err := tokens.Create(t.Context(), model.Actor{System: model.SystemController}, token.Token{
			Name: "form", Owner: bob.Name, Scope: scope, App: &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: "form"}})
		if err != nil {
			t.Fatal(err)
		}
		a := &authn.Authenticator{People: people, Tokens: tokens, GroupsMaxAge: 30 * 24 * time.Hour,
			Apps: func(context.Context, token.App, token.Scope) (bool, error) { return true, nil }}
		if _, _, _, err := a.LiveCaller(t.Context(), text); errors.Is(err, token.ErrInvalid) != refused {
			t.Errorf("%s: %v, want refused %v", scope, err, refused)
		}
	}
}

// Removing a job's call list is the only job connectors change, and only
// a browser session may make it; reading the job is not one.
func TestIsJobConnectorsChangeIsAWriteOfAJobsCallList(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"DELETE", "/api/jobs/nightly/connectors", true},
		{"DELETE", "/api/jobs/{name}/connectors", true},
		{"DELETE", "/api/jobs//nightly/connectors/", true},
		{"DELETE", "api/jobs/x/../nightly/connectors", true},
		{"PUT", "/api/jobs/nightly/connectors", true},
		{"POST", "/api/jobs/nightly/connectors", true},
		{"GET", "/api/jobs/nightly/connectors", false},
		{"HEAD", "/api/jobs/nightly/connectors", false},
		{"DELETE", "/api/jobs/nightly", false},
		{"DELETE", "/api/jobs/connectors", false},
		{"DELETE", "/api/jobs//connectors", false},
		{"DELETE", "/api/jobs/nightly/connectors/x", false},
		{"DELETE", "/api/jobs/nightly/connectorsx", false},
		{"DELETE", "/api/workspaces/nightly/connectors", false},
	} {
		if got := authn.IsJobConnectorsChange(tc.method, tc.path); got != tc.want {
			t.Errorf("IsJobConnectorsChange(%s, %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// Every API token gets the job connectors refusal on the route, before its
// scope is asked.
func TestSessionOnlyRefusalNamesTheJobConnectorsRoute(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         reasons.MessageCode
		ok           bool
	}{
		{"DELETE", "/api/jobs/{name}/connectors", reasons.MsgJobConnectorsSessionOnly, true},
		{"DELETE", "/api/jobs/nightly/connectors", reasons.MsgJobConnectorsSessionOnly, true},
		{"GET", "/api/jobs/nightly", "", false},
		{"DELETE", "/api/jobs/nightly", "", false},
	} {
		if got, ok := authn.SessionOnlyRefusal(tc.method, tc.path); got != tc.want || ok != tc.ok {
			t.Errorf("SessionOnlyRefusal(%s, %s) = %q, %v; want %q, %v", tc.method, tc.path, got, ok, tc.want, tc.ok)
		}
	}
}

// Every API token gets the AI limits refusal on the admin limits routes
// (spec T15), whatever the method; the person's own GET /api/ai/limit and
// the other admin AI routes are not session-only.
func TestSessionOnlyRefusalNamesTheAILimitsRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         reasons.MessageCode
		ok           bool
	}{
		{"GET", "/api/admin/ai/limits", reasons.MsgAILimitsSessionOnly, true},
		{"PUT", "/api/admin/ai/limits/default", reasons.MsgAILimitsSessionOnly, true},
		{"DELETE", "/api/admin/ai/limits/groups", reasons.MsgAILimitsSessionOnly, true},
		{"PUT", "/api/admin/ai/limits/people", reasons.MsgAILimitsSessionOnly, true},
		{"GET", "/api/admin/ai/limits/", reasons.MsgAILimitsSessionOnly, true},
		{"GET", "/api/admin/ai/./limits", reasons.MsgAILimitsSessionOnly, true},
		{"GET", "/api/admin/ai", "", false},
		{"GET", "/api/admin/ai/limitsx", "", false},
		{"GET", "/api/ai/limit", "", false},
	} {
		if got, ok := authn.SessionOnlyRefusal(tc.method, tc.path); got != tc.want || ok != tc.ok {
			t.Errorf("SessionOnlyRefusal(%s, %s) = %q, %v; want %q, %v", tc.method, tc.path, got, ok, tc.want, tc.ok)
		}
	}
}
