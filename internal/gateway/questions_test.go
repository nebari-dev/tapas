package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/workflowrun"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// asking is a gateway with alice's installed workflow copy talk (engine
// workflow, the answer trigger on), its run token and one run; bob and
// carol, signed in, each with a browser session; and alice's own
// read-write token.
type asking struct {
	*apitest.Fixture
	job                model.Job
	run                model.Run
	runTok, aliceToken string
	alice, bob, carol  string // their names
	aliceC, bobC       *http.Cookie
	carolC             *http.Cookie
}

func newAsking(t *testing.T) *asking { return newAskingWith(t, apitest.Options{}) }

// newAskingWith is newAsking on a gateway built with o.
func newAskingWith(t *testing.T, o apitest.Options) *asking {
	t.Helper()
	ctx := context.Background()
	o.People = []apitest.TestPerson{apitest.SignedIn("bob", time.Time{}), apitest.SignedIn("carol", time.Time{})}
	f := apitest.New(t, o, apitest.JobTemplateObj())
	aliceC := f.LoginAlice()
	alice := apitest.LocalAlice()
	job, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: alice}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "talk", Owner: alice,
		Spec: model.JobSpec{DisplayName: "Talk", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/talk/v1"}, Command: []string{"run"}},
	}, store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-1", Version: 1, OnAnswer: true, AskOthers: true}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.Db.Jobs().RequestRun(ctx, model.Actor{Person: alice}, job.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	mint := func(tk token.Token) string {
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, tk)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	bob, carol := apitest.PersonID("bob"), apitest.PersonID("carol")
	return &asking{
		Fixture: f, job: job, run: run,
		runTok:     mint(token.Token{Name: "talk.job-connectors", Owner: alice, Scope: token.ScopeConnectors, Job: job.ID}),
		aliceToken: mint(token.Token{Name: "laptop", Owner: alice, Scope: token.ScopeReadWrite}),
		alice:      alice, bob: bob, carol: carol,
		aliceC: aliceC, bobC: f.Session(bob), carolC: f.Session(carol),
	}
}

// ask is POST /api/run/questions with the run token, naming the run.
func (a *asking) ask(body string) (int, workflowrun.RunQuestion, string) {
	a.T.Helper()
	w := a.Bearer("POST", "/api/run/questions", body, a.runTok, nil, "Tapas-Run", a.run.ID)
	var q workflowrun.RunQuestion
	_ = json.Unmarshal(w.Body.Bytes(), &q)
	return w.Code, q, w.Body.String()
}

func TestARunAsksAPersonWhoAnswersOnTheirPage(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	due := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	code, q, body := a.ask(`{"person":"bob","question":"What is your view on the release date?","context":"Alice wants Friday.","choices":["Friday","Monday"],"dueAt":"` + due.Format(time.RFC3339) + `","key":"talk:view:bob"}`)
	if code != http.StatusCreated || q.State != model.QuestionOpen || q.Person != "bob" || q.Key != "talk:view:bob" || q.DueAt == nil || !q.DueAt.Equal(due) {
		t.Fatalf("ask: %d %s", code, body)
	}
	// The run learns bob's display name, to address him, and nothing else
	// of him: not his identity name or email.
	if q.PersonName != "Bob" {
		t.Errorf("personName = %q, want Bob", q.PersonName)
	}
	for _, leak := range []string{a.bob, "bob@example.com"} {
		if strings.Contains(body, leak) {
			t.Errorf("the run's answer holds %q: %s", leak, body)
		}
	}
	if _, owner, _ := a.ask(`{"person":"owner","question":"And you?"}`); owner.PersonName != "alice" {
		t.Errorf("the owner's personName = %q, want alice (no display name: the username)", owner.PersonName)
	}

	// Bob sees it, with the workflow's and its owner's names.
	list := apitest.Decode[struct{ Items []workflowrun.PersonQuestion }](t, a.Do("GET", "/api/questions", "", a.bobC))
	if len(list.Items) != 1 || list.Items[0].ID != q.ID || list.Items[0].Workflow != "Talk" || list.Items[0].Owner != "alice" || list.Items[0].OwnerIsYou ||
		len(list.Items[0].Choices) != 2 || list.Items[0].Context != "Alice wants Friday." {
		t.Fatalf("bob's questions: %+v", list.Items)
	}
	// Carol does not, and cannot read or answer it.
	if got := apitest.Decode[struct{ Items []workflowrun.PersonQuestion }](t, a.Do("GET", "/api/questions", "", a.carolC)); len(got.Items) != 0 {
		t.Errorf("carol's questions: %+v", got.Items)
	}
	for _, w := range []int{
		a.Do("GET", "/api/questions/"+q.ID, "", a.carolC).Code,
		a.Do("POST", "/api/questions/"+q.ID+"/answer", `{"answer":"Monday"}`, a.carolC).Code,
		a.Do("POST", "/api/questions/"+q.ID+"/decline", "", a.carolC).Code,
	} {
		if w != http.StatusNotFound {
			t.Errorf("carol on bob's question: %d, want 404", w)
		}
	}

	w := a.Do("POST", "/api/questions/"+q.ID+"/answer", `{"answer":"Monday, after the review."}`, a.bobC)
	if w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	if w := a.Do("POST", "/api/questions/"+q.ID+"/decline", "", a.bobC); w.Code != http.StatusConflict {
		t.Errorf("declining an answered question: %d, want 409", w.Code)
	}
	got := apitest.Decode[workflowrun.RunQuestion](t, a.Bearer("GET", "/api/run/questions/"+q.ID, "", a.runTok, nil, "Tapas-Run", a.run.ID))
	if got.State != model.QuestionAnswered || got.Answer != "Monday, after the review." || got.AnsweredAt == nil {
		t.Errorf("the run reads %+v", got)
	}
	if list := apitest.Decode[struct{ Items []workflowrun.PersonQuestion }](t, a.Do("GET", "/api/questions", "", a.bobC)); len(list.Items) != 0 {
		t.Errorf("still waiting on bob: %+v", list.Items)
	}
}

// Only a workflow's run token asks, and only the person, in their browser,
// reads and answers: every token is refused there, their own included.
func TestOnlyARunAsksAndOnlyThePersonsBrowserAnswers(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	_, q, _ := a.ask(`{"person":"owner","question":"Did the sync run?"}`)
	if q.ID == "" {
		t.Fatal("the run could not ask its owner")
	}
	runOnly := reasons.Msg(reasons.MsgRunTokenOnly)
	if w := a.Bearer("POST", "/api/run/questions", `{"person":"bob","question":"Hi?"}`, a.aliceToken, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), runOnly) {
		t.Errorf("alice's own token asks: %d %s", w.Code, w.Body)
	}
	if w := a.Do("POST", "/api/run/questions", `{"person":"bob","question":"Hi?"}`, a.aliceC); w.Code != http.StatusForbidden {
		t.Errorf("alice's browser asks: %d %s", w.Code, w.Body)
	}
	sessionOnly := reasons.Msg(reasons.MsgQuestionsSessionOnly)
	for _, path := range []string{"/api/questions", "/api/questions/" + q.ID} {
		if w := a.Bearer("GET", path, "", a.aliceToken, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), sessionOnly) {
			t.Errorf("alice's token reads %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := a.Bearer("POST", "/api/questions/"+q.ID+"/answer", `{"answer":"yes"}`, a.aliceToken, nil); w.Code != http.StatusForbidden {
		t.Errorf("alice's token answers: %d %s", w.Code, w.Body)
	}
	if w := a.Bearer("GET", "/api/questions", "", a.runTok, nil); w.Code != http.StatusForbidden {
		t.Errorf("the run token reads alice's questions: %d %s", w.Code, w.Body)
	}
	// The owner's question waits on alice, as her own.
	list := apitest.Decode[struct{ Items []workflowrun.PersonQuestion }](t, a.Do("GET", "/api/questions", "", a.aliceC))
	if len(list.Items) != 1 || !list.Items[0].OwnerIsYou {
		t.Errorf("alice's questions: %+v", list.Items)
	}
}

func TestAskRefusesWhatItCannotAsk(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	soon := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, tc := range []struct {
		name, body string
		want       int
		wantText   string
	}{
		{"nobody of that name", `{"person":"mallory","question":"Hi?"}`, http.StatusUnprocessableEntity, "Nobody who may use this platform has that username"},
		{"an email, not a username", `{"person":"bob@example.com","question":"Hi?"}`, http.StatusUnprocessableEntity, "Nobody who may use this platform has that username"},
		{"a due date gone", `{"person":"bob","question":"Hi?","dueAt":"2020-01-01T00:00:00Z"}`, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgQuestionDueInvalid)},
		{"a due date too far", `{"person":"bob","question":"Hi?","dueAt":"2099-01-01T00:00:00Z"}`, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgQuestionDueInvalid)},
		{"two lines", `{"person":"bob","question":"Hi?\nThere","dueAt":"` + soon + `"}`, http.StatusUnprocessableEntity, "must be one line"},
		{"hidden text", `{"person":"bob","question":"Pick ‮A"}`, http.StatusUnprocessableEntity, "visible text"},
		{"a choice twice", `{"person":"bob","question":"Hi?","choices":["a","a"]}`, http.StatusUnprocessableEntity, "more than once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, body := a.ask(tc.body)
			if code != tc.want || !strings.Contains(body, tc.wantText) {
				t.Errorf("%d %s; want %d %q", code, body, tc.want, tc.wantText)
			}
		})
	}
	// A run header naming a run of no job of this token is refused.
	other, err := a.Db.Jobs().CreateWith(context.Background(), model.Actor{Person: a.alice}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "other", Owner: a.alice,
		Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"python", "x.py"}},
	}, store.JobExtras{})
	if err != nil {
		t.Fatal(err)
	}
	otherRun, err := a.Db.Jobs().RequestRun(context.Background(), model.Actor{Person: a.alice}, other.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := a.Bearer("POST", "/api/run/questions", `{"person":"bob","question":"Hi?"}`, a.runTok, nil, "Tapas-Run", otherRun.ID); w.Code != http.StatusForbidden {
		t.Errorf("naming another job's run: %d %s", w.Code, w.Body)
	}
}

// One copy asks at most AskLimit.Burst questions at once; then it is told
// to wait, with Retry-After.
func TestAskingIsRateLimitedPerWorkflow(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	for i := range workflowrun.AskLimit.Burst + 1 {
		to := "bob"
		if i%2 == 1 {
			to = "carol"
		}
		w := a.Bearer("POST", "/api/run/questions", `{"person":"`+to+`","question":"Question?"}`, a.runTok, nil)
		switch {
		case i < store.MaxOpenQuestionsPerPerson*2 && i < workflowrun.AskLimit.Burst && w.Code != http.StatusCreated:
			t.Fatalf("ask %d: %d %s", i, w.Code, w.Body)
		case i == workflowrun.AskLimit.Burst && (w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == ""):
			t.Fatalf("ask past the burst: %d %s", w.Code, w.Body)
		}
	}
}

// An installed copy runs someone else's code: unless its version declares
// access.askPeople it asks only its owner. A job that is no workflow, a
// call list or not, asks nobody.
func TestACopyAsksOthersOnlyWhenItsVersionSaysSo(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	ctx := context.Background()
	copyJob, err := a.Db.Jobs().CreateWith(ctx, model.Actor{Person: a.alice}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "quiet", Owner: a.alice,
		Spec: model.JobSpec{Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/quiet/v1"}, Command: []string{"run"}},
	}, store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-2", Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	copyTok, _, err := a.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{Name: "quiet.job-connectors", Owner: a.alice, Scope: token.ScopeConnectors, Job: copyJob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if w := a.Bearer("POST", "/api/run/questions", `{"person":"bob","question":"Hi?"}`, copyTok, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "asks only its owner") {
		t.Errorf("asking bob: %d %s", w.Code, w.Body)
	}
	if w := a.Bearer("POST", "/api/run/questions", `{"person":"owner","question":"Hi?"}`, copyTok, nil); w.Code != http.StatusCreated {
		t.Errorf("asking its owner: %d %s", w.Code, w.Body)
	}
	cmd, err := a.Db.Jobs().CreateWith(ctx, model.Actor{Person: a.alice}, &model.Job{
		Namespace: gatewaytest.Namespace, Name: "nightly", Owner: a.alice,
		Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"python", "x.py"}},
	}, store.JobExtras{Connectors: &model.JobConnectors{Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: "c-1", ConnectorURL: "https://mcp.example/fake", Mode: "read"}}, Plan: "p-1", ApprovedBy: a.alice, ApprovedAt: time.Now(), OwnerEmail: "alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	text, _, err := a.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{Name: "nightly.job-connectors", Owner: a.alice, Scope: token.ScopeConnectors, Job: cmd.ID})
	if err != nil {
		t.Fatal(err)
	}
	if w := a.Bearer("POST", "/api/run/questions", `{"person":"owner","question":"Hi?"}`, text, nil); w.Code != http.StatusForbidden {
		t.Errorf("a command job's run token asks: %d %s", w.Code, w.Body)
	}
}

// What a workflow keeps is its owner's to read in the browser: no token,
// their own included, and nobody else.
func TestAWorkflowsStateIsReadByItsOwnerInTheBrowser(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	if w := a.Bearer("PUT", "/api/run/state/talk", `{"value":{"phase":"views"}}`, a.runTok, nil); w.Code != http.StatusOK {
		t.Fatalf("state_set: %d %s", w.Code, w.Body)
	}
	w := a.Do("GET", "/api/jobs/talk/state", "", a.aliceC)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"phase":"views"`) {
		t.Errorf("alice's browser: %d %s", w.Code, w.Body)
	}
	if w := a.Bearer("GET", "/api/jobs/talk/state", "", a.aliceToken, nil); w.Code != http.StatusForbidden {
		t.Errorf("alice's token: %d %s", w.Code, w.Body)
	}
	if w := a.Do("GET", "/api/jobs/talk/state", "", a.bobC); w.Code != http.StatusNotFound {
		t.Errorf("bob's browser: %d %s", w.Code, w.Body)
	}
}

// A run tells a person something they read among their recent activity:
// one line and a link inside the platform, nothing to answer. The same
// people may be told as asked, only in the browser are notices read, and
// the run learns the person's display name only.
func TestARunTellsAPersonSomething(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	w := a.Bearer("POST", "/api/run/notices", `{"person":"bob","text":"The talk has ended. Both accepted the next steps.","link":"/files/Workflows/talk"}`, a.runTok, nil, "Tapas-Run", a.run.ID)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"personName":"Bob"`) || strings.Contains(w.Body.String(), "bob@example.com") {
		t.Fatalf("tell bob: %d %s", w.Code, w.Body)
	}
	type notice struct {
		Workflow, Owner, Text, Link string
		OwnerIsYou                  bool
	}
	got := apitest.Decode[struct{ Items []notice }](t, a.Do("GET", "/api/notices", "", a.bobC))
	if len(got.Items) != 1 || got.Items[0].Workflow != "Talk" || got.Items[0].Owner != "alice" || got.Items[0].Link != "/files/Workflows/talk" {
		t.Fatalf("bob's notices %+v", got.Items)
	}
	if list := apitest.Decode[struct{ Items []workflowrun.PersonQuestion }](t, a.Do("GET", "/api/questions", "", a.bobC)); len(list.Items) != 0 {
		t.Errorf("a notice waits on bob: %+v", list.Items)
	}
	if got := apitest.Decode[struct{ Items []notice }](t, a.Do("GET", "/api/notices", "", a.carolC)); len(got.Items) != 0 {
		t.Errorf("carol's notices %+v", got.Items)
	}
	if w := a.Bearer("GET", "/api/notices", "", a.aliceToken, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token reads notices: %d", w.Code)
	}
	for _, body := range []string{
		`{"person":"bob","text":"See https://evil.example","link":"https://evil.example/"}`,
		`{"person":"bob","text":"two\nlines"}`,
		`{"person":"mallory","text":"Hi"}`,
	} {
		if w := a.Bearer("POST", "/api/run/notices", body, a.runTok, nil); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := a.Bearer("POST", "/api/run/notices", `{"person":"bob","text":"Hi"}`, a.aliceToken, nil); w.Code != http.StatusForbidden {
		t.Errorf("alice's own token tells: %d", w.Code)
	}
}

// A run sets the one line people see for it; the last write wins, and the
// run's view carries it. Only a run names its own run.
func TestARunSetsItsResult(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	for _, text := range []string{"Asked both for their views.", "Both accepted the next steps."} {
		if w := a.Bearer("PUT", "/api/run/result", `{"text":"`+text+`"}`, a.runTok, nil, "Tapas-Run", a.run.ID); w.Code != http.StatusOK {
			t.Fatalf("set result: %d %s", w.Code, w.Body)
		}
	}
	w := a.Do("GET", "/api/jobs/talk", "", a.aliceC)
	if !strings.Contains(w.Body.String(), `"result":"Both accepted the next steps."`) {
		t.Errorf("the job's runs: %s", w.Body)
	}
	for what, w := range map[string]*httptest.ResponseRecorder{
		"no run named":     a.Bearer("PUT", "/api/run/result", `{"text":"x"}`, a.runTok, nil),
		"two lines":        a.Bearer("PUT", "/api/run/result", `{"text":"a\nb"}`, a.runTok, nil, "Tapas-Run", a.run.ID),
		"a person's token": a.Bearer("PUT", "/api/run/result", `{"text":"x"}`, a.aliceToken, nil, "Tapas-Run", a.run.ID),
	} {
		if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
}

// A person chooses what they are told and where, in the browser only, and
// only for themselves.
func TestAPersonChoosesWhatTheyAreTold(t *testing.T) {
	t.Parallel()
	a := newAsking(t)
	is := func(want workflowrun.NoticeSettings, c *http.Cookie) {
		t.Helper()
		if got := apitest.Decode[workflowrun.NoticeSettings](t, a.Do("GET", "/api/notices/settings", "", c)); got != want {
			t.Errorf("settings %+v, want %+v", got, want)
		}
	}
	is(workflowrun.NoticeSettings{Mail: true, SlackRuns: true}, a.bobC)
	if w := a.Do("PUT", "/api/notices/settings", `{"mail":true,"slackRuns":false}`, a.bobC); w.Code != http.StatusOK {
		t.Fatalf("switch off: %d %s", w.Code, w.Body)
	}
	is(workflowrun.NoticeSettings{Mail: true}, a.bobC)
	is(workflowrun.NoticeSettings{Mail: true, SlackRuns: true}, a.carolC)
	for _, method := range []string{"GET", "PUT"} {
		if w := a.Bearer(method, "/api/notices/settings", `{"mail":false,"slackRuns":false}`, a.aliceToken, nil); w.Code != http.StatusForbidden {
			t.Errorf("a token may %s it: %d", method, w.Code)
		}
	}
}
