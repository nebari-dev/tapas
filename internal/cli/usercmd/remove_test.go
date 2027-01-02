package usercmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/cli/clitest"
	"github.com/nebari-dev/javo/internal/cli/homeclaims"
	"github.com/nebari-dev/javo/internal/cli/kubeclient"
	"github.com/nebari-dev/javo/internal/controller/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
)

const idp = "https://idp.example.com/realms/javo"

// ssoPerson is someone who signed in through the identity provider: a people
// row and nothing in local_accounts.
func ssoPerson(t *testing.T, e *userEnv, subject, username, email string) model.Person {
	t.Helper()
	p, err := e.db.People(store.IDRange{}).Ensure(context.Background(),
		store.Claims{Issuer: idp, Subject: subject, Username: username, Email: email})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// withSecretKeys makes the database's secrets keyset, so secrets can be stored.
func withSecretKeys(t *testing.T, e *userEnv) {
	t.Helper()
	kek, err := secrets.KEKFromFile(clitest.KEKFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := (&secrets.Keys{Store: e.db, KEK: kek}).Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// signedIn gives the person a browser session and an API token, and returns them.
func signedIn(t *testing.T, e *userEnv, p model.Person) (sess, tok string) {
	t.Helper()
	ctx := context.Background()
	sess, err := e.sessions().Create(ctx, session.Session{
		Principal: authz.Principal{ID: p.Name, Username: p.Username, Email: p.Email, Issuer: idp}, Provider: "oidc", Kind: session.KindUI,
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err = (&token.DBStore{Tokens: e.db.Tokens()}).Create(ctx, model.Actor{Person: p.Name},
		token.Token{Name: "ci", Owner: p.Name, Scope: token.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	return sess, tok
}

// Someone who signs in through the identity provider has no local account,
// yet the operator can remove them by their email, their username or their
// identity name: their sessions end, their API tokens and secrets go, and
// nobody else is touched.
func TestUserRemoveRemovesAnSSOPersonByEmailUsernameOrIdentityName(t *testing.T) {
	ctx := context.Background()
	for _, by := range []string{"email", "username", "identity name"} {
		e := newEnv(t)
		withSecretKeys(t, e)
		alice := ssoPerson(t, e, "s-1", "alice", "Alice@Example.com")
		bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
		aliceSess, aliceTok := signedIn(t, e, alice)
		bobSess, bobTok := signedIn(t, e, bob)
		clitest.StoreSecret(t, e.db, alice.Name, "db-password", "x")
		clitest.StoreSecret(t, e.db, bob.Name, "db-password", "y")

		who := map[string]string{"email": "alice@example.com", "username": "alice", "identity name": alice.Name}[by]
		out, _, err := runUser(t, e, "remove", who)
		if err != nil {
			t.Fatalf("by %s: %v", by, err)
		}
		if !strings.Contains(out, alice.Name) {
			t.Errorf("by %s: output does not name who was removed: %q", by, out)
		}
		if live(e.sessions(), aliceSess) || !live(e.sessions(), bobSess) {
			t.Errorf("by %s: alice's session live %v, bob's %v", by, live(e.sessions(), aliceSess), live(e.sessions(), bobSess))
		}
		tokens := &token.DBStore{Tokens: e.db.Tokens()}
		if _, err := tokens.Authenticate(ctx, aliceTok); !errors.Is(err, token.ErrInvalid) {
			t.Errorf("by %s: alice's token: %v", by, err)
		}
		if _, err := tokens.Authenticate(ctx, bobTok); err != nil {
			t.Errorf("by %s: bob's token: %v", by, err)
		}
		if left, _ := e.db.Secrets().List(ctx, alice.Name); len(left) != 0 {
			t.Errorf("by %s: alice's secrets left: %d", by, len(left))
		}
		if left, _ := e.db.Secrets().List(ctx, bob.Name); len(left) != 1 {
			t.Errorf("by %s: bob's secrets: %d", by, len(left))
		}
	}
}

// A username or email that more than one person signs in with removes no one:
// the command lists each person's identity name, and one of those removes
// exactly that person.
func TestUserRemoveRefusesAnAmbiguousNameAndListsWhoMatches(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	sso := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	ssoSess, _ := signedIn(t, e, sso)
	localSess := sessionsOf(t, e.sessions(), "alice", 1)[0]

	_, _, err := runUser(t, e, "remove", "alice")
	if err == nil {
		t.Fatal("an ambiguous name removed someone")
	}
	for _, want := range []string{sso.Name, local.UserID("alice")} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not list %s: %v", want, err)
		}
	}
	if !live(e.sessions(), ssoSess) || !live(e.sessions(), localSess) {
		t.Fatal("a refused remove ended sessions")
	}
	if _, err := e.users().Lookup(ctx, "alice"); err != nil {
		t.Fatalf("a refused remove deleted the local account: %v", err)
	}

	if _, _, err := runUser(t, e, "remove", sso.Name); err != nil {
		t.Fatal(err)
	}
	if live(e.sessions(), ssoSess) || !live(e.sessions(), localSess) {
		t.Fatal("removing by identity name hit the wrong person")
	}
	if _, err := e.users().Lookup(ctx, "alice"); err != nil {
		t.Fatalf("removing the SSO alice deleted the local account: %v", err)
	}
}

// A person with apps or jobs is removed only when the operator says their
// apps and jobs go too; then each is marked deleted for the controller.
func TestUserRemoveDeletesAppsAndJobsOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	sess, _ := signedIn(t, e, p)
	if _, err := e.db.Apps().Create(ctx, model.Actor{Person: p.Name}, &model.App{
		Namespace: "javo-apps", Name: "notebook", Owner: p.Name, Template: "jupyterlab", DisplayName: "notebook", Size: "small",
	}); err != nil {
		t.Fatal(err)
	}
	job := &model.Job{Namespace: "javo-apps", Name: "nightly", Owner: p.Name, Spec: model.JobSpec{
		Template: "papermill", Engine: "papermill", Kernel: "python3", Source: model.JobSource{Path: "nightly.ipynb"},
	}}
	job.ApplyDefaults()
	if _, err := e.db.Jobs().Create(ctx, model.Actor{Person: p.Name}, job); err != nil {
		t.Fatal(err)
	}

	_, _, err := runUser(t, e, "remove", "alice@example.com")
	if err == nil || !strings.Contains(err.Error(), "notebook") || !strings.Contains(err.Error(), "nightly") ||
		!strings.Contains(err.Error(), "--delete-apps-and-jobs") {
		t.Fatalf("remove with work left = %v", err)
	}
	if !live(e.sessions(), sess) {
		t.Fatal("a refused remove ended the session")
	}

	if _, _, err := runUser(t, e, "remove", "alice@example.com", "--delete-apps-and-jobs"); err != nil {
		t.Fatal(err)
	}
	if apps, _ := e.db.Apps().List(ctx, p.Name, true); len(apps) != 0 {
		t.Errorf("apps left: %+v", apps)
	}
	if jobs, _ := e.db.Jobs().List(ctx, p.Name); len(jobs) != 0 {
		t.Errorf("jobs left: %+v", jobs)
	}
	if live(e.sessions(), sess) {
		t.Error("session survived")
	}
}

// runWith runs `javo args...` on e's database and the cluster c.
func runWith(t *testing.T, e *userEnv, c client.Client, args ...string) (string, error) {
	t.Helper()
	return clitest.Run(New(func() (homeclaims.Claims, error) { return kubeclient.Claims(c), nil }, clitest.Opener(t, e.db)), args...)
}

// Removing a person removes their home rows, so they are not backed up or
// listed any more. Their files stay unless --delete-home says otherwise:
// someone added again under the same name gets them back.
func TestUserRemoveRemovesTheirHomeAndOnlyAskedDeletesTheirFiles(t *testing.T) {
	ctx := context.Background()
	for _, deleteFiles := range []bool{false, true} {
		e := newEnv(t)
		c := clitest.Cluster(t)
		if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
			t.Fatal(err)
		}
		owner := local.UserID("alice")
		if _, err := e.db.Homes().Ensure(ctx, "javo-apps", owner, nil); err != nil {
			t.Fatal(err)
		}
		pvc := clitest.HomeClaim(t, c, "javo-apps", owner)
		// A finished backup Job of the home still holds the claim until it goes.
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "javo-backup-x", Namespace: "javo-apps",
			Labels: map[string]string{model.LabelOwner: owner, model.LabelRole: model.RoleHomeBackup}}}
		if err := c.Create(ctx, job); err != nil {
			t.Fatal(err)
		}
		args := []string{"user", "remove", "alice"}
		if deleteFiles {
			args = append(args, "--delete-home")
		}
		if out, err := runWith(t, e, c, args...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if left, _ := e.db.Homes().ListByOwner(ctx, owner); len(left) != 0 {
			t.Fatalf("home rows left: %+v", left)
		}
		err := c.Get(ctx, client.ObjectKeyFromObject(pvc), &corev1.PersistentVolumeClaim{})
		if deleteFiles != apierrors.IsNotFound(err) {
			t.Fatalf("--delete-home %v: claim get = %v", deleteFiles, err)
		}
		err = c.Get(ctx, client.ObjectKeyFromObject(job), &batchv1.Job{})
		if deleteFiles != apierrors.IsNotFound(err) {
			t.Fatalf("--delete-home %v: the home's backup Job get = %v", deleteFiles, err)
		}
	}
}

// The volumes of the person's Slack channels go with --delete-home, also
// where they never had a home. Else they stay, and the command names them, as
// nothing else does from then on.
func TestUserRemoveDeletesOrNamesTheVolumesOfTheirChannels(t *testing.T) {
	ctx := context.Background()
	for _, hasHome := range []bool{false, true} {
		for _, deleteFiles := range []bool{false, true} {
			t.Run(fmt.Sprintf("home %v, delete %v", hasHome, deleteFiles), func(t *testing.T) {
				e, c := newEnv(t), clitest.Cluster(t)
				if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
					t.Fatal(err)
				}
				owner := local.UserID("alice")
				if hasHome {
					if _, err := e.db.Homes().Ensure(ctx, "javo-apps", owner, nil); err != nil {
						t.Fatal(err)
					}
				}
				claims := map[string]*corev1.PersistentVolumeClaim{}
				for who, place := range map[string]string{owner: "T1/C1", "bob": "T1/C2"} {
					ch, err := e.db.Channels().Ensure(ctx, "javo-apps", who, place, time.Now())
					if err != nil {
						t.Fatal(err)
					}
					for _, name := range []string{naming.ChannelClaimName(ch.ID), naming.ChannelPrivateClaimName(ch.ID)} {
						claims[name] = &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "javo-apps", Labels: map[string]string{model.LabelOwner: who, model.LabelChannel: ch.ID}}}
						if err := c.Create(ctx, claims[name]); err != nil {
							t.Fatal(err)
						}
					}
				}
				args := []string{"user", "remove", "alice"}
				if deleteFiles {
					args = append(args, "--delete-home")
				}
				out, err := runWith(t, e, c, args...)
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				for name, claim := range claims {
					hers := claim.Labels[model.LabelOwner] == owner
					err := c.Get(ctx, client.ObjectKeyFromObject(claim), &corev1.PersistentVolumeClaim{})
					if gone := apierrors.IsNotFound(err); gone != (hers && deleteFiles) {
						t.Errorf("%s, hers %v: %v", name, hers, err)
					}
					if named := regexp.MustCompile(`javo-apps/` + name + `(,|\n|$)`).MatchString(out); named != (hers && !deleteFiles) {
						t.Errorf("%s, hers %v: named %v in %q", name, hers, named, out)
					}
				}
			})
		}
	}
}

// A forgotten home stays forgotten: the controller's volume finder, which
// gives a row to every home volume it finds without one, must not bring it
// back (it would be listed and backed up again).
func TestUserRemoveForgottenHomeIsNotFoundAgain(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	c := clitest.Cluster(t)
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	owner := local.UserID("alice")
	if _, err := e.db.Homes().Ensure(ctx, "javo-apps", owner, nil); err != nil {
		t.Fatal(err)
	}
	clitest.HomeClaim(t, c, "javo-apps", owner)
	if out, err := runWith(t, e, c, "user", "remove", "alice"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := (storage.VolumeFinder{Reader: c, Store: e.db, Namespaces: []string{"javo-apps"}}).AdoptHomes(ctx); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.db.Homes().ListByOwner(ctx, owner); len(left) != 0 {
		t.Fatalf("the forgotten home came back: %+v", left)
	}
}

// --delete-home refuses, before removing anything, while the person still
// has apps: the controller would make their home again for them right away,
// a home with no account that nobody removes.
func TestUserRemoveDeleteHomeRefusesWhileTheyHaveApps(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	c := clitest.Cluster(t)
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	owner := local.UserID("alice")
	if _, err := e.db.Homes().Ensure(ctx, "javo-apps", owner, nil); err != nil {
		t.Fatal(err)
	}
	pvc := clitest.HomeClaim(t, c, "javo-apps", owner)
	if _, err := e.db.Apps().Create(ctx, model.Actor{Person: owner}, &model.App{
		Namespace: "javo-apps", Name: "notebook", Owner: owner, Template: "jupyterlab", DisplayName: "notebook", Size: "small",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := runWith(t, e, c, "user", "remove", "alice", "--delete-home")
	if err == nil || !strings.Contains(err.Error(), "notebook") {
		t.Fatalf("remove with an app left = %v\n%s", err, out)
	}
	if _, err := (&local.DBUsers{Accounts: e.db.LocalAccounts()}).Lookup(ctx, "alice"); err != nil {
		t.Fatalf("the account went: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(pvc), &corev1.PersistentVolumeClaim{}); err != nil {
		t.Fatalf("the claim went: %v", err)
	}
}

func TestUserRemoveDeletesTheirSecrets(t *testing.T) {
	e := newEnv(t)
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	kek, err := secrets.KEKFromFile(clitest.KEKFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := (&secrets.Keys{Store: e.db, KEK: kek}).Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	clitest.StoreSecret(t, e.db, local.UserID("alice"), "API_KEY", "v")
	if _, _, err := runUser(t, e, "remove", "alice"); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.db.Secrets().List(context.Background(), local.UserID("alice")); len(list) != 0 {
		t.Fatalf("left %+v", list)
	}
}

// A removed person's connected accounts go; other people's stay.
func TestUserRemoveDeletesTheirConnectedAccounts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	conn, err := e.db.Connectors().Create(ctx, cliActor, store.Connector{
		Slug: "fake", Name: "Fake", URL: "https://mcp.example.org/mcp", Enabled: true,
	}, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{local.UserID("alice"), "bob-1"} {
		if _, err := e.db.ConnectorConnections().Put(ctx, cliActor, store.ConnectorConnection{
			ConnectorID: conn.ID, Subject: subject, Resource: conn.URL,
		}, conn.SignInBinding(), func(string) ([]byte, []byte, error) { return []byte("sealed"), nil, nil }); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := runUser(t, e, "remove", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "connected accounts deleted") {
		t.Fatalf("summary %q", out)
	}
	left, err := e.db.ConnectorConnections().ForConnector(ctx, conn.ID)
	if err != nil || len(left) != 1 || left[0].Subject != "bob-1" {
		t.Fatalf("left %+v, %v", left, err)
	}
}

// A removed person's yes to apps calling as them goes, so the same person
// coming back is asked again; other people's stay.
func TestUserRemoveDeletesWhatTheyAllowedApps(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	consents := e.db.AppCallConsents()
	for _, person := range []string{local.UserID("alice"), "bob-1"} {
		if err := consents.Agree(ctx, cliActor, store.AppCallConsent{Person: person, App: "a-1", AppName: "Team board", AppOwner: "carol-1", Plan: "plan-7"}); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := runUser(t, e, "remove", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "permissions they gave apps deleted") {
		t.Fatalf("summary %q", out)
	}
	if left, err := consents.List(ctx, local.UserID("alice")); err != nil || len(left) != 0 {
		t.Fatalf("left %+v, %v", left, err)
	}
	if left, err := consents.List(ctx, "bob-1"); err != nil || len(left) != 1 {
		t.Fatalf("bob's %+v, %v", left, err)
	}
}

// dockerInstall is the config file of an install that runs apps on
// Docker, for the --config of a command.
func dockerInstall(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "auth:\n  local:\n    enabled: true\nexecutor: docker\nkeysDir: /var/lib/javo/keys\ndocker:\n  gateway: javo\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Where apps do not run on Kubernetes a home is a Docker volume or a
// folder, and there is no cluster to ask: removing a person forgets
// their home without one, and --delete-home is refused before anything
// is removed, since this command never removes a volume or a folder.
func TestUserRemoveWithoutAClusterForgetsTheHomeAndNeverDeletesIt(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	config := dockerInstall(t)
	if _, _, err := runUserAdd(t, e, "alice", "--password-file", filepath.Join(t.TempDir(), "alice")); err != nil {
		t.Fatal(err)
	}
	owner := local.UserID("alice")
	if _, err := e.db.Homes().Ensure(ctx, "javo-apps", owner, nil); err != nil {
		t.Fatal(err)
	}
	// Any use of a cluster fails the command.
	noCluster := func() (homeclaims.Claims, error) { return nil, errors.New("there is no cluster here") }
	run := func(args ...string) (string, error) {
		return clitest.Run(New(noCluster, clitest.Opener(t, e.db)), append([]string{"user", "remove", "alice", "--config", config}, args...)...)
	}
	out, err := run("--delete-home")
	if err == nil || !strings.Contains(err.Error(), "--delete-home is not available with executor docker") {
		t.Fatalf("--delete-home: %v\n%s", err, out)
	}
	if _, err := e.users().Lookup(ctx, "alice"); err != nil {
		t.Fatalf("the refused command removed the account: %v", err)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "home forgotten (its files are kept)") {
		t.Fatalf("%v\n%s", err, out)
	}
	if left, _ := e.db.Homes().ListByOwner(ctx, owner); len(left) != 0 {
		t.Fatalf("home rows left: %+v", left)
	}
}

// Removing a person marks their stored offline token for revocation instead
// of deleting it, so the gateway's janitor or Purge can end it at Keycloak
// (Q96): the live row moves unchanged to person_offline_revocations with one
// agent_access.revoke audit row as system:cli (Q94). Waiting rows they
// already had and a block stay (Q60), the command needs no sessions key, and
// the summary says "agent access revoked" only when a row was moved.
func TestUserRemoveMarksTheirAgentTokenForRevocation(t *testing.T) {
	ctx := context.Background()
	cli := model.Actor{System: model.SystemCLI}
	tests := []struct {
		name string
		// setup gives alice her token state and returns the waiting rows
		// she has before the remove.
		setup func(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation
		// live is the sealed value of her live row when the remove starts;
		// empty for none.
		live    string
		blocked bool
	}{
		{
			name: "a live token is moved",
			setup: func(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation {
				putOffline(t, o, person, "v1.alice-live")
				return nil
			},
			live: "v1.alice-live",
		},
		{
			name: "no token moves nothing",
			setup: func(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation {
				return nil
			},
		},
		{
			name: "a waiting row they already had stays beside the moved one",
			setup: func(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation {
				putOffline(t, o, person, "v1.alice-old")
				waiting, err := o.MarkRevoking(ctx, model.Actor{Person: person}, person)
				if err != nil {
					t.Fatal(err)
				}
				putOffline(t, o, person, "v1.alice-new")
				return []store.OfflineRevocation{waiting}
			},
			live: "v1.alice-new",
		},
		{
			name: "a blocked person keeps the block and the waiting row it left",
			setup: func(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation {
				putOffline(t, o, person, "v1.alice-blocked")
				waiting, moved, err := o.Block(ctx, model.Actor{Person: "admin"}, person)
				if err != nil || !moved {
					t.Fatalf("Block: moved %v, %v", moved, err)
				}
				return []store.OfflineRevocation{waiting}
			},
			blocked: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
			bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
			o := e.db.OfflineTokens()
			before := tt.setup(t, o, alice.Name)
			putOffline(t, o, bob.Name, "v1.bob-live")
			revokesBefore := map[string]bool{}
			for _, ev := range revokeAudits(t, e.db, alice.Name) {
				revokesBefore[ev.ID] = true
			}

			out, _, err := runUser(t, e, "remove", alice.Name)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := o.Get(ctx, alice.Name); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("alice's live row: %v", err)
			}
			if tok, err := o.Get(ctx, bob.Name); err != nil || tok.Sealed != "v1.bob-live" {
				t.Errorf("bob's live row: %+v, %v", tok, err)
			}
			waiting := revokingOf(t, o, alice.Name)
			wantWaiting := len(before)
			if tt.live != "" {
				wantWaiting++
			}
			if len(waiting) != wantWaiting {
				t.Fatalf("alice's waiting rows: %+v, want %d", waiting, wantWaiting)
			}
			for _, b := range before {
				if !containsRevocation(waiting, b) {
					t.Errorf("waiting row %+v she already had is gone: %+v", b, waiting)
				}
			}
			if tt.live != "" {
				var moved bool
				for _, w := range waiting {
					moved = moved || w.Sealed == tt.live
				}
				if !moved {
					t.Errorf("her live token %q is not waiting unchanged: %+v", tt.live, waiting)
				}
			}

			var added []store.AuditEvent
			for _, ev := range revokeAudits(t, e.db, alice.Name) {
				if !revokesBefore[ev.ID] {
					added = append(added, ev)
				}
			}
			if tt.live == "" && len(added) != 0 {
				t.Errorf("nothing was moved, yet audited: %+v", added)
			}
			if tt.live != "" && (len(added) != 1 || added[0].Actor != cli.System || added[0].Via != "system") {
				t.Errorf("audit rows for the move: %+v, want one as %s", added, cli.System)
			}

			if says := strings.Contains(out, "agent access revoked"); says != (tt.live != "") {
				t.Errorf("summary says agent access revoked: %v, a row moved: %v\n%s", says, tt.live != "", out)
			}
			if blocked, err := o.Blocked(ctx, alice.Name); err != nil || blocked != tt.blocked {
				t.Errorf("alice blocked: %v, %v; want %v", blocked, err, tt.blocked)
			}
		})
	}
}

func putOffline(t *testing.T, o *store.OfflineTokens, person, sealed string) {
	t.Helper()
	if _, err := o.Put(context.Background(), person, sealed); err != nil {
		t.Fatalf("Put(%s): %v", person, err)
	}
}

// revokingOf is the person's waiting revocations.
func revokingOf(t *testing.T, o *store.OfflineTokens, person string) []store.OfflineRevocation {
	t.Helper()
	all, err := o.Revoking(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var mine []store.OfflineRevocation
	for _, r := range all {
		if r.Person == person {
			mine = append(mine, r)
		}
	}
	return mine
}

func containsRevocation(rows []store.OfflineRevocation, want store.OfflineRevocation) bool {
	for _, r := range rows {
		if r.ID == want.ID && r.Gen == want.Gen && r.Sealed == want.Sealed {
			return true
		}
	}
	return false
}

// revokeAudits is the person's agent_access.revoke audit rows.
func revokeAudits(t *testing.T, s *store.Store, person string) []store.AuditEvent {
	t.Helper()
	events, err := s.Audit().List(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.AuditEvent
	for _, ev := range events {
		if ev.Action == "agent_access.revoke" && ev.ObjectName == person {
			out = append(out, ev)
		}
	}
	return out
}

// A removed person's stored model list goes; other people's stay.
func TestUserRemoveDeletesTheirModelList(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		hasList bool
	}{
		{"a stored list is deleted", true},
		{"no stored list removes them all the same", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
			bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
			rows := e.db.PersonModels()
			people := []string{bob.Name}
			if tt.hasList {
				people = append(people, alice.Name)
			}
			for _, p := range people {
				if err := rows.Put(ctx, store.PersonModelList{Person: p, Models: []string{"gpt-4o"}, FetchedAt: at}); err != nil {
					t.Fatal(err)
				}
			}

			if _, _, err := runUser(t, e, "remove", alice.Name); err != nil {
				t.Fatal(err)
			}

			if _, err := rows.Get(ctx, alice.Name); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("alice's model list: %v, want store.ErrNotFound", err)
			}
			if got, err := rows.Get(ctx, bob.Name); err != nil || len(got.Models) != 1 {
				t.Errorf("bob's model list: %+v, %v", got, err)
			}
		})
	}
}

// A removed person's published workflows are withdrawn from the catalogue,
// each audited; other people's stay.
func TestUserRemoveWithdrawsTheirPublishedWorkflows(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
	published := map[string]string{}
	for _, p := range []model.Person{alice, bob} {
		v, err := e.db.Workflows().Publish(ctx, model.Actor{Person: p.Name}, model.Workflow{
			Publisher: p.Name, Name: "weekly-report", Description: "Posts last week's issues.",
		}, model.WorkflowVersion{
			Repository: "registry.example.com/tapas/workflows/weekly-report",
			Digest:     "sha256:" + strings.Repeat("a", 64), Tag: "sha-" + strings.Repeat("1", 12),
		})
		if err != nil {
			t.Fatal(err)
		}
		published[p.Name] = v.WorkflowID
	}

	out, _, err := runUser(t, e, "remove", alice.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 published workflow withdrawn") {
		t.Errorf("summary %q", out)
	}
	if _, err := e.db.Workflows().Get(ctx, published[alice.Name]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("alice's workflow: %v, want store.ErrNotFound", err)
	}
	if _, err := e.db.Workflows().Get(ctx, published[bob.Name]); err != nil {
		t.Errorf("bob's workflow: %v", err)
	}
	events, err := e.db.Audit().List(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var withdrawn []store.AuditEvent
	for _, ev := range events {
		if ev.Action == "workflow.withdraw" {
			withdrawn = append(withdrawn, ev)
		}
	}
	if len(withdrawn) != 1 || withdrawn[0].ObjectID != published[alice.Name] || withdrawn[0].Actor != model.SystemCLI {
		t.Errorf("withdraw audits = %+v, want one for alice's workflow by the CLI", withdrawn)
	}
}

// A removed person's gap reports are deleted, with what is attached to
// them; other people's stay. The deletion is audited and summed up.
func TestUserRemoveDeletesTheirGapReports(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	e := newEnv(t)
	alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
	for i, who := range []string{alice.Name, alice.Name, bob.Name} {
		r := store.GapReport{ID: "r" + string(rune('1'+i)), Reporter: who, Kind: "bug", Title: "Save fails",
			Details: map[string]string{"happened": "an error", "expected": "saved"}, CreatedAt: at}
		if err := e.db.GapReports().Create(ctx, model.Actor{Person: who}, r, 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
	}

	out, _, err := runUser(t, e, "remove", alice.Name)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out, "2 gap reports deleted") {
		t.Errorf("summary %q does not say the reports were deleted", out)
	}
	if left, err := e.db.GapReports().ListByReporter(ctx, alice.Name); err != nil || len(left) != 0 {
		t.Errorf("alice's reports left: %+v, %v", left, err)
	}
	if left, err := e.db.GapReports().ListByReporter(ctx, bob.Name); err != nil || len(left) != 1 {
		t.Errorf("bob's reports: %+v, %v", left, err)
	}
	events, err := e.db.Audit().List(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var deletes []store.AuditEvent
	for _, ev := range events {
		if ev.Action == "gap_report.delete_all" {
			deletes = append(deletes, ev)
		}
	}
	if len(deletes) != 1 || deletes[0].ObjectOwner != alice.Name {
		t.Errorf("audit: %+v", deletes)
	}
}

// The Slack files still to be saved for a removed person are forgotten.
func TestUserRemoveForgetsTheirSlackFiles(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
	rows, now := e.db.SlackFiles(), time.Now()
	for _, who := range []string{alice.Name, bob.Name} {
		if err := rows.Keep(ctx, store.SlackFile{Conversation: "c-" + who, File: "F0001", Person: who, Channel: "D0001", Expires: now.Add(time.Hour)}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := runUser(t, e, "remove", alice.Name); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]int{alice.Name: 0, bob.Name: 1} {
		if got, err := rows.In(ctx, who, "c-"+who, now); err != nil || len(got) != want {
			t.Errorf("%s: %+v, %v, want %d", who, got, err, want)
		}
	}
}

// Someone removed is no longer mailed what waits for them: removing them
// counts as a sign-in their provider revoked, which every channel checks.
func TestUserRemoveStopsMailToThem(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	alice := ssoPerson(t, e, "s-1", "alice", "alice@example.com")
	bob := ssoPerson(t, e, "s-2", "bob", "bob@example.com")
	j, err := e.db.Jobs().Create(ctx, model.Actor{Person: bob.Name}, &model.Job{
		Namespace: "javo-apps", Name: "talk", Owner: bob.Name,
		Spec: model.JobSpec{Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/talk/v1"}, Command: []string{"run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Questions().Ask(ctx, model.Actor{Person: bob.Name}, model.Question{JobID: j.ID, Owner: bob.Name, Person: alice.Name, AskedAs: "alice", Text: "Ready?"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runUser(t, e, "remove", alice.Name); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.Deliveries().ByEmail(0, 7*24*time.Hour).Next(ctx, "email", time.Now().Add(time.Second))
	if err != nil || len(got) != 0 {
		t.Fatalf("offered %+v, %v after the removal", got, err)
	}
}
