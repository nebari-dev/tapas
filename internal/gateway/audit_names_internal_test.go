package gateway

import (
	"context"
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
