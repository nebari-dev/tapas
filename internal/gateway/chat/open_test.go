package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/confine"
	"github.com/nebari-dev/javo/internal/workload"
)

const answered = "data: {\"type\":\"text-start\"}\n\ndata: {\"type\":\"text-delta\",\"delta\":\"Done.\"}\n\ndata: {\"type\":\"finish\"}\n\n"

// openFixture is a chat whose app handles requests with app, and the runs
// others read.
func openFixture(t *testing.T, app http.HandlerFunc) (*chat.API, context.Context) {
	t.Helper()
	a, alice := rejoinFixture(t, nil, nil)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	a.Client = srv.Client()
	a.Addr = func(context.Context, workload.Ref, int32) (string, error) {
		return strings.TrimPrefix(srv.URL, "http://"), nil
	}
	return a, alice
}

// A question whose answer others read goes to the route that holds the
// agent back, with its files, and is on record before it is sent. Once the
// agent asked for anything private, what follows in the conversation goes
// the ordinary way.
func TestAnOpenQuestionIsOnRecordBeforeItIsAsked(t *testing.T) {
	t.Parallel()
	var a *chat.API
	var paths, keys []string
	var firsts []bool
	a, alice := openFixture(t, func(w http.ResponseWriter, r *http.Request) {
		run, err := a.DB.OpenRuns().Get(context.Background(), conv)
		if err != nil || len(paths) == 0 && !run.Open(time.Now()) {
			t.Errorf("asked with the run %+v, %v", run, err)
		}
		var body chatbridge.SendBody
		_ = json.NewDecoder(r.Body).Decode(&body)
		firsts = append(firsts, body.First)
		paths, keys = append(paths, r.URL.Path), append(keys, r.Header.Get(chatbridge.KeyHeader))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, answered)
	})
	q := chat.Question{Text: "add this clip", Files: []string{"chat-uploads/" + conv + "/clip.mp4"}, Open: true}
	for range 2 {
		if got, err := a.Ask(alice, conv, q, chat.Watch{}); err != nil || got.Text != "Done." {
			t.Fatalf("%+v %v", got, err)
		}
		if err := a.DB.OpenRuns().PrivateRun(alice, conv, "Google Calendar", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(paths) != 2 || paths[0] != "/v1/open/"+conv+"/messages" || paths[1] != "/v1/conversations/"+conv+"/messages" {
		t.Errorf("asked at %q", paths)
	}
	if !slices.Equal(firsts, []bool{true, false}) {
		t.Errorf("no record of it: %v", firsts)
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Errorf("the bridge was given %q", keys)
	}
	if run, _ := a.DB.OpenRuns().Get(alice, conv); run.Open(time.Now()) {
		t.Error("asking again opened it again")
	}
}

// A chat app that cannot hold its agent back is asked nothing.
func TestAnAppThatCannotAnswerInTheOpenIsNotAsked(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]http.HandlerFunc{
		"older": http.NotFound,
		"no extension": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":"not-open","error":"x"}`)
		},
	} {
		a, alice := openFixture(t, answer)
		if _, err := a.Ask(alice, conv, chat.Question{Text: "hi", Open: true}, chat.Watch{}); !errors.Is(err, chat.ErrNotOpen) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A file that others are to read is the chat app's copy of it, from the
// folders of that answer.
func TestAFileForOthersIsTheChatAppsCopy(t *testing.T) {
	t.Parallel()
	var path string
	var body chatbridge.OpenFileBody
	a, alice := openFixture(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, "the copy")
	})
	a.Confine = confine.Apps{DB: a.DB}
	f, size, err := a.OpenShown(alice, conv, "chat-uploads/"+conv+"/a.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	if string(b) != "the copy" || size != 8 || path != "/v1/open/"+conv+"/file" || body.Path != "chat-uploads/"+conv+"/a.csv" || !slices.Contains(body.Folders, "chat-uploads/"+conv) {
		t.Errorf("%q, %d bytes, asked %s for %+v", b, size, path, body)
	}
}
