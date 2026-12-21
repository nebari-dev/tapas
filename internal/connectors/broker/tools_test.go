package broker_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// A job's caller is offered only the tools on its list, as long as the
// grant holds: never a tool the connector offers that is not on it, none
// while the grant is void or cannot be read, and none of a listed tool
// whose connector or mode is not the approved one.
func TestAJobIsOfferedOnlyItsListedTools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		edit   func(j *jobs)
		caller func(*connectors.Caller)
		noJobs bool
		want   []string
	}{
		{name: "both tools listed", want: []string{"fake__echo", "fake__post"}},
		{name: "only the read listed, though the connector offers the write", edit: func(j *jobs) {
			j.grant.Connectors.Calls = j.grant.Connectors.Calls[:1]
		}, want: []string{"fake__echo"}},
		{name: "a listed tool the connector does not offer", edit: func(j *jobs) {
			j.grant.Connectors.Calls = append(j.grant.Connectors.Calls[:1], model.JobConnectorCall{
				Tool: "fake__gone", ConnectorID: j.grant.Connectors.Calls[0].ConnectorID,
				ConnectorURL: j.grant.Connectors.Calls[0].ConnectorURL, Mode: "read",
			})
		}, want: []string{"fake__echo"}},
		{name: "no calls listed", edit: func(j *jobs) { j.grant.Connectors.Calls = nil }},
		{name: "a void grant", edit: func(j *jobs) { j.grant.Void = connectors.VoidJobChanged }},
		{name: "a grant that cannot be read", edit: func(j *jobs) { j.err = errors.New("disk on fire") }},
		{name: "a run that is not the job's", edit: func(j *jobs) { j.err = store.ErrNotFound }},
		{name: "a grant of another run", edit: func(j *jobs) { j.grant.Run.ID = "run-2" }},
		{name: "a caller that names no run", caller: func(c *connectors.Caller) { c.Job.Run = "" }},
		{name: "a caller that names no attempt", caller: func(c *connectors.Caller) { c.Job.Attempt = "" }},
		{name: "no grants configured", noJobs: true},
		{name: "a listed tool of a connector made again", edit: func(j *jobs) { j.grant.Connectors.Calls[0].ConnectorID = "old-id" },
			want: []string{"fake__post"}},
		{name: "a listed tool of a connector moved", edit: func(j *jobs) {
			j.grant.Connectors.Calls[1].ConnectorURL = "https://elsewhere.example/mcp"
		}, want: []string{"fake__echo"}},
		{name: "a listed tool whose mode is not the approved one", edit: func(j *jobs) { j.grant.Connectors.Calls[0].Mode = "write" },
			want: []string{"fake__post"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			if tc.edit != nil {
				tc.edit(j)
			}
			var bj broker.Jobs = j
			if tc.noJobs {
				bj = nil
			}
			f.b = jobBroker(f, bj, allowAll{}, nil)
			c := jobCaller()
			if tc.caller != nil {
				tc.caller(&c)
			}
			var got []string
			for _, tool := range f.b.Tools(ctx, c) {
				got = append(got, tool.Name)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tools %v, want %v", got, tc.want)
			}
		})
	}
}

// A job's listed write runs under its one approved plan, so its
// description does not say it only proposes the change; it is still not
// marked read-only. A person on the same broker is offered the write as a
// proposal still.
func TestAJobsListedWriteIsNotOfferedAsAProposal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		caller   func() connectors.Caller
		tool     string
		readOnly bool
		proposes bool
	}{
		{name: "a job's write", caller: jobCaller, tool: "fake__post"},
		{name: "a job's read", caller: jobCaller, tool: "fake__echo", readOnly: true},
		{name: "a person's write", caller: alice, tool: "fake__post", proposes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			f.b = jobBroker(f, granted(f.conn), allowAll{}, nil)
			tool := names(f.b.Tools(ctx, tc.caller()))[tc.tool]
			if tool == nil || tool.Annotations == nil {
				t.Fatalf("%s not offered: %+v", tc.tool, tool)
			}
			if !strings.HasPrefix(tool.Description, "Fake: ") || tool.Annotations.ReadOnlyHint != tc.readOnly ||
				strings.Contains(tool.Description, "Proposes the change only") != tc.proposes {
				t.Fatalf("%s %+v %+v", tc.tool, tool, tool.Annotations)
			}
		})
	}
}

// propose refuses a job's call, read or write, if it is ever reached: a
// job's call is never planned, and the step must not let it on to forward.
// A person's read passes it, as before.
func TestProposeRefusesAJobsCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		caller  func() connectors.Caller
		mode    connectors.ToolMode
		refused bool
	}{
		{name: "a job's write", caller: jobCaller, mode: connectors.ToolWrite, refused: true},
		{name: "a job's read", caller: jobCaller, mode: connectors.ToolRead, refused: true},
		{name: "a person's read", caller: alice, mode: connectors.ToolRead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			res := broker.ProposeFor(f.b, tc.caller(), "fake__post", tc.mode)
			if refused := res != nil && res.IsError; refused != tc.refused {
				t.Fatalf("refused %v, want %v: %+v", refused, tc.refused, res)
			}
			if tc.refused && text(t, res) != reasons.Msg(reasons.MsgServerError) {
				t.Fatalf("got %q", text(t, res))
			}
			if pending, _ := f.db.Plans().Pending(ctx, "alice"); len(pending) != 0 {
				t.Fatalf("plans %+v", pending)
			}
		})
	}
}

// Slack keeps one draft per channel and offers no tool to change or delete
// one, so its draft tool tells the agent so, and not to say a draft was
// changed when the call failed (openteams-ai/powershift#15). The note
// follows the catalog entry, not the slug an admin chose, and no other tool
// or connector gets it.
func TestSlacksDraftToolSaysADraftCannotBeChanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, catalog, tool string
		note                bool
	}{
		{name: "Slack's draft tool", catalog: "slack", tool: "slack_send_message_draft", note: true},
		{name: "Slack's send tool", catalog: "slack", tool: "slack_send_message"},
		{name: "a tool of that name on another connector", catalog: "github", tool: "slack_send_message_draft"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := connectors.Connector{Slug: "chat", Name: "Chat", CatalogID: tc.catalog}
			got := broker.Offered(conn, &sdk.Tool{Name: tc.tool, Description: "Drafts a message."})
			if got == nil {
				t.Fatal("not offered")
			}
			if has := strings.Contains(got.Description, "attached_draft_exists"); has != tc.note {
				t.Fatalf("note %v, want %v: %q", has, tc.note, got.Description)
			}
		})
	}
}
