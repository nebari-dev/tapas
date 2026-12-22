package audit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/store"
)

// countingNames knows everyone whose name does not start with "gone", and
// counts what it is asked.
type countingNames struct{ asked map[string]int }

func (n countingNames) Person(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}
func (n countingNames) Subject(_ context.Context, person string) (string, bool) {
	n.asked["person "+person]++
	return "sub-" + person, person != "gone"
}
func (n countingNames) Object(_ context.Context, kind, id string) (string, bool) {
	n.asked[kind+" "+id]++
	return "", false
}

func TestAuditItemsAskOncePerPersonAndObjectOfAPage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		row  func(i int) store.AuditEvent
		want int // lookups
	}{
		{"one person, their own objects", func(int) store.AuditEvent {
			return store.AuditEvent{Actor: "alice", Via: "session", ObjectKind: "app", ObjectID: "a1", ObjectName: "lab", ObjectOwner: "alice"}
		}, 1},
		{"a person Tapas does not know", func(int) store.AuditEvent {
			return store.AuditEvent{Actor: "gone", Via: "session", ObjectKind: "app", ObjectOwner: "gone"}
		}, 1},
		{"three people and two objects with no name", func(i int) store.AuditEvent {
			return store.AuditEvent{Actor: fmt.Sprintf("p%d", i%3), Via: "session", ObjectKind: "app", ObjectID: fmt.Sprintf("a%d", i%2), ObjectOwner: "p0"}
		}, 5},
		{"a system component, a file and no owner", func(int) store.AuditEvent {
			return store.AuditEvent{Actor: "system:cli", Via: "system", ObjectKind: "file", ObjectID: "c1"}
		}, 0},
		{"a trusted agent and its own files", func(int) store.AuditEvent {
			return store.AuditEvent{Actor: "app:pi", Via: "trusted", ObjectKind: "file", ObjectOwner: "app:pi"}
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := make([]store.AuditEvent, 200)
			for i := range rows {
				rows[i] = tc.row(i)
			}
			names := countingNames{asked: map[string]int{}}
			if got := itemsOf(context.Background(), names, rows); len(got) != len(rows) {
				t.Fatalf("%d items, want %d", len(got), len(rows))
			}
			if len(names.asked) != tc.want {
				t.Errorf("asked %v, want %d lookups", names.asked, tc.want)
			}
			for what, n := range names.asked {
				if n != 1 {
					t.Errorf("asked %d times for %s", n, what)
				}
			}
		})
	}
}

// personNames answers Person with what it holds.
type personNames struct {
	Names
	ok  bool
	err error
}

func (n personNames) Person(context.Context, string, string) (string, bool, error) {
	return "", n.ok, n.err
}

func TestAuditSubjectFilterTellsNobodyFromAFailedLookup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		names personNames
		want  int // the problem's status, 0 for an empty page
	}{
		{"nobody has the subject", personNames{}, 0},
		{"the lookup fails", personNames{err: errors.New("database is down")}, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := (&API{Names: tc.names}).events(context.Background(), &eventsInput{Subject: "sub-alice", Limit: 50})
			if tc.want == 0 {
				if err != nil || len(out.Body.Items) != 0 {
					t.Fatalf("%+v, %v, want an empty page", out, err)
				}
				return
			}
			var p *problem.Details
			if !errors.As(err, &p) || p.Status != tc.want {
				t.Fatalf("err = %v, want a %d", err, tc.want)
			}
		})
	}
}
