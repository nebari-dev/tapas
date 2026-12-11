package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// fakeLimits answers every Forward with one status, body and error.
type fakeLimits struct {
	status int
	answer string
	err    error
}

func (f fakeLimits) Forward(context.Context, string, string, url.Values, []byte) (int, []byte, error) {
	return f.status, []byte(f.answer), f.err
}

// forwardLimits answers each error of the pack's limits API, and each
// status the pack answers, with a problem whose words come from reasons.
func TestForwardLimitsAnswers(t *testing.T) {
	tests := []struct {
		name      string
		pack      fakeLimits
		wantCode  int // 0: no problem
		wantTitle reasons.MessageCode
		// wantLog is the pack's status an ai.limits_unavailable line must
		// name; 0: no such line with a status.
		wantLog int
	}{
		{name: "not a browser session", pack: fakeLimits{err: fmt.Errorf("limits admin: %w", authn.ErrNoSession)}, wantCode: http.StatusForbidden, wantTitle: reasons.MsgAILimitsSessionOnly},
		{name: "the admin's AI access is off", pack: fakeLimits{err: fmt.Errorf("x: %w", provider.ErrAccessOff)}, wantCode: http.StatusForbidden, wantTitle: reasons.MsgAIAccessOff},
		{name: "the admin's AI access is blocked", pack: fakeLimits{err: fmt.Errorf("x: %w", provider.ErrAccessBlocked)}, wantCode: http.StatusForbidden, wantTitle: reasons.MsgAIAccessBlocked},
		{name: "the broker cannot answer", pack: fakeLimits{err: fmt.Errorf("x: %w", provider.ErrUnavailable)}, wantCode: http.StatusServiceUnavailable, wantTitle: reasons.MsgAILimitsUnavailable},
		{name: "the pack cannot be reached", pack: fakeLimits{err: errors.New("connection refused")}, wantCode: http.StatusServiceUnavailable, wantTitle: reasons.MsgAILimitsUnavailable},
		{name: "a 204", pack: fakeLimits{status: http.StatusNoContent}},
		{name: "a 302", pack: fakeLimits{status: http.StatusFound}, wantCode: http.StatusServiceUnavailable, wantTitle: reasons.MsgAILimitsUnavailable, wantLog: http.StatusFound},
		// A 401 is the pack refusing Tapas's token, as with no
		// auth.trustedClients entry for Tapas: the log line is the cause.
		{name: "a 401", pack: fakeLimits{status: http.StatusUnauthorized, answer: "unauthorized secret-body"}, wantCode: http.StatusServiceUnavailable, wantTitle: reasons.MsgAILimitsUnavailable, wantLog: http.StatusUnauthorized},
		{name: "a 409 keeps its status", pack: fakeLimits{status: http.StatusConflict}, wantCode: http.StatusConflict, wantTitle: reasons.MsgAILimitsUnavailable, wantLog: http.StatusConflict},
		{name: "a 500 keeps its status", pack: fakeLimits{status: http.StatusInternalServerError, answer: "writing limit failed"}, wantCode: http.StatusInternalServerError, wantTitle: reasons.MsgAILimitsUnavailable, wantLog: http.StatusInternalServerError},
		{name: "a 403 is the pack's answer, not logged", pack: fakeLimits{status: http.StatusForbidden}, wantCode: http.StatusForbidden, wantTitle: reasons.MsgAILimitsForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })
			a := &API{Limits: tc.pack}
			err := a.forwardLimits(context.Background(), http.MethodDelete, "/api/limits/default", nil, nil, nil)
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("forwardLimits = %v, want none", err)
				}
				return
			}
			var p *problem.Details
			if !errors.As(err, &p) {
				t.Fatalf("forwardLimits = %v, want a problem", err)
			}
			if p.Status != tc.wantCode || p.Title != reasons.Msg(tc.wantTitle) {
				t.Errorf("problem %d %q, want %d %q", p.Status, p.Title, tc.wantCode, reasons.Msg(tc.wantTitle))
			}
			line := fmt.Sprintf("level=WARN msg=ai.limits_unavailable user=\"\" status=%d", tc.wantLog)
			if got := strings.Contains(logs.String(), line); got != (tc.wantLog != 0) {
				t.Errorf("log %q: has %q = %v, want %v", logs, line, got, tc.wantLog != 0)
			}
			if tc.pack.answer != "" && strings.Contains(logs.String(), tc.pack.answer) {
				t.Errorf("log %q carries the pack's body", logs)
			}
		})
	}
}
