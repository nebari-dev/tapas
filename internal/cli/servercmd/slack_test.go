package servercmd

import (
	"path/filepath"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// The gateway starts whether or not the Slack app's secret files exist yet:
// the endpoint reads them when events come.
func TestSlackSecretFilesNeedNotExistAtStart(t *testing.T) {
	if c := slackConfig(config.SlackCfg{}); c.Enabled {
		t.Fatalf("off: %+v", c)
	}
	dir := t.TempDir()
	in := config.SlackCfg{
		Enabled: true, TeamID: "T0001", Connector: "slack",
		SigningSecretFile: filepath.Join(dir, "none", "signing-secret"), BotTokenFile: filepath.Join(dir, "none", "bot-token"),
	}
	want := slackbot.Config{
		Enabled: true, TeamID: "T0001", Connector: "slack", SigningSecretFile: in.SigningSecretFile, BotTokenFile: in.BotTokenFile,
	}
	if c := slackConfig(in); c.Enabled != want.Enabled || c.TeamID != want.TeamID || c.Connector != want.Connector ||
		c.SigningSecretFile != want.SigningSecretFile || c.BotTokenFile != want.BotTokenFile {
		t.Fatalf("slackConfig = %+v, want %+v", c, want)
	}
}
