package workspace

import (
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/exposurepath"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workload"
)

// An app's pod is started with the base path and host it is served at
// ({{.BaseURL}}, {{.Host}}). Moving apps from paths to subdomains changes
// both, so every running app is out of date and restarts once at its new
// address, as does a change of the apps domain. In path mode every
// fingerprint is the one it had before: an upgrade restarts nothing.
func TestSwitchingToSubdomainsRestartsRunningApps(t *testing.T) {
	t.Parallel()
	layout := testLayout(FixedUID)
	paths := config.URLs{Mode: "path", UIHost: "javo.example.com", AppsHost: "apps.example.com", Scheme: "https"}
	subs := config.URLs{Mode: "subdomain", UIHost: "javo.example.com", AppsHost: "apps.example.com", AppsDomain: "apps.example.com", Scheme: "https"}
	moved := subs
	moved.AppsDomain = "apps2.example.com"
	byPath := &Reconciler{Exposure: exposurepath.New(paths)}
	bySub := &Reconciler{Exposure: exposuresubdomain.New(subs)}
	byMoved := &Reconciler{Exposure: exposuresubdomain.New(moved)}
	for _, name := range shippedNames(t) {
		tpl := shippedTemplate(t, name)
		app := &model.App{ID: "app-1", Namespace: "javo-apps", Name: "demo", Owner: "alice", Template: name}
		was := LayoutFingerprint(app, tpl, layout)
		if got := byPath.layoutFingerprint(app, tpl, layout, nil); got != was {
			t.Errorf("%s, path mode: fingerprint %s, want %s as before", name, got, was)
		}
		onSub := bySub.layoutFingerprint(app, tpl, layout, nil)
		if !(workload.Fingerprint{Layout: onSub}).Outdated(workload.Fingerprint{Layout: was}) {
			t.Errorf("%s: a pod started in path mode is not replaced after the switch to subdomains", name)
		}
		if !(workload.Fingerprint{Layout: byMoved.layoutFingerprint(app, tpl, layout, nil)}).Outdated(workload.Fingerprint{Layout: onSub}) {
			t.Errorf("%s: a pod started on one apps domain is not replaced after a move to another", name)
		}
	}
}
