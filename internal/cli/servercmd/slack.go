package servercmd

import (
	"bytes"
	"fmt"
	"os"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// minSlackSecret is the shortest signing secret taken; Slack's are 32
// characters.
const minSlackSecret = 16

// slackConfig is the Slack events endpoint's settings, with the signing
// secret and the bot token read from their files. Off, it is the zero
// value. No error carries a secret.
func slackConfig(c config.SlackCfg) (slackbot.Config, error) {
	if !c.Enabled {
		return slackbot.Config{}, nil
	}
	secret, err := os.ReadFile(c.SigningSecretFile)
	if err != nil {
		return slackbot.Config{}, fmt.Errorf("slack.signingSecretFile: the file cannot be read")
	}
	if secret = bytes.TrimSpace(secret); len(secret) < minSlackSecret {
		return slackbot.Config{}, fmt.Errorf("slack.signingSecretFile: the secret has %d characters, want at least %d", len(secret), minSlackSecret)
	}
	tok, err := os.ReadFile(c.BotTokenFile)
	if err != nil {
		return slackbot.Config{}, fmt.Errorf("slack.botTokenFile: the file cannot be read")
	}
	if tok = bytes.TrimSpace(tok); !bytes.HasPrefix(tok, []byte("xoxb-")) {
		return slackbot.Config{}, fmt.Errorf("slack.botTokenFile: not a bot token (xoxb-)")
	}
	return slackbot.Config{
		Enabled: true, SigningSecret: secret, BotToken: string(tok), TeamID: c.TeamID, Connector: c.Connector,
	}, nil
}
