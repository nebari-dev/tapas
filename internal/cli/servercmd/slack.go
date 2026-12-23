package servercmd

import (
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// slackConfig is the Slack events endpoint's settings. Off, it is the zero
// value. The secret files are not read here: the endpoint reads them when
// events come, so the gateway starts before the Slack app's Secret exists.
func slackConfig(c config.SlackCfg) slackbot.Config {
	if !c.Enabled {
		return slackbot.Config{}
	}
	return slackbot.Config{
		Enabled: true, SigningSecretFile: c.SigningSecretFile, BotTokenFile: c.BotTokenFile, TeamID: c.TeamID, Connector: c.Connector,
	}
}
