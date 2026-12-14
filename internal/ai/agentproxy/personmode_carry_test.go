package agentproxy_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/reasons"
)

// GET /models in person mode answers the broker's refusal as chat does: a
// person whose access is off gets 401 and the access-off text, one an
// admin blocked 403, and an access check that failed 503 with the
// access-unavailable text. None of these causes is logged by the proxy (the
// credential source logs what an operator needs). Any other failure stays
// the model-list 503.
func TestPersonModeModelListAnswersTheBrokersRefusal(t *testing.T) {
	for _, tc := range []struct {
		name         string
		err          error
		status       int
		kind, msg    string
		loggedReason bool
	}{
		{name: "access off", err: fmt.Errorf("model list: %w: %w", provider.ErrAccessOff, errors.New("cause-x")),
			status: http.StatusUnauthorized, kind: "authentication_error", msg: reasons.Msg(reasons.MsgAIAccessOff)},
		{name: "blocked", err: fmt.Errorf("model list: %w: %w", provider.ErrAccessBlocked, errors.New("cause-x")),
			status: http.StatusForbidden, kind: "permission_denied", msg: reasons.Msg(reasons.MsgAIAccessBlocked)},
		{name: "access cannot be checked", err: fmt.Errorf("model list: %w: %w", provider.ErrUnavailable, errors.New("cause-x")),
			status: http.StatusServiceUnavailable, kind: "server_error", msg: reasons.Msg(reasons.MsgAIAccessUnavailable)},
		{name: "the list cannot be read", err: errors.New("cause-x"),
			status: http.StatusServiceUnavailable, kind: "server_error", msg: reasons.Msg(reasons.MsgModelListUnavailable), loggedReason: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })
			u := newUpstream(t)
			pp := newPersonProxy(u.URL+"/v1", personCred(), nil, nil, tc.err, nil)
			w := httptest.NewRecorder()
			pp.ServeHTTP(w, httptest.NewRequest("GET", agentproxy.Route+"/models", nil))
			if w.Code != tc.status {
				t.Fatalf("answer %d %s, want %d", w.Code, w.Body, tc.status)
			}
			if kind, msg := errorType(t, w); kind != tc.kind || msg != tc.msg {
				t.Fatalf("refusal %q %q, want %q %q", kind, msg, tc.kind, tc.msg)
			}
			if got := strings.Contains(logs.String(), "cause-x"); got != tc.loggedReason {
				t.Fatalf("cause logged %v, want %v: %s", got, tc.loggedReason, logs.String())
			}
		})
	}
}

// LimitSeen never holds the request: by the time it runs the agent has the
// whole refusal (status, header and body), so a LimitSeen that is slow or
// stuck costs the agent nothing. LimitSeen here blocks until the agent has
// read the answer to its end; a proxy that kept the answer open until
// LimitSeen returned would never let that read finish.
func TestLimitSeenDoesNotHoldTheAgentsAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream bool
		ct     string
	}{
		{name: "a refusal", ct: "application/json"},
		{name: "a refusal of a stream", stream: true, ct: "application/json"},
		{name: "a refusal labelled as events", stream: true, ct: "text/event-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newLimitUpstreamAs(t, true, tc.ct)
			read := make(chan struct{})
			released := make(chan struct{})
			p := &agentproxy.Proxy{
				Upstream: func(context.Context) (agentproxy.Upstream, bool) {
					return agentproxy.Upstream{BaseURL: u.URL + "/v1", APIKey: adminKey, Model: "admin/model"}, true
				},
				MaxRequestBytes: 4096,
				Caller:          func(context.Context) (string, bool) { return "alice", true },
				Credentials:     func(context.Context) (provider.Credential, error) { return personCred(), nil },
				Models:          func(context.Context, string) ([]string, error) { return nil, nil },
				LimitSeen: func(string) {
					select {
					case <-read:
					case <-time.After(10 * time.Second):
					}
					close(released)
				},
			}
			mux := http.NewServeMux()
			p.Register(mux)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				body = `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			}
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Post(srv.URL+agentproxy.Route+"/chat/completions", "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatalf("the agent could not read the whole refusal while LimitSeen ran: %v", err)
			}
			close(read)
			if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("x-llm-limit") != "exceeded" || string(got) != limitBody {
				t.Fatalf("answer %d %q %q", resp.StatusCode, resp.Header.Get("x-llm-limit"), got)
			}
			select {
			case <-released:
			case <-time.After(10 * time.Second):
				t.Fatal("LimitSeen was not called")
			}
		})
	}
}
