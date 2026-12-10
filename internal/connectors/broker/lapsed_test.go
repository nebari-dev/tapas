package broker_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/reasons"
)

// failingTokens is a token source whose connection does not work, for err.
type failingTokens struct{ err error }

func (f failingTokens) Token(context.Context, connectors.Connector, string) (string, error) {
	return "", f.err
}

// lapsingTokens gives a token the connector refuses, and cannot replace it
// for err.
type lapsingTokens struct{ err error }

func (lapsingTokens) Token(context.Context, connectors.Connector, string) (string, error) {
	return "tok-refused", nil
}

func (l lapsingTokens) Invalidate(context.Context, connectors.Connector, string, string) error {
	return l.err
}

const connectAt = "https://tapas.example.org/settings/connections"

// An agent whose call fails because the connection does not work is told
// why, in the words the person's page uses, instead of a generic error:
// whether the person must connect again, an admin must fix the connector,
// or the vendor is not answering for now. The same holds when the
// connector refused the token and replacing it failed.
func TestAnAgentIsToldWhyAConnectionDoesNotWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want string
	}{
		{connectors.ErrClientChanged, reasons.Msg(reasons.MsgConnectorSettingsChanged, "Fake", connectAt)},
		{connectors.ErrConnectorClient, reasons.Msg(reasons.MsgConnectorClientRejected, "Fake")},
		{fmt.Errorf("%w: server_error", connectors.ErrUnavailable), reasons.Msg(reasons.MsgConnectorUnavailable, "Fake")},
	} {
		f := newFixture(t, options{tokens: failingTokens{tc.err}})
		if res := call(t, f, alice(), "fake__echo", `{}`); !res.IsError || text(t, res) != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, text(t, res), tc.want)
		}
		f = newFixture(t, options{tokens: lapsingTokens{tc.err}})
		f.fake.Unauthorized(true)
		if res := call(t, f, alice(), "fake__echo", `{}`); !res.IsError || text(t, res) != tc.want {
			t.Errorf("%v after a refused token: got %q, want %q", tc.err, text(t, res), tc.want)
		}
	}
}
