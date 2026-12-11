package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// limitTokens is the broker: every person gets a token named after them.
type limitTokens struct{}

func (limitTokens) Token(_ context.Context, r agenttoken.Request) (agenttoken.Issued, error) {
	return agenttoken.Issued{Token: "token-" + r.Person, Expires: time.Now().Add(time.Hour)}, nil
}

func (limitTokens) Status(context.Context, string) (agenttoken.Status, error) {
	return agenttoken.Status{}, nil
}

// A read of a person's limit status that is in flight when Seen drops their
// entry must not store its answer, which may be from before the spend-limit
// refusal: the next read asks the pack again (Q14). Without a Seen the
// answer is kept, and the next read is served from the cache.
func TestAReadInFlightDuringSeenIsNotKept(t *testing.T) {
	const person = "alice-1"
	tests := []struct {
		name      string
		seen      bool // Seen(person) while the first read waits in the pack
		wantCalls int32
	}{
		{name: "Seen during the read: the next read asks the pack", seen: true, wantCalls: 2},
		{name: "no Seen: the next read is cached", wantCalls: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			arrived, release := make(chan struct{}), make(chan struct{})
			pack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if calls.Add(1) == 1 {
					close(arrived)
					<-release
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"subject":"s","spent":"1","limit":"10","source":"person","group":"","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":false}`)
			}))
			t.Cleanup(pack.Close)
			l := &packLimits{
				creds: modelCredentials{Tokens: limitTokens{}, Service: "models"},
				pack:  &packapi.Client{BaseURL: pack.URL}, now: time.Now,
				entries: map[string]limitEntry{}, gens: map[string]uint64{},
			}
			r := authn.SignInModelRequest(person, "models") // kind session, as Mine builds for a session
			ctx := context.Background()

			done := make(chan error, 1)
			go func() {
				_, _, err := l.mine(ctx, r)
				done <- err
			}()
			<-arrived
			if tc.seen {
				l.Seen(person)
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatalf("first read: %v", err)
			}
			if _, _, err := l.mine(ctx, r); err != nil {
				t.Fatalf("second read: %v", err)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Errorf("the pack got %d reads, want %d", got, tc.wantCalls)
			}
		})
	}
}
