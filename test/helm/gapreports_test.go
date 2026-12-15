package helm

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/config"
)

// gapSecretMount is where d mounts controller.gapReportsSecret, and from
// which Secret; empty when it does not.
func gapSecretMount(d appsv1.Deployment) (path, secret string) {
	for _, v := range d.Spec.Template.Spec.Volumes {
		if v.Name != "gap-reports" || v.Secret == nil {
			continue
		}
		for _, m := range d.Spec.Template.Spec.Containers[0].VolumeMounts {
			if m.Name == "gap-reports" {
				return m.MountPath, v.Secret.SecretName
			}
		}
	}
	return "", ""
}

// The platform's GitHub token for Report a gap reaches only the pod that
// runs the controller, from the Secret named in controller.gapReportsSecret,
// and the config's token file points at it.
func TestGapReportsSecretReachesOnlyTheController(t *testing.T) {
	t.Parallel()
	for _, engine := range engines {
		base := engineArgs(engine)
		out, err := render(t, base...)
		if err != nil {
			t.Fatalf("render: %v\n%s", err, out)
		}
		if p, _ := gapSecretMount(deploymentOf(t, out, engine, "controller")); p != "" {
			t.Fatalf("%s: mounted without a Secret named", engine)
		}
		on := append(append([]string{}, base...), "--set", "config.gapReports.enabled=true",
			"--set", "config.gapReports.github.repository=acme/feedback", "--set", "controller.gapReportsSecret=javo-gap-reports")
		out, err = render(t, on...)
		if err != nil {
			t.Fatalf("render: %v\n%s", err, out)
		}
		path, secret := gapSecretMount(deploymentOf(t, out, engine, "controller"))
		if path != "/etc/javo-gap-reports" || secret != "javo-gap-reports" {
			t.Fatalf("%s: controller mounts %q from %q", engine, path, secret)
		}
		if engine == "postgres" {
			if p, _ := gapSecretMount(deploymentOf(t, out, engine, "gateway")); p != "" {
				t.Fatal("the gateway gets the GitHub token")
			}
		}
		var cfg config.Platform
		if err := yaml.Unmarshal([]byte(platformConfigMap(t, out).Data["config.yaml"]), &cfg); err != nil {
			t.Fatal(err)
		}
		if got := cfg.GapReports.GitHub.TokenFile; got != "/etc/javo-gap-reports/github-token" {
			t.Fatalf("%s: tokenFile %q", engine, got)
		}
	}
}

// A repository with no token to file with is refused at render time.
func TestGapReportsRepositoryNeedsItsSecret(t *testing.T) {
	t.Parallel()
	out, err := render(t, "--set", "config.gapReports.enabled=true", "--set", "config.gapReports.github.repository=acme/feedback")
	if err == nil || !strings.Contains(out, "controller.gapReportsSecret") {
		t.Fatalf("render = %v\n%s", err, out)
	}
}

// The Slack bot token comes from the same Secret, key slack-bot-token; a
// channel with no token to post with is refused at render time.
func TestGapReportsSlackTokenComesFromTheSecret(t *testing.T) {
	t.Parallel()
	out, err := render(t, "--set", "config.gapReports.enabled=true", "--set", "config.gapReports.slack.channel=C0123ABCD",
		"--set", "controller.gapReportsSecret=javo-gap-reports")
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	var cfg config.Platform
	if err := yaml.Unmarshal([]byte(platformConfigMap(t, out).Data["config.yaml"]), &cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg.GapReports.Slack.BotTokenFile; got != "/etc/javo-gap-reports/slack-bot-token" {
		t.Fatalf("botTokenFile %q", got)
	}
	out, err = render(t, "--set", "config.gapReports.enabled=true", "--set", "config.gapReports.slack.channel=C0123ABCD")
	if err == nil || !strings.Contains(out, "controller.gapReportsSecret") {
		t.Fatalf("render = %v\n%s", err, out)
	}
}
