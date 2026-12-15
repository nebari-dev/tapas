package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

type gapChatSummary struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Messages int    `json:"messages"`
}

type gapChatView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Messages []struct {
		ID    string           `json:"id"`
		Role  string           `json:"role"`
		Parts []map[string]any `json:"parts"`
	} `json:"messages"`
}

const gapChatHistory = `{"id":"` + chatConv + `","messages":[
	{"id":"m1","role":"user","parts":[{"type":"text","text":"Save my job\n\nFiles in my home folder:\n- chat-uploads/x/job.py"}]},
	{"id":"m2","role":"assistant","parts":[{"type":"reasoning","text":"think about TOKEN=abc"},{"type":"text","text":"It failed: permission denied"},{"type":"dynamic-tool","toolName":"bash","state":"output-available","input":{"cmd":"cat secrets.env"},"output":"KEY=hunter2"}]},
	{"id":"m3","role":"user","parts":[{"type":"text","text":"thanks"}]}]}`

func gapChatFixture(t *testing.T) *apitest.Fixture {
	t.Helper()
	f, bridges := chatFixtureOpts(t, func(o *apitest.Options) {
		o.GapReports, o.GapReviewers = true, []string{gapReviewers}
	})
	bridges[apitest.LocalAlice()].history = gapChatHistory
	return f
}

func sendWithChats(f *apitest.Fixture, c *http.Cookie, chats string) *httptest.ResponseRecorder {
	return f.Do("POST", "/api/gaps", strings.TrimSuffix(bugReport, "}")+`,"chats":`+chats+`}`, c)
}

// The reporter attaches the messages they chose; the report keeps a copy,
// which the team reads, and nothing else of the conversation.
func TestGapReportsKeepACopyOfTheChosenMessages(t *testing.T) {
	f := gapChatFixture(t)
	alice := f.LoginAlice()
	w := sendWithChats(f, alice, `[{"conversation":"`+chatConv+`","title":"Saving a job","messages":["m2"]},{"conversation":"`+chatConv+`","title":"All of it"}]`)
	wantCode(t, "report", w, http.StatusCreated)
	r := apitest.Decode[struct {
		ID    string           `json:"id"`
		Chats []gapChatSummary `json:"chats"`
	}](t, w)
	if len(r.Chats) != 2 || r.Chats[0].Title != "Saving a job" || r.Chats[0].Messages != 1 || r.Chats[1].Messages != 3 {
		t.Fatalf("chats %+v", r.Chats)
	}

	carol := f.Session("carol-0000", gapReviewers)
	w = f.Do("GET", "/api/gaps/"+r.ID+"/chats/"+r.Chats[0].ID, "", carol)
	wantCode(t, "reviewer reads the chat", w, http.StatusOK)
	got := apitest.Decode[gapChatView](t, w)
	if got.Title != "Saving a job" || len(got.Messages) != 1 || got.Messages[0].ID != "m2" || len(got.Messages[0].Parts) != 2 || got.Messages[0].Parts[1]["toolName"] != "bash" {
		t.Fatalf("chat %+v", got)
	}
	// Not chosen: other messages, the model's reasoning, and (unless asked
	// for) what a tool was given and gave back.
	for _, hidden := range []string{"thanks", "Save my job", "TOKEN=abc", "secrets.env", "hunter2"} {
		if strings.Contains(w.Body.String(), hidden) {
			t.Fatalf("%q reached the team: %s", hidden, w.Body)
		}
	}
	wantCode(t, "bob", f.Do("GET", "/api/gaps/"+r.ID+"/chats/"+r.Chats[0].ID, "", f.Session("bob-1")), http.StatusNotFound)

	evs, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range evs {
		found = found || (e.Action == "gap_report.read" && e.ObjectID == r.ID && strings.Contains(string(e.Detail), r.Chats[0].ID))
	}
	if !found {
		t.Fatal("the reviewer's read of the chat was not audited")
	}
}

// With tools, the reporter chose to share what the assistant's tools were
// given and gave back.
func TestGapReportsKeepToolOutputWhenTheReporterSharesIt(t *testing.T) {
	f := gapChatFixture(t)
	alice := f.LoginAlice()
	w := sendWithChats(f, alice, `[{"conversation":"`+chatConv+`","title":"t","messages":["m2"],"tools":true}]`)
	wantCode(t, "report", w, http.StatusCreated)
	id := apitest.Decode[gapReportView](t, w).ID
	chats := apitest.Decode[struct {
		Chats []gapChatSummary `json:"chats"`
	}](t, f.Do("GET", "/api/gaps/"+id, "", alice)).Chats
	w = f.Do("GET", "/api/gaps/"+id+"/chats/"+chats[0].ID, "", alice)
	if !strings.Contains(w.Body.String(), "hunter2") || strings.Contains(w.Body.String(), "TOKEN=abc") {
		t.Fatalf("chat %s", w.Body)
	}
}

// A person at the day's cap is told so before any chat is read.
func TestGapReportsCapIsCheckedBeforeChatsAreRead(t *testing.T) {
	f, bridges := chatFixtureOpts(t, func(o *apitest.Options) { o.GapReports = true })
	bridges[apitest.LocalAlice()].history = gapChatHistory
	alice := f.LoginAlice()
	for range 20 {
		wantCode(t, "report", f.Do("POST", "/api/gaps", bugReport, alice), http.StatusCreated)
	}
	before := len(bridges[apitest.LocalAlice()].requests())
	wantCode(t, "over the cap", sendWithChats(f, alice, `[{"conversation":"`+chatConv+`","title":"t"}]`), http.StatusTooManyRequests)
	if got := bridges[apitest.LocalAlice()].requests()[before:]; len(got) != 0 {
		t.Fatalf("the chat app was asked %v", got)
	}
}

// The files a person's message listed are named, but their address (which
// reads whoever opens it's own home) is not passed on.
func TestGapReportsChatsNameFilesWithoutTheirAddress(t *testing.T) {
	f := gapChatFixture(t)
	alice := f.LoginAlice()
	w := sendWithChats(f, alice, `[{"conversation":"`+chatConv+`","title":"t","messages":["m1"]}]`)
	wantCode(t, "report", w, http.StatusCreated)
	id := apitest.Decode[gapReportView](t, w).ID
	chats := apitest.Decode[struct {
		Chats []gapChatSummary `json:"chats"`
	}](t, f.Do("GET", "/api/gaps/"+id, "", alice)).Chats
	w = f.Do("GET", "/api/gaps/"+id+"/chats/"+chats[0].ID, "", alice)
	wantCode(t, "read", w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "job.py") || strings.Contains(w.Body.String(), "/api/files/raw") {
		t.Fatalf("chat %s", w.Body)
	}
}

func TestGapReportsRefuseChatsThatCannotBeCopied(t *testing.T) {
	f := gapChatFixture(t)
	alice := f.LoginAlice()
	for name, chats := range map[string]string{
		"a message not in it": `[{"conversation":"` + chatConv + `","title":"t","messages":["m9"]}]`,
		"not a conversation":  `[{"conversation":"../../etc","title":"t"}]`,
		"no title":            `[{"conversation":"` + chatConv + `","title":" "}]`,
		"four chats":          `[` + strings.Repeat(`{"conversation":"`+chatConv+`","title":"t"},`, 3) + `{"conversation":"` + chatConv + `","title":"t"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			wantCode(t, name, sendWithChats(f, alice, chats), http.StatusUnprocessableEntity)
		})
	}
	if list := apitest.Decode[[]gapReportView](t, f.Do("GET", "/api/gaps", "", alice)); len(list) != 0 {
		t.Fatalf("a refused report was stored: %+v", list)
	}
}

// Reports carry copies of chats, which no app's or job's token reads
// through the chat API; so no such token, a trusted agent's included,
// reads a report either.
func TestGapReportsAreNotReadWithAnAppsToken(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{GapReports: true})
	w := f.Do("POST", "/api/gaps", bugReport, f.alice)
	wantCode(t, "report", w, http.StatusCreated)
	id := apitest.Decode[gapReportView](t, w).ID
	refused := reasons.Msg(reasons.MsgGapNotForAppTokens)
	for _, trusted := range []bool{false, true} {
		if trusted {
			f.trust(f.alice, 1)
		}
		for _, path := range []string{"/api/gaps/status", "/api/gaps", "/api/gaps/" + id, "/api/gaps/" + id + "/chats/c1", "/api/gaps/" + id + "/files/f1"} {
			w := f.agent("GET", path, "")
			if w.Code != http.StatusForbidden || apitest.Decode[apitest.Problem](t, w).Title != refused {
				t.Errorf("GET %s with the agent's token (trusted: %v): %d %s", path, trusted, w.Code, w.Body)
			}
		}
	}
}
