package workflows_test

import (
	"context"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
)

type listed []connectors.Connector

func (l listed) ListEnabled(context.Context) ([]connectors.Connector, error) { return l, nil }

type vault map[string]string // person -> token of the github connector

func (v vault) Token(_ context.Context, c connectors.Connector, person string) (string, error) {
	if c.CatalogID != "github" {
		return "tok-other", nil
	}
	if t, ok := v[person]; ok {
		return t, nil
	}
	return "", connectors.ErrNotConnected
}

// A person's GitHub token is their own connection to the GitHub connector
// an admin added (whatever its short name); none without a connection or
// without the connector.
func TestConnectorGitHub(t *testing.T) {
	t.Parallel()
	g := workflows.ConnectorGitHub{
		Connectors: listed{{Slug: "slack", CatalogID: "slack"}, {Slug: "gh", CatalogID: "github"}},
		Tokens:     vault{"alice": "tok-alice"},
	}
	for person, want := range map[string]string{"alice": "tok-alice", "bob": ""} {
		if got, err := g.GitHubToken(context.Background(), person); err != nil || got != want {
			t.Errorf("%s: %q, %v", person, got, err)
		}
	}
	none := workflows.ConnectorGitHub{Connectors: listed{{Slug: "slack", CatalogID: "slack"}}, Tokens: vault{"alice": "tok-alice"}}
	if got, err := none.GitHubToken(context.Background(), "alice"); err != nil || got != "" {
		t.Errorf("no GitHub connector: %q, %v", got, err)
	}
}
