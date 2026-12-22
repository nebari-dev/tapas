package gateway

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A person who is not found and a database that does not answer are told
// apart, also for a local account, whose subject is their row id.
func TestAuditNamesPersonAnswersAFailedLookup(t *testing.T) {
	t.Parallel()
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	names := auditNames{DB: storetest.New(t)} // no identity provider
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		wantErr bool
	}{
		{"nobody has the id", context.Background(), false},
		{"the lookup fails", gone, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, ok, err := names.Person(tc.ctx, audit.App, "p1")
			if name != "" || ok || (err != nil) != tc.wantErr {
				t.Errorf("Person = %q, %v, %v; want no name, and an error: %v", name, ok, err, tc.wantErr)
			}
		})
	}
}

// A name that cannot be looked up is logged, but not for a caller who went
// away. Not parallel: it captures the default logger.
func TestAuditNamesLogAFailedLookupUnlessTheCallerLeft(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"the caller is there", context.Background(), true},
		{"the caller left", gone, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			if found(tc.ctx, "person", errors.New("database is down")) {
				t.Error("a failed lookup found something")
			}
			if got := logs.Len() > 0; got != tc.want {
				t.Errorf("logged %v, want %v: %s", got, tc.want, &logs)
			}
		})
	}
}
