package chat_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/workload"
)

const conv = "0197b5a0-0000-8000-8000-000000000001"

// rejoinFixture is a chat whose app answers a conversation's messages with
// each of histories in turn, the last for good, and its stream with each of
// streams, "" being that nothing is written now.
func rejoinFixture(t *testing.T, histories, streams []string, change ...func(*model.App)) (*chat.API, context.Context) {
	t.Helper()
	next := func(from *[]string) string {
		if len(*from) == 0 {
			return ""
		}
		s := (*from)[0]
		if len(*from) > 1 {
			*from = (*from)[1:]
		}
		return s
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stream") || r.Method == http.MethodPost {
			s := next(&streams)
			if s == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, s)
			return
		}
		switch s := next(&histories); s {
		case "down":
			w.WriteHeader(http.StatusBadGateway)
		case "none":
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"code":"not-found","error":"x"}`)
		case "busy":
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"code":"busy","error":"x"}`)
		default:
			io.WriteString(w, s)
		}
	}))
	t.Cleanup(app.Close)
	db := storetest.New(t)
	people := db.People(store.IDRange{First: 100000, Last: 199999})
	p, err := people.Ensure(context.Background(), store.Claims{Issuer: "https://idp.example", Subject: "u-alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := (&authn.Authenticator{People: people, GroupsMaxAge: 24 * time.Hour}).PersonContext(context.Background(), p.Name)
	if err != nil {
		t.Fatal(err)
	}
	tpl := gatewaytest.Template("chat", chat.Kind)
	tpl.Spec.Port = 7681
	chatApp := gatewaytest.App(p.Name, "chat")
	chatApp.Template, chatApp.Status.Phase = "chat", "Running"
	for _, c := range change {
		c(chatApp)
	}
	gatewaytest.Seed(t, db, []any{tpl, chatApp})
	return &chat.API{
		DB: db, Log: slog.Default(), Client: app.Client(),
		Addr: func(context.Context, workload.Ref, int32) (string, error) {
			return strings.TrimPrefix(app.URL, "http://"), nil
		},
	}, alice
}

func user(text string) string {
	return fmt.Sprintf(`{"id":"m","role":"user","parts":[{"type":"text","text":%q}]}`, text)
}

func reply(parts ...string) string {
	return `{"id":"m","role":"assistant","parts":[` + strings.Join(parts, ",") + `]}`
}

func said(text string) string { return fmt.Sprintf(`{"type":"text","text":%q}`, text) }

func used(state string) string {
	return `{"type":"dynamic-tool","toolCallId":"c1","toolName":"stop","input":{},"state":"` + state + `","toolMetadata":{"tapas":{"kind":"approval","planId":"p1"}}}`
}

func history(replying bool, msgs ...string) string {
	return fmt.Sprintf(`{"id":%q,"replying":%v,"messages":[%s]}`, conv, replying, strings.Join(msgs, ","))
}

const following = "data: {\"type\":\"text-start\"}\n\ndata: {\"type\":\"text-delta\",\"delta\":\"Live.\"}\n\n"

// A reply whose reader went away is read all the same: followed while it is
// written, or from the conversation once it ended, however the app comes
// and goes meanwhile. What was never asked, or was cut off, is told apart.
func TestRejoinReadsAReplyLeftBehind(t *testing.T) {
	t.Parallel()
	q := chat.Question{Text: "stop sales", Files: []string{"a.txt"}}
	asked := user("stop sales\n\nFiles in my home folder:\n- a.txt")
	done := history(false, user("hi"), reply(said("Hello.")), asked, reply(said("Let me look."), used("output-available"), said("Stopped.")))
	for name, c := range map[string]struct {
		histories, streams []string
		question           string
		want               string
		err                error
	}{
		"ended":                {[]string{done}, nil, q.Digest(), "Stopped.", nil},
		"still written":        {[]string{history(true, asked)}, []string{following + "data: {\"type\":\"finish\"}\n\n"}, q.Digest(), "Live.", nil},
		"ends as we come":      {[]string{history(true, asked), done}, []string{""}, q.Digest(), "Stopped.", nil},
		"breaks off, ended":    {[]string{history(true, asked), done}, []string{following}, q.Digest(), "Stopped.", nil},
		"app away for a while": {[]string{"down", done}, nil, q.Digest(), "Stopped.", nil},
		"asked more since":     {[]string{history(true, asked, reply(said("Stopped.")), user("more"))}, nil, q.Digest(), "Stopped.", nil},
		"the last, unnamed":    {[]string{done}, nil, "", "Stopped.", nil},
		"never asked":          {[]string{history(false, user("hi"), reply(said("Hello.")))}, nil, q.Digest(), "", chat.ErrNotAsked},
		"no conversation":      {[]string{"none"}, nil, q.Digest(), "", chat.ErrNotAsked},
		"cut off in a step":    {[]string{history(false, asked, reply(said(strings.Repeat("Found. ", 40)), used("input-available")))}, nil, q.Digest(), strings.TrimSpace(strings.Repeat("Found. ", 40)), chat.ErrReplyBroken},
		"cut off after a step": {[]string{history(false, asked, reply(used("output-available")))}, nil, q.Digest(), "", chat.ErrReplyBroken},
		"stopped by them":      {[]string{history(false, asked, `{"id":"m","role":"assistant","metadata":{"stopped":true},"parts":[`+used("output-available")+`]}`)}, nil, q.Digest(), "", nil},
		"no reply":             {[]string{history(false, asked)}, nil, q.Digest(), "", chat.ErrReplyBroken},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, alice := rejoinFixture(t, c.histories, c.streams)
			got, err := a.Rejoin(alice, conv, c.question, chat.Watch{})
			if got.Text != c.want || !errors.Is(err, c.err) {
				t.Fatalf("got %q, %v; want %q, %v", got.Text, err, c.want, c.err)
			}
		})
	}
}

// The changes a reply waits on are announced also when it is read back.
func TestRejoinAnnouncesPlans(t *testing.T) {
	t.Parallel()
	a, alice := rejoinFixture(t, []string{history(false, user("stop"), reply(used("output-available"), said("Approve it.")))}, nil)
	var plans []string
	if _, err := a.Rejoin(alice, conv, "", chat.Watch{Plan: func(id string) { plans = append(plans, id) }}); err != nil || len(plans) != 1 || plans[0] != "p1" {
		t.Fatalf("announced %v, %v", plans, err)
	}
}

// A message to a chat app that comes back by itself, or that did not
// answer, may be sent again (ErrAway); one to an app its owner stopped is
// refused as before.
func TestAskTellsAnAppThatIsAway(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		phase  string
		paused bool
		away   bool
	}{
		"starting":    {phase: "Starting", away: true},
		"replaced":    {phase: "Stopped", away: true},
		"unreachable": {phase: "Running", away: true},
		"stopped":     {phase: "Stopped", paused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, alice := rejoinFixture(t, nil, nil, func(app *model.App) { app.Status.Phase, app.Paused = tc.phase, tc.paused })
			if name == "unreachable" {
				a.Addr = func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:1", nil }
			}
			_, err := a.Ask(alice, conv, chat.Question{Text: "stop sales"}, chat.Watch{})
			var d *problem.Details
			if errors.Is(err, chat.ErrAway) != tc.away || !errors.As(err, &d) {
				t.Errorf("%v", err)
			}
		})
	}
}

// Who watches hears what the answer waits on: a chat app only when its pod
// starts, and a model that says nothing for as long as it does.
func TestWatchHearsWhatAnAnswerWaitsOn(t *testing.T) {
	t.Parallel()
	const passing, starting, away, reading, thinking, tool, result = chat.StagePassing, chat.StageStarting, chat.StageAway, chat.StageReading, chat.StageThinking, chat.StageTool, chat.StageResult
	for name, tc := range map[string]struct {
		phase, stream string
		want          []chat.Stage
	}{
		"starting":    {phase: "Starting", want: []chat.Stage{passing, starting}},
		"replaced":    {phase: "Stopped", want: []chat.Stage{passing, away}},
		"failed":      {phase: "Failed", want: []chat.Stage{passing, away}},
		"model quiet": {"Running", sseOf("start", "start-step"), []chat.Stage{passing, reading}},
		"a tool": {"Running", sseOf("start", "start-step", "reasoning-start", "tool-input-start", "tool-input-available", "tool-output-available", "finish-step", "start-step", "text-start"),
			[]chat.Stage{passing, reading, thinking, tool, result, thinking}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, alice := rejoinFixture(t, nil, []string{tc.stream}, func(app *model.App) { app.Status.Phase = tc.phase })
			var got []chat.Stage
			_, _ = a.Ask(alice, conv, chat.Question{Text: "stop sales"}, chat.Watch{Stage: func(s chat.Stage) {
				if len(got) == 0 || got[len(got)-1] != s {
					got = append(got, s)
				}
			}})
			if !slices.Equal(got, tc.want) {
				t.Errorf("heard %v, want %v", got, tc.want)
			}
		})
	}
}

// sseOf is a stream of chunks of those types, of one tool call.
func sseOf(types ...string) string {
	var b strings.Builder
	for _, typ := range types {
		fmt.Fprintf(&b, "data: {\"type\":%q,\"toolCallId\":\"c1\",\"toolName\":\"stop\"}\n\n", typ)
	}
	return b.String()
}

// A conversation is deleted once the app is back and its reply ended; one
// that is gone already is no error, and one that never is free is.
func TestForgetWaitsUntilTheConversationIsFree(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answers []string
		fails   bool
	}{
		"at once":       {[]string{""}, false},
		"away and busy": {[]string{"down", "busy", ""}, false},
		"gone already":  {[]string{"none"}, false},
		"always busy":   {[]string{"busy"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, alice := rejoinFixture(t, c.answers, nil)
			ctx, cancel := context.WithTimeout(alice, 4*time.Second)
			defer cancel()
			if err := a.Forget(ctx, conv); (err != nil) != c.fails {
				t.Errorf("deleted: %v", err)
			}
		})
	}
}

// The private things a conversation took up to an answer are read from all of
// it, and whether that is known to be all.
func TestUsedReadsTheWholeConversation(t *testing.T) {
	t.Parallel()
	call := func(tool string) string {
		return `{"type":"dynamic-tool","toolCallId":"c1","toolName":"` + tool + `","input":{"path":"/home/user/pay.csv"},"state":"output-available"}`
	}
	q := chat.Question{Text: "shorter"}
	msgs := []string{user("my day?"), reply(call("mcp__tapas__gcalendar__list_events"), said("Pay at 3.")), user("shorter"), reply(call("read"), said("3 pm.")),
		user("and mail?"), reply(call("mcp__tapas__gmail__search"), said("None."))}
	calendar, file := chat.Use{Connector: "gcalendar"}, chat.Use{Own: chat.UsesFiles}
	whole := func(h string) string { return strings.Replace(h, `{`, `{"whole":true,`, 1) }
	for name, tc := range map[string]struct {
		history string
		want    []chat.Use
		all     bool
		failed  bool
	}{
		"whole":                     {whole(history(false, msgs...)), []chat.Use{calendar, file}, true, false},
		"with a later reply on":     {whole(history(true, msgs...)), []chat.Use{calendar, file}, true, false},
		"shortened, or not said":    {history(false, msgs...), []chat.Use{calendar, file}, false, false},
		"without the question":      {whole(history(false, msgs[:2]...)), []chat.Use{calendar}, false, false},
		"with its own reply not in": {whole(history(true, msgs[:3]...)), []chat.Use{calendar}, false, false},
		"no such conversation":      {"none", nil, false, true},
		"a chat app that is not up": {"down", nil, false, true},
	} {
		a, alice := rejoinFixture(t, []string{tc.history}, nil)
		got, all, err := a.Used(alice, conv, q.Digest())
		if !slices.Equal(got, tc.want) || all != tc.all || (err != nil) != tc.failed {
			t.Errorf("%s: %+v, all %v, %v", name, got, all, err)
		}
	}
}
