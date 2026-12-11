package broker_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// span is one span a tracer was asked for: what it started with and how
// it ended.
type span struct {
	attrs telemetry.CallAttrs
	end   telemetry.CallEnd
	ends  int
}

// tracer is a fake broker.CallTracer that keeps its spans.
type tracer struct {
	mu    sync.Mutex
	spans []*span
}

func (tr *tracer) Start(ctx context.Context, a telemetry.CallAttrs) (context.Context, func(telemetry.CallEnd)) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	s := &span{attrs: a}
	tr.spans = append(tr.spans, s)
	return ctx, func(e telemetry.CallEnd) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		s.end = e
		s.ends++
	}
}

// Every call is one span, started with the connector and the tool and
// ended once with the call's outcome, the effect of the rules that decided
// it and the stored mode; a job's call ends with the job and run only once
// grant confirmed the run is the job's, so a call refused before that
// carries neither (Journey 10, Q79).
func TestEveryCallIsOneSpanEndedWithItsOutcome(t *testing.T) {
	t.Parallel()
	echo := telemetry.CallAttrs{Connector: "fake", Tool: "echo"}
	post := telemetry.CallAttrs{Connector: "fake", Tool: "post"}
	job := func(e telemetry.CallEnd) telemetry.CallEnd {
		e.JobName, e.JobID, e.RunID = "nightly", "job-1", "run-1"
		return e
	}
	for _, tc := range []struct {
		name   string
		caller func() connectors.Caller
		tool   string
		edit   func(*jobs, *broker.Config)
		attrs  telemetry.CallAttrs
		want   telemetry.CallEnd
	}{
		{name: "a person's read", caller: alice, tool: "fake__echo", attrs: echo,
			want: telemetry.CallEnd{Outcome: "ok", Effect: "allow", Mode: "read"}},
		{name: "a person's read not connected", caller: alice, tool: "fake__echo", attrs: echo,
			edit: func(_ *jobs, c *broker.Config) { c.Tokens = refusingTokens },
			want: telemetry.CallEnd{Outcome: "not_connected"}}, // the token is asked before the mode is read
		{name: "a job's read", caller: jobCaller, tool: "fake__echo", attrs: echo,
			want: job(telemetry.CallEnd{Outcome: "ok", Effect: "allow", Mode: "read"})},
		{name: "a job's write an org rule denies", caller: jobCaller, tool: "fake__post", attrs: post,
			edit: func(_ *jobs, c *broker.Config) {
				c.Policy = decided{policy.Decision{Effect: policy.Deny, Reason: "No."}}
			},
			want: job(telemetry.CallEnd{Outcome: "denied_policy", Effect: "deny", Mode: "write"})},
		{name: "a job's write an org rule wants approved", caller: jobCaller, tool: "fake__post", attrs: post,
			edit: func(_ *jobs, c *broker.Config) {
				c.Policy = decided{policy.Decision{Effect: policy.RequireApproval, Reason: "Ask."}}
			},
			want: job(telemetry.CallEnd{Outcome: "denied_policy", Effect: "require_approval", Mode: "write"})},
		{name: "a job's write its own rules deny", caller: jobCaller, tool: "fake__post", attrs: post,
			edit: func(j *jobs, c *broker.Config) {
				j.grant.Connectors.Rules = []model.JobRuleUse{{Template: "recipient-is-owner", Params: json.RawMessage(`{"tool":"fake__post"}`)}}
				c.JobPolicy = &jobRules{d: policy.Decision{Effect: policy.Deny, Reason: "Owner only."}}
			},
			want: job(telemetry.CallEnd{Outcome: "denied_policy", Effect: "deny", Mode: "write"})},
		{name: "a job's call whose connector changed", caller: jobCaller, tool: "fake__echo", attrs: echo,
			edit: func(j *jobs, _ *broker.Config) { j.grant.Connectors.Calls[0].ConnectorID = "old-id" },
			want: job(telemetry.CallEnd{Outcome: "denied_grant", Mode: "read"})},
		{name: "a job's call with a lapsed connection", caller: jobCaller, tool: "fake__echo", attrs: echo,
			edit: func(_ *jobs, c *broker.Config) { c.Tokens = refusingTokens },
			want: job(telemetry.CallEnd{Outcome: "denied_not_connected", Mode: "read"})},
		{name: "a job's call the connector fails", caller: jobCaller, tool: "fake__echo", attrs: echo,
			edit: func(_ *jobs, c *broker.Config) { c.Forwarder = &failingCall{err: client.ErrUpstream} },
			want: job(telemetry.CallEnd{Outcome: "upstream_error", Effect: "allow", Mode: "read"})},
		{name: "a job's call naming a run that is not the job's", caller: jobCaller, tool: "fake__echo", attrs: echo,
			edit: func(j *jobs, _ *broker.Config) { j.err = store.ErrNotFound },
			want: telemetry.CallEnd{Outcome: "denied_token"}},
		{name: "a job's call naming no attempt", caller: func() connectors.Caller {
			c := jobCaller()
			c.Job.Attempt = ""
			return c
		}, tool: "fake__echo", attrs: echo,
			want: telemetry.CallEnd{Outcome: "denied_token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			tr := &tracer{}
			cfg := jobConfig(f, j, allowAll{}, nil)
			cfg.Trace = tr
			if tc.edit != nil {
				tc.edit(j, &cfg)
			}
			f.b = broker.New(cfg)
			call(t, f, tc.caller(), tc.tool, `{"to":["secret-payload"]}`)
			if len(tr.spans) != 1 {
				t.Fatalf("%d spans", len(tr.spans))
			}
			got := *tr.spans[0]
			want := span{attrs: tc.attrs, end: tc.want, ends: 1}
			if got != want {
				t.Fatalf("span\n %+v\nwant\n %+v", got, want)
			}
			if strings.Contains(fmt.Sprintf("%+v", got), "secret-payload") {
				t.Fatalf("an argument reached the span: %+v", got)
			}
		})
	}
}

// spanForwarder records whether the forward ran inside a span.
type spanForwarder struct {
	client.Forwarder
	mu     sync.Mutex
	traced []bool
}

func (s *spanForwarder) CallTool(ctx context.Context, t client.Target, bearer, tool string, args json.RawMessage) (*sdk.CallToolResult, error) {
	s.mu.Lock()
	s.traced = append(s.traced, trace.SpanFromContext(ctx).SpanContext().IsValid())
	s.mu.Unlock()
	return s.Forwarder.CallTool(ctx, t, bearer, tool, args)
}

// With the real telemetry and an in-memory exporter, a job's call is one
// connector.call span holding the job, run, connector, tool, mode and outcome
// and none of the arguments, and the connector is called inside it; a
// broker with no Trace makes no span at all (Journey 10). Not parallel: it
// installs the global tracer provider.
func TestTheRealTracerRecordsOneSpanAndANilTraceNone(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(old) })

	for _, tc := range []struct {
		name  string
		trace broker.CallTracer
		spans int
	}{
		{name: "the real tracer", trace: telemetry.NewCalls(), spans: 1},
		{name: "no Trace", spans: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec.Reset()
			f := newFixture(t, options{})
			fw := &spanForwarder{Forwarder: realClient()}
			cfg := jobConfig(f, granted(f.conn), allowAll{}, nil)
			cfg.Forwarder, cfg.Trace = fw, tc.trace
			f.b = broker.New(cfg)
			if res := call(t, f, jobCaller(), "fake__echo", `{"text":"secret-payload"}`); res.IsError {
				t.Fatalf("%+v", res)
			}
			ended := rec.Ended()
			if len(ended) != tc.spans {
				t.Fatalf("%d spans, want %d", len(ended), tc.spans)
			}
			if len(fw.traced) != 1 || fw.traced[0] != (tc.spans == 1) {
				t.Fatalf("forwarded inside a span: %v", fw.traced)
			}
			if tc.spans == 0 {
				return
			}
			s := ended[0]
			got := map[string]string{}
			for _, kv := range s.Attributes() {
				got[string(kv.Key)] = kv.Value.Emit()
				if strings.Contains(kv.Value.Emit(), "secret-payload") {
					t.Fatalf("an argument reached the span: %v", kv)
				}
			}
			for k, v := range map[string]string{
				"tapas.job.name": "nightly", "tapas.job.id": "job-1", "tapas.run.id": "run-1", "tapas.connector": "fake",
				"tapas.tool": "echo", "tapas.tool.mode": "read", "tapas.outcome": "ok", "tapas.policy.effect": "allow",
			} {
				if got[k] != v {
					t.Fatalf("attribute %s = %q, want %q (all %v)", k, got[k], v, got)
				}
			}
			if s.Name() != "connector.call" {
				t.Fatalf("span %q", s.Name())
			}
		})
	}
}
