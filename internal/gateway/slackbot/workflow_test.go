package slackbot_test

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/gateway/workflowrun"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// asks is a fixture where alice's installed workflow Trips, which runs again
// on an answer, asks bob questions.
type asks struct {
	*fixture
	job model.Job
}

func workflowAsks(t *testing.T) asks {
	t.Helper()
	f := newFixture(t, func(c *slackbot.Config) {
		c.Questions = &workflowrun.API{DB: c.DB, People: c.DB.People(store.IDRange{})}
	})
	f.api = map[string]string{"/conversations.open": `{"ok":true,"channel":{"id":"D0001"}}`}
	job, err := f.db.Jobs().CreateWith(ctx, model.Actor{Person: f.alice}, &model.Job{
		Namespace: "javo-apps", Name: "trips", Owner: f.alice,
		Spec: model.JobSpec{DisplayName: "Trips", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/trips/v1"}, Command: []string{"run"},
			Parameters: []model.JobParameter{{Name: "key", Type: "string"}, {Name: "answer", Type: "string"}}},
	}, store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-1", Version: 1, OnAnswer: true}})
	if err != nil {
		t.Fatal(err)
	}
	return asks{f, job}
}

func (a asks) ask(q model.Question) model.Question {
	a.t.Helper()
	q.JobID, q.Owner, q.AskedAs = a.job.ID, a.job.Owner, q.Person
	got, err := a.db.Questions().Ask(ctx, model.Actor{Person: a.alice}, q)
	if err != nil {
		a.t.Fatal(err)
	}
	// Nothing is sent before it was asked.
	if a.now.Before(got.CreatedAt) {
		a.now = got.CreatedAt
	}
	return got
}

func (a asks) question(id string) model.Question {
	a.t.Helper()
	q, err := a.db.Questions().Get(ctx, id)
	if err != nil {
		a.t.Fatal(err)
	}
	return q
}

// click presses action with value on the card ts-1, written by author.
func (a asks) click(user, author, action, value, words string) {
	a.t.Helper()
	b, _ := json.Marshal(map[string]any{
		"type": "block_actions", "team": map[string]any{"id": "T0001"}, "user": map[string]any{"id": user, "team_id": "T0001"},
		"channel": map[string]any{"id": "D0001"}, "message": map[string]any{"ts": "ts-1", "user": author},
		"actions": []any{map[string]any{"action_id": action, "value": value, "type": "button"}},
		"state":   map[string]any{"values": map[string]any{"flow_answer": map[string]any{"flow_answer": map[string]any{"value": words}}}},
	})
	a.press("payload="+url.QueryEscape(string(b)), nil)
}

// A workflow's question reaches the person it asks in Slack, once, and one
// press answers it: the workflow runs again with the choice, and the card
// says what they answered.
func TestAWorkflowsQuestionIsAnsweredInSlack(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	q := a.ask(model.Question{Person: a.bob, Text: "Approve <Dana> attending?", Context: "3 days.", Choices: []string{"Approve", "Deny"}, Key: "k-1", DueAt: time.Now().Add(time.Hour)})
	a.h.ShowQuestions(ctx)
	a.h.ShowQuestions(ctx)
	posts, _ := a.got()
	card := a.shown[0]
	if len(posts) != 1 || posts[0].Channel != "D0001" || posts[0].Thread != "" || !strings.Contains(posts[0].Text, "workflow Trips asks: Approve &lt;Dana&gt; attending?") ||
		!slices.Equal(card.Buttons, []string{"Approve flow_pick_0", "Deny flow_pick_1"}) || !strings.Contains(a.raw[0], "/questions/"+q.ID) || !strings.Contains(a.raw[0], "Answer by") {
		t.Fatalf("posted %+v, card %+v", posts, card)
	}
	if !strings.Contains(strings.Join(a.asked, "\n"), `"users":"U0002"`) {
		t.Fatalf("sent to %q, want bob's account", a.asked)
	}
	a.click("U0002", "U0BOT", "flow_pick_1", card.Values["flow_pick_1"], "")
	got := a.question(q.ID)
	if got.State != model.QuestionAnswered || got.Answer != "Deny" || got.WokeRun == "" || len(a.updates) != 1 || !strings.Contains(a.updates[0], "You answered: Deny") || len(a.changed[0].Buttons) != 0 {
		t.Fatalf("question %+v, card %q", got, a.updates)
	}
	run, err := a.db.Jobs().Run(ctx, got.WokeRun)
	if err != nil || run.Parameters["answer"] != "Deny" || run.Parameters["key"] != "k-1" {
		t.Fatalf("woke %+v, %v", run, err)
	}
	events, err := a.db.Audit().List(ctx, 1)
	if err != nil || events[0].Action != "job.question.answer" || events[0].Actor != a.bob || !strings.Contains(string(events[0].Detail), `"answered_in":"slack"`) {
		t.Fatalf("audited %+v, %v", events, err)
	}
	// A second press changes nothing.
	a.click("U0002", "U0BOT", "flow_pick_0", card.Values["flow_pick_0"], "")
	if got := a.question(q.ID); got.Answer != "Deny" {
		t.Fatalf("answered again: %+v", got)
	}
}

// Only the person asked answers, with a button the app made for that
// answer, on a message of the app's.
func TestAWorkflowsQuestionTakesNoOneElsesPress(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	q := a.ask(model.Question{Person: a.bob, Text: "Approve?", Choices: []string{"Approve", "Deny"}})
	a.h.ShowQuestions(ctx)
	v := a.shown[0].Values
	a.click("U0001", "U0BOT", "flow_pick_0", v["flow_pick_0"], "")  // alice, the workflow's owner
	a.click("U0009", "U0BOT", "flow_pick_0", v["flow_pick_0"], "")  // nobody the platform knows
	a.click("U0002", "U0002", "flow_pick_0", v["flow_pick_0"], "")  // a copy bob's agent posted
	a.click("U0002", "U0BOT", "flow_pick_0", v["flow_pick_1"], "")  // another button's value
	a.click("U0002", "U0BOT", "flow_pick_0", q.ID+".00", "")        // a made up stamp
	a.click("U0002", "U0BOT", "flow_send", v["flow_pick_0"], "yes") // another action
	if got := a.question(q.ID); got.State != model.QuestionOpen {
		t.Fatalf("answered: %+v", got)
	}
}

// A question with no choices is answered in words; nothing written is not an
// answer.
func TestAWorkflowsQuestionIsAnsweredInWords(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	q := a.ask(model.Question{Person: a.bob, Text: "Why not?"})
	a.h.ShowQuestions(ctx)
	send := a.shown[0].Values["flow_send"]
	a.click("U0002", "U0BOT", "flow_send", send, "  ")
	if got := a.question(q.ID); got.State != model.QuestionOpen || a.count("Write your answer first") != 1 {
		t.Fatalf("question %+v, posts %+v", got, a.posts)
	}
	a.click("U0002", "U0BOT", "flow_send", send, "Too <costly>.")
	if got := a.question(q.ID); got.Answer != "Too <costly>." || !strings.Contains(a.updates[0], "Too &lt;costly&gt;.") {
		t.Fatalf("question %+v, card %q", got, a.updates)
	}
}

// Choices too long for a button are shown whole.
func TestAWorkflowsLongChoicesAreShownWhole(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	long := strings.Repeat("very ", 18)
	a.ask(model.Question{Person: a.bob, Text: "Which?", Choices: []string{long + "good", long + "bad"}})
	a.h.ShowQuestions(ctx)
	if !strings.Contains(a.raw[0], long+"good") || !strings.Contains(a.raw[0], long+"bad") {
		t.Fatalf("posted %s", a.raw[0])
	}
}

// A question that ends elsewhere loses its buttons in Slack; one that ends
// before it was sent is not sent.
func TestAQuestionThatEndedElsewhereLosesItsButtons(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	browser := a.ask(model.Question{Person: a.bob, Text: "In the browser?"})
	late := a.ask(model.Question{Person: a.bob, Text: "In time?", DueAt: time.Now().Add(time.Hour)})
	a.h.ShowQuestions(ctx)
	bob := model.Actor{Person: a.bob}
	if _, err := a.db.Questions().Close(ctx, bob, browser.ID, a.bob, model.QuestionAnswered, "Yes, there", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := a.db.Questions().MarkOverdue(ctx, late.DueAt.Add(time.Second)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	early := a.ask(model.Question{Person: a.bob, Text: "Too late?"})
	if _, err := a.db.Questions().Close(ctx, bob, early.ID, a.bob, model.QuestionDeclined, "", ""); err != nil {
		t.Fatal(err)
	}
	a.h.ShowQuestions(ctx)
	a.h.ShowQuestions(ctx)
	all := strings.Join(a.updates, "\n")
	if posts, _ := a.got(); len(posts) != 2 || len(a.updates) != 2 || !strings.Contains(all, "You answered: Yes, there") || !strings.Contains(all, "not answered in time") {
		t.Fatalf("%d posts, cards %q", len(posts), a.updates)
	}
}

// Someone who has not connected Slack is not sent anything until they do,
// and what Slack fails is sent again later.
func TestAQuestionWaitsForSlack(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	p, err := a.db.People(store.IDRange{First: 200000, Last: 299999}).Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "u-carol", Username: "carol"})
	if err != nil {
		t.Fatal(err)
	}
	a.ask(model.Question{Person: p.Name, Text: "Ready?"})
	a.h.ShowQuestions(context.Background())
	if posts, _ := a.got(); len(posts) != 0 {
		t.Fatalf("posted %+v", posts)
	}
	a.connect(p.Name, "U0003")
	a.failing = map[string]int{"/chat.postMessage": 1}
	a.h.ShowQuestions(ctx)
	if posts, _ := a.got(); len(posts) != 0 {
		t.Fatalf("posted %+v while Slack failed", posts)
	}
	// However long Slack is down, the question is sent once it is back.
	for range 30 {
		a.now = a.now.Add(time.Hour + time.Minute)
		a.failing = map[string]int{"/chat.postMessage": 1}
		a.h.ShowQuestions(ctx)
	}
	a.failing = nil
	a.now = a.now.Add(time.Hour + time.Minute)
	a.h.ShowQuestions(ctx)
	a.h.ShowQuestions(ctx)
	if posts, _ := a.got(); len(posts) != 1 {
		t.Fatalf("posted %+v, want the question once", posts)
	}
}

// A question with a due date is reminded in Slack once, a day before it:
// who asks, as on its card, its words as plain text, the due date and the
// link; one answered is not.
func TestAQuestionIsRemindedInSlackBeforeItIsDue(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	due := time.Now().Add(72 * time.Hour)
	q := a.ask(model.Question{Person: a.bob, Text: "Approve <Dana>?", Choices: []string{"Approve", "Deny"}, DueAt: due})
	answered := a.ask(model.Question{Person: a.bob, Text: "Lunch?", DueAt: due})
	a.h.ShowQuestions(ctx)
	if _, err := a.db.Questions().Close(ctx, model.Actor{Person: a.bob}, answered.ID, a.bob, model.QuestionDeclined, "", ""); err != nil {
		t.Fatal(err)
	}
	a.now = due.Add(-24 * time.Hour)
	a.h.ShowQuestions(ctx)
	a.h.ShowQuestions(ctx)
	posts, _ := a.got()
	if len(posts) != 3 || posts[2].Channel != "D0001" || posts[2].Text != "Reminder: alice's workflow Trips asks: Approve &lt;Dana&gt;?" ||
		!strings.Contains(a.raw[2], "/questions/"+q.ID) || !strings.Contains(a.raw[2], `"text":"Due \u003c!date^`) || len(a.shown[2].Buttons) != 0 {
		t.Fatalf("posted %+v, last %s", posts, a.raw[len(a.raw)-1])
	}
}

// A run of a job whose owner asked to hear of its success tells them in
// Slack, once, with a link to the run.
func TestASucceededRunTellsItsOwnerInSlack(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	job, err := a.db.Jobs().Create(ctx, model.Actor{Person: a.alice}, &model.Job{
		Namespace: "javo-apps", Name: "nightly", Owner: a.alice,
		Spec: model.JobSpec{DisplayName: "Nightly <report>", Template: "lab", Engine: "command", Command: []string{"run"}, Notify: model.JobNotify{OnSuccess: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := a.db.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Trigger: "manual", Handle: "nightly-1", Outcome: model.RunOutcomeSucceeded, FinishTime: a.now})
	if err != nil {
		t.Fatal(err)
	}
	a.now = time.Now()
	a.h.ShowQuestions(ctx)
	a.h.ShowQuestions(ctx)
	posts, _ := a.got()
	if len(posts) != 1 || posts[0].Text != "Nightly &lt;report&gt; succeeded." || !strings.Contains(a.raw[0], "/jobs/nightly/runs/"+run.ID) {
		t.Fatalf("posted %+v", posts)
	}
	if !strings.Contains(strings.Join(a.asked, "\n"), `"users":"U0001"`) {
		t.Fatalf("sent to %q, want alice's account", a.asked)
	}
}

// A question whose card is posted already, by a gateway that stopped before
// it recorded the notice or by one of the version before, is not posted
// again: the first card stays the one that says how it ended.
func TestAQuestionWithACardIsNotPostedAgain(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	q := a.ask(model.Question{Person: a.bob, Text: "Approve?", Choices: []string{"Approve", "Deny"}})
	cards := a.db.SlackQuestions()
	if first, err := cards.ToPost(ctx, q.ID, a.now, time.Minute); err != nil || !first {
		t.Fatal(first, err)
	}
	// While the other gateway posts it, this one waits.
	a.h.ShowQuestions(ctx)
	if err := cards.Posted(ctx, store.SlackCard{Question: q.ID, Channel: "D0001", TS: "ts-first"}); err != nil {
		t.Fatal(err)
	}
	a.now = a.now.Add(2 * time.Minute)
	a.h.ShowQuestions(ctx)
	if posts, _ := a.got(); len(posts) != 0 {
		t.Fatalf("posted %+v, want no second card", posts)
	}
	if ns, err := a.db.Deliveries().ByEmail(0, 365*24*time.Hour).Next(ctx, "email", a.now.Add(time.Hour)); err != nil || len(ns) != 0 {
		t.Fatalf("still to send: %+v, %v", ns, err)
	}
	if _, err := a.db.Questions().Close(ctx, model.Actor{Person: a.bob}, q.ID, a.bob, model.QuestionDeclined, "", ""); err != nil {
		t.Fatal(err)
	}
	a.h.ShowQuestions(ctx)
	if len(a.updates) != 1 || !strings.Contains(a.updates[0], "ts-first") {
		t.Fatalf("the first card was not changed: %+v", a.updates)
	}
}

// What a notice says is private to its person: where Slack names any other
// conversation than their direct messages, nothing is sent.
func TestANoticeGoesToDirectMessagesOnly(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	a.ask(model.Question{Person: a.bob, Text: "Approve?"})
	for _, channel := range []string{"C0001", "G0001"} {
		a.api["/conversations.open"] = `{"ok":true,"channel":{"id":"` + channel + `"}}`
		a.now = a.now.Add(time.Hour)
		a.h.ShowQuestions(ctx)
	}
	if posts, _ := a.got(); len(posts) != 0 {
		t.Fatalf("posted %+v", posts)
	}
}

// fail has a new job of alice's for each name fail once.
func (a asks) fail(names ...string) {
	a.t.Helper()
	for _, name := range names {
		job, err := a.db.Jobs().Create(ctx, model.Actor{Person: a.alice}, &model.Job{
			Namespace: "javo-apps", Name: name, Owner: a.alice,
			Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"run"}},
		})
		if err != nil {
			a.t.Fatal(err)
		}
		if _, err := a.db.Jobs().RecordRun(ctx, model.Run{JobID: job.ID, Trigger: "manual", Handle: name + "-1", Outcome: model.RunOutcomeFailed, FinishTime: a.now}); err != nil {
			a.t.Fatal(err)
		}
	}
	// Nothing is sent before the platform learned of it.
	a.now = time.Now()
}

// How alice's runs ended comes as one message, and not at all once she
// switched it off; a question that waits for her answer still comes.
func TestRunNoticesComeTogetherAndCanBeSwitchedOff(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	a.fail("one", "two", "three")
	a.h.ShowQuestions(ctx)
	posts, _ := a.got()
	if len(posts) != 1 || posts[0].Channel != "D0001" || strings.Count(posts[0].Text, " failed.") != 3 || strings.Count(a.raw[0], "/runs/") != 3 {
		t.Fatalf("posted %+v, want one message of three", posts)
	}
	if err := a.db.People(store.IDRange{}).SetNoticeSettings(ctx, model.Actor{Person: a.alice}, a.alice, store.NoticeSettings{Mail: true}); err != nil {
		t.Fatal(err)
	}
	a.fail("four")
	a.ask(model.Question{Person: a.alice, Text: "Approve?"})
	a.h.ShowQuestions(ctx)
	if posts, _ := a.got(); len(posts) != 2 || !strings.Contains(posts[1].Text, "Approve?") {
		t.Fatalf("posted %+v, want the question only", posts)
	}
}

// A question never waits behind what is only for information, however much
// of that waits and however long already.
func TestAQuestionGoesBeforeRunNotices(t *testing.T) {
	t.Parallel()
	a := workflowAsks(t)
	var names []string
	for i := range 30 {
		names = append(names, "job-"+strconv.Itoa(i))
	}
	a.fail(names...)
	a.now = a.now.Add(time.Minute)
	a.ask(model.Question{Person: a.alice, Text: "Approve?"})
	a.h.ShowQuestions(ctx)
	if posts, _ := a.got(); len(posts) != 3 || !strings.Contains(posts[0].Text, "Approve?") {
		t.Fatalf("posted %d, first %+v, want the question first", len(posts), posts[0])
	}
}
