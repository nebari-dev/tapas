package jobs

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// grant is a connector grant of one read tool.
var grant = []model.JobConnectorGrant{{Connector: "github", Tools: []string{"search_issues"}}}

// connectorsJob is a ready job of alice's with a connector grant, from a
// template that also gives an API token.
func connectorsJob(t *testing.T) (*harness, *token.DBStore, model.Job) {
	t.Helper()
	tokens := &token.DBStore{}
	h := newHarnessWith(t, func(r *Reconciler) {
		tokens.Tokens = r.Store.Tokens()
		r.Tokens, r.APIURL = tokens, "https://tapas.example.com"
	})
	h.template(func(s *model.TemplateSpec) { s.APIToken = true })
	p, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "local", Subject: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	d := h.definition("nightly", func(j *model.Job) {
		j.Owner = p.Name
		j.Spec.Connectors = grant
	})
	h.waitPhase(d, model.JobPhaseReady)
	return h, tokens, d
}

// connectorsToken is the token in the job's connectors bundle, once there.
func (h *harness) connectorsToken(tokens *token.DBStore, d model.Job) (*corev1.Secret, token.Token) {
	h.t.Helper()
	sec := &corev1.Secret{}
	var got token.Token
	eventually(h.t, "the job's connectors token", func() bool {
		if err := k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: jobName(&d) + ".job-connectors"}, sec); err != nil {
			return false
		}
		var err error
		got, err = tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
		return err == nil
	})
	return sec, got
}

func secretGone(sec *corev1.Secret) bool {
	return apierrors.IsNotFound(k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}))
}

// A job with a connector grant gets a token for its connector calls, of its
// own, apart from its template's API token; emptying the grant revokes it
// and leaves the API token alone.
func TestAJobWithAGrantGetsAConnectorsToken(t *testing.T) {
	t.Parallel()
	h, tokens, d := connectorsJob(t)
	sec, got := h.connectorsToken(tokens, d)
	if got.Owner != d.Owner || got.Scope != token.ScopeConnectors || got.Job != d.ID || !got.Workload() {
		t.Fatalf("token = %+v", got)
	}
	api := h.k8sSecret(apiSecretName(&d))
	if api == nil || string(api.Data[APITokenKey]) == string(sec.Data[APITokenKey]) {
		t.Fatalf("the API token is not its own: %+v", api)
	}
	// A run's helper, and nothing else of it, reads it from that bundle.
	_, k := h.requestRun(d, nil)
	pod := k.Spec.Template.Spec
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		if reads := readsBundle(c, pod.Volumes, sec.Name); reads != (c.Name == "agent-helper") {
			t.Fatalf("container %s reads the connectors bundle: %v", c.Name, reads)
		}
	}
	// A repeat reconcile keeps it.
	if _, err := h.rec.Reconcile(bg, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, again := h.connectorsToken(tokens, d); again.ID != got.ID {
		t.Fatalf("the token was made again: %s, was %s", again.ID, got.ID)
	}

	if _, err := h.db.Jobs().UpdateSpec(bg, actor, d.ID, h.job(d.ID).Version, func(j *model.Job) error {
		j.Spec.Connectors = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "connectors token revoked", func() bool {
		ok, err := tokens.Exists(bg, got.ID)
		return err == nil && !ok
	})
	eventually(t, "connectors bundle gone", func() bool { return secretGone(sec) })
	if h.k8sSecret(apiSecretName(&d)) == nil {
		t.Fatal("emptying the grant dropped the API token")
	}
}

// Deleting a job with a grant revokes its connectors token.
func TestDeletingAJobRevokesItsConnectorsToken(t *testing.T) {
	t.Parallel()
	h, tokens, d := connectorsJob(t)
	sec, got := h.connectorsToken(tokens, d)
	if err := h.db.Jobs().MarkDeleted(bg, actor, d.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "connectors token revoked", func() bool {
		ok, err := tokens.Exists(bg, got.ID)
		return err == nil && !ok
	})
	eventually(t, "connectors bundle gone", func() bool { return secretGone(sec) })
}

// A bundle that names a token not of the job (another job's) is never
// adopted, and that token is not revoked.
func TestAConnectorsBundleNamingAnotherTokenIsReplaced(t *testing.T) {
	t.Parallel()
	h, tokens, d := connectorsJob(t)
	sec, _ := h.connectorsToken(tokens, d)
	weekly := h.definition("weekly", func(j *model.Job) { j.Owner = d.Owner })
	text, other, err := tokens.Create(bg, actor, token.Token{Name: "job weekly connectors", Owner: d.Owner, Scope: token.ScopeConnectors, Job: weekly.ID})
	if err != nil {
		t.Fatal(err)
	}
	sec.Annotations[model.AnnotationTokenID] = other.ID
	sec.Data[APITokenKey] = []byte(text)
	if err := k8s.Update(bg, sec); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a token of the job's own", func() bool {
		if err := k8s.Get(bg, client.ObjectKeyFromObject(sec), sec); err != nil {
			return false
		}
		got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
		return err == nil && got.Job == d.ID && got.Scope == token.ScopeConnectors
	})
	if ok, err := tokens.Exists(bg, other.ID); err != nil || !ok {
		t.Fatalf("another token was revoked: %v, %v", ok, err)
	}
}
