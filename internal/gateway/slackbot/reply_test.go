package slackbot_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

const inThread = "1700000000.000010"

// spoken is a message.channels event: what user wrote in the thread that
// the mentions of these tests are in; extra fields are set on it.
func spoken(event, user, text string, extra map[string]any) string {
	ev := map[string]any{"channel": "C0001", "channel_type": "channel", "thread_ts": inThread, "ts": "1700000000.000900"}
	maps.Copy(ev, extra)
	return dm(event, "T0001", user, text, ev)
}

// begun is a thread in which alice (U0001) mentioned the app, and got her
// answer.
func begun(t *testing.T, change ...func(*slackbot.Config)) *fixture {
	t.Helper()
	f := inChannel(t, change...)
	f.deliver(mentioned("U0001", "<@U0BOT> why?", map[string]any{"thread_ts": inThread}), nil)
	if _, ran := f.got(); len(ran) != 1 {
		t.Fatalf("ran %+v", ran)
	}
	return f
}

// since are the texts posted after the first n posts.
func (f *fixture) since(n int) []string {
	posts, _ := f.got()
	var out []string
	for _, p := range posts[n:] {
		out = append(out, p.Channel+" "+p.Text)
	}
	return out
}

// stored reports whether the event is recorded, or user in the thread.
func (f *fixture) stored(event, user, thread string) bool {
	f.t.Helper()
	known, err := f.db.SlackThreads().Known(ctx, store.SlackThread{Team: "T0001", Channel: "C0001", Thread: thread, Sender: user}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	_, first, err := f.db.SlackEvents().Take(ctx, event, nil, store.SlackTurn{}, f.now, time.Minute)
	if err != nil {
		f.t.Fatal(err)
	}
	return known || !first
}

// A reply in a thread by someone who mentioned the app there is handled as
// a mention: the same notes, the thread, in private or in the open.
func TestAReplyInAThreadNeedsNoMention(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]bool{"in private": false, "in the open": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			said := func(event string) ([]string, []slackbot.Message, []chat.Question) {
				f := inChannel(t)
				f.open, f.openAnswer = open, chat.Answer{Text: "It is the disk."}
				f.deliver(mentioned("U0001", "<@U0BOT> why?", map[string]any{"thread_ts": inThread}), nil)
				posts, ran := f.got()
				asked := len(f.openly)
				f.deliver(event, nil)
				_, all := f.got()
				return f.since(len(posts)), all[len(ran):], f.openly[asked:]
			}
			posts, ran, openly := said(spoken("Ev0002", "U0001", "and since when?", nil))
			wantPosts, wantRan, wantOpenly := said(strings.Replace(
				mentioned("U0001", "<@U0BOT> and since when?", map[string]any{"thread_ts": inThread, "ts": "1700000000.000900"}), "Ev0001", "Ev0002", 1))
			if len(wantPosts) == 0 || !slices.Equal(posts, wantPosts) {
				t.Errorf("posted %q, want %q", posts, wantPosts)
			}
			if fmt.Sprint(ran) != fmt.Sprint(wantRan) || fmt.Sprint(openly) != fmt.Sprint(wantOpenly) || len(openly) != 1 {
				t.Errorf("ran %+v, %+v; want %+v, %+v", ran, openly, wantRan, wantOpenly)
			}
		})
	}
}

// So is one under a mention that started the thread, in a private channel,
// with files, /me and one also sent to the channel; and by who joined later.
func TestTheRepliesThatAreTaken(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ mention, reply map[string]any }{
		"under the mention": {map[string]any{"ts": inThread}, nil},
		"a private channel": {map[string]any{"channel": "G0001", "thread_ts": inThread}, map[string]any{"channel": "G0001", "channel_type": "group"}},
		"a file":            {map[string]any{"thread_ts": inThread}, map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "a.csv"}}}},
		"/me":               {map[string]any{"thread_ts": inThread}, map[string]any{"subtype": "me_message"}},
		"to the channel":    {map[string]any{"thread_ts": inThread}, map[string]any{"subtype": "thread_broadcast"}},
		"an escaped tag":    {map[string]any{"thread_ts": inThread}, map[string]any{"text": "why is &lt;@U0002&gt; there?"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := inChannel(t)
			f.deliver(mentioned("U0001", "<@U0BOT> why?", tc.mention), nil)
			posts, _ := f.got()
			f.deliver(spoken("Ev0002", "U0001", "go on", tc.reply), nil)
			if len(f.since(len(posts))) == 0 {
				t.Error("not taken")
			}
		})
	}
}

// Everything else in a channel is dropped: Slack has its 200, and nothing is
// posted, asked of Slack, given to an agent, kept or logged.
func TestOtherMessagesInAChannelAreDropped(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	for name, tc := range map[string]struct {
		user  string
		extra map[string]any
	}{
		"a new message":           {"U0001", map[string]any{"thread_ts": ""}},
		"a thread's start":        {"U0001", map[string]any{"thread_ts": "1700000000.000900"}},
		"another thread":          {"U0001", map[string]any{"thread_ts": "1700000000.000011"}},
		"that thread elsewhere":   {"U0001", map[string]any{"channel": "C0002"}},
		"someone else":            {"U0002", nil},
		"a stranger":              {"U0009", nil},
		"to someone else":         {"U0001", map[string]any{"text": "<@U0002> secret-word"}},
		"to someone named":        {"U0001", map[string]any{"text": "secret-word <@U0002|bob>"}},
		"to a group":              {"U0001", map[string]any{"text": "<!subteam^S01> secret-word"}},
		"to everyone":             {"U0001", map[string]any{"text": "<!here> secret-word"}},
		"with a mention":          {"U0001", map[string]any{"text": "<@U0BOT> secret-word"}},
		"the app":                 {"U0001", map[string]any{"bot_id": "B0001"}},
		"an app for her":          {"U0001", map[string]any{"app_id": "A0002"}},
		"an app as her":           {"U0001", map[string]any{"bot_profile": map[string]any{"id": "B0001", "app_id": "A0002"}}},
		"an app's file as hers":   {"U0001", map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "a.csv", "app_id": "A0002"}}}},
		"a bot's file as hers":    {"U0001", map[string]any{"files": []any{map[string]any{"id": "F0002", "name": "b.csv"}, map[string]any{"id": "F0001", "name": "a.csv", "bot_id": "B0001"}}}},
		"a file with no words":    {"U0001", map[string]any{"subtype": "file_share", "text": " ", "files": []any{map[string]any{"id": "F0001", "name": "a.csv"}}}},
		"a bot":                   {"U0001", map[string]any{"subtype": "bot_message"}},
		"an edit":                 {"U0001", map[string]any{"subtype": "message_changed"}},
		"a deletion":              {"U0001", map[string]any{"subtype": "message_deleted"}},
		"a join":                  {"U0001", map[string]any{"subtype": "channel_join"}},
		"nothing said":            {"U0001", map[string]any{"text": " "}},
		"another workspace's":     {"U0001", map[string]any{"user_team": "T0002"}},
		"a group direct message":  {"U0001", map[string]any{"channel": "G0002", "channel_type": "mpim"}},
		"a channel said to be im": {"U0001", map[string]any{"channel_type": "im"}},
	} {
		slog.SetDefault(old)
		f := begun(t)
		posts, ran := f.got()
		calls := len(f.asked)
		logs.Reset()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		w := f.deliver(spoken("Ev0002", tc.user, "secret-word", tc.extra), nil)
		if w.Code != http.StatusOK || len(f.since(len(posts))) != 0 || len(f.asked) != calls {
			t.Errorf("%s: %d, posted %q, asked %q", name, w.Code, f.since(len(posts)), f.asked[calls:])
		}
		if _, now := f.got(); len(now) != len(ran) || logs.Len() != 0 {
			t.Errorf("%s: ran %d, logged %s", name, len(now)-len(ran), &logs)
		}
		if f.stored("Ev0002", tc.user, "1700000000.000900") || tc.user != "U0001" && f.stored("Ev0004", tc.user, inThread) {
			t.Errorf("%s: something is kept", name)
		}
	}
}

// A message that mentions the app comes as two events, in either order,
// again when Slack retries, and to any gateway: it is answered once. So is
// one whose message event does not show the mention.
func TestAMessageDeliveredTwiceIsAnsweredOnce(t *testing.T) {
	t.Parallel()
	const ts = "1700000000.000900"
	mention := strings.Replace(mentioned("U0001", "<@U0BOT> and now?", map[string]any{"thread_ts": inThread, "ts": ts}), "Ev0001", "Ev0002", 1)
	for name, text := range map[string]string{"shown": "<@U0BOT> and now?", "not shown": "and now?"} {
		message := spoken("Ev0003", "U0001", text, nil)
		for order, bodies := range map[string][]string{"mention first": {mention, message}, "message first": {message, mention}} {
			t.Run(name+", "+order, func(t *testing.T) {
				t.Parallel()
				f := begun(t)
				for _, body := range append(bodies, bodies...) {
					if w := f.deliver(body, nil); w.Code != http.StatusOK {
						t.Fatalf("answered %d", w.Code)
					}
				}
				if _, ran := f.got(); len(ran) != 2 || !strings.HasPrefix(ran[1].Text, "and now?") {
					t.Errorf("ran %+v", ran)
				}
			})
		}
		t.Run(name+", at once on two gateways", func(t *testing.T) {
			t.Parallel()
			f := begun(t)
			other := slackbot.New(f.config)
			var wg sync.WaitGroup
			for _, to := range []http.HandlerFunc{f.h.ServeHTTP, other.ServeHTTP} {
				for _, body := range []string{mention, message} {
					wg.Go(func() { f.send(slackbot.Route, to, body, map[string]string{"wait": "no"}) })
				}
			}
			wg.Wait()
			f.h.Wait()
			other.Wait()
			if _, ran := f.got(); len(ran) != 2 {
				t.Errorf("ran %+v", ran)
			}
		})
	}
	// Taken by a gateway that stopped, and taken up by the next, as it would be.
	t.Run("after a restart", func(t *testing.T) {
		t.Parallel()
		f := begun(t)
		stopping, stop := context.WithCancel(ctx)
		stop()
		first := slackbot.New(f.config)
		first.Run(stopping)
		f.send(slackbot.Route, first.ServeHTTP, spoken("Ev0003", "U0001", "and now?", nil), nil)
		first.Wait()
		if _, ran := f.got(); len(ran) != 1 {
			t.Fatalf("a stopped gateway ran %+v", ran)
		}
		f.deliver(mention, nil)
		f.now = f.now.Add(time.Minute)
		f.h.Resume(ctx)
		f.h.Wait()
		f.deliver(mention, nil)
		if _, ran := f.got(); len(ran) != 2 {
			t.Errorf("ran %+v", ran)
		}
	})
}

// Someone else in the thread joins by mentioning the app, and only they.
func TestAnotherPersonJoinsByMentioning(t *testing.T) {
	t.Parallel()
	f := begun(t)
	f.deliver(strings.Replace(mentioned("U0002", "<@U0BOT> me too", map[string]any{"thread_ts": inThread, "ts": "1700000000.000800"}), "Ev0001", "Ev0002", 1), nil)
	f.deliver(spoken("Ev0003", "U0002", "and me?", nil), nil)
	if _, ran := f.got(); len(ran) != 3 || ran[2].Person != f.bob || !strings.HasPrefix(ran[2].Text, "and me?") {
		t.Errorf("ran %+v", ran)
	}
}

// The thread is hers for 30 days after she last wrote to the app there.
func TestAThreadIsForgotten(t *testing.T) {
	t.Parallel()
	for days, want := range map[int]int{29: 2, 31: 1} {
		f := begun(t)
		f.now = f.now.Add(time.Duration(days) * 24 * time.Hour)
		f.deliver(spoken("Ev0002", "U0001", "and now?", nil), nil)
		if _, ran := f.got(); len(ran) != want {
			t.Errorf("after %d days: ran %d, want %d", days, len(ran), want)
		}
		f.now = f.now.Add(29 * 24 * time.Hour)
		if kept := f.stored("Ev0003", "U0001", inThread); kept != (want == 2) {
			t.Errorf("after %d days, and 29 more: kept %v", days, kept)
		}
	}
}

// Who may not ask any more is told once in a thread, by their mention or by
// their first reply, and told again only when they mention the app.
func TestWhoMayNotAskIsToldOnce(t *testing.T) {
	t.Parallel()
	reply := func(f *fixture, n int) []string {
		posts, _ := f.got()
		f.deliver(spoken("Ev010"+strconv.Itoa(n), "U0009", "hello?", map[string]any{"ts": "1700000000.00095" + strconv.Itoa(n)}), nil)
		return f.since(len(posts))
	}
	for name, tc := range map[string]struct {
		lose func(*fixture)
		told string
	}{
		"disconnected": {func(f *fixture) {
			if err := f.db.ConnectorConnections().Delete(ctx, model.Actor{Person: f.alice}, f.conn.ID, f.alice, nil); err != nil {
				t.Fatal(err)
			}
		}, "Connect your Slack account"},
		"signed in long ago": {func(f *fixture) {
			f.now = f.now.Add(20 * 24 * time.Hour)
			f.deliver(spoken("Ev0002", "U0001", "still there", nil), nil)
			f.now = f.now.Add(20 * 24 * time.Hour)
		}, "Sign in to PowerShift again"},
	} {
		f := begun(t)
		tc.lose(f)
		n, _ := f.got()
		_, ran := f.got()
		for i := range 3 {
			f.deliver(spoken("Ev020"+strconv.Itoa(i), "U0001", "hello?", map[string]any{"ts": "1700000000.00097" + strconv.Itoa(i)}), nil)
		}
		got := strings.Join(f.since(len(n)), "\n")
		if _, now := f.got(); len(now) != len(ran) || strings.Count(got, tc.told) != 1 || strings.Count(got, "C0001 ") != 1 {
			t.Errorf("%s: ran %d, posted %q", name, len(now)-len(ran), got)
		}
	}
	f := inChannel(t)
	f.deliver(mentioned("U0009", "<@U0BOT> why?", map[string]any{"thread_ts": inThread}), nil)
	if len(f.since(0)) == 0 {
		t.Fatal("a mention was not answered")
	}
	if got := append(reply(f, 1), reply(f, 2)...); len(got) != 0 {
		t.Errorf("told again: %q", got)
	}
	posts, _ := f.got()
	f.deliver(strings.Replace(mentioned("U0009", "<@U0BOT> why?", map[string]any{"thread_ts": inThread, "ts": "1700000000.000960"}), "Ev0001", "Ev0200", 1), nil)
	if len(f.since(len(posts))) == 0 {
		t.Error("a mention was not answered again")
	}
}

// A gateway that cannot tell whose a message is has Slack send it again, and
// does not fill the log.
func TestALookupThatFailsIsTriedAgain(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	f := begun(t)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	for i := range 20 {
		if w := f.deliver(spoken("Ev01"+strconv.Itoa(10+i), "U0001", "secret-word", nil), nil); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("answered %d", w.Code)
		}
	}
	if n := strings.Count(logs.String(), "\n"); n != 1 || strings.Contains(logs.String(), "secret-word") {
		t.Errorf("logged %d lines: %s", n, &logs)
	}
	// What is for nobody needs no lookup.
	if w := f.deliver(spoken("Ev0002", "U0001", "hi", map[string]any{"thread_ts": ""}), nil); w.Code != http.StatusOK {
		t.Errorf("a new message: %d", w.Code)
	}
}
