package helm

import (
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// dashboards returns the rendered ConfigMaps Grafana would load.
func dashboards(t *testing.T, args ...string) []corev1.ConfigMap {
	t.Helper()
	out, err := render(t, args...)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	var found []corev1.ConfigMap
	for _, u := range manifests(t, out) {
		if _, ok := u.GetLabels()["grafana_dashboard"]; u.GetKind() != "ConfigMap" || !ok {
			continue
		}
		var cm corev1.ConfigMap
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &cm); err != nil {
			t.Fatal(err)
		}
		found = append(found, cm)
	}
	return found
}

// Grafana finds a dashboard by its label and files it by its annotation, so a
// typo in either makes it vanish without an error.
func TestTheGrafanaDashboardIsAddedOnlyWhenAskedFor(t *testing.T) {
	t.Parallel()
	if got := dashboards(t); len(got) != 0 {
		t.Errorf("by default the chart adds %d dashboards, want none", len(got))
	}
	got := dashboards(t, "--set", "grafanaDashboard.enabled=true")
	if len(got) != 1 {
		t.Fatalf("turned on, the chart adds %d dashboards, want 1", len(got))
	}
	if v := got[0].Labels["grafana_dashboard"]; v != "1" {
		t.Errorf("label grafana_dashboard is %q, want 1", v)
	}
	if v := got[0].Annotations["grafana_folder"]; v != "Nebari" {
		t.Errorf("annotation grafana_folder is %q, want Nebari", v)
	}
	if len(got[0].Data) != 1 {
		t.Fatalf("the ConfigMap holds %d files, want 1", len(got[0].Data))
	}
	for file, text := range got[0].Data {
		var d struct{ UID string }
		if err := json.Unmarshal([]byte(text), &d); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if file != d.UID+".json" {
			t.Errorf("the file is %s but the dashboard's uid is %s", file, d.UID)
		}
	}
}

// The dashboard finds Tapas's own pods by the names of its Deployments.
func TestTheGrafanaDashboardKnowsTapassDeployments(t *testing.T) {
	t.Parallel()
	text := dashboards(t, "--set", "grafanaDashboard.enabled=true")[0].Data["nebari-tapas-health.json"]
	const names = "javo(-gateway|-controller)?"
	if !strings.Contains(text, names) {
		t.Fatalf("the dashboard does not match pods by %s", names)
	}
	for _, engine := range engines {
		out, err := render(t, engineArgs(engine)...)
		if err != nil {
			t.Fatalf("render: %v\n%s", err, out)
		}
		for _, name := range kindNames(t, out, "Deployment") {
			if name != "javo" && name != "javo-gateway" && name != "javo-controller" {
				t.Errorf("%s: the dashboard does not show the Deployment %s", engine, name)
			}
		}
	}
}
