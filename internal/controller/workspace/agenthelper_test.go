package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/controller/secretenv"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// The Secrets the agent app of these tests reads its credentials from.
var (
	agentApp          = &model.App{ID: "app-1", Namespace: "javo-apps", Name: "agent", Owner: "alice"}
	testTokenSecret   = APITokenSecretName(agentApp.ObjectName())
	testSecretsSecret = AppSecretsName(agentApp.ObjectName())
)

// credentialPod is the pod of an app from the shipped template name with an
// API token, the agent model of mode and, in own mode, the owner's key
// among the app's secrets, as the reconciler builds it.
func credentialPod(t *testing.T, name, mode string) *corev1.Pod {
	t.Helper()
	tpl := shippedTemplate(t, name)
	s := agentSpec(t, name)
	app := &model.App{ID: "app-1", Namespace: "javo-apps", Name: "agent", Owner: "alice", Template: tpl.Name}
	addAPIToken(&s, tpl, Inputs{APIAccess: model.APIAccessReadWrite, APIURL: "https://javo.example.com", APIInternalURL: "http://gateway.javo:8080"}, containerPlaces)
	m := agentModel{mode: mode, model: "vendor/m1", baseURL: "http://gateway.javo:8080/api/ai/openai/v1"}
	var set secretenv.Set
	if mode == model.AgentModeOwn {
		m.baseURL = "https://llm.example.com/v1"
		set = secretenv.Set{Bindings: []store.SealedBinding{{Env: envAgentKey}, {Env: "MY_OWN_SECRET"}}, Fingerprint: "fp"}
	}
	addAppSecrets(&s, set)
	addAgent(&s, app, tpl, m, true)
	addAgentHelper(&s, tpl, testImages.Runner, true, "")
	return podOf(s)
}

func envNamed(c *corev1.Container, name string) *corev1.EnvVar {
	for i := range c.Env {
		if c.Env[i].Name == name {
			return &c.Env[i]
		}
	}
	return nil
}

// credentialRef is whether e reads the API token or the owner's agent key.
func credentialRef(e corev1.EnvVar) bool {
	r := e.ValueFrom
	if r == nil || r.SecretKeyRef == nil {
		return false
	}
	return r.SecretKeyRef.Name == testTokenSecret || (r.SecretKeyRef.Name == testSecretsSecret && r.SecretKeyRef.Key == envAgentKey)
}

func appContainers(pod *corev1.Pod) []*corev1.Container {
	var out []*corev1.Container
	for _, cs := range [][]corev1.Container{pod.Spec.InitContainers, pod.Spec.Containers} {
		for i := range cs {
			if cs[i].Name != AgentHelperContainer {
				out = append(out, &cs[i])
			}
		}
	}
	return out
}

// A coding agent's container holds no credential: the API token and the
// model key are only in the helper sidecar, which the agent reaches on a
// socket (javo-api) and on a local address (the model).
func TestCodingAgentsHoldNoCredentials(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ template, mode string }{
		{"pi", model.AgentModePlatform}, {"pi", model.AgentModeOwn}, {"pi", model.AgentModeLogin}, {"claude-code", ""}, {"herdr", ""},
		{"chat", model.AgentModePlatform}, {"chat", model.AgentModeOwn},
	} {
		t.Run(c.template+"-"+c.mode, func(t *testing.T) {
			pod := credentialPod(t, c.template, c.mode)
			for _, ctr := range appContainers(pod) {
				for _, e := range ctr.Env {
					if credentialRef(e) || e.Name == envToken || e.Name == envAgentKey {
						t.Errorf("container %s gets %s (%+v)", ctr.Name, e.Name, e.ValueFrom)
					}
				}
			}
			_, helper := initContainer(pod, AgentHelperContainer)
			if helper == nil {
				t.Fatal("no helper sidecar")
			}
			if helper.RestartPolicy == nil || *helper.RestartPolicy != corev1.ContainerRestartPolicyAlways || helper.Image != testImages.Runner.Ref {
				t.Fatalf("helper %+v", helper)
			}
			sc := helper.SecurityContext
			if sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem || sc.Capabilities == nil || !slices.Contains(sc.Capabilities.Drop, "ALL") {
				t.Fatalf("helper security %+v", sc)
			}
			if tok := envNamed(helper, envToken); tok == nil || !credentialRef(*tok) {
				t.Fatalf("helper token %+v", tok)
			}
			app := &pod.Spec.Containers[0]
			if e := envNamed(app, envAPISocket); e == nil || e.Value != agentHelperSocket {
				t.Fatalf("app %s = %+v", envAPISocket, e)
			}
			// git reaches the code of apps the person edits through the
			// helper, which adds the token.
			if e := envNamed(app, envCodeURL); e == nil || e.Value != "http://"+agentHelperAddr+"/api/code" {
				t.Fatalf("app %s = %+v", envCodeURL, e)
			}
			if m := mountAtPath(app, agentHelperDir); m == nil || !m.ReadOnly {
				t.Fatalf("app mount of %s: %+v", agentHelperDir, m)
			}
			key, base := envNamed(helper, envAgentKey), envNamed(helper, envAgentBaseURL)
			switch c.mode {
			case model.AgentModePlatform, model.AgentModeOwn:
				if key == nil || !credentialRef(*key) {
					t.Fatalf("helper key %+v", key)
				}
				if got, _ := plainEnv(pod, envAgentBaseURL); got != agentHelperModelURL {
					t.Fatalf("app model URL %q, want the helper's", got)
				}
				want := "http://gateway.javo:8080/api/ai/openai/v1"
				if c.mode == model.AgentModeOwn {
					want = "https://llm.example.com/v1"
				}
				if base == nil || base.Value != want {
					t.Fatalf("helper model URL %+v, want %s", base, want)
				}
			default:
				if key != nil || base != nil {
					t.Fatalf("helper has a model: %+v %+v", key, base)
				}
			}
			if c.mode == model.AgentModeOwn && envNamed(app, "MY_OWN_SECRET") == nil {
				t.Fatal("the person's own secret left the app")
			}
		})
	}
}

// An agent with no credentials (herdr without API access) gets no helper,
// and other templates keep their token as before.
func TestNoHelperWithoutCredentialsOrOutsideAgents(t *testing.T) {
	t.Parallel()
	herdr := shippedTemplate(t, "herdr")
	s := agentSpec(t, "herdr")
	addAPIToken(&s, herdr, Inputs{APIAccess: model.APIAccessNone, APIURL: "https://javo.example.com"}, containerPlaces)
	addAgentHelper(&s, herdr, testImages.Runner, true, "")
	pod := podOf(s)
	if _, h := initContainer(pod, AgentHelperContainer); h != nil {
		t.Fatal("herdr got a helper")
	}
	tpl := shippedTemplate(t, "jupyterlab")
	s = workload.Spec{Main: workload.Unit{Name: workload.MainUnit}}
	addAPIToken(&s, tpl, Inputs{APIAccess: model.APIAccessReadWrite, APIURL: "https://javo.example.com"}, containerPlaces)
	addAgentHelper(&s, tpl, testImages.Runner, true, "")
	pod = podOf(s)
	if _, h := initContainer(pod, AgentHelperContainer); h != nil || envNamed(&pod.Spec.Containers[0], envToken) == nil {
		t.Fatalf("a JupyterLab app changed: %+v", pod.Spec)
	}
}

// The reconciler builds a coding agent's pod with the helper: the API token
// and the model key are in the sidecar only.
func TestReconcilerMovesAgentCredentialsToTheHelper(t *testing.T) {
	t.Parallel()
	fx := newEnv(t, func(r *Reconciler) {
		r.Agent = func(context.Context) (model.AgentSet, error) { return model.AgentSet{Model: "admin/model"}, nil }
	})
	fx.newTemplate(t, "pi-helper", func(s *model.TemplateSpec) {
		s.Kind, s.Image, s.Port, s.Category = "pi", "example.com/agents:1", 7681, model.CategoryAgents
		s.Command, s.Args = []string{"ttyd"}, nil
		s.APIToken, s.AgentDeploy, s.AgentModel = true, true, true
	})
	alice := fx.signedIn(t, "alice-helper")
	app := fx.newApp(t, "ws-pi-helper", alice, "pi-helper")
	pod := fx.appPod(t, app.ObjectName(), "pod", func(p *corev1.Pod) bool { return len(p.Spec.Containers) > 0 })
	if hasTokenEnv(pod) || secretEnv(pod, envAgentKey) != nil {
		t.Fatalf("the agent container holds a credential: %+v", pod.Spec.Containers[0].Env)
	}
	_, helper := initContainer(pod, AgentHelperContainer)
	if helper == nil || envNamed(helper, envToken) == nil || envNamed(helper, envAgentKey) == nil {
		t.Fatalf("helper %+v", helper)
	}
}

// The agent app's pod, helper included, is what it was before the helper
// unit had a builder of its own: units and their order, volumes, mounts, env,
// args, security context and resources. The expected pods are in testdata.
func TestAgentAppHelperUnchanged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		pod  func(t *testing.T) *corev1.Pod
	}{
		{"pi-platform-model", func(t *testing.T) *corev1.Pod { return credentialPod(t, "pi", model.AgentModePlatform) }},
		{"pi-own-key", func(t *testing.T) *corev1.Pod { return credentialPod(t, "pi", model.AgentModeOwn) }},
		{"pi-frames", func(t *testing.T) *corev1.Pod { return framesPod(t, "pi", true) }},
		{"pi-no-frames", func(t *testing.T) *corev1.Pod { return framesPod(t, "pi", false) }},
		{"claude-code-frames", func(t *testing.T) *corev1.Pod { return framesPod(t, "claude-code", true) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.MarshalIndent(c.pod(t).Spec, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "agent_helper_"+c.name+".json")
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got)+"\n" != string(want) {
				t.Errorf("pod spec changed (-want +got):\n%s", lineDiff(string(want), string(got)+"\n"))
			}
		})
	}
}

// lineDiff is the lines of want and got that differ, with two lines of
// context around each, from the first difference on; "-" is want, "+" got.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	i := 0
	for i < len(w) && i < len(g) && w[i] == g[i] {
		i++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "first difference at line %d\n", i+1)
	for _, l := range w[max(i-2, 0):i] {
		fmt.Fprintf(&b, "  %s\n", l)
	}
	for _, l := range w[i:min(i+5, len(w))] {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	for _, l := range g[i:min(i+5, len(g))] {
		fmt.Fprintf(&b, "+ %s\n", l)
	}
	return b.String()
}

// The agent learns how to reach Tapas's own app tools
// (ai.agent.appTools) where it gets the MCP server, and only there.
func TestAgentGetsTheAppToolsExposureWithTheMCPServer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mcp  bool
		want string
	}{{true, "direct"}, {true, "hidden"}, {false, ""}} {
		tpl := shippedTemplate(t, "chat")
		s := agentSpec(t, "chat")
		in := Inputs{APIAccess: model.APIAccessReadWrite, APIURL: "https://javo.example.com", APIInternalURL: "http://gateway.javo:8080"}
		addAPIToken(&s, tpl, in, containerPlaces)
		exposure := c.want
		if !c.mcp {
			exposure = "direct"
		}
		addAgentHelper(&s, tpl, testImages.Runner, c.mcp, exposure)
		e := envNamed(&podOf(s).Spec.Containers[0], envAppTools)
		switch {
		case c.want == "" && e != nil:
			t.Errorf("mcp off: %s = %+v, want unset", envAppTools, e)
		case c.want != "" && (e == nil || e.Value != c.want):
			t.Errorf("mcp on: %s = %+v, want %q", envAppTools, e, c.want)
		}
	}
}
