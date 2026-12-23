package apps_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// staticSite is a template that serves one HTML file, as the shipped
// static-site does.
func staticSite() *model.Template {
	t := gatewaytest.Template("static-site", "static")
	t.Spec.FileExtensions = []string{".html"}
	return t
}

// quoted is s as a JSON string, for a param that is itself JSON.
func quoted(s string) string { return strconv.Quote(s) }

// planParams is the params of a stored plan, which PlanJSON leaves out.
type planParams struct {
	Planned struct {
		Params map[string]string `json:"params"`
	} `json:"planned"`
}

const page = "<!doctype html><h1>Sales</h1><script>alert(1)</script>"

// A create-app plan may carry the app's files. Proposing writes nothing,
// and says which files go where; approving writes them, as the person,
// into a new folder of their home and creates the app on them, audited as
// an upload and as a create.
func TestACreateAppPlanWithFilesWritesThemOnlyOnceApproved(t *testing.T) {
	t.Parallel()
	homes := apitest.NewMemHomes(nil)
	f := apitest.New(t, apitest.Options{Homes: homes}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	logo := []byte{0x89, 'P', 'N', 'G', 0, 1, 2}
	files, _ := json.Marshal(map[string]string{"index.html": page, "css/site.css": "h1{color:red}"})
	bin, _ := json.Marshal(map[string]string{"img/logo.png": base64.StdEncoding.EncodeToString(logo)})
	params := `{"template":"static-site","files":` + quoted(string(files)) + `,"filesBase64":` + quoted(string(bin)) + `}`
	w := f.Do("POST", "/api/plans", createPlan("Sales site", params), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	changes := map[string]string{}
	for _, c := range p.Planned.Changes {
		changes[c.Field] = c.To
	}
	if changes["folder"] != "deploys/sales-site" || changes["file"] != "deploys/sales-site/index.html" ||
		changes["files"] != "css/site.css (13 bytes), img/logo.png (7 bytes), index.html (54 bytes)" {
		t.Fatalf("changes %v", changes)
	}
	if got := homes.Under(apitest.PlanOwner, "deploys"); len(got) != 0 {
		t.Fatalf("proposing wrote %v", got)
	}
	if f.WorkspaceCount() != 0 {
		t.Fatal("proposing created the app")
	}

	w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice)
	if w.Code != http.StatusOK || apitest.Decode[apitest.PlanJSON](t, w).State != "applied" {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	got := homes.Under(apitest.PlanOwner, "deploys/sales-site")
	if len(got) != 3 || got["index.html"] != page || got["css/site.css"] != "h1{color:red}" || got["img/logo.png"] != string(logo) {
		t.Fatalf("written %q", got)
	}
	app := f.GetWorkspace(apitest.PlanOwner, "sales-site")
	if app == nil || app.Template != "static-site" || app.File != "deploys/sales-site/index.html" {
		t.Fatalf("created %+v", app)
	}
	evs, err := f.Db.Audit().List(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range evs {
		seen[e.Action] = e.Actor + " " + string(e.Detail)
	}
	if seen["file.upload"] != apitest.PlanOwner+` {"bytes":74}` || !strings.HasPrefix(seen["app.create"], apitest.PlanOwner) {
		t.Fatalf("audit %v", seen)
	}
}

// The files are checked when proposed: each path stays inside the app's
// folder, the content is what the param says, the entry is known, the
// folder is new, and there are no more files and bytes than a folder upload
// may hold. Nothing is stored for a refused proposal.
func TestACreateAppPlanChecksItsFiles(t *testing.T) {
	t.Parallel()
	one := func(path, content string) string {
		b, _ := json.Marshal(map[string]string{path: content})
		return `{"template":"static-site","files":` + quoted(string(b)) + `}`
	}
	for _, tc := range []struct {
		name, params, field, msg string
	}{
		{"files that are not an object", `{"template":"static-site","files":"[1]"}`, "body.files", reasons.Msg(reasons.MsgCreateAppFilesInvalid)},
		{"an absolute path", one("/etc/index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "/etc/index.html")},
		{"a path that climbs out", one("../index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "../index.html")},
		{"a path that climbs out and back", one("a/../index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "a/../index.html")},
		{"a dot path", one("./index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "./index.html")},
		{"an empty part", one("a//index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "a//index.html")},
		{"a backslash", one(`a\index.html`, page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, `a\index.html`)},
		{"a control character", one("a\nb.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "a\nb.html")},
		{"a character that reverses the text", one("gpj.‮index.html", page), "body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "gpj.‮index.html")},
		{"a name longer than a file system takes", one(strings.Repeat("a", 252)+".html", page), "body.files",
			reasons.Msg(reasons.MsgCreateAppFilePath, strings.Repeat("a", 252)+".html")},
		{"two names that differ only by case", `{"template":"static-site","files":` + quoted(`{"index.html":"x","Index.html":"y"}`) + `,"file":"index.html"}`,
			"body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "index.html")},
		{"a file where a folder is", `{"template":"static-site","files":` + quoted(`{"a":"x","a/index.html":"y"}`) + `}`,
			"body.files", reasons.Msg(reasons.MsgCreateAppFilePath, "a/index.html")},
		{"the same path twice", `{"template":"static-site","files":` + quoted(`{"index.html":"x"}`) + `,"filesBase64":` + quoted(`{"index.html":"eA=="}`) + `}`,
			"body.filesBase64", reasons.Msg(reasons.MsgCreateAppFilePath, "index.html")},
		{"content that is not base64", `{"template":"static-site","files":` + quoted(`{"index.html":"x"}`) + `,"filesBase64":` + quoted(`{"a.png":"%%"}`) + `}`,
			"body.filesBase64", reasons.Msg(reasons.MsgCreateAppFileNotBase64, "a.png")},
		{"no file at all", `{"template":"static-site","files":"{}"}`, "body.files", reasons.Msg(reasons.MsgCreateAppFilesInvalid)},
		{"an entry that is not one of them", `{"template":"static-site","file":"other.html","files":` + quoted(`{"index.html":"x"}`) + `}`,
			"body.file", reasons.Msg(reasons.MsgCreateAppEntryUnknown, "other.html")},
		{"two pages and no entry", `{"template":"static-site","files":` + quoted(`{"a.html":"x","b.html":"y"}`) + `}`,
			"body.file", reasons.Msg(reasons.MsgCreateAppEntryNeeded)},
		{"more files than an upload may hold", `{"template":"static-site","files":` + quoted(`{"a.html":"x","b.css":"y","c.css":"z"}`) + `,"file":"a.html"}`,
			"body.files", reasons.Msg(reasons.MsgUploadTooManyFiles, 2)},
		{"more bytes than an upload may hold", one("index.html", strings.Repeat("x", 65)), "body.files", reasons.Msg(reasons.MsgUploadTooLarge, "64 bytes")},
		{"a folder that is there", `{"template":"static-site","files":` + quoted(`{"index.html":"x"}`) + `}`,
			"body.files", reasons.Msg(reasons.MsgCreateAppFolderTaken, "deploys/sales-site")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			homes := apitest.NewMemHomes(map[string]string{apitest.PlanOwner + "/deploys/sales-site/notes.txt": "mine"})
			if tc.name != "a folder that is there" {
				homes = apitest.NewMemHomes(nil)
			}
			f := apitest.New(t, apitest.Options{Homes: homes, APILimits: config.APILimitsCfg{UploadBytes: 64, UploadFiles: 2}}, staticSite())
			alice := f.Session(apitest.PlanOwner)
			w := f.Do("POST", "/api/plans", createPlan("Sales site", tc.params), alice)
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("propose: %d %s", w.Code, w.Body)
			}
			if msg, ok := apitest.Decode[apitest.Problem](t, w).FieldMessage(tc.field); !ok || msg != tc.msg {
				t.Fatalf("errors %s, want %s: %q", w.Body, tc.field, tc.msg)
			}
			if list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", alice)); len(list) != 0 {
				t.Fatalf("plans stored: %+v", list)
			}
		})
	}
}

// What is written is what was shown: a plan whose files differ from the
// ones it pinned is refused on approval, and nothing is written or made.
func TestApprovingACreateAppPlanRefusesFilesChangedSinceProposed(t *testing.T) {
	t.Parallel()
	homes := apitest.NewMemHomes(nil)
	f := apitest.New(t, apitest.Options{Homes: homes}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales site", `{"template":"static-site","files":`+quoted(`{"index.html":"shown"}`)+`}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", alice))
	if len(list) != 1 {
		t.Fatalf("plans %+v", list)
	}
	ctx := context.Background()
	row, err := f.Db.Plans().Get(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(row.Body), `shown`) {
		t.Fatalf("body %s", row.Body)
	}
	// The same plan with other content under the pinned digest.
	row.ID = strings.Repeat("ab", 32)
	row.Body = json.RawMessage(strings.Replace(string(row.Body), "shown", "other", 1))
	if err := f.Db.Plans().Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	w = f.Do("POST", "/api/plans/"+row.ID+"/approve", "", alice)
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgCreateAppFilesChanged) {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got := homes.Under(apitest.PlanOwner, "deploys"); len(got) != 0 || f.WorkspaceCount() != 0 {
		t.Fatalf("written %v, apps %d", got, f.WorkspaceCount())
	}
}

// Approving never writes over what is there: a folder made since the plan
// was proposed fails the plan, keeps its files, and no app is created.
func TestApprovingACreateAppPlanKeepsAFolderMadeSince(t *testing.T) {
	t.Parallel()
	homes := apitest.NewMemHomes(nil)
	f := apitest.New(t, apitest.Options{Homes: homes}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales site", `{"template":"static-site","files":`+quoted(`{"index.html":"new"}`)+`}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	homes.Mu.Lock()
	homes.Files[apitest.PlanOwner+"/deploys/sales-site/index.html"] = "mine"
	homes.Mu.Unlock()
	w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice)
	if w.Code != http.StatusConflict {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got, _ := homes.Get(apitest.PlanOwner, "deploys/sales-site/index.html"); got != "mine" || f.WorkspaceCount() != 0 {
		t.Fatalf("file %q, apps %d", got, f.WorkspaceCount())
	}
}

// A create that fails once the files are written says where they are, so
// the person can use or delete them.
func TestACreateAppPlanThatFailsAfterWritingSaysWhereTheFilesAre(t *testing.T) {
	t.Parallel()
	homes := apitest.NewMemHomes(nil)
	f := apitest.New(t, apitest.Options{Homes: homes}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales site", `{"template":"static-site","files":`+quoted(`{"index.html":"new"}`)+`}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.PlanJSON](t, w)
	// Another create takes the name while the files are written.
	homes.AfterUnpack = func() {
		if w := f.Do("POST", "/api/workspaces", `{"displayName":"Sales site","template":"static-site","file":"other.html"}`, alice); w.Code != http.StatusCreated {
			t.Errorf("create: %d %s", w.Code, w.Body)
		}
	}
	w = f.Do("POST", "/api/plans/"+p.ID+"/approve", "", alice)
	want := reasons.Msg(reasons.MsgCreateAppFilesKept, "deploys/sales-site", reasons.Msg(reasons.MsgNameTakenByYou, "Sales site"))
	if w.Code != http.StatusUnprocessableEntity || apitest.Decode[apitest.Problem](t, w).Title != want {
		t.Fatalf("approve: %d %s, want %q", w.Code, w.Body, want)
	}
	if got := apitest.Decode[apitest.PlanJSON](t, f.Do("GET", "/api/plans/"+p.ID, "", alice)); got.State != "failed" || got.Error != want {
		t.Fatalf("plan %+v", got)
	}
	if got, _ := homes.Get(apitest.PlanOwner, "deploys/sales-site/index.html"); got != "new" {
		t.Fatalf("file %q", got)
	}
}

// Approving a plan whose person's home is still opening (its file pod
// starting) waits for it, instead of failing a plan that cannot be retried.
func TestApprovingACreateAppPlanWaitsForTheHomeToOpen(t *testing.T) {
	t.Parallel()
	var lists atomic.Int32
	homes := apitest.NewMemHomes(nil)
	// The proposal's listing answers; then the home is opening for two more
	// listings, and nothing can be written to it meanwhile.
	opening := func() bool { n := lists.Load(); return n >= 2 && n <= 3 }
	homes.BeforeList = func(context.Context, string) error {
		lists.Add(1)
		if opening() {
			return files.ErrHomeStarting
		}
		return nil
	}
	homes.BeforeUnpack = func() error {
		if lists.Load() < 4 {
			return files.ErrHomeStarting
		}
		return nil
	}
	f := apitest.New(t, apitest.Options{Homes: homes}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	w := f.Do("POST", "/api/plans", createPlan("Sales site", `{"template":"static-site","files":`+quoted(`{"index.html":"new"}`)+`}`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/plans/"+apitest.Decode[apitest.PlanJSON](t, w).ID+"/approve", "", alice); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got, _ := homes.Get(apitest.PlanOwner, "deploys/sales-site/index.html"); got != "new" || lists.Load() < 4 {
		t.Fatalf("file %q after %d listings", got, lists.Load())
	}
}

// The plan pins the files with what it shows: their folder, the entry in
// the home, the content and its digest.
func TestACreateAppPlanPinsItsFiles(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{Homes: apitest.NewMemHomes(nil), Limits: store.Limits{}}, staticSite())
	alice := f.Session(apitest.PlanOwner)
	// Text sent as base64 is still text: it is pinned, and shown, as text.
	script := base64.StdEncoding.EncodeToString([]byte("print('<b>')\n"))
	logo := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0})
	params := `{"template":"static-site","folder":"elsewhere","files":` + quoted(`{"index.html":"<h1>x</h1>"}`) +
		`,"filesBase64":` + quoted(`{"run.py":"`+script+`","logo.png":"`+logo+`"}`) + `}`
	w := f.Do("POST", "/api/plans", createPlan("Sales site", params), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[planParams](t, f.Do("GET", "/api/plans/"+apitest.Decode[apitest.PlanJSON](t, w).ID, "", alice)).Planned.Params
	if got["folder"] != "deploys/sales-site" || got["file"] != "deploys/sales-site/index.html" ||
		got["files"] != `{"index.html":"<h1>x</h1>","run.py":"print('<b>')\n"}` || got["filesBase64"] != `{"logo.png":"`+logo+`"}` ||
		len(got["filesDigest"]) != 64 {
		t.Fatalf("params %v", got)
	}
}
