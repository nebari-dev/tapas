package workspace

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/podspec"
)

// inResearch puts everyone in the group research.
type inResearch struct{}

func (inResearch) Groups(context.Context, string) ([]string, error) { return []string{"research"}, nil }

// The pod of a channel's app has the channel's volume where others have the
// person's home, and nothing of theirs: not their home, not their groups'
// folders. The one that answers there has a token of the channel's scope,
// and one it made has none.
func TestAChannelsAppHasNothingOfThePersons(t *testing.T) {
	t.Parallel()
	fx := newEnv(t, func(r *Reconciler) {
		r.Storage.Groups, r.MCP, r.RunnerImage = inResearch{}, true, podspec.Image{Ref: "example.com/runner:1"}
		r.APIInternalURL = "http://gateway.example"
	})
	gina := fx.signedIn(t, "gina")
	f, err := fx.db.SharedFolders().Create(bg, actor, model.SharedFolder{Namespace: fx.ns, Name: "research", Spec: model.SharedFolderSpec{Group: "research"}})
	if err != nil {
		t.Fatal(err)
	}
	f.Status = model.SharedFolderStatus{ClaimName: "folder-research", GID: 5001, Prepared: true, Conditions: readyNow()}
	if _, err := fx.db.SharedFolders().Update(bg, f, f.Version); err != nil {
		t.Fatal(err)
	}
	primeHome(t, fx.db, gina, fx.ns)
	c, err := fx.db.Channels().Ensure(bg, fx.ns, gina, "T1/C1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{model.KindChannel, "streamlit"} {
		fx.newTemplate(t, "tpl-"+kind, func(s *model.TemplateSpec) {
			s.Kind, s.APIToken, s.Category, s.PodFiles = kind, true, model.CategoryAgents, true
		})
	}
	made := func(name, tpl string) model.App {
		app, err := fx.db.Apps().Create(bg, model.Actor{Person: gina, Channel: c.ID}, &model.App{Namespace: fx.ns, Name: name, Owner: gina, Template: tpl})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	answers, page := made("answers", "tpl-"+model.KindChannel), made("page", "tpl-streamlit")
	reconcileNow(t, fx.rec, page.ID)
	if fx.exists(&corev1.Pod{}, page.ObjectName()) {
		t.Fatal("a pod before the channel's volume is ready")
	}
	claim := naming.ChannelClaimName(c.ID)
	if err := k8s.Create(bg, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: fx.ns, Name: claim}, Spec: corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := fx.db.Channels().SetStatus(bg, c.ID, model.HomeStatus{Mode: model.HomeModePerUser, ClaimName: claim, Prepared: true, Conditions: readyNow()}); err != nil {
		t.Fatal(err)
	}
	for _, app := range []model.App{answers, page} {
		pod := &corev1.Pod{}
		eventually(t, "pod of "+app.Name, func() bool { return fx.exists(pod, app.ObjectName()) })
		var claims []string
		for _, v := range pod.Spec.Volumes {
			if v.PersistentVolumeClaim != nil {
				claims = append(claims, v.PersistentVolumeClaim.ClaimName)
			}
		}
		if !slices.Equal(claims, []string{claim}) || len(pod.Spec.SecurityContext.SupplementalGroups) != 0 {
			t.Errorf("%s: claims %v, groups %v", app.Name, claims, pod.Spec.SecurityContext.SupplementalGroups)
		}
		// What is said of its files is of the channel's volume.
		eventually(t, "the claim of "+app.Name, func() bool {
			st, err := fx.rec.Exec.Observe(bg, RefOf(&app))
			return err == nil && st != nil && strings.Contains(strings.Join(st.Facts[model.ConditionHomeReady], " "), claim)
		})
		// The app that answers says which channel it was built for.
		want := map[string]string{answers.Name: c.ID}[app.Name]
		if e := envNamed(&pod.Spec.Containers[0], chatbridge.ChannelEnv); (e == nil) != (want == "") || e != nil && e.Value != want {
			t.Errorf("%s: %s is %+v, want %q", app.Name, chatbridge.ChannelEnv, e, want)
		}
		for i := range pod.Spec.Containers {
			if envNamed(&pod.Spec.Containers[i], envMCPURL) != nil {
				t.Errorf("%s is told of the MCP server", app.Name)
			}
		}
		// Nothing the channel's agent wrote runs before the network policy holds.
		if first := pod.Spec.InitContainers[0]; first.Name != model.NetworkPolicyContainer || first.Image != "example.com/runner:1" ||
			!slices.Equal(first.Command, []string{"/javo", "netprobe", "held", "--control=http://gateway.example/healthz"}) || len(first.VolumeMounts) != 0 {
			t.Errorf("%s: first runs %+v", app.Name, first)
		}
		if pod.Labels[model.LabelChannel] != c.ID {
			t.Errorf("%s: labels %v", app.Name, pod.Labels)
		}
	}
	sec := fx.appTokenSecret(t, answers.ObjectName())
	tok, err := fx.records().Authenticate(context.Background(), string(sec.Data[APITokenKey]))
	if err != nil || tok.Scope != token.ScopeChannel {
		t.Errorf("token %+v, %v", tok, err)
	}
	var secrets corev1.SecretList
	if err := k8s.List(bg, &secrets, client.InNamespace(fx.ns)); err != nil {
		t.Fatal(err)
	}
	for _, s := range secrets.Items {
		if strings.HasPrefix(s.Name, page.ObjectName()) {
			t.Errorf("the app made there has %s", s.Name)
		}
	}
}
