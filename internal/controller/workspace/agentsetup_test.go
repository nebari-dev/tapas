package workspace

import (
	"context"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// chatTemplate is a template of the chat's kind, with the platform's files
// (the shipped chat gets them with its environment), an API token and the
// agent's model.
func chatTemplate(s *model.TemplateSpec) {
	s.Kind, s.Category, s.Image, s.Port = chatKind, model.CategoryAgents, "example.com/agents:1", 7681
	s.Command, s.Args = []string{"ttyd"}, nil
	s.PodFiles, s.APIToken, s.AgentModel = true, true, true
}

// agentSetupFixture is a chat app and a lab app of one person, each with a
// pod built by a reconciler set up as before.
type agentSetupFixture struct {
	s         *store.Store
	ns        string
	chat, lab model.App
}

func newAgentSetupFixture(t *testing.T, name string, before func(*Reconciler)) *agentSetupFixture {
	t.Helper()
	fx := &agentSetupFixture{s: storetest.New(t), ns: newNamespace(t, "javo-apps", nil)}
	p, err := fx.s.People(store.IDRange{First: 100700, Last: 100799}).Ensure(bg, store.Claims{Issuer: "https://idp.example.com", Subject: name, Username: name})
	if err != nil {
		t.Fatal(err)
	}
	putTemplateIn(t, fx.s, name+"-chat", chatTemplate)
	putTemplateIn(t, fx.s, name+"-lab")
	fx.chat = newAppIn(t, fx.s, fx.ns, name+"-chat", p.Name, name+"-chat")
	fx.lab = createApp(t, fx.s, fx.ns, name+"-lab", p.Name, name+"-lab")
	r := fx.rec(before)
	reconcileNow(t, r, fx.chat.ID)
	reconcileNow(t, r, fx.lab.ID)
	return fx
}

// rec is a reconciler of the fixture's apps, with the platform tuned so.
func (fx *agentSetupFixture) rec(tune func(*Reconciler)) *Reconciler {
	return newRec(fx.s, func(r *Reconciler) {
		r.Tokens = &token.DBStore{Tokens: fx.s.Tokens()}
		tune(r)
	})
}

func (fx *agentSetupFixture) pod(t *testing.T, app model.App) *corev1.Pod {
	t.Helper()
	p := &corev1.Pod{}
	if err := k8s.Get(bg, types.NamespacedName{Namespace: fx.ns, Name: app.ObjectName()}, p); err != nil {
		t.Fatalf("%s's pod: %v", app.Name, err)
	}
	return p
}

// usedAt records, as the gateways do, that the app was last used at.
func (fx *agentSetupFixture) usedAt(t *testing.T, app model.App, at time.Time) {
	t.Helper()
	if err := fx.s.Apps().NoteActivity(bg, map[string]time.Time{app.ID: at}); err != nil {
		t.Fatal(err)
	}
}

func filesImage(p *corev1.Pod) string {
	for _, c := range p.Spec.InitContainers {
		if c.Name == podfiles.CopyContainer {
			return c.Image
		}
	}
	return ""
}

func platformImage(ref string) func(*Reconciler) {
	return func(r *Reconciler) { r.RunnerImage = podspec.Image{Ref: ref} }
}

// A chat runs pi-setup.mjs, from the platform's files, once, when its pod
// starts: what it set up (the tools pi is shown, its system prompt, the
// guide) stays until the pod is replaced. After an upgrade (other files)
// or a change of what pi-setup reads (the app tools' exposure, the admin's
// model), a chat nobody has used for agentQuiet is replaced, once, by a pod
// set up the new way, so its next conversation sees, for one, report_gap.
// Other apps keep running: an upgrade does not restart every app.
func TestAChatNobodyUsesIsSetUpAgainWhenItsAgentSetupChanges(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		before, after func(*Reconciler)
		check         func(*corev1.Pod) bool
	}{
		{
			name: "upgrade", before: platformImage("example.com/javo:1"), after: platformImage("example.com/javo:2"),
			check: func(p *corev1.Pod) bool { return filesImage(p) == "example.com/javo:2" },
		},
		{
			name:   "app-tools",
			before: func(r *Reconciler) { r.MCP, r.AppTools = true, "hidden" },
			after:  func(r *Reconciler) { r.MCP, r.AppTools = true, "direct" },
			check: func(p *corev1.Pod) bool {
				e := envNamed(&p.Spec.Containers[0], envAppTools)
				return e != nil && e.Value == "direct"
			},
		},
		{
			name:   "skills",
			before: func(*Reconciler) {},
			after:  func(r *Reconciler) { r.Skills = map[string]string{"house-style": "new"} },
			check: func(p *corev1.Pod) bool {
				return slices.ContainsFunc(p.Spec.InitContainers, func(c corev1.Container) bool { return envNamed(&c, podfiles.SkillsEnv) != nil })
			},
		},
		{
			name: "model",
			before: func(r *Reconciler) {
				r.Agent = func(context.Context) (model.AgentSet, error) { return model.NewAgentSet("old/model", nil, nil), nil }
			},
			after: func(r *Reconciler) {
				r.Agent = func(context.Context) (model.AgentSet, error) { return model.NewAgentSet("new/model", nil, nil), nil }
			},
			check: func(p *corev1.Pod) bool { v, ok := plainEnv(p, envAgentModel); return ok && v == "new/model" },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fx := newAgentSetupFixture(t, "setup-"+c.name, c.before)
			oldChat, oldLab := fx.pod(t, fx.chat), fx.pod(t, fx.lab)
			fx.usedAt(t, fx.chat, time.Now().Add(-agentQuiet-time.Minute))

			r := fx.rec(c.after)
			for range 3 {
				reconcileNow(t, r, fx.chat.ID)
				reconcileNow(t, r, fx.lab.ID)
			}
			chat := fx.pod(t, fx.chat)
			if chat.UID == oldChat.UID {
				t.Fatal("the chat's pod was not replaced")
			}
			if !c.check(chat) {
				t.Fatalf("the new chat pod is not set up the new way: %+v", chat.Spec)
			}
			if lab := fx.pod(t, fx.lab); lab.UID != oldLab.UID {
				t.Fatal("the lab's pod was replaced")
			}
			for range 2 {
				reconcileNow(t, r, fx.chat.ID)
			}
			if again := fx.pod(t, fx.chat); again.UID != chat.UID {
				t.Fatal("the chat's pod was replaced again with nothing changed")
			}
		})
	}
}

// A chat someone used within agentQuiet may be in the middle of a reply:
// its pod is kept, and looked at again once it has been unused that long.
func TestAChatInUseKeepsItsPodUntilNobodyUsesIt(t *testing.T) {
	t.Parallel()
	fx := newAgentSetupFixture(t, "setup-busy", platformImage("example.com/javo:1"))
	old := fx.pod(t, fx.chat)
	fx.usedAt(t, fx.chat, time.Now().Add(-agentQuiet+time.Minute))

	again := reconcileNow(t, fx.rec(platformImage("example.com/javo:2")), fx.chat.ID)
	if p := fx.pod(t, fx.chat); p.UID != old.UID {
		t.Fatal("the pod of a chat in use was replaced")
	}
	if again <= 0 || again > time.Minute+time.Second {
		t.Fatalf("looked at again in %v, want once it has been unused for agentQuiet (about a minute)", again)
	}
}
