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
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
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
	made := func(name, tpl, file string) model.App {
		app, err := fx.db.Apps().Create(bg, model.Actor{Person: gina, Channel: c.ID}, &model.App{Namespace: fx.ns, Name: name, Owner: gina, Template: tpl, File: file})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	answers, page := made("answers", "tpl-"+model.KindChannel, ""), made("page", "tpl-streamlit", "projects/page/app.py")
	reconcileNow(t, fx.rec, page.ID)
	if fx.exists(&corev1.Pod{}, page.ObjectName()) {
		t.Fatal("a pod before the channel's volume is ready")
	}
	// One volume with all on it, as an earlier version left it, is not that.
	if err := fx.db.Channels().SetStatus(bg, c.ID, model.HomeStatus{Mode: model.HomeModePerUser, ClaimName: naming.ChannelClaimName(c.ID), Prepared: true, Conditions: readyNow()}); err != nil {
		t.Fatal(err)
	}
	reconcileNow(t, fx.rec, page.ID)
	if fx.exists(&corev1.Pod{}, page.ObjectName()) || fx.exists(&corev1.Pod{}, answers.ObjectName()) {
		t.Fatal("a pod before the conversations are off the apps' volume")
	}
	fx.channelClaims(t, c.ID)
	fx.openChannel(t, c.ID)
	private, work := naming.ChannelPrivateClaimName(c.ID), naming.ChannelClaimName(c.ID)
	for _, app := range []model.App{answers, page} {
		pod := &corev1.Pod{}
		eventually(t, "pod of "+app.Name, func() bool { return fx.exists(pod, app.ObjectName()) })
		var claims []string
		for _, v := range pod.Spec.Volumes {
			if v.PersistentVolumeClaim != nil {
				claims = append(claims, v.PersistentVolumeClaim.ClaimName)
			}
		}
		wantClaims, claim := []string{work}, work
		if app.Name == answers.Name {
			wantClaims, claim = []string{private, work}, private
		}
		slices.Sort(claims)
		slices.Sort(wantClaims)
		if !slices.Equal(claims, wantClaims) || len(pod.Spec.SecurityContext.SupplementalGroups) != 0 {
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

// channelApp is an app of gina's channel on a coding agent's template, made
// by it, with the channel's volume ready.
func (fx *env) channelApp(t *testing.T, person string) model.App {
	t.Helper()
	c, err := fx.db.Channels().Ensure(bg, fx.ns, person, "T1/C1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fx.newTemplate(t, "tpl-"+person, func(s *model.TemplateSpec) {
		s.Kind, s.APIToken, s.Category, s.PodFiles, s.AgentModel = model.KindChannel, true, model.CategoryAgents, true, true
	})
	app, err := fx.db.Apps().Create(bg, model.Actor{Person: person, Channel: c.ID}, &model.App{Namespace: fx.ns, Name: "answers", Owner: person, Template: "tpl-" + person})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// channelClaims makes the claims of the channel id.
func (fx *env) channelClaims(t *testing.T, id string) {
	t.Helper()
	for _, name := range []string{naming.ChannelClaimName(id), naming.ChannelPrivateClaimName(id)} {
		if err := k8s.Create(bg, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: fx.ns, Name: name}, Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
		}}); err != nil {
			t.Fatal(err)
		}
	}
}

func (fx *env) openChannel(t *testing.T, id string) {
	t.Helper()
	if err := fx.db.Channels().SetStatus(bg, id, model.HomeStatus{
		Mode: model.HomeModePerUser, ClaimName: naming.ChannelClaimName(id), Conditions: readyNow(),
		Channel: &model.ChannelVolumes{PrivateClaimName: naming.ChannelPrivateClaimName(id), Folders: model.ChannelFolders, Ready: true},
	}); err != nil {
		t.Fatal(err)
	}
}

// The person's own key for a model never reaches a channel's pod.
func TestAChannelsAppGetsNoModelKeyOfThePersons(t *testing.T) {
	t.Parallel()
	fx := newEnv(t, func(r *Reconciler) {
		r.RunnerImage, r.APIInternalURL = podspec.Image{Ref: "example.com/runner:1"}, "http://gateway.example"
	})
	hana := fx.signedIn(t, "hana")
	fx.putSecret(t, hana, model.AgentKeySecret, testValue)
	if err := fx.db.AgentSettings().Put(bg, store.AgentSetting{Owner: hana, BaseURL: "https://llm.example.com/v1", Model: "vendor/m1", KeyLast4: "0451"}); err != nil {
		t.Fatal(err)
	}
	app := fx.channelApp(t, hana)
	fx.openChannel(t, app.Channel)
	pod := fx.appPod(t, app.ObjectName(), "pod", func(p *corev1.Pod) bool { _, ok := plainEnv(p, "JAVO_AGENT_MODE"); return ok })
	if mode, _ := plainEnv(pod, "JAVO_AGENT_MODE"); mode != model.AgentModeLogin || secretEnv(pod, "JAVO_AGENT_KEY") != nil || fx.envSecret(app) != nil {
		t.Errorf("mode %q, key %+v", mode, secretEnv(pod, "JAVO_AGENT_KEY"))
	}
}

// A channel's app as an earlier version reads it, without its channel, is
// built by no version: that one would give it the person's home.
func TestAChannelsAppWithoutItsChannelIsNotBuilt(t *testing.T) {
	t.Parallel()
	fx := newEnv(t)
	ivan := fx.signedIn(t, "ivan")
	primeHome(t, fx.db, ivan, fx.ns)
	app := fx.channelApp(t, ivan)
	storetest.Exec(t, fx.db, "UPDATE apps SET spec = '{}' WHERE id = '"+app.ID+"'")
	reconcileNow(t, fx.rec, app.ID)
	eventually(t, "phase Failed", fx.phaseIs(app.ID, "Failed"))
	if c := condition(fx.getApp(t, app.ID), model.ConditionScheduled); c == nil || c.Reason != "TemplateMissing" {
		t.Errorf("scheduled %+v", c)
	}
	if fx.exists(&corev1.Pod{}, app.ObjectName()) {
		t.Error("it has a pod")
	}
}
