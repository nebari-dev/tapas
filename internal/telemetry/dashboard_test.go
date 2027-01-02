package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The chart's Grafana dashboard reads these metrics by name. The collector
// writes the dots as underscores. A renamed metric would leave its panels
// empty without an error.
func TestTheGrafanaDashboardReadsMetricsTapasSends(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "helm", "javo", "files", "dashboards", "nebari-tapas-health.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{modelCallCounter, modelListRefreshFailures, refusalCounter} {
		if !strings.Contains(string(b), strings.ReplaceAll(name, ".", "_")+"{") {
			t.Errorf("the dashboard does not read %s", name)
		}
	}
}
