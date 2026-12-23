package storetest

import (
	"context"
	"fmt"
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
// audit.Translate does not know, or an object kind the audit format refuses.
// Every store a test opens here is checked as the test ends, once it is
// closed, so an action or a kind somebody adds to the code fails the first
// test that writes it.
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
	refused, err := refusedKinds(cfg)
	if err != nil {
		t.Logf("storetest: the audit object kinds were not checked: %v", err)
		return
	}
	for _, k := range refused {
		t.Errorf("storetest: the audit format does not take the object kind of %s as it is written: use lower case letters, digits, _ and .", k)
	}
}

// unknownActions are the actions in the audit log at cfg that are neither
// Tapas's nor a test's.
func unknownActions(cfg store.Config) ([]string, error) {
	known := audit.Actions()
	return auditRows(cfg, func(action, _ string) string {
		if _, test := testActions[action]; !test && !slices.Contains(known, action) {
			return action
		}
		return ""
	})
}

// refusedKinds are Tapas's actions in the audit log at cfg, each with its
// object kind, whose event does not have the kind as the row does. Export
// sets an event without a kind aside.
func refusedKinds(cfg store.Config) ([]string, error) {
	return auditRows(cfg, func(action, kind string) string {
		if _, test := testActions[action]; !test && audit.Translate(audit.Row{Action: action, ObjectKind: kind}).ObjectKind != kind {
			return fmt.Sprintf("%s, %q", action, kind)
		}
		return ""
	})
}

// auditRows is what wrong says, when it says anything, of each action and
// object kind in the audit log at cfg. The store is closed by then, so it
// reads through a connection of its own, which creates no file.
func auditRows(cfg store.Config, wrong func(action, kind string) string) ([]string, error) {
	cfg.ReadOnly = true
	db, err := store.OpenDB(cfg)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT action, object_kind FROM audit_events ORDER BY action, object_kind")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var action, kind string
		if err := rows.Scan(&action, &kind); err != nil {
			return nil, err
		}
		if w := wrong(action, kind); w != "" && !slices.Contains(found, w) {
			found = append(found, w)
		}
	}
	return found, rows.Err()
}
