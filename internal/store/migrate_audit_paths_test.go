package store_test

import (
	"fmt"
	"maps"
	"testing"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// auditColumns is the audit row id as the table holds it: every column by
// name, as text.
func auditColumns(t *testing.T, s *store.Store, id string) map[string]string {
	t.Helper()
	rows, err := s.DB().QueryContext(ctx, "SELECT * FROM audit_events WHERE id = $1", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatalf("no audit row %s: %v", id, rows.Err())
	}
	values, into := make([]any, len(names)), make([]any, len(names))
	for i := range values {
		into[i] = &values[i]
	}
	if err := rows.Scan(into...); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(names))
	for i, n := range names {
		out[n] = fmt.Sprint(values[i])
	}
	return out
}

// The migration blanks the path in the rows of kind file from before it. A
// chat upload's path was its conversation's folder, so that row gets the
// conversation as its object ID, as newer ones have. Nothing else changes, in
// them or in any other row. Its Down brings no path back, and it runs again
// after it.
func TestMigrationBlanksThePathsOfFileRows(t *testing.T) {
	t.Parallel()
	const before, after = 69, 70
	const chat = "0197a3c1-3b7e-7c1d-9a55-0d2f8e7b4c10"
	tests := []struct {
		id, action, kind, name, objectID, detail string
		exportState                              int
		wantName, wantID                         string
	}{
		{"read", "file.read", "file", "notes/a.md", "", `{"bytes":5}`, stateNotSent, "", ""},
		{"save-waiting", "file.save", "file", "notes/a.py", "", `{"bytes":6}`, stateWaiting, "", ""},
		{"create-set-aside", "file.create", "file", "notes/b.py", "", `{"bytes":7}`, stateSetAside, "", ""},
		{"upload-sent", "file.upload", "file", "deploys/site", "", `{"bytes":8}`, stateSent, "", ""},
		{"chat-upload", "file.upload", "file", "chat-uploads/" + chat, "", `{"bytes":9}`, stateNotSent, "", chat},
		{"chat-upload-waiting", "file.upload", "file", "chat-uploads/" + chat, "", `{"bytes":9}`, stateWaiting, "", chat},
		{"chat-upload-with-id", "file.upload", "file", "chat-uploads/" + chat, "c2", `{"bytes":9}`, stateNotSent, "", "c2"},
		{"upload-below-a-chat", "file.upload", "file", "chat-uploads/" + chat + "/site", "", `{"bytes":8}`, stateNotSent, "", ""},
		{"upload-other-folder", "file.upload", "file", "chat-uploads/notes", "", `{"bytes":8}`, stateNotSent, "", ""},
		{"save-like-a-chat", "file.save", "file", "chat-uploads/" + chat, "", `{"bytes":8}`, stateNotSent, "", ""},
		{"chat-upload-no-path", "file.upload", "file", "", "c1", `{"bytes":9}`, stateWaiting, "", "c1"},
		{"app", "app.create", "app", "file", "a1", `{}`, stateWaiting, "file", "a1"},
		{"folder", "folder.create", "folder", "team/data", "f1", `{"group":"team"}`, stateSent, "team/data", "f1"},
		{"workflow", "workflow.import", "workflow", "talk", "w1", `{"path":"flows/talk"}`, stateSetAside, "talk", "w1"},
	}
	s := storetest.Open(t, storetest.Config(t))
	if err := s.MigrateTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{}
	for i, tt := range tests {
		storetest.Exec(t, s, `INSERT INTO audit_events (id, at, actor, via, action, object_kind, object_name, object_id,
			object_namespace, object_owner, allowed, detail, export_state, export_failed_at, export_failure, actor_app_id)
			VALUES (?, ?, 'app:alice-agent', 'trusted', ?, ?, ?, ?, 'apps', 'alice', ?, ?, ?, 7, 'status 400', 'agent1')`,
			tt.id, i+1, tt.action, tt.kind, tt.name, tt.objectID, true, tt.detail, tt.exportState)
		want[tt.id] = auditColumns(t, s, tt.id)
		want[tt.id]["object_name"], want[tt.id]["object_id"] = tt.wantName, tt.wantID
	}
	check := func(t *testing.T, when string) {
		for _, tt := range tests {
			t.Run(when+"/"+tt.id, func(t *testing.T) {
				if got := auditColumns(t, s, tt.id); !maps.Equal(got, want[tt.id]) {
					t.Errorf("row = %v\nwant  %v", got, want[tt.id])
				}
			})
		}
	}
	if err := s.MigrateTo(ctx, after); err != nil {
		t.Fatal(err)
	}
	check(t, "up")
	if err := s.MigrateDownTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	check(t, "down")
	if err := s.MigrateTo(ctx, after); err != nil {
		t.Fatal(err)
	}
	check(t, "up again")
}
