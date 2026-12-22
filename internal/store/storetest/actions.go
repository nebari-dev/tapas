package storetest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/store"
)

// testActions are the audit actions only tests write, each with where.
var testActions = map[string]string{
	"":             "TestAuditPageIsNotMovedByEventsWrittenBetweenPages, TestAuditPageComparesTimesFinerThanAMillisecond (internal/store)",
	"app.open":     "TestAuditRecordsDeniedActions, TestAuditPageReturnsWholeEvents (internal/store)",
	"app.stop":     "TestAuditEventPagesReachTheOldest (internal/gateway/audit)",
	"storage.seed": "gatewaytest.Seed (internal/gateway/gatewaytest)",
	"storage.test": "the harness of internal/controller/storage (harness_test.go)",
	"test.first":   "TestAdminReadsTheAuditLog (internal/gateway/admin)",
	"test.second":  "TestAdminReadsTheAuditLog (internal/gateway/admin)",
}

// checkActions fails t when the database at cfg holds an audit action that
// audit.Translate does not know. Every store a test opens here is checked as
// the test ends, once it is closed, so an action somebody adds to the code fails the first test
// that writes it.
func checkActions(t testing.TB, cfg store.Config) {
	t.Helper()
	unknown, err := unknownActions(cfg)
	if err != nil {
		// Some tests close, break or never migrate their database.
		t.Logf("storetest: the audit actions were not checked: %v", err)
		return
	}
	for _, a := range unknown {
		t.Errorf("storetest: the audit action %q is not in audit.Actions(): add it to actions in internal/audit/translate.go, "+
			"with what its detail gives an event, or to testActions in internal/store/storetest/actions.go when only a test writes it", a)
	}
}

// unknownActions are the actions in the audit log at cfg that are neither
// Tapas's nor a test's. The store is closed by then, so it reads through a
// connection of its own, which creates no file.
func unknownActions(cfg store.Config) ([]string, error) {
	cfg.ReadOnly = true
	db, err := store.OpenDB(cfg)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT action FROM audit_events ORDER BY action")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := audit.Actions()
	var unknown []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		if _, test := testActions[a]; !test && !slices.Contains(known, a) {
			unknown = append(unknown, a)
		}
	}
	return unknown, rows.Err()
}
