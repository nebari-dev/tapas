package servercmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
)

// The Slack endpoint's secrets are read from their files; a file that is
// missing, a secret too short to be Slack's, or a token that is not a bot
// token stops the gateway naming the setting, never the value.
func TestSlackSecretsAreReadFromTheirFiles(t *testing.T) {
	dir := t.TempDir()
	file := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := config.SlackCfg{
		Enabled: true, TeamID: "T0001", Connector: "slack",
		SigningSecretFile: file("secret", "0123456789abcdef0123456789abcdef\n"), BotTokenFile: file("bot", "xoxb-1-2-abc\n"),
	}
	if c, err := slackConfig(config.SlackCfg{}); err != nil || c.Enabled {
		t.Fatalf("off: %+v, %v", c, err)
	}
	c, err := slackConfig(good)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Enabled || string(c.SigningSecret) != "0123456789abcdef0123456789abcdef" || c.BotToken != "xoxb-1-2-abc" || c.TeamID != "T0001" || c.Connector != "slack" {
		t.Fatalf("slackConfig = %+v", c)
	}
	for name, tc := range map[string]struct {
		change func(*config.SlackCfg)
		key    string
	}{
		"no secret file": {func(c *config.SlackCfg) { c.SigningSecretFile = filepath.Join(dir, "none") }, "slack.signingSecretFile"},
		"short secret":   {func(c *config.SlackCfg) { c.SigningSecretFile = file("short", "abc") }, "slack.signingSecretFile"},
		"no bot file":    {func(c *config.SlackCfg) { c.BotTokenFile = filepath.Join(dir, "none") }, "slack.botTokenFile"},
		"user token":     {func(c *config.SlackCfg) { c.BotTokenFile = file("user", "xoxp-secret-user-token") }, "slack.botTokenFile"},
	} {
		in := good
		tc.change(&in)
		_, err := slackConfig(in)
		if err == nil || !strings.Contains(err.Error(), tc.key) || strings.Contains(err.Error(), "secret-user-token") {
			t.Errorf("%s: %v, want an error naming %s and no secret", name, err, tc.key)
		}
	}
}
