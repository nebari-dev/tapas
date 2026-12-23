package gateway_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/store"
)

type gapUnseen struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updates int    `json:"updates"`
}

// What happened on a report's issue is on the report, and counts as unseen
// for its reporter until they say they saw it; a reviewer reading it marks
// nothing.
func TestGapReportsShowTheirIssuesUpdatesToTheReporter(t *testing.T) {
	f := gapFilesFixture(t)
	r := alicesReport(t, f)
	alice := f.LoginAlice()
	ctx := context.Background()
	if err := f.Db.GapReports().Issued(ctx, r.ID, 7, "https://github.com/acme/feedback/issues/7"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if _, err := f.Db.GapReports().Record(ctx, r.ID, "closed", []string{"fixed"}, []store.GapUpdate{
		{ID: "u1", Source: "comment:1", Kind: "comment", Author: "octo", Text: "Fixed in the next release", At: at},
		{ID: "u2", Source: "state:closed", Kind: "closed", Text: "completed", At: at.Add(time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	unseen := apitest.Decode[[]gapUnseen](t, f.Do("GET", "/api/gaps/unseen", "", alice))
	if len(unseen) != 1 || unseen[0].ID != r.ID || unseen[0].Updates != 2 || unseen[0].Title != r.Title {
		t.Fatalf("unseen %+v", unseen)
	}
	got := apitest.Decode[struct {
		Issue struct {
			State string `json:"state"`
		} `json:"issue"`
		Updates []struct {
			Kind, Author, Text string
			Seen               bool
		} `json:"updates"`
	}](t, f.Do("GET", "/api/gaps/"+r.ID, "", alice))
	if got.Issue.State != "closed" || len(got.Updates) != 2 || got.Updates[0].Text != "Fixed in the next release" || got.Updates[0].Author != "octo" || got.Updates[0].Seen {
		t.Fatalf("report %+v", got)
	}

	carol := f.Session("carol-0000", gapReviewers)
	wantCode(t, "a reviewer reads", f.Do("GET", "/api/gaps/"+r.ID, "", carol), http.StatusOK)
	wantCode(t, "a reviewer marks", f.Do("POST", "/api/gaps/"+r.ID+"/seen", "", carol), http.StatusNotFound)
	if n := len(apitest.Decode[[]gapUnseen](t, f.Do("GET", "/api/gaps/unseen", "", alice))); n != 1 {
		t.Fatalf("after the reviewer's read: %d unseen, want 1", n)
	}
	wantCode(t, "seen", f.Do("POST", "/api/gaps/"+r.ID+"/seen", "", alice), http.StatusNoContent)
	if n := len(apitest.Decode[[]gapUnseen](t, f.Do("GET", "/api/gaps/unseen", "", alice))); n != 0 {
		t.Fatalf("after seen: %d unseen", n)
	}
}
