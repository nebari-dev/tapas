package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

func (fx *env) newAgentTemplate(t *testing.T, name string) {
	t.Helper()
	fx.newTemplate(t, name, func(s *model.TemplateSpec) {
		s.Kind, s.Image, s.Port = "claude-code", "example.com/agents:1", 7681
		s.Command, s.Args = []string{"ttyd"}, nil
		s.APIToken, s.AgentDeploy, s.AgentModel = true, true, true
	})
}

func plainEnv(pod *corev1.Pod, name string) (string, bool) {
	e := secretEnv(pod, name)
	if e == nil || e.ValueFrom != nil {
		return "", false
	}
	return e.Value, true
}

// With the admin's agent model on, an agent app is pointed at the gateway's
// endpoint and authenticates there with its own token; its first prompt
// comes in a variable.
func TestAgentAppGetsThePlatformModel(t *testing.T) {
	t.Parallel()
	fx := newEnv(t, func(r *Reconciler) {
		r.Agent = func(context.Context) (model.AgentSet, error) {
			return model.NewAgentSet("admin/model", []string{"fast/model", "admin/model"}, []string{"fast/model", "admin/model", "not/allowed"}), nil
		}
	})
	fx.newAgentTemplate(t, "pi-plat")
	alice := fx.signedIn(t, "alice-plat")
	// A prompt stored with characters nobody sees reaches the pod without them.
	app := fx.newApp(t, "ws-pi-plat", alice, "pi-plat", func(a *model.App) { a.AgentPrompt = "build a\u200b dashboard\U000E0041\u202e" })
	pod := fx.appPod(t, app.ObjectName(), "pod", hasTokenEnv)
	for name, want := range map[string]string{
		"JAVO_AGENT_MODE": model.AgentModePlatform, "JAVO_AGENT_MODEL": "admin/model",
		"JAVO_AGENT_BASE_URL": "https://javo.example.com/api/ai/openai/v1", "JAVO_AGENT_PROMPT": "build a dashboard",
		// The other models the admin allows, without the app's own.
		"JAVO_AGENT_MODELS": `["fast/model"]`,
		// The models it may use that take images, the app's own first.
		"JAVO_AGENT_IMAGE_MODELS": `["admin/model","fast/model"]`,
	} {
		if got, ok := plainEnv(pod, name); !ok || got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	key := secretEnv(pod, "JAVO_AGENT_KEY")
	if key == nil || key.ValueFrom == nil || key.ValueFrom.SecretKeyRef.Name != APITokenSecretName(app.ObjectName()) || key.ValueFrom.SecretKeyRef.Key != APITokenKey {
		t.Fatalf("JAVO_AGENT_KEY %+v, want the app's own token", key)
	}
}

// Without the admin's model, the owner's own key reaches their agent app,
// never another person's, and never a plain app of theirs.
func TestOwnAgentKeyReachesOnlyTheOwnersAgentApps(t *testing.T) {
	t.Parallel()
	fx := newEnv(t)
	fx.newAgentTemplate(t, "pi-own")
	fx.newAPITokenTemplate(t, "plain-own")
	alice := fx.signedIn(t, "alice-own")
	bob := fx.signedIn(t, "bob-own")
	fx.putSecret(t, alice, model.AgentKeySecret, testValue)
	if err := fx.db.AgentSettings().Put(bg, store.AgentSetting{Owner: alice, BaseURL: "https://llm.example.com/v1", Model: "vendor/m1", KeyLast4: "0451"}); err != nil {
		t.Fatal(err)
	}
	mine := fx.newApp(t, "ws-pi-own", alice, "pi-own")
	pod := fx.appPod(t, mine.ObjectName(), "pod", func(p *corev1.Pod) bool { return secretEnv(p, "JAVO_AGENT_KEY") != nil })
	if got, _ := plainEnv(pod, "JAVO_AGENT_MODE"); got != model.AgentModeOwn {
		t.Fatalf("mode %q", got)
	}
	if got, _ := plainEnv(pod, "JAVO_AGENT_BASE_URL"); got != "https://llm.example.com/v1" {
		t.Fatalf("base URL %q", got)
	}
	key := secretEnv(pod, "JAVO_AGENT_KEY")
	if key.ValueFrom == nil || key.ValueFrom.SecretKeyRef.Name != AppSecretsName(mine.ObjectName()) {
		t.Fatalf("JAVO_AGENT_KEY %+v", key)
	}
	if sec := fx.envSecret(mine); sec == nil || string(sec.Data["JAVO_AGENT_KEY"]) != testValue {
		t.Fatal("the key is not in the app's Secret")
	}
	raw, _ := json.Marshal(pod)
	if strings.Contains(string(raw), testValue) {
		t.Fatal("the key is in the pod spec")
	}

	plain := fx.newApp(t, "ws-plain-own", alice, "plain-own")
	bobs := fx.newApp(t, "ws-pi-bob", bob, "pi-own")
	for _, app := range []model.App{plain, bobs} {
		p := fx.appPod(t, app.ObjectName(), "pod", hasTokenEnv)
		if secretEnv(p, "JAVO_AGENT_KEY") != nil {
			t.Errorf("%s got an agent key", app.Name)
		}
		if sec := fx.envSecret(app); sec != nil && len(sec.Data["JAVO_AGENT_KEY"]) > 0 {
			t.Errorf("%s's Secret holds the key", app.Name)
		}
	}
	if got, _ := plainEnv(fx.appPod(t, bobs.ObjectName(), "pod", hasTokenEnv), "JAVO_AGENT_MODE"); got != model.AgentModeLogin {
		t.Fatalf("bob's mode %q", got)
	}
}

// In person mode (Reconciler.PersonModels set) an agent app gets its owner's
// own models: their default as JAVO_AGENT_MODEL, the rest as
// JAVO_AGENT_MODELS, always mode platform (never login, never the owner's own
// key); shared mode (PersonModels nil) is the same env as before.
func TestAgentAppGetsTheOwnersModels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		person     func(ctx context.Context, owner string) ([]string, string, error)
		images     []string // ai.agent.imageModels, in person mode
		admin      string
		ownKey     bool
		wantMode   string
		wantModel  string
		wantModels string // "" means the variable is not set
		wantImages string // "" means the variable is not set
	}{
		{
			name:  "a stored list",
			admin: "", ownKey: true,
			person: func(context.Context, string) ([]string, string, error) {
				return []string{"gpt-4o", "pack/default"}, "gpt-4o", nil
			},
			wantMode: model.AgentModePlatform, wantModel: "gpt-4o", wantModels: `["pack/default"]`,
		},
		{
			name:  "no row: the platform default alone",
			admin: "", ownKey: true,
			person: func(context.Context, string) ([]string, string, error) {
				return []string{"pack/default"}, "pack/default", nil
			},
			wantMode: model.AgentModePlatform, wantModel: "pack/default",
		},
		{
			name:   "image models: those of the owner's models on ai.agent.imageModels",
			images: []string{"pack/default", "vision/other", "gpt-4o"},
			person: func(context.Context, string) ([]string, string, error) {
				return []string{"gpt-4o", "pack/default", "text/only"}, "gpt-4o", nil
			},
			wantMode: model.AgentModePlatform, wantModel: "gpt-4o", wantModels: `["pack/default","text/only"]`, wantImages: `["gpt-4o","pack/default"]`,
		},
		{
			name:   "image models: none of the owner's are on the list",
			images: []string{"vision/other"},
			person: func(context.Context, string) ([]string, string, error) {
				return []string{"pack/default"}, "pack/default", nil
			},
			wantMode: model.AgentModePlatform, wantModel: "pack/default",
		},
		{
			name:   "no visible id: login, no model, no address",
			ownKey: true,
			person: func(context.Context, string) ([]string, string, error) {
				return []string{}, "", nil
			},
			wantMode: model.AgentModeLogin,
		},
		{
			name:     "shared mode: the admin's models, an own key unused while the admin has a model",
			admin:    "admin/model",
			wantMode: model.AgentModePlatform, wantModel: "admin/model", wantModels: `["fast/model"]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newEnv(t, func(r *Reconciler) {
				r.PersonModels = tc.person
				r.PersonImageModels = tc.images
				if tc.admin != "" {
					r.Agent = func(context.Context) (model.AgentSet, error) {
						return model.AgentSet{Model: tc.admin, More: []string{"fast/model"}}, nil
					}
				}
			})
			fx.newAgentTemplate(t, "pi-pm")
			alice := fx.signedIn(t, "alice-pm")
			if tc.ownKey {
				fx.putSecret(t, alice, model.AgentKeySecret, testValue)
				if err := fx.db.AgentSettings().Put(bg, store.AgentSetting{Owner: alice, BaseURL: "https://llm.example.com/v1", Model: "vendor/m1", KeyLast4: "0451"}); err != nil {
					t.Fatal(err)
				}
			}
			app := fx.newApp(t, "ws-pi-pm", alice, "pi-pm")
			pod := fx.appPod(t, app.ObjectName(), "pod", func(p *corev1.Pod) bool { return len(p.Spec.Containers) > 0 })
			if got, _ := plainEnv(pod, "JAVO_AGENT_MODE"); got != tc.wantMode {
				t.Errorf("JAVO_AGENT_MODE = %q, want %q", got, tc.wantMode)
			}
			if got, _ := plainEnv(pod, "JAVO_AGENT_MODEL"); got != tc.wantModel {
				t.Errorf("JAVO_AGENT_MODEL = %q, want %q", got, tc.wantModel)
			}
			got, ok := plainEnv(pod, "JAVO_AGENT_MODELS")
			if got != tc.wantModels || ok != (tc.wantModels != "") {
				t.Errorf("JAVO_AGENT_MODELS = %q (set %v), want %q", got, ok, tc.wantModels)
			}
			if got, ok := plainEnv(pod, "JAVO_AGENT_IMAGE_MODELS"); got != tc.wantImages || ok != (tc.wantImages != "") {
				t.Errorf("JAVO_AGENT_IMAGE_MODELS = %q (set %v), want %q", got, ok, tc.wantImages)
			}
			if tc.wantMode == model.AgentModeLogin {
				for _, n := range []string{"JAVO_AGENT_MODEL", "JAVO_AGENT_BASE_URL", "JAVO_AGENT_KEY"} {
					if secretEnv(pod, n) != nil {
						t.Errorf("%s is set for a person with no allowed model", n)
					}
				}
				return
			}
			if base, _ := plainEnv(pod, "JAVO_AGENT_BASE_URL"); !strings.HasSuffix(base, "/api/ai/openai/v1") {
				t.Errorf("JAVO_AGENT_BASE_URL = %q, want the gateway's", base)
			}
		})
	}
}

// In person mode the pod follows the coding agent switch, as GET
// /api/ai/agent does: with ai.agent.enabled false the owner's app is in
// mode login (no model, address or key) even with a stored list and an own
// key; with it on the stored list applies. Built as the controller command
// builds it: personmodels.PodModels over aisettings.AgentModelOf.
func TestAgentAppFollowsTheAgentSwitchInPersonMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		agentOff  bool
		wantMode  string
		wantModel string
	}{
		{name: "agent on: the stored list", wantMode: model.AgentModePlatform, wantModel: "pack/default"},
		{name: "agent off: login", agentOff: true, wantMode: model.AgentModeLogin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm.pack.svc/v1", Identity: "person"}
			if tc.agentOff {
				c.Agent.Enabled = ptr.To(false)
			}
			fx := newEnv(t, func(r *Reconciler) {
				r.PersonModels = personmodels.PodModels(r.Store.PersonModels(), nil, aisettings.AgentModelOf(r.Store, c))
			})
			fx.newAgentTemplate(t, "pi-sw")
			alice := fx.signedIn(t, "alice-sw")
			if err := fx.db.PersonModels().Put(bg, store.PersonModelList{Person: alice, Models: []string{"gpt-4o", "pack/default"}, FetchedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			fx.putSecret(t, alice, model.AgentKeySecret, testValue)
			if err := fx.db.AgentSettings().Put(bg, store.AgentSetting{Owner: alice, BaseURL: "https://llm.example.com/v1", Model: "vendor/m1", KeyLast4: "0451"}); err != nil {
				t.Fatal(err)
			}
			app := fx.newApp(t, "ws-pi-sw", alice, "pi-sw")
			pod := fx.appPod(t, app.ObjectName(), "pod", func(p *corev1.Pod) bool { return len(p.Spec.Containers) > 0 })
			if got, _ := plainEnv(pod, "JAVO_AGENT_MODE"); got != tc.wantMode {
				t.Errorf("JAVO_AGENT_MODE = %q, want %q", got, tc.wantMode)
			}
			if got, _ := plainEnv(pod, "JAVO_AGENT_MODEL"); got != tc.wantModel {
				t.Errorf("JAVO_AGENT_MODEL = %q, want %q", got, tc.wantModel)
			}
			if tc.wantMode == model.AgentModeLogin {
				for _, n := range []string{"JAVO_AGENT_MODEL", "JAVO_AGENT_MODELS", "JAVO_AGENT_BASE_URL", "JAVO_AGENT_KEY"} {
					if _, ok := plainEnv(pod, n); ok || secretEnv(pod, n) != nil {
						t.Errorf("%s is set with the agent off", n)
					}
				}
			}
		})
	}
}
