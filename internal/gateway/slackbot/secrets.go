package slackbot

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// ReloadEvery is how long the secrets read from their files are used
// before the files are read again, so a Secret created after Slack was
// turned on, or rotated, is taken without a restart.
const ReloadEvery = 10 * time.Second

// minSecret is the shortest signing secret taken; Slack's are 32
// characters.
const minSecret = 16

// secrets are the signing secret and the bot token as last read.
type secrets struct {
	signing []byte
	token   string
}

// secretFiles reads the signing secret and the bot token from their files
// when they are needed, at most once every ReloadEvery.
type secretFiles struct {
	signingFile, tokenFile string
	now                    func() time.Time

	mu   sync.Mutex
	read time.Time
	got  secrets
	err  error
}

// load is the secrets, or why they cannot be used: a file missing, empty,
// or not holding one of Slack's. Neither the error nor the log line it
// writes carries what a file holds. The secrets returned are never changed
// afterwards: a reload replaces them.
func (f *secretFiles) load() (secrets, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if age := now.Sub(f.read); !f.read.IsZero() && age >= 0 && age < ReloadEvery {
		return f.got, f.err
	}
	f.read = now
	f.got, f.err = readSecrets(f.signingFile, f.tokenFile)
	if f.err != nil {
		slog.Warn("slack.secrets_missing", "err", f.err)
	}
	return f.got, f.err
}

// readSecrets reads both files and names every one that cannot be used.
func readSecrets(signingFile, tokenFile string) (secrets, error) {
	var problems []string
	signing, err := os.ReadFile(signingFile)
	switch signing = bytes.TrimSpace(signing); {
	case err != nil:
		problems = append(problems, "slack.signingSecretFile "+signingFile+" cannot be read")
	case len(signing) < minSecret:
		problems = append(problems, fmt.Sprintf("slack.signingSecretFile %s has %d characters, want at least %d", signingFile, len(signing), minSecret))
	}
	token, err := os.ReadFile(tokenFile)
	switch token = bytes.TrimSpace(token); {
	case err != nil:
		problems = append(problems, "slack.botTokenFile "+tokenFile+" cannot be read")
	case !bytes.HasPrefix(token, []byte("xoxb-")):
		problems = append(problems, "slack.botTokenFile "+tokenFile+" does not hold a bot token (xoxb-)")
	}
	if len(problems) > 0 {
		return secrets{}, errors.New("waiting for the Slack app's Secret: " + strings.Join(problems, "; "))
	}
	return secrets{signing: signing, token: string(token)}, nil
}
