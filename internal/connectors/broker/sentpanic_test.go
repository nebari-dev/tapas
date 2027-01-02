package broker_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/reasons"
)

// panicking is a forwarder that panics once the connector has the call.
type panicking struct{ client.Forwarder }

func (panicking) CallTool(context.Context, client.Target, string, string, json.RawMessage) (*sdk.CallToolResult, error) {
	panic("an answer it cannot read")
}

// badPolicy panics on an approved call, before the connector gets it.
type badPolicy struct{}

func (badPolicy) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	if in.Phase == policy.PhaseApply {
		panic("a rule it cannot read")
	}
	return policy.Decision{Effect: policy.Allow}, nil
}

// A call that panics is audited like any other. A change the connector got
// may have been made, so nobody is told to try again.
func TestACallThatPanicsIsAuditedAndSaysWhatMayBeDone(t *testing.T) {
	t.Parallel()
	again := reasons.Msg(reasons.MsgServerError)
	const check = "Something went wrong on our side, so the change may have been made. Check Fake before you ask for it again."
	bad := panicking{&client.Client{HTTP: &http.Client{}}}
	approve := func(t *testing.T, f *fixture) string {
		pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if err = as(f, owner()).Apply(ctx, pl.Proposal); err == nil {
			t.Fatal("applied")
		}
		return err.Error()
	}
	for name, tc := range map[string]struct {
		o    options
		make func(*testing.T, *fixture) string
		want string
		rows int
	}{
		"a read": {o: options{forwarder: bad}, want: again, rows: 1,
			make: func(t *testing.T, f *fixture) string { return text(t, call(t, f, alice(), "fake__echo", `{}`)) }},
		"a job's write": {want: check, rows: 1,
			make: func(t *testing.T, f *fixture) string {
				f.b = jobBroker(f, granted(f.conn), &counting{}, bad)
				return text(t, call(t, f, jobCaller(), "fake__post", `{}`))
			}},
		"an approved write":              {o: options{forwarder: bad}, want: check, rows: 2, make: approve},
		"an approved write not sent yet": {o: options{policy: badPolicy{}}, want: again, rows: 2, make: approve},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.o)
			if got := tc.make(t, f); got != tc.want {
				t.Errorf("says %q, want %q", got, tc.want)
			}
			rows := callRows(t, f.db)
			var d map[string]any
			if len(rows) != tc.rows || json.Unmarshal(rows[0].Detail, &d) != nil || d["outcome"] != "upstream_error" {
				t.Errorf("rows %+v", rows)
			}
		})
	}
}
