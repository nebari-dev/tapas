package workspace

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/sizes"
)

// An app whose code Tapas keeps clones its live version from the gateway,
// inside the cluster, with the clone token only the clone step reads; a
// preview clones its own commit of its parent's repository. Both fetch
// whole: the gateway serves no shallow clones.
func TestManagedAppClonesFromTheGateway(t *testing.T) {
	t.Parallel()
	ws, tpl := sourceFixtures()
	ws.Source = &model.Source{Managed: true}
	in := Inputs{App: ws, Template: tpl, BaseURL: "/u/a/b/", Layout: testLayout(FixedUID), Images: testImages, APIInternalURL: "http://javo-gateway.javo:8080"}
	s, err := planRun(in, containerPlaces)
	if err != nil {
		t.Fatal(err)
	}
	addGitToken(&s, ws, ws.ObjectName(), "repo-1")
	clone := initNamed(t, podOf(s), "clone")
	for _, want := range []string{"--repo=http://javo-gateway.javo:8080/api/repos/" + ws.ID + ".git", "--ref=live", "--depth=0", "--password-file=" + gitTokenDir + "/" + gitTokenKey} {
		if !slices.Contains(clone.Args, want) {
			t.Errorf("clone args %q lack %q", clone.Args, want)
		}
	}
	if slices.ContainsFunc(clone.Args, func(a string) bool { return strings.HasPrefix(a, "--depth=1") }) {
		t.Error("a shallow clone")
	}

	preview := *ws
	preview.ID, preview.ParentID, preview.PullNumber = "kid-1", ws.ID, 0
	preview.Source = &model.Source{Managed: true, Ref: "0123456789abcdef0123456789abcdef01234567"}
	in.App = &preview
	s, err = planRun(in, containerPlaces)
	if err != nil {
		t.Fatal(err)
	}
	clone = initNamed(t, podOf(s), "clone")
	if !slices.Contains(clone.Args, "--repo=http://javo-gateway.javo:8080/api/repos/"+ws.ID+".git") || !slices.Contains(clone.Args, "--ref="+preview.Source.Ref) {
		t.Errorf("preview clone args %q", clone.Args)
	}
	_ = sizes.Size{}
}

// The controller makes an app whose code Tapas keeps a clone token: the
// Secret holds it, the gateway (through the store) accepts it, and the pod's
// clone step reads it from the Secret. Later passes keep it and the pod.
func TestManagedAppGetsACloneToken(t *testing.T) {
	t.Parallel()
	fx := newEnv(t, func(r *Reconciler) { r.APIInternalURL = "http://javo-gateway.javo:8080" })
	fx.newTemplate(t, "lab-mg1")
	app := fx.newApp(t, "ws-mg1", "alice", "lab-mg1", func(a *model.App) {
		a.File = "app.py"
		a.Source = &model.Source{Managed: true}
	})
	var pod *corev1.Pod
	eventually(t, "a pod that clones with a token", func() bool {
		pod = fx.podOf(app)
		return pod != nil && strings.HasPrefix(pod.Annotations[model.AnnotationGitToken], "repo-")
	})
	sec := fx.gitSecret(app)
	if sec == nil {
		t.Fatal("no token Secret")
	}
	if ok, err := fx.db.Repos().CloneTokenValid(bg, app.ID, string(sec.Data["token"])); err != nil || !ok {
		t.Fatalf("the gateway would refuse the Secret's token: %v %v", ok, err)
	}
	if !slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
		return slices.Contains(c.Args, "--repo=http://javo-gateway.javo:8080/api/repos/"+app.ID+".git")
	}) {
		t.Fatalf("the clone does not read from the gateway: %v", initNames(pod))
	}
	for range 3 {
		reconcileNow(t, fx.rec, app.ID)
	}
	if cur := fx.podOf(app); cur == nil || cur.UID != pod.UID {
		t.Fatal("the pod was replaced without a new token")
	}
	if again := fx.gitSecret(app); string(again.Data["token"]) != string(sec.Data["token"]) {
		t.Fatal("the token changed on its own")
	}
}
