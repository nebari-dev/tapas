package store_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func gapReport(id, reporter string, at time.Time) store.GapReport {
	return store.GapReport{
		ID: id, Reporter: reporter, Kind: "bug", Title: "Save fails " + id,
		Details: map[string]string{"happened": "an error", "expected": "saved"}, CreatedAt: at,
	}
}

func TestGapReportsCreateGetAndListTheReportersOwnNewestFirst(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	actor := model.Actor{Person: "alice"}
	for _, r := range []store.GapReport{gapReport("r1", "alice", at), gapReport("r2", "bob", at.Add(time.Minute)), gapReport("r3", "alice", at.Add(2*time.Minute))} {
		if err := s.GapReports().Create(ctx, actor, r, 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatalf("Create(%s) = %v", r.ID, err)
		}
	}
	got, err := s.GapReports().Get(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := gapReport("r1", "alice", at)
	if got.ID != want.ID || got.Reporter != want.Reporter || got.Kind != want.Kind || got.Title != want.Title ||
		!reflect.DeepEqual(got.Details, want.Details) || !got.CreatedAt.Equal(at) {
		t.Errorf("Get = %+v, want %+v", got, want)
	}
	list, err := s.GapReports().ListByReporter(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []string{"r3", "r1"}) {
		t.Errorf("alice's list = %v, want [r3 r1]", ids)
	}
	if _, err := s.GapReports().Get(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get(missing) = %v, want ErrNotFound", err)
	}
}

// A reporter may file max reports after since; older ones and other
// people's do not count.
func TestGapReportsCreateRefusesOverTheReportersLimit(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	since := at.Add(-time.Hour)
	actor := model.Actor{Person: "alice"}
	for _, r := range []store.GapReport{gapReport("old", "alice", since.Add(-time.Minute)), gapReport("a1", "alice", at), gapReport("b1", "bob", at), gapReport("a2", "alice", at)} {
		if err := s.GapReports().Create(ctx, actor, r, 2, since, store.GapAttachments{}); err != nil {
			t.Fatalf("Create(%s) = %v", r.ID, err)
		}
	}
	if err := s.GapReports().Create(ctx, actor, gapReport("a3", "alice", at), 2, since, store.GapAttachments{}); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("third within the window = %v, want ErrLimit", err)
	}
	if _, err := s.GapReports().Get(ctx, "a3"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the refused report was stored: %v", err)
	}
}

func gapFile(id, owner string, at time.Time) store.GapFile {
	return store.GapFile{ID: id, Owner: owner, Name: id + ".png", ContentType: "image/png", Data: []byte("png " + id), CreatedAt: at}
}

// A file waits, unattached, until its owner's report takes it; a report
// takes only its reporter's own waiting files, and each once.
func TestGapReportsTakeTheReportersWaitingFiles(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	for _, f := range []store.GapFile{gapFile("f1", "alice", at), gapFile("f2", "alice", at), gapFile("fb", "bob", at)} {
		if err := g.AddFile(ctx, f, 5, at.Add(-time.Hour)); err != nil {
			t.Fatalf("AddFile(%s) = %v", f.ID, err)
		}
	}
	actor := model.Actor{Person: "alice"}
	if err := g.Create(ctx, actor, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Files: []string{"f1", "fb"}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a report taking bob's file = %v, want ErrNotFound", err)
	}
	if _, err := g.Get(ctx, "r1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the refused report was stored: %v", err)
	}
	if err := g.Create(ctx, actor, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Files: []string{"f1", "f2"}}); err != nil {
		t.Fatal(err)
	}
	if err := g.Create(ctx, actor, gapReport("r2", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Files: []string{"f1"}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a second report taking f1 = %v, want ErrNotFound", err)
	}
	files, err := g.Files(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].ID != "f1" || files[1].ID != "f2" || files[0].Size != int64(len("png f1")) || files[0].Data != nil {
		t.Fatalf("Files = %+v, want f1 and f2 without their bytes", files)
	}
	f, err := g.File(ctx, "r1", "f2")
	if err != nil || string(f.Data) != "png f2" || f.ContentType != "image/png" {
		t.Fatalf("File = %+v, %v", f, err)
	}
	if _, err := g.File(ctx, "r2", "f2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("File of another report = %v, want ErrNotFound", err)
	}
}

// A person holds at most max waiting files; those older than staleBefore
// are dropped first, so a form left half done frees its place.
func TestGapReportsAddFileCapsAndDropsStaleWaitingFiles(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	if err := g.AddFile(ctx, gapFile("old", "alice", at.Add(-2*time.Hour)), 2, at.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := g.AddFile(ctx, gapFile("f1", "alice", at), 2, at.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := g.AddFile(ctx, gapFile("f2", "alice", at), 2, at.Add(-3*time.Hour)); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("a third waiting file = %v, want ErrLimit", err)
	}
	if err := g.AddFile(ctx, gapFile("f2", "alice", at), 2, at.Add(-time.Hour)); err != nil {
		t.Fatalf("with the old one stale = %v", err)
	}
	if err := g.Create(ctx, model.Actor{Person: "alice"}, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Files: []string{"old"}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the dropped file was still there: %v", err)
	}
}

// A report keeps the chats it was sent with as they were then.
func TestGapReportsKeepTheirChats(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	chats := []store.GapChat{
		{ID: "c9", Conversation: "conv-1", Title: "Saving a job", Messages: []byte(`[{"id":"m1"}]`), Count: 1},
		{ID: "c2", Conversation: "conv-2", Title: "Exports", Messages: []byte(`[{"id":"m1"},{"id":"m2"}]`), Count: 2},
	}
	if err := g.Create(ctx, model.Actor{Person: "alice"}, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Chats: chats}); err != nil {
		t.Fatal(err)
	}
	list, err := g.Chats(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "c9" || list[1].Title != "Exports" || list[1].Count != 2 || list[0].Messages != nil {
		t.Fatalf("Chats = %+v", list)
	}
	c, err := g.Chat(ctx, "r1", "c2")
	if err != nil || string(c.Messages) != `[{"id":"m1"},{"id":"m2"}]` || c.Conversation != "conv-2" {
		t.Fatalf("Chat = %+v, %v", c, err)
	}
	if _, err := g.Chat(ctx, "r2", "c2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Chat of another report = %v, want ErrNotFound", err)
	}
}

// Reports wait to be filed as issues: recent ones only, a failed one not
// again until its retry time, and each is filed once.
func TestGapReportsToFileAsIssues(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	other := gapReport("elsewhere", "bob", at)
	other.Repository = "acme/old-feedback"
	for _, r := range []store.GapReport{gapReport("old", "alice", at.Add(-8*24*time.Hour)), gapReport("r1", "alice", at), gapReport("r2", "bob", at.Add(time.Minute)), other, gapReport("none", "bob", at)} {
		if r.ID != "none" && r.ID != "elsewhere" {
			r.Repository = "acme/feedback"
		}
		if err := g.Create(ctx, model.Actor{Person: r.Reporter}, r, 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
	}
	since := at.Add(-7 * 24 * time.Hour)
	ids := func(retryBefore time.Time) []string {
		t.Helper()
		list, err := g.ToFile(ctx, "acme/feedback", since, retryBefore, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(at); !reflect.DeepEqual(got, []string{"r1", "r2"}) {
		t.Fatalf("to file %v, want [r1 r2]", got)
	}
	if err := g.IssueFailed(ctx, "r1", "rate limited", at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := ids(at.Add(2 * time.Minute)); !reflect.DeepEqual(got, []string{"r2"}) {
		t.Fatalf("right after r1 failed %v, want [r2]", got)
	}
	if got := ids(at.Add(10 * time.Minute)); !reflect.DeepEqual(got, []string{"r1", "r2"}) {
		t.Fatalf("at the retry time %v, want [r1 r2]", got)
	}
	if err := g.Issued(ctx, "r1", 42, "https://github.example.com/o/r/issues/42"); err != nil {
		t.Fatal(err)
	}
	if err := g.Issued(ctx, "r1", 43, "x"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("filing r1 twice = %v, want ErrConflict", err)
	}
	r, err := g.Get(ctx, "r1")
	if err != nil || r.IssueNumber != 42 || r.IssueURL != "https://github.example.com/o/r/issues/42" || r.IssueError != "" {
		t.Fatalf("r1 = %+v, %v", r, err)
	}
	if got := ids(at.Add(10 * time.Minute)); !reflect.DeepEqual(got, []string{"r2"}) {
		t.Fatalf("after r1 was filed %v, want [r2]", got)
	}
}

// Reports wait to be announced in Slack: once each, a failed one not again
// until its retry time, and, when issues are filed, only once filed.
func TestGapReportsToAnnounce(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	for _, r := range []store.GapReport{gapReport("r1", "alice", at), gapReport("r2", "bob", at.Add(time.Minute))} {
		if err := g.Create(ctx, model.Actor{Person: r.Reporter}, r, 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
	}
	since := at.Add(-time.Hour)
	ids := func(retryBefore time.Time, filedOnly bool) []string {
		t.Helper()
		list, err := g.ToAnnounce(ctx, since, retryBefore, filedOnly, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(at, true); len(got) != 0 {
		t.Fatalf("before any issue %v, want none", got)
	}
	if err := g.Issued(ctx, "r2", 7, "https://github.example.com/o/r/issues/7"); err != nil {
		t.Fatal(err)
	}
	if got := ids(at, true); !reflect.DeepEqual(got, []string{"r2"}) {
		t.Fatalf("filed only %v, want [r2]", got)
	}
	if got := ids(at, false); !reflect.DeepEqual(got, []string{"r1", "r2"}) {
		t.Fatalf("all %v, want [r1 r2]", got)
	}
	if err := g.AnnounceFailed(ctx, "r1", "channel_not_found", at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := ids(at.Add(2*time.Minute), false); !reflect.DeepEqual(got, []string{"r2"}) {
		t.Fatalf("right after r1 failed %v, want [r2]", got)
	}
	if err := g.Announced(ctx, "r2", at.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := g.Announced(ctx, "r2", at.Add(4*time.Minute)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("announcing r2 twice = %v, want ErrConflict", err)
	}
	if got := ids(at.Add(10*time.Minute), false); !reflect.DeepEqual(got, []string{"r1"}) {
		t.Fatalf("later %v, want [r1]", got)
	}
}

// What happens on a report's issue is kept once each, with the issue as
// last seen, and stays unseen for its reporter until they open the report.
func TestGapReportsKeepTheirIssuesUpdates(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	for _, r := range []store.GapReport{gapReport("r1", "alice", at), gapReport("r2", "alice", at.Add(time.Minute))} {
		r.Repository = "o/r"
		if err := g.Create(ctx, model.Actor{Person: "alice"}, r, 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Issued(ctx, "r1", 7, "https://github.example.com/o/r/issues/7"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.ByIssue(ctx, "o/other", 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ByIssue in another repository = %v, want ErrNotFound", err)
	}
	r, err := g.ByIssue(ctx, "o/r", 7)
	if err != nil || r.ID != "r1" || r.IssueState != "open" || len(r.IssueLabels) != 0 {
		t.Fatalf("ByIssue = %+v, %v", r, err)
	}
	if _, err := g.ByIssue(ctx, "o/r", 8); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ByIssue(8) = %v, want ErrNotFound", err)
	}
	ups := []store.GapUpdate{
		{ID: "u1", Source: "comment:1", Kind: "comment", Author: "octo", Text: "Looking at it", At: at.Add(time.Hour)},
		{ID: "u2", Source: "state:closed", Kind: "closed", Text: "completed", At: at.Add(2 * time.Hour)},
	}
	if n, err := g.Record(ctx, "r1", "closed", []string{"fixed"}, ups); err != nil || n != 2 {
		t.Fatalf("Record = %d, %v", n, err)
	}
	// Read again from GitHub: nothing new.
	ups[0].ID, ups[1].ID = "u3", "u4"
	if n, err := g.Record(ctx, "r1", "closed", []string{"fixed"}, ups); err != nil || n != 0 {
		t.Fatalf("Record again = %d, %v", n, err)
	}
	r, _ = g.Get(ctx, "r1")
	if r.IssueState != "closed" || !reflect.DeepEqual(r.IssueLabels, []string{"fixed"}) {
		t.Fatalf("issue as seen %q %v", r.IssueState, r.IssueLabels)
	}
	list, err := g.Updates(ctx, "r1")
	if err != nil || len(list) != 2 || list[0].Text != "Looking at it" || list[1].Kind != "closed" || list[0].Seen {
		t.Fatalf("Updates = %+v, %v", list, err)
	}
	unseen, err := g.Unseen(ctx, "alice")
	if err != nil || len(unseen) != 1 || unseen[0].ReportID != "r1" || unseen[0].Count != 2 {
		t.Fatalf("Unseen = %+v, %v", unseen, err)
	}
	if other, _ := g.Unseen(ctx, "bob"); len(other) != 0 {
		t.Fatalf("bob's unseen %+v", other)
	}
	if err := g.MarkSeen(ctx, "r1", at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if unseen, _ := g.Unseen(ctx, "alice"); len(unseen) != 0 {
		t.Fatalf("after seen %+v", unseen)
	}
	if list, _ := g.Updates(ctx, "r1"); !list[0].Seen {
		t.Fatal("an update read is not marked seen")
	}
}

// Deleting a reporter's reports takes their chats and screenshots with
// them, those attached and those still waiting for a report; other
// people's stay.
func TestGapReportsDeleteForTakesTheReportersFiles(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	for _, f := range []store.GapFile{gapFile("f1", "alice", at), gapFile("f2", "alice", at), gapFile("fb", "bob", at)} {
		if err := g.AddFile(ctx, f, 5, at.Add(-time.Hour)); err != nil {
			t.Fatalf("AddFile(%s) = %v", f.ID, err)
		}
	}
	chats := []store.GapChat{{ID: "c1", Conversation: "conv-1", Title: "Saving a job", Messages: []byte(`[{"id":"m1"}]`), Count: 1}}
	if err := g.Create(ctx, model.Actor{Person: "alice"}, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{Files: []string{"f1"}, Chats: chats}); err != nil {
		t.Fatal(err)
	}
	n, err := g.DeleteFor(ctx, model.Actor{Person: "system:cli"}, "alice")
	if err != nil || n != 1 {
		t.Fatalf("DeleteFor = %d, %v, want 1 report", n, err)
	}
	if _, err := g.File(ctx, "r1", "f1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the attached file: %v, want ErrNotFound", err)
	}
	if _, err := g.Chat(ctx, "r1", "c1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the attached chat: %v, want ErrNotFound", err)
	}
	if w, err := g.Waiting(ctx, "alice", at.Add(-time.Hour)); err != nil || w != 0 {
		t.Errorf("alice's waiting files = %d, %v, want none", w, err)
	}
	if w, err := g.Waiting(ctx, "bob", at.Add(-time.Hour)); err != nil || w != 1 {
		t.Errorf("bob's waiting files = %d, %v, want 1", w, err)
	}
}

// An edited comment, read again, replaces the stored text and is unseen
// again; the same text read again changes nothing.
func TestGapReportsRecordTakesAnEditedComment(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	if err := g.Create(ctx, model.Actor{Person: "alice"}, gapReport("r1", "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
		t.Fatal(err)
	}
	u := store.GapUpdate{ID: "u1", Source: "comment:1", Kind: "comment", Author: "octo", Text: "Fixed in 1.2", At: at.Add(time.Hour)}
	if n, err := g.Record(ctx, "r1", "open", nil, []store.GapUpdate{u}); err != nil || n != 1 {
		t.Fatalf("Record = %d, %v", n, err)
	}
	if err := g.MarkSeen(ctx, "r1", at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	u.ID, u.Text = "u2", "Fixed in 1.3"
	if n, err := g.Record(ctx, "r1", "open", nil, []store.GapUpdate{u}); err != nil || n != 1 {
		t.Fatalf("Record of the edit = %d, %v", n, err)
	}
	u.ID = "u3"
	if n, err := g.Record(ctx, "r1", "open", nil, []store.GapUpdate{u}); err != nil || n != 0 {
		t.Fatalf("Record of the same text = %d, %v", n, err)
	}
	list, err := g.Updates(ctx, "r1")
	if err != nil || len(list) != 1 || list[0].Text != "Fixed in 1.3" || list[0].Seen || list[0].ID != "u1" {
		t.Fatalf("Updates = %+v, %v", list, err)
	}
}

// DeleteClosed deletes the reports whose issue is closed and was last
// closed before the time given, each audited; an open one, one closed
// later, and one reopened stay.
func TestGapReportsDeleteClosed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g := s.GapReports()
	for i, id := range []string{"old", "recent", "open", "reopened"} {
		if err := g.Create(ctx, model.Actor{Person: "alice"}, gapReport(id, "alice", at), 10, at.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
		if err := g.Issued(ctx, id, int64(i+1), ""); err != nil {
			t.Fatal(err)
		}
	}
	closed := func(id, state string, when time.Time) {
		t.Helper()
		ups := []store.GapUpdate{{ID: id + when.String(), Source: "state:closed:" + when.String(), Kind: "closed", Text: "completed", At: when}}
		if _, err := g.Record(ctx, id, state, nil, ups); err != nil {
			t.Fatal(err)
		}
	}
	closed("old", "closed", at.Add(time.Hour))
	closed("recent", "closed", at.Add(48*time.Hour))
	closed("reopened", "open", at.Add(time.Hour))
	n, err := g.DeleteClosed(ctx, model.Actor{Person: model.SystemController}, at.Add(24*time.Hour), 10)
	if err != nil || n != 1 {
		t.Fatalf("DeleteClosed = %d, %v, want 1", n, err)
	}
	if _, err := g.Get(ctx, "old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old: %v, want ErrNotFound", err)
	}
	for _, id := range []string{"recent", "open", "reopened"} {
		if _, err := g.Get(ctx, id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	events, err := s.Audit().List(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Action == "gap_report.delete" && ev.ObjectID == "old" && ev.ObjectOwner == "alice" && ev.Actor == model.SystemController {
			found = true
		}
	}
	if !found {
		t.Fatalf("no gap_report.delete audit for old in %+v", events)
	}
}
