package gateway_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

type gapStatus struct {
	Enabled bool `json:"enabled"`
}

type gapReportView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Happened  string    `json:"happened"`
	Expected  string    `json:"expected"`
	Steps     string    `json:"steps"`
	Problem   string    `json:"problem"`
	Solution  string    `json:"solution"`
	Context   string    `json:"context"`
	CreatedAt time.Time `json:"createdAt"`
}

const bugReport = `{"kind":"bug","title":"Saving a job fails","happened":"An error toast","expected":"The job is saved","steps":"1. Open a job\n2. Save"}`

// gapFixture has Report a gap on and a clock that moves a second on each
// read, so reports sent one after the other have their own times.
func gapFixture(t *testing.T) *apitest.Fixture {
	t.Helper()
	var mu sync.Mutex
	at := time.Now()
	return apitest.New(t, apitest.Options{GapReports: true, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		at = at.Add(time.Second)
		return at
	}})
}

func TestGapReportsOffSaysSoAndRefusesReports(t *testing.T) {
	f := apitest.New(t, apitest.Options{})
	alice := f.Session(apitest.LocalAlice())
	w := f.Do("GET", "/api/gaps/status", "", alice)
	wantCode(t, "status", w, http.StatusOK)
	if apitest.Decode[gapStatus](t, w).Enabled {
		t.Fatal("status says on while gapReports.enabled is off")
	}
	wantCode(t, "report", f.Do("POST", "/api/gaps", bugReport, alice), http.StatusNotFound)
	w = f.Do("GET", "/api/gaps", "", alice)
	wantCode(t, "list", w, http.StatusNotFound)
	// No dead end: the refusal says who turns it on, and with what.
	if body := w.Body.String(); !strings.Contains(body, "platform admin") || !strings.Contains(body, "gapReports.enabled") {
		t.Fatalf("the refusal does not say how to turn it on: %s", body)
	}
}

func TestGapReportsAReporterSeesOnlyTheirOwn(t *testing.T) {
	f := gapFixture(t)
	alice := f.Session(apitest.LocalAlice())
	bob := f.Session("bob-0000")
	if !apitest.Decode[gapStatus](t, f.Do("GET", "/api/gaps/status", "", alice)).Enabled {
		t.Fatal("status says off while gapReports.enabled is on")
	}

	w := f.Do("POST", "/api/gaps", bugReport, alice)
	wantCode(t, "report", w, http.StatusCreated)
	made := apitest.Decode[gapReportView](t, w)
	if made.ID == "" || made.Kind != "bug" || made.Title != "Saving a job fails" || made.Steps != "1. Open a job\n2. Save" || made.CreatedAt.IsZero() {
		t.Fatalf("created %+v", made)
	}
	feature := `{"kind":"feature","title":"Export to CSV","problem":"I copy rows by hand","solution":"A CSV button"}`
	wantCode(t, "feature", f.Do("POST", "/api/gaps", feature, alice), http.StatusCreated)

	list := apitest.Decode[[]gapReportView](t, f.Do("GET", "/api/gaps", "", alice))
	if len(list) != 2 || list[0].Title != "Export to CSV" || list[1].ID != made.ID {
		t.Fatalf("alice's list, newest first: %+v", list)
	}
	got := apitest.Decode[gapReportView](t, f.Do("GET", "/api/gaps/"+made.ID, "", alice))
	if !got.CreatedAt.Equal(made.CreatedAt) {
		t.Fatalf("read back created at %v, created at %v", got.CreatedAt, made.CreatedAt)
	}
	got.CreatedAt = made.CreatedAt
	if got != made {
		t.Fatalf("get %+v, want %+v", got, made)
	}

	if list := apitest.Decode[[]gapReportView](t, f.Do("GET", "/api/gaps", "", bob)); len(list) != 0 {
		t.Fatalf("bob sees %+v", list)
	}
	wantCode(t, "bob reads alice's", f.Do("GET", "/api/gaps/"+made.ID, "", bob), http.StatusNotFound)
}

func TestGapReportsRefusesAReportMissingItsKindsFields(t *testing.T) {
	f := gapFixture(t)
	alice := f.Session(apitest.LocalAlice())
	long := strings.Repeat("x", 201)
	for name, body := range map[string]string{
		"unknown kind":          `{"kind":"idea","title":"t","problem":"p"}`,
		"no title":              `{"kind":"bug","title":"  ","happened":"h","expected":"e"}`,
		"title too long":        `{"kind":"bug","title":"` + long + `","happened":"h","expected":"e"}`,
		"bug without happened":  `{"kind":"bug","title":"t","expected":"e"}`,
		"bug without expected":  `{"kind":"bug","title":"t","happened":"h"}`,
		"bug with a feature's":  `{"kind":"bug","title":"t","happened":"h","expected":"e","problem":"p"}`,
		"feature without need":  `{"kind":"feature","title":"t","solution":"s"}`,
		"feature with a bug's":  `{"kind":"feature","title":"t","problem":"p","steps":"s"}`,
		"text over the maximum": `{"kind":"feature","title":"t","problem":"` + strings.Repeat("p", 10001) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			wantCode(t, name, f.Do("POST", "/api/gaps", body, alice), http.StatusUnprocessableEntity)
		})
	}
	if list := apitest.Decode[[]gapReportView](t, f.Do("GET", "/api/gaps", "", alice)); len(list) != 0 {
		t.Fatalf("a refused report was stored: %+v", list)
	}
}

// Reporting is the person's own act in the browser: no API token files one.
func TestGapReportsAreFiledInTheBrowserOnly(t *testing.T) {
	f := gapFixture(t)
	alice := f.LoginAlice()
	tok := f.NewToken(alice, `{"name":"t","scope":"read-write"}`)
	wantCode(t, "token", f.Bearer("POST", "/api/gaps", bugReport, tok.Token, nil), http.StatusForbidden)
}

func TestGapReportsLimitsHowManyAPersonFilesADay(t *testing.T) {
	f := gapFixture(t)
	alice := f.Session(apitest.LocalAlice())
	for range 20 {
		wantCode(t, "report", f.Do("POST", "/api/gaps", bugReport, alice), http.StatusCreated)
	}
	wantCode(t, "one too many", f.Do("POST", "/api/gaps", bugReport, alice), http.StatusTooManyRequests)
	wantCode(t, "bob still may", f.Do("POST", "/api/gaps", bugReport, f.Session("bob-0000")), http.StatusCreated)
}
