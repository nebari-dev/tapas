package helm

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
)

// connectorsOn turns connectors on, with the UI host their OAuth redirect
// address is built from.
var connectorsOn = []string{"--set", "config.connectors.enabled=true", "--set", "ingress.host=tapas.example.com"}

var examples = filepath.Join("..", "..", "deploy", "policy", "examples")

// policyVolume returns the gateway's volume mounted at /etc/javo-policy and
// whether the gateway mounts one there (whole, not a subPath).
func policyVolume(t *testing.T, d appsv1.Deployment) (corev1.Volume, bool) {
	t.Helper()
	return policyVolumeAt(t, d, "/etc/javo-policy")
}

// policyVolumeAt is policyVolume at dir.
func policyVolumeAt(t *testing.T, d appsv1.Deployment, dir string) (corev1.Volume, bool) {
	t.Helper()
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, m := range c.VolumeMounts {
			if m.MountPath != dir {
				continue
			}
			if m.SubPath != "" || !m.ReadOnly {
				t.Fatalf("%s mounts the rules with subPath %q, readOnly %v", d.Name, m.SubPath, m.ReadOnly)
			}
			for _, v := range d.Spec.Template.Spec.Volumes {
				if v.Name == m.Name {
					return v, true
				}
			}
			t.Fatalf("%s mounts volume %s, which it does not have", d.Name, m.Name)
		}
	}
	return corev1.Volume{}, false
}

func TestInlineConnectorRulesAreMountedWhereTheConfigSays(t *testing.T) {
	t.Parallel()
	for _, engine := range engines {
		out, err := render(t, append(append(engineArgs(engine), connectorsOn...),
			"--set-file", `connectorPolicy.rules.greenhouse\.rego=`+filepath.Join(examples, "greenhouse.rego"),
			"--set-file", `connectorPolicy.rules.email\.rego=`+filepath.Join(examples, "email.rego"))...)
		if err != nil {
			t.Fatalf("%s render: %v\n%s", engine, err, out)
		}
		if dir := loadedConfig(t, out).Connectors.Policy.RulesDir; dir != "/etc/javo-policy" {
			t.Fatalf("%s: rulesDir = %q", engine, dir)
		}
		var cm corev1.ConfigMap
		if !object(t, out, "ConfigMap", "javo-connector-policy", &cm) {
			t.Fatalf("%s: no ConfigMap javo-connector-policy", engine)
		}
		v, ok := policyVolume(t, deploymentOf(t, out, engine, "gateway"))
		if !ok || v.ConfigMap == nil || v.ConfigMap.Name != "javo-connector-policy" || len(v.ConfigMap.Items) != 0 {
			t.Fatalf("%s: rules volume = %+v (mounted %v)", engine, v, ok)
		}

		// The rendered files are the rules, and they load.
		local := t.TempDir()
		for name, src := range cm.Data {
			if err := os.WriteFile(filepath.Join(local, name), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if len(cm.Data) != 2 {
			t.Fatalf("%s: ConfigMap keys = %v", engine, cm.Data)
		}
		if err := opa.New(opa.Config{Dir: local}).Reload(context.Background()); err != nil {
			t.Fatalf("%s: the gateway would refuse the rendered rules: %v", engine, err)
		}
	}
}

func TestConnectorRulesFromAnExistingConfigMap(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(connectorsOn, "--set", "connectorPolicy.configMap=tapas-rules")...)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	if dir := loadedConfig(t, out).Connectors.Policy.RulesDir; dir != "/etc/javo-policy" {
		t.Fatalf("rulesDir = %q", dir)
	}
	if object(t, out, "ConfigMap", "javo-connector-policy", &corev1.ConfigMap{}) {
		t.Fatal("a ConfigMap javo-connector-policy beside the existing one")
	}
	v, ok := policyVolume(t, deploymentOf(t, out, "sqlite", "gateway"))
	if !ok || v.ConfigMap == nil || v.ConfigMap.Name != "tapas-rules" {
		t.Fatalf("rules volume = %+v (mounted %v)", v, ok)
	}
}

func TestAnExplicitRulesDirIsWhereTheRulesAreMounted(t *testing.T) {
	t.Parallel()
	out, err := render(t, append(connectorsOn, "--set", "connectorPolicy.configMap=tapas-rules",
		"--set", "config.connectors.policy.rulesDir=/srv/rules")...)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	if dir := loadedConfig(t, out).Connectors.Policy.RulesDir; dir != "/srv/rules" {
		t.Fatalf("rulesDir = %q", dir)
	}
	// The rules are mounted where the gateway reads them, not elsewhere.
	d := deploymentOf(t, out, "sqlite", "gateway")
	if v, ok := policyVolumeAt(t, d, "/srv/rules"); !ok || v.ConfigMap == nil || v.ConfigMap.Name != "tapas-rules" {
		t.Fatalf("rules volume at /srv/rules = %+v (mounted %v)", v, ok)
	}
	if _, ok := policyVolume(t, d); ok {
		t.Fatal("rules also mounted at /etc/javo-policy")
	}
}

func TestConnectorsNeedOneSourceOfRules(t *testing.T) {
	t.Parallel()
	out, err := render(t, connectorsOn...)
	if err == nil || !strings.Contains(out, "every connector call would be denied") {
		t.Fatalf("connectors without rules: err %v\n%s", err, out)
	}
	out, err = render(t, append(connectorsOn, "--set", "connectorPolicy.configMap=tapas-rules",
		"--set", `connectorPolicy.rules.a\.rego=package tapas.rules.a`)...)
	if err == nil || !strings.Contains(out, "not both") {
		t.Fatalf("connectors with both sources: err %v\n%s", err, out)
	}
}

func TestConnectorsOffRenderNoRules(t *testing.T) {
	t.Parallel()
	for _, engine := range engines {
		out, err := render(t, append(engineArgs(engine), "--set", "connectorPolicy.configMap=tapas-rules")...)
		if err != nil {
			t.Fatalf("%s render: %v\n%s", engine, err, out)
		}
		if object(t, out, "ConfigMap", "javo-connector-policy", &corev1.ConfigMap{}) {
			t.Fatalf("%s: a ConfigMap javo-connector-policy with connectors off", engine)
		}
		if _, ok := policyVolume(t, deploymentOf(t, out, engine, "gateway")); ok {
			t.Fatalf("%s: rules mounted with connectors off", engine)
		}
		if dir := loadedConfig(t, out).Connectors.Policy.RulesDir; dir != "" {
			t.Fatalf("%s: rulesDir = %q with connectors off", engine, dir)
		}
	}
}

// Coding agents' plans for jobs that call connectors are off unless
// config.connectors.jobs.enabled turns them on (Q88), and the chart passes
// the setting through to the platform config as it is.
func TestJobConnectorPlansAreOffUnlessTurnedOn(t *testing.T) {
	t.Parallel()
	withRules := append(slices.Clone(connectorsOn), "--set", "connectorPolicy.configMap=tapas-rules")
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"the chart's defaults", nil, false},
		{"connectors on", withRules, false},
		{"connectors on with job plans off", append(slices.Clone(withRules), "--set", "config.connectors.jobs.enabled=false"), false},
		{"connectors on with job plans on", append(slices.Clone(withRules), "--set", "config.connectors.jobs.enabled=true"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := render(t, tc.args...)
			if err != nil {
				t.Fatalf("render: %v\n%s", err, out)
			}
			if got := loadedConfig(t, out).Connectors.Jobs.Enabled; got != tc.want {
				t.Fatalf("connectors.jobs.enabled = %v, want %v", got, tc.want)
			}
		})
	}
}
