package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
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
	{"id":"m2","role":"assistant","parts":[{"type":"text","text":"It failed: permission denied"},{"type":"dynamic-tool","toolName":"bash","state":"output-available","input":{"cmd":"ls"},"output":"denied"}]},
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
	if got.Title != "Saving a job" || len(got.Messages) != 1 || got.Messages[0].ID != "m2" || len(got.Messages[0].Parts) != 2 {
		t.Fatalf("chat %+v", got)
	}
	if strings.Contains(w.Body.String(), "thanks") || strings.Contains(w.Body.String(), "Save my job") {
		t.Fatalf("messages not chosen reached the team: %s", w.Body)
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
