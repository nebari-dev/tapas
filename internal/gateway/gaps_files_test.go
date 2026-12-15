package gateway_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

type gapFileView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
}

type gapReportWithFiles struct {
	gapReportView
	Files    []gapFileView `json:"files"`
	Reporter struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
	} `json:"reporter"`
}

const gapReviewers = "gap-team"

func screenshot(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func uploadShot(f *apitest.Fixture, c *http.Cookie, name, body string) *httptest.ResponseRecorder {
	return f.DoWith("PUT", "/api/gaps/files?name="+name, body, c, map[string]string{"Content-Type": "image/png", authn.RequestHeader: "1"})
}

func gapFilesFixture(t *testing.T) *apitest.Fixture {
	t.Helper()
	return apitest.New(t, apitest.Options{GapReports: true, GapReviewers: []string{gapReviewers}})
}

// alicesReport sends a bug with one screenshot as alice and returns it.
func alicesReport(t *testing.T, f *apitest.Fixture) gapReportWithFiles {
	t.Helper()
	alice := f.LoginAlice()
	res := uploadShot(f, alice, "screen.png", screenshot(t))
	wantCode(t, "upload", res, http.StatusCreated)
	up := apitest.Decode[gapFileView](t, res)
	if up.ID == "" || up.Name != "screen.png" || up.ContentType != "image/png" || up.Size == 0 {
		t.Fatalf("uploaded %+v", up)
	}
	w := f.Do("POST", "/api/gaps", strings.TrimSuffix(bugReport, "}")+`,"files":["`+up.ID+`"]}`, alice)
	wantCode(t, "report", w, http.StatusCreated)
	r := apitest.Decode[gapReportWithFiles](t, w)
	if len(r.Files) != 1 || r.Files[0] != up {
		t.Fatalf("report files %+v, want %+v", r.Files, up)
	}
	return r
}

func TestGapReportsCarryTheScreenshotsTheReporterAttached(t *testing.T) {
	f := gapFilesFixture(t)
	r := alicesReport(t, f)
	w := f.Do("GET", "/api/gaps/"+r.ID+"/files/"+r.Files[0].ID, "", f.Session(apitest.LocalAlice()))
	wantCode(t, "file", w, http.StatusOK)
	if w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("headers %v", w.Header())
	}
	if _, err := png.Decode(w.Body); err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
}

func TestGapReportsRefuseFilesThatAreNotTheReportersPictures(t *testing.T) {
	f := gapFilesFixture(t)
	alice, bob := f.Session(apitest.LocalAlice()), f.Session("bob-0000")
	wantCode(t, "a text file", uploadShot(f, alice, "notes.txt", "just text"), http.StatusUnprocessableEntity)
	bobs := apitest.Decode[gapFileView](t, uploadShot(f, bob, "bob.png", screenshot(t)))
	w := f.Do("POST", "/api/gaps", strings.TrimSuffix(bugReport, "}")+`,"files":["`+bobs.ID+`"]}`, alice)
	wantCode(t, "alice attaches bob's file", w, http.StatusUnprocessableEntity)
	if p := apitest.Decode[apitest.Problem](t, w); len(p.Errors) != 1 || p.Errors[0].Location != "body.files" {
		t.Fatalf("problem %+v", p)
	}
	tok := f.NewToken(f.LoginAlice(), `{"name":"t","scope":"read-write"}`)
	if w := f.Bearer("PUT", "/api/gaps/files?name=a.png", screenshot(t), tok.Token, nil, "Content-Type", "image/png"); w.Code != http.StatusForbidden {
		t.Fatalf("a token uploading: %d, want 403", w.Code)
	}
}

// The reporter, platform admins and the reviewer groups read a report and
// its files; each read by someone else is audited. Anyone else, and a
// reviewer's API token, is told it does not exist.
func TestGapReportsAreReadByTheReporterAndReviewersOnly(t *testing.T) {
	f := gapFilesFixture(t)
	r := alicesReport(t, f)
	file := "/api/gaps/" + r.ID + "/files/" + r.Files[0].ID
	carol := f.Session("carol-0000", gapReviewers)
	admin := f.Session("dave-0000", "javo-admins")
	bob := f.Session("bob-0000", "other")
	for name, c := range map[string]*http.Cookie{"reviewer": carol, "platform admin": admin} {
		w := f.Do("GET", "/api/gaps/"+r.ID, "", c)
		wantCode(t, name, w, http.StatusOK)
		if got := apitest.Decode[gapReportWithFiles](t, w); got.Title != r.Title || got.Reporter.Username != "alice" {
			t.Fatalf("%s read %+v", name, got)
		}
		wantCode(t, name+" file", f.Do("GET", file, "", c), http.StatusOK)
	}
	wantCode(t, "bob", f.Do("GET", "/api/gaps/"+r.ID, "", bob), http.StatusNotFound)
	wantCode(t, "bob's file", f.Do("GET", file, "", bob), http.StatusNotFound)
	if list := apitest.Decode[[]gapReportView](t, f.Do("GET", "/api/gaps", "", carol)); len(list) != 0 {
		t.Fatalf("a reviewer's own list holds %+v", list)
	}

	evs, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	reads := map[string]int{}
	for _, e := range evs {
		if e.Action == "gap_report.read" && e.ObjectID == r.ID {
			reads[e.Actor]++
		}
	}
	if len(reads) != 2 {
		t.Fatalf("reads audited by %v, want the reviewer and the admin once each", reads)
	}
}

// A reviewer reads others' reports in the browser only: their API token,
// which an agent may hold, reads none.
func TestGapReportsAreNotReadWithAReviewersToken(t *testing.T) {
	f := gapFilesFixture(t)
	bob := f.Session("bob-0000")
	w := f.Do("POST", "/api/gaps", bugReport, bob)
	wantCode(t, "bob's report", w, http.StatusCreated)
	id := apitest.Decode[gapReportView](t, w).ID
	tok := f.NewToken(f.LoginAlice(), `{"name":"t","scope":"read"}`)
	storetest.Exec(t, f.Db, "UPDATE people SET groups = ? WHERE username = ?", `["`+gapReviewers+`"]`, "alice")
	if w := f.Bearer("GET", "/api/gaps/"+id, "", tok.Token, nil); w.Code != http.StatusNotFound {
		t.Fatalf("a reviewer's token: %d %s, want 404", w.Code, w.Body)
	}
}

// A person with five pictures waiting is told so before their sixth is
// decoded: the bound on decoding, shared by everyone, is not spent on it.
func TestGapReportsRefuseASixthWaitingPictureBeforeDecodingIt(t *testing.T) {
	f := gapFilesFixture(t)
	alice := f.LoginAlice()
	for range 5 {
		wantCode(t, "upload", uploadShot(f, alice, "a.png", screenshot(t)), http.StatusCreated)
	}
	wantCode(t, "a sixth, not even a picture", uploadShot(f, alice, "notes.txt", "just text"), http.StatusTooManyRequests)
}

// A page of an app, on another host of the same site, gets the reviewer's
// cookie sent with an image or a script it loads: such a request reads no
// report and writes no audit row in the reviewer's name.
func TestGapReportsAreNotReadFromAnAppsPage(t *testing.T) {
	f := gapFilesFixture(t)
	r := alicesReport(t, f)
	carol := f.Session("carol-0000", gapReviewers)
	fromApp := map[string]string{"Sec-Fetch-Site": "same-site"}
	for _, path := range []string{"/api/gaps/" + r.ID, "/api/gaps/" + r.ID + "/files/" + r.Files[0].ID} {
		wantCode(t, path, f.DoWith("GET", path, "", carol, fromApp), http.StatusForbidden)
	}
	wantCode(t, "report without the UI's header", f.DoWith("GET", "/api/gaps/"+r.ID, "", carol, nil), http.StatusForbidden)
	wantCode(t, "picture as the UI loads it", f.DoWith("GET", "/api/gaps/"+r.ID+"/files/"+r.Files[0].ID, "", carol, map[string]string{"Sec-Fetch-Site": "same-origin"}), http.StatusOK)
	evs, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, e := range evs {
		if e.Action == "gap_report.read" {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads audited, want only the UI's", reads)
	}
}

// The form says where reports go, and a filed report links its issue.
func TestGapReportsSayWhereTheyAreFiled(t *testing.T) {
	f := apitest.New(t, apitest.Options{GapReports: true, GapRepository: "acme/feedback"})
	alice := f.LoginAlice()
	st := apitest.Decode[struct {
		Repository string `json:"repository"`
	}](t, f.Do("GET", "/api/gaps/status", "", alice))
	if st.Repository != "acme/feedback" {
		t.Fatalf("status names %q", st.Repository)
	}
	w := f.Do("POST", "/api/gaps", bugReport, alice)
	wantCode(t, "report", w, http.StatusCreated)
	id := apitest.Decode[gapReportView](t, w).ID
	if stored, err := f.Db.GapReports().Get(context.Background(), id); err != nil || stored.Repository != "acme/feedback" {
		t.Fatalf("stored with repository %q, %v; want the one the form named", stored.Repository, err)
	}
	if err := f.Db.GapReports().Issued(context.Background(), id, 7, "https://github.com/acme/feedback/issues/7"); err != nil {
		t.Fatal(err)
	}
	got := apitest.Decode[struct {
		Issue *struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		} `json:"issue"`
	}](t, f.Do("GET", "/api/gaps/"+id, "", alice))
	if got.Issue == nil || got.Issue.Number != 7 || got.Issue.URL != "https://github.com/acme/feedback/issues/7" {
		t.Fatalf("issue %+v", got.Issue)
	}
	list := apitest.Decode[[]struct {
		Issue *struct {
			Number int `json:"number"`
		} `json:"issue"`
	}](t, f.Do("GET", "/api/gaps", "", alice))
	if len(list) != 1 || list[0].Issue == nil || list[0].Issue.Number != 7 {
		t.Fatalf("list %+v", list)
	}
}
