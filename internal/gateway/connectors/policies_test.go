package connectors_test

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

const greenhouseRule = `package tapas.rules.greenhouse

# METADATA
# title: Only recruiting uses Greenhouse
# description: Greenhouse holds candidates' data, so only the recruiting group may use it.
deny contains rego.metadata.rule() if {
	input.where.connector == "greenhouse"
	not "recruiting" in input.who.groups
}
`

const emailRule = `package tapas.rules.email

send := {"send_email", "send_draft"}

# METADATA
# title: Email sends need approval
# description: An email leaves the company, so a person approves each send.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in send
	not input.approval
}
`

type policySet struct {
	Revision string
	Files    []struct{ Name, Source string }
	Rules    []struct {
		ID, Package, Effect, Title, Description, File, Source string
		Line                                                  int
		Connectors, Tools                                     []string
		Conditions                                            []struct{ Text, Rego string }
	}
	Failed *struct{ Revision, Error string }
}

type policyDecision struct {
	Effect, Reason, Revision string
	Rules                    []struct{ ID, Title string }
}

func policyFixture(t *testing.T) *apitest.Fixture {
	t.Helper()
	dir := t.TempDir()
	for name, src := range map[string]string{"greenhouse.rego": greenhouseRule, "email.rego": emailRule} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return apitest.New(t, apitest.Options{Connectors: true, ConnectorRules: dir, PublicURL: "https://tapas.example.org"})
}

func TestOnlyAdminsSeeOrTryThePolicy(t *testing.T) {
	t.Parallel()
	f := policyFixture(t)
	member := f.Session(apitest.MemberID)
	if w := f.Do("GET", "/api/admin/connector-policies", "", member); w.Code != http.StatusForbidden {
		t.Errorf("list by a member: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/admin/connector-policies/evaluate", `{"connector":"gmail","tool":"send_email"}`, member); w.Code != http.StatusForbidden {
		t.Errorf("try by a member: %d %s", w.Code, w.Body)
	}
	off := fixture(t, false)
	admin := off.Session(apitest.AdminID, "javo-admins")
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/admin/connector-policies", ""},
		{"POST", "/api/admin/connector-policies/evaluate", `{"connector":"gmail","tool":"send_email"}`},
	} {
		w := off.Do(r.method, r.path, r.body, admin)
		if w.Code != http.StatusConflict || apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorsOff) {
			t.Errorf("%s %s while off: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
}

func TestAdminReadsTheLoadedRules(t *testing.T) {
	t.Parallel()
	f := policyFixture(t)
	w := f.Do("GET", "/api/admin/connector-policies", "", f.Session(apitest.AdminID, "javo-admins"))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	rs := apitest.Decode[policySet](t, w)
	if rs.Revision == "" || rs.Failed != nil || len(rs.Files) != 2 || len(rs.Rules) != 2 {
		t.Fatalf("rule set = %+v", rs)
	}
	email := rs.Rules[0]
	if email.ID != "email.rego:8" || email.Effect != "require_approval" || len(email.Connectors) != 1 || email.Connectors[0] != "gmail" || len(email.Tools) != 2 ||
		len(email.Conditions) != 3 || email.Conditions[1].Text != "The tool is one of send_draft, send_email" || email.Source == "" {
		t.Errorf("email rule = %+v", email)
	}
	if gh := rs.Rules[1]; gh.Effect != "deny" || gh.Tools == nil || len(gh.Tools) != 0 {
		t.Errorf("greenhouse rule = %+v", gh)
	}
}

func TestAdminTriesACall(t *testing.T) {
	t.Parallel()
	f := policyFixture(t)
	admin := f.Session(apitest.AdminID, "javo-admins")
	for _, tc := range []struct {
		name, body, effect, rule string
	}{
		{"outside the group", `{"connector":"greenhouse","tool":"list_candidates","mode":"read"}`, "deny", "greenhouse.rego:6"},
		{"inside the group", `{"connector":"greenhouse","tool":"list_candidates","mode":"read","groups":["recruiting"]}`, "allow", ""},
		{"a held send", `{"connector":"gmail","tool":"send_email"}`, "require_approval", "email.rego:8"},
		{"an approved send", `{"connector":"gmail","tool":"send_email","approved":true}`, "allow", ""},
		{"no rule", `{"connector":"slack","tool":"post","arguments":{"text":"hi"}}`, "allow", ""},
	} {
		w := f.Do("POST", "/api/admin/connector-policies/evaluate", tc.body, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
		d := apitest.Decode[policyDecision](t, w)
		if d.Effect != tc.effect || d.Revision == "" {
			t.Errorf("%s: %+v", tc.name, d)
		}
		switch {
		case tc.rule == "" && len(d.Rules) != 0:
			t.Errorf("%s: rules %+v", tc.name, d.Rules)
		case tc.rule != "" && (len(d.Rules) != 1 || d.Rules[0].ID != tc.rule || d.Reason == ""):
			t.Errorf("%s: %+v", tc.name, d)
		}
	}
	if w := f.Do("POST", "/api/admin/connector-policies/evaluate", `{"connector":"slack","tool":"post","arguments":[1]}`, admin); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("arguments not an object: %d %s", w.Code, w.Body)
	}
}

func TestAdminTracesACallThroughARule(t *testing.T) {
	t.Parallel()
	f := policyFixture(t)
	admin := f.Session(apitest.AdminID, "javo-admins")
	type traced struct {
		Effect string
		Trace  *struct {
			Rule   string
			Held   bool
			Checks []string
		}
	}
	for _, tc := range []struct {
		name, body, effect string
		held               bool
		checks             []string
	}{
		{"fires", `{"connector":"gmail","tool":"send_email","rule":"email.rego:8"}`, "require_approval", true, []string{"held", "held", "held"}},
		{"stops at the tool", `{"connector":"gmail","tool":"read_inbox","mode":"read","rule":"email.rego:8"}`, "allow", false, []string{"held", "failed", "skipped"}},
		{"stops at the approval", `{"connector":"gmail","tool":"send_email","approved":true,"rule":"email.rego:8"}`, "allow", false, []string{"held", "held", "failed"}},
	} {
		w := f.Do("POST", "/api/admin/connector-policies/evaluate", tc.body, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
		d := apitest.Decode[traced](t, w)
		if d.Effect != tc.effect || d.Trace == nil || d.Trace.Rule != "email.rego:8" || d.Trace.Held != tc.held || !reflect.DeepEqual(d.Trace.Checks, tc.checks) {
			t.Errorf("%s: %+v %+v", tc.name, d, d.Trace)
		}
	}
	if w := f.Do("POST", "/api/admin/connector-policies/evaluate", `{"connector":"gmail","tool":"x"}`, admin); strings.Contains(w.Body.String(), `"trace"`) {
		t.Errorf("a trace without a rule: %s", w.Body)
	}
	if w := f.Do("POST", "/api/admin/connector-policies/evaluate", `{"connector":"gmail","tool":"x","rule":"gone.rego:1"}`, admin); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("an unknown rule: %d %s", w.Code, w.Body)
	}
}

const jobsRule = `package tapas.rules.jobs

# METADATA
# title: Jobs are told apart from people
# description: A rule sees a job's call as a job's.
deny contains rego.metadata.rule() if {
	input.job.name == "impostor"
	input.agent.kind != "job"
}

granted contains t if {
	some c in input.grant.connectors
	c.connector == input.where.connector
	some t in c.tools
}

# METADATA
# title: Jobs call connectors on their schedule only
# description: A job's connector calls are allowed only in its scheduled runs.
deny contains rego.metadata.rule() if {
	input.job.name != ""
	input.run.trigger != "schedule"
}

# METADATA
# title: Jobs call only granted tools
# description: A job calls only the tools its owner granted it.
deny contains rego.metadata.rule() if {
	input.job.name != ""
	not input.where.tool in granted
}
`

// An admin tries a rule against a scheduled job's call: the input has the
// job, its run and its grant, and the call is a read that nobody can
// approve, as the broker checks a job's call.
func TestAdminTriesAJobsCall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, src := range map[string]string{"jobs.rego": jobsRule, "email.rego": emailRule} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := apitest.New(t, apitest.Options{Connectors: true, ConnectorRules: dir, PublicURL: "https://tapas.example.org"})
	admin := f.Session(apitest.AdminID, "javo-admins")
	for _, tc := range []struct {
		name, body, effect, rule string
	}{
		{"a scheduled run", `{"connector":"github","tool":"search_issues","job":{"name":"nightly-sync"}}`, "allow", ""},
		{"a job's call is a job's", `{"connector":"github","tool":"search_issues","job":{"name":"impostor"}}`, "allow", ""},
		{"a run started by hand", `{"connector":"github","tool":"search_issues","job":{"name":"nightly-sync","trigger":"manual"}}`, "deny", "jobs.rego:20"},
		{"a tool outside the grant", `{"connector":"github","tool":"get_me","job":{"name":"nightly-sync","grant":[{"connector":"github","tools":["search_issues"]}]}}`, "deny", "jobs.rego:28"},
		{"a tool in the grant", `{"connector":"github","tool":"get_me","job":{"name":"nightly-sync","grant":[{"connector":"github","tools":["get_me","search_issues"]}]}}`, "allow", ""},
		// Nobody can approve a job's call when it runs: held is denied.
		{"a held call", `{"connector":"gmail","tool":"send_email","job":{"name":"digest"}}`, "deny", "email.rego:8"},
	} {
		w := f.Do("POST", "/api/admin/connector-policies/evaluate", tc.body, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
		d := apitest.Decode[policyDecision](t, w)
		if d.Effect != tc.effect {
			t.Errorf("%s: %+v", tc.name, d)
		}
		switch {
		case tc.rule == "" && len(d.Rules) != 0:
			t.Errorf("%s: rules %+v", tc.name, d.Rules)
		case tc.rule != "" && (len(d.Rules) != 1 || d.Rules[0].ID != tc.rule || d.Reason == ""):
			t.Errorf("%s: %+v", tc.name, d)
		}
		if tc.name == "a held call" && !strings.Contains(d.Reason, reasons.Msg(reasons.MsgConnectorJobNeedsApproval)) {
			t.Errorf("%s: reason %q", tc.name, d.Reason)
		}
	}
	for _, body := range []string{
		`{"connector":"github","tool":"x","approved":true,"job":{"name":"j"}}`,
		`{"connector":"github","tool":"x","mode":"write","job":{"name":"j"}}`,
		`{"connector":"github","tool":"x","job":{"name":""}}`,
		`{"connector":"github","tool":"x","job":{"name":"j","trigger":"cron"}}`,
	} {
		if w := f.Do("POST", "/api/admin/connector-policies/evaluate", body, admin); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}
