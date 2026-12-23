package jobs

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/model"
)

// A run of an installed workflow whose owner accepted that it uses a model
// gets one as an agent app does: the helper holds the key (the run token)
// and the gateway's model endpoint, and the main container gets the mode,
// the model and the helper's /model, never the key. With no model to give
// (RunModel.Mode login) the run gets the mode alone. A run of any other job
// gets none of it.
func TestARunOfAWorkflowThatUsesAModelGetsOneThroughTheHelper(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		model RunModel
	}{
		{"the platform's model", RunModel{Mode: model.AgentModePlatform, Model: "gpt-x", More: []string{"gpt-y"}}},
		{"no model to give", RunModel{Mode: model.AgentModeLogin}},
		{"a job that uses none", RunModel{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			in := testInputs(nil)
			in.Connectors, in.Model = connectorsAPI, c.model
			k, err := BuildManualJob(in, "run-1", nil)
			if err != nil {
				t.Fatal(err)
			}
			pod := k.Spec.Template.Spec
			envOf := func(cs []corev1.Container, name string) map[string]corev1.EnvVar {
				i := slices.IndexFunc(cs, func(c corev1.Container) bool { return c.Name == name })
				if i < 0 {
					t.Fatalf("no %s in %+v", name, cs)
				}
				out := map[string]corev1.EnvVar{}
				for _, e := range cs[i].Env {
					out[e.Name] = e
				}
				return out
			}
			helper, app := envOf(pod.InitContainers, "agent-helper"), envOf(pod.Containers, pod.Containers[0].Name)
			if _, ok := app["JAVO_AGENT_KEY"]; ok {
				t.Fatal("the main container holds the model key")
			}
			if app["JAVO_AGENT_MODE"].Value != c.model.Mode {
				t.Fatalf("main mode %+v, want %q", app["JAVO_AGENT_MODE"], c.model.Mode)
			}
			if c.model.Mode != model.AgentModePlatform {
				for _, name := range []string{"JAVO_AGENT_BASE_URL", "JAVO_AGENT_KEY"} {
					if e, ok := helper[name]; ok {
						t.Fatalf("no model, but the helper has %+v", e)
					}
				}
				return
			}
			if key := helper["JAVO_AGENT_KEY"]; key.ValueFrom == nil || key.ValueFrom.SecretKeyRef == nil || key.ValueFrom.SecretKeyRef.Name != "nightly.job-connectors" {
				t.Fatalf("helper key %+v", key)
			}
			if got := helper["JAVO_AGENT_BASE_URL"].Value; got != connectorsAPI.Internal+"/api/ai/openai/v1" {
				t.Fatalf("helper model URL %q", got)
			}
			if app["JAVO_AGENT_MODEL"].Value != "gpt-x" || app["JAVO_AGENT_BASE_URL"].Value != "http://127.0.0.1:7690/model" || app["JAVO_AGENT_MODELS"].Value != `["gpt-y"]` {
				t.Fatalf("main model env %+v %+v %+v", app["JAVO_AGENT_MODEL"], app["JAVO_AGENT_BASE_URL"], app["JAVO_AGENT_MODELS"])
			}
		})
	}
}
