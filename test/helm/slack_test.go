package helm

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// slackOn turns Slack direct messages on, with the Secret holding the
// app's signing secret and bot token.
var slackOn = append(slices.Clone(connectorsOn), "--set", "gateway.slackSecret=dev-slack",
	"--set", "config.slack.enabled=true", "--set", "config.slack.teamID=T0001",
	"--set-file", `connectorPolicy.rules.greenhouse\.rego=`+filepath.Join(examples, "greenhouse.rego"))

// The Slack app's signing secret and bot token come from a Secret the
// gateway mounts, and the config names the mounted files; with Slack on
// and neither the Secret nor the files, the render fails.
func TestSlackSecretsAreMountedFromASecret(t *testing.T) {
	t.Parallel()
	for _, engine := range engines {
		out, err := render(t, append(engineArgs(engine), slackOn...)...)
		if err != nil {
			t.Fatalf("%s render: %v\n%s", engine, err, out)
		}
		c := loadedConfig(t, out).Slack
		if !c.Enabled || c.TeamID != "T0001" {
			t.Fatalf("%s: slack = %+v", engine, c)
		}
		pod := deploymentOf(t, out, engine, "gateway").Spec.Template.Spec
		for key, file := range map[string]string{"signing-secret": c.SigningSecretFile, "bot-token": c.BotTokenFile} {
			found := false
			for _, m := range pod.Containers[0].VolumeMounts {
				if filepath.Dir(file) != filepath.Clean(m.MountPath) || !m.ReadOnly {
					continue
				}
				for _, v := range pod.Volumes {
					if v.Name != m.Name || v.Secret == nil || v.Secret.SecretName != "dev-slack" {
						continue
					}
					// The Secret may be created after Slack is turned on:
					// the pod starts without it, and the endpoint waits.
					if v.Secret.Optional == nil || !*v.Secret.Optional {
						t.Errorf("%s: Secret dev-slack is not mounted optional", engine)
					}
					for _, it := range v.Secret.Items {
						found = found || it.Key == key && it.Path == filepath.Base(file)
					}
				}
			}
			if !found {
				t.Errorf("%s: %s (%s) is not key %s of Secret dev-slack mounted read-only", engine, file, key, key)
			}
		}
	}
	// Off by default, whatever Secret is named.
	out, err := render(t, "--set", "gateway.slackSecret=dev-slack")
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	if loadedConfig(t, out).Slack.Enabled {
		t.Fatal("slack is on by default")
	}
	out, err = render(t, append(slices.Clone(slackOn), "--set", "gateway.slackSecret=")...)
	if err == nil || !strings.Contains(out+err.Error(), "gateway.slackSecret") {
		t.Fatalf("slack on without its Secret rendered: %v", err)
	}
	// Files of the admin's own, without the Secret, are taken as they are.
	out, err = render(t, append(slices.Clone(slackOn), "--set", "gateway.slackSecret=",
		"--set", "config.slack.signingSecretFile=/etc/own/signing-secret", "--set", "config.slack.botTokenFile=/etc/own/bot-token")...)
	if err != nil {
		t.Fatalf("own files: %v\n%s", err, out)
	}
	if c := loadedConfig(t, out).Slack; c.SigningSecretFile != "/etc/own/signing-secret" || c.BotTokenFile != "/etc/own/bot-token" {
		t.Fatalf("own files: slack = %+v", c)
	}
	// A team id that is not a workspace's would stop the gateway: the
	// render refuses it.
	for _, team := range []string{"", "t0001", "acme"} {
		out, err = render(t, append(slices.Clone(slackOn), "--set", "config.slack.teamID="+team)...)
		if err == nil || !strings.Contains(out+err.Error(), "config.slack.teamID") {
			t.Errorf("team %q rendered: %v", team, err)
		}
	}
}
