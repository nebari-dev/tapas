package jobs

import (
	"context"
	"errors"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// helperOf is the run's agent helper, failing without one.
func helperOf(t *testing.T, pod corev1.PodSpec) corev1.Container {
	t.Helper()
	i := slices.IndexFunc(pod.InitContainers, func(c corev1.Container) bool { return c.Name == "agent-helper" })
	if i < 0 {
		t.Fatalf("no helper in %+v", pod.InitContainers)
	}
	return pod.InitContainers[i]
}

// A run of an agent job asks the admin's model through the helper, which
// holds the job's connectors token and forwards /model to the gateway's
// model endpoint; the job's container gets the helper's model address and
// the model's name, never the token. Without a grant it gets no MCP address.
func TestAnAgentRunAsksThePlatformModelThroughTheHelper(t *testing.T) {
	t.Parallel()
	in := agentInputs(nil)
	in.AgentModel = "model-placeholder"
	job, err := BuildManualJob(in, "run-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	main := pod.Containers[0]
	if u := envOf(main, "TAPAS_MODEL_URL"); u == nil || u.Value != "http://127.0.0.1:7690/model" {
		t.Fatalf("TAPAS_MODEL_URL = %+v", u)
	}
	if m := envOf(main, "TAPAS_AGENT_MODEL"); m == nil || m.Value != "model-placeholder" {
		t.Fatalf("TAPAS_AGENT_MODEL = %+v", m)
	}
	if u := envOf(main, "TAPAS_MCP_URL"); u != nil {
		t.Fatalf("TAPAS_MCP_URL without a grant: %+v", u)
	}
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		if c.Name != "agent-helper" && readsBundle(c, pod.Volumes, "nightly.job-connectors") {
			t.Fatalf("container %s reads the connectors token", c.Name)
		}
	}
	helper := helperOf(t, pod)
	if u := envOf(helper, "JAVO_AGENT_BASE_URL"); u == nil || u.Value != in.Connectors.Internal+"/api/ai/openai/v1" {
		t.Fatalf("helper JAVO_AGENT_BASE_URL = %+v", u)
	}
	if tok := envOf(helper, "JAVO_TOKEN"); tok == nil || tok.ValueFrom.SecretKeyRef.Name != "nightly.job-connectors" {
		t.Fatalf("helper JAVO_TOKEN = %+v", tok)
	}

	// With no model set by the admin the run is told none, and fails
	// AgentModelUnavailable.
	in.AgentModel = ""
	job, err = BuildManualJob(in, "run-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := envOf(job.Spec.Template.Spec.Containers[0], "TAPAS_AGENT_MODEL"); m != nil && m.Value != "" {
		t.Fatalf("TAPAS_AGENT_MODEL = %+v", m)
	}
}

// The helper of a job with a grant and no agent block serves no model.
func TestAGrantOnlyHelperServesNoModel(t *testing.T) {
	t.Parallel()
	job, err := BuildManualJob(grantInputs(), "run-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if u := envOf(helperOf(t, pod), "JAVO_AGENT_BASE_URL"); u != nil {
		t.Fatalf("helper JAVO_AGENT_BASE_URL = %+v", u)
	}
	if u := envOf(pod.Containers[0], "TAPAS_MODEL_URL"); u != nil {
		t.Fatalf("TAPAS_MODEL_URL = %+v", u)
	}
}

// A job with an agent block and no grant gets the connectors token too, kept
// for its helper, and its runs are told the admin's model.
func TestAnAgentJobGetsItsTokenAndTheAdminsModel(t *testing.T) {
	t.Parallel()
	tokens := &token.DBStore{}
	h := newHarnessWith(t, func(r *Reconciler) {
		tokens.Tokens = r.Store.Tokens()
		r.Tokens, r.APIURL = tokens, "https://tapas.example.com"
		r.AgentModel = func(context.Context) (string, error) { return "model-placeholder", nil }
	})
	h.template(func(s *model.TemplateSpec) { s.Jobs.Engines = []string{"agent"} })
	p, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "local", Subject: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	d := h.definition("weekly", func(j *model.Job) {
		j.Owner = p.Name
		j.Spec.Engine, j.Spec.Kernel, j.Spec.Source = "agent", "", model.JobSource{}
		j.Spec.Agent = &model.JobAgent{Prompt: "Summarise my week."}
	})
	h.waitPhase(d, model.JobPhaseReady)
	sec, got := h.connectorsToken(tokens, d)
	if got.Scope != token.ScopeConnectors || got.Job != d.ID {
		t.Fatalf("token = %+v", got)
	}
	_, k := h.requestRun(d, nil)
	pod := k.Spec.Template.Spec
	if m := envOf(pod.Containers[0], "TAPAS_AGENT_MODEL"); m == nil || m.Value != "model-placeholder" {
		t.Fatalf("TAPAS_AGENT_MODEL = %+v", m)
	}
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		if reads := readsBundle(c, pod.Volumes, sec.Name); reads != (c.Name == "agent-helper") {
			t.Fatalf("container %s reads the connectors bundle: %v", c.Name, reads)
		}
	}
}

// An agent job's run is not planned as plain processes of a machine, as
// for a grant: the helper's token would be open to the job's code.
func TestAnAgentRunIsNotPlannedOnAHost(t *testing.T) {
	t.Parallel()
	in := agentInputs(nil)
	in.Template.Spec.Image = ""
	in.Layout = podstorage.Local("/home/alice", "/var/tapas/tmp", "/var/tapas/scratch", workload.User{})
	in.Host = &workload.Host{Volumes: "/var/tapas/volumes", Files: "/var/tapas/files", Platform: "linux-64"}
	_, err := PlanRun(in, "run-1", nil, testSlot)
	var no *executor.UnsupportedError
	if !errors.As(err, &no) {
		t.Fatalf("PlanRun = %v, want it unsupported", err)
	}
}
