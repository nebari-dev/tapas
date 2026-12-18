package helm

import (
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func workflowsRegistryArgs(engine string) []string {
	return append(slices.Clone(engineArgs(engine)),
		"--set", "config.workflows.enabled=true",
		"--set", "config.workflows.registry.url=https://registry.example.com/tapas",
		"--set", "workflowsRegistry.existingSecret=workflows-robot")
}

// secretMountedAt is the Secret volume the gateway container mounts at dir.
func secretMountedAt(d appsv1.Deployment, dir string) *corev1.SecretVolumeSource {
	var name string
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, m := range c.VolumeMounts {
			if m.MountPath == dir {
				name = m.Name
			}
		}
	}
	for _, v := range d.Spec.Template.Spec.Volumes {
		if v.Name == name && v.Secret != nil {
			return v.Secret
		}
	}
	return nil
}

// The gateway, which publishes and installs, finds the registry account
// where the config says, from the admin's Secret; nothing else gets it.
func TestWorkflowsRegistryAccountIsMountedWhereTheConfigSays(t *testing.T) {
	t.Parallel()
	for _, engine := range engines {
		out, err := render(t, workflowsRegistryArgs(engine)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", engine, err, out)
		}
		r := loadConfig(t, out).Workflows.Registry
		if r.URL != "https://registry.example.com/tapas" || r.CredentialsDir == "" {
			t.Fatalf("%s: config = %+v", engine, r)
		}
		s := secretMountedAt(deploymentOf(t, out, engine, "gateway"), r.CredentialsDir)
		if s == nil || s.SecretName != "workflows-robot" {
			t.Fatalf("%s: gateway mounts %+v at %s", engine, s, r.CredentialsDir)
		}
		var paths []string
		for _, it := range s.Items {
			paths = append(paths, it.Path)
		}
		slices.Sort(paths)
		if !slices.Equal(paths, []string{"password", "username"}) {
			t.Errorf("%s: the Secret's files are %v, want password and username", engine, paths)
		}
		// The gateway pod may have no fsGroup (an admission policy says
		// so), so the kubelet's root-owned files must be readable by all.
		if s.DefaultMode == nil || *s.DefaultMode&0o004 == 0 {
			t.Errorf("%s: the Secret's mode does not let the gateway's user read the account", engine)
		}
		if engine == "postgres" && hasVolumeFromSecret(deploymentOf(t, out, engine, "controller"), "workflows-robot") {
			t.Errorf("the controller mounts the workflows registry account")
		}
	}
}

func TestWorkflowsRegistryWithoutASecretIsAnonymous(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(slices.Clone(engineArgs("postgres")),
		"--set", "config.workflows.registry.url=http://registry.registry.svc:5000",
		"--set", "config.workflows.registry.insecure=true")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r := loadConfig(t, out).Workflows.Registry
	if s := secretMountedAt(deploymentOf(t, out, "postgres", "gateway"), r.CredentialsDir); s != nil {
		t.Fatalf("gateway mounts %+v with no workflowsRegistry.existingSecret", s)
	}
}

func TestWorkflowsRegistrySecretNeedsARegistry(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(slices.Clone(engineArgs("postgres")), "--set", "workflowsRegistry.existingSecret=workflows-robot")...)
	if err == nil || !strings.Contains(out, "config.workflows.registry.url") {
		t.Fatalf("a registry account with no registry: err = %v, and the message does not name config.workflows.registry.url:\n%s", err, out)
	}
}

// A kubernetes.io/dockerconfigjson Secret is mounted as the file the
// config reads it from, its other keys left out.
func TestWorkflowsRegistryAccountFromADockerConfigSecret(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(workflowsRegistryArgs("postgres"), "--set", "workflowsRegistry.format=dockerconfigjson")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r := loadConfig(t, out).Workflows.Registry
	s := secretMountedAt(deploymentOf(t, out, "postgres", "gateway"), r.CredentialsDir)
	if s == nil || s.SecretName != "workflows-robot" {
		t.Fatalf("gateway mounts %+v at %s", s, r.CredentialsDir)
	}
	if len(s.Items) != 1 || s.Items[0].Key != ".dockerconfigjson" || s.Items[0].Path != ".dockerconfigjson" {
		t.Fatalf("items = %+v, want .dockerconfigjson alone", s.Items)
	}
}

func TestWorkflowsRegistryRefusesAnUnknownSecretFormat(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(workflowsRegistryArgs("postgres"), "--set", "workflowsRegistry.format=netrc")...)
	if err == nil || !strings.Contains(out, "workflowsRegistry.format") {
		t.Fatalf("format netrc: err = %v, and the message does not name workflowsRegistry.format:\n%s", err, out)
	}
}
