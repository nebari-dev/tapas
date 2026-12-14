package authn

import (
	"context"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
)

// A tag value is at most 128 characters of [A-Za-z0-9._:/-]; anything
// else is left empty so its header is left out (Review Focus 5).
func TestTagValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{name: "empty", in: "", want: ""},
		{name: "every allowed character", in: "AZaz09._:/-", want: "AZaz09._:/-"},
		{name: "an app id", in: "javo-apps/app-1a2b", want: "javo-apps/app-1a2b"},
		{name: "128 characters", in: strings.Repeat("a", 128), want: strings.Repeat("a", 128)},
		{name: "129 characters", in: strings.Repeat("a", 129), want: ""},
		{name: "a space", in: "pi agent", want: ""},
		{name: "a newline", in: "pi\n", want: ""},
		{name: "a plus", in: "pi+1", want: ""},
		{name: "an at sign", in: "pi@x", want: ""},
		{name: "a non-ASCII letter", in: "pé", want: ""},
		{name: "a comma", in: "pi,app", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tagValue(tc.in); got != tc.want {
				t.Fatalf("tagValue(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// An app id or job id the collector would drop leaves only the instance
// tag empty; the request and the other tags are built as always (Review
// Focus 5). Real app and job ids cannot be made this way, so the context is
// filled as RequireUser fills it.
func TestModelRequestLeavesADroppedInstanceEmpty(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("n", 123) // with "/app-1", 129 characters
	for _, tc := range []struct {
		name string
		tok  token.Token
		caps AgentCaps
		job  string // the agent JobModels gave; "-" for none
		want ModelTags
	}{
		{name: "an app id over 128 characters", tok: token.Token{ID: "t1", Scope: token.ScopeReadWrite, App: &token.App{Namespace: long, Name: "app-1"}},
			caps: AgentCaps{Model: true, Agent: "pi"}, job: "-", want: ModelTags{Surface: surfaceApp, Agent: "pi"}},
		{name: "an app id with a bad character", tok: token.Token{ID: "t1", Scope: token.ScopeReadWrite, App: &token.App{Namespace: "ns", Name: "app 1"}},
			caps: AgentCaps{Model: true, Chat: true, Agent: "pi"}, job: "-", want: ModelTags{Surface: surfaceChat, Agent: "pi"}},
		{name: "an agent with a bad character", tok: token.Token{ID: "t1", Scope: token.ScopeReadWrite, App: &token.App{Namespace: "ns", Name: "app-1"}},
			caps: AgentCaps{Model: true, Agent: "Pi Agent"}, job: "-", want: ModelTags{Surface: surfaceApp, Instance: "ns/app-1"}},
		{name: "a job id over 128 characters", tok: token.Token{ID: "t1", Scope: token.ScopeReadWrite, Job: strings.Repeat("j", 129)},
			job: "pi", want: ModelTags{Surface: surfaceJob, Agent: "pi"}},
		{name: "a job id with a bad character", tok: token.Token{ID: "t1", Scope: token.ScopeReadWrite, Job: "job;1"},
			job: "pi", want: ModelTags{Surface: surfaceJob, Agent: "pi"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), userKey{}, authz.Principal{ID: "alice"})
			ctx = context.WithValue(ctx, tokenRecordKey{}, tc.tok)
			ctx = context.WithValue(ctx, appTokenKey{}, tc.tok.Workload())
			ctx = context.WithValue(ctx, agentKey{}, tc.caps)
			if tc.job != "-" {
				ctx = context.WithValue(ctx, jobModelKey{}, tc.job)
			}
			req, tags, err := ModelRequest(ctx, "models")
			if err != nil {
				t.Fatal(err)
			}
			if tags != tc.want {
				t.Fatalf("tags %+v, want %+v", tags, tc.want)
			}
			if req.Person != "alice" || req.Service != "models" || req.TokenScope != token.ScopeReadWrite || req.Agent.ID == "" {
				t.Fatalf("request %+v, want alice's built in full", req)
			}
		})
	}
}
