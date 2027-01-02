package slackbot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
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
// a mention: the same posts, the thread, in private or in the open; but for
// the note there, which waits, and that its agent may leave the message.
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
				// The number of a post, and the chat named after one, say how many came before.
				said := strings.Split(regexp.MustCompile(`ts-\d+|chat/[0-9a-f-]+`).ReplaceAllString(strings.Join(f.since(len(posts)), "\n"), "n"), "\n")
				said = slices.DeleteFunc(said, func(s string) bool { return s == "C0001 Working on it." })
				if q := &f.openly[asked]; q.Unnamed == strings.Contains(event, "app_mention") {
					t.Errorf("asked %+v", q)
				} else {
					q.Unnamed = false
				}
				return said, all[len(ran):], f.openly[asked:]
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
		f.deliver(spoken("Ev0002", "U0001", "and now?", map[string]any{"ts": strconv.FormatInt(f.now.Unix(), 10) + ".000900"}), nil)
		if _, ran := f.got(); len(ran) != want {
			t.Errorf("after %d days: ran %d, want %d", days, len(ran), want)
		}
		f.now = f.now.Add(29 * 24 * time.Hour)
		if kept := f.stored("Ev0003", "U0001", inThread); kept != (want == 2) {
			t.Errorf("after %d days, and 29 more: kept %v", days, kept)
		}
	}
}

// lasting are the causes that keep a person from an answer in any channel
// until they do something, and what they alone are told of them.
func lasting(t *testing.T) map[string]struct {
	set  func(*fixture)
	says string
} {
	refused := func(code reasons.MessageCode) error { return problem.New(http.StatusConflict, reasons.Msg(code)) }
	const accounts = "<https://tapas.example.org/settings/connections|Connected accounts>"
	return map[string]struct {
		set  func(*fixture)
		says string
	}{
		"not connected": {func(f *fixture) {
			if err := f.db.ConnectorConnections().Delete(ctx, model.Actor{Person: f.alice}, f.conn.ID, f.alice, nil); err != nil {
				t.Fatal(err)
			}
		}, "Connect your Slack account in PowerShift first: " + accounts + ". Then mention me here again."},
		"connected twice": {func(f *fixture) { f.connect(f.bob, "U0001") }, "This Slack account is connected to more than one PowerShift account, so it cannot tell who you are. Disconnect it from the others in " + accounts + ". Then mention me here again."},
		"not allowed": {func(f *fixture) {
			c := f.conn
			c.AllowedGroups = []string{"finance"}
			if _, err := f.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, nil); err != nil {
				t.Fatal(err)
			}
		}, "Connect your Slack account in PowerShift first: " + accounts + ". Then mention me here again."},
		"sign-in expired":                   {func(f *fixture) { f.now = time.Now().Add(40 * 24 * time.Hour) }, "Sign in to PowerShift again: <https://tapas.example.org|PowerShift>. Then mention me here again."},
		"only their own sign-in to a model": {func(f *fixture) { f.open, f.openErr = true, refused(reasons.MsgChatOwnSignInOnly) }, "Your agent has only a model that you signed in to yourself, and that is never used in a channel. Send me a direct message instead."},
		"an old chat app":                   {func(f *fixture) { f.open, f.openErr = true, refused(reasons.MsgChatAppOutdated) }, "Your chat app started before the last update of PowerShift. Stop and start it there under Apps, then mention me here again."},
		"their own key": {func(f *fixture) {
			f.open, f.openAnswer, f.here.noStart = true, chat.Answer{Here: true}, refused(reasons.MsgChannelOwnKey)
		}, "This takes a computer for this channel, and your agent uses your own model key, which such a computer never gets. Send me a direct message instead."},
	}
}

// at is a time in Slack's form: n microseconds past f's now.
func (f *fixture) at(n int) string { return fmt.Sprintf("%d.%06d", f.now.Unix(), 900+n) }

// again is alice's n-th later mention in the thread.
func (f *fixture) again(n int) []string {
	posts, _ := f.got()
	f.deliver(strings.Replace(mentioned("U0001", "<@U0BOT> and now?", map[string]any{"thread_ts": inThread, "ts": f.at(n)}), "Ev0001", fmt.Sprintf("Ev03%02d", n), 1), nil)
	return slices.DeleteFunc(f.since(len(posts)), func(s string) bool { return s == "C0001 Working on it." })
}

// whispers are what was shown to alice alone, in the thread, since the first n
// calls.
func (f *fixture) whispers(t *testing.T, n int) (out []string) {
	for _, a := range f.asked[n:] {
		body, ok := strings.CutPrefix(a, "/chat.postEphemeral ")
		if !ok {
			continue
		}
		var in struct {
			Channel, User, Text string
			ThreadTS            string `json:"thread_ts"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil || in.Channel != "C0001" || in.User != "U0001" || in.ThreadTS != inThread {
			t.Errorf("shown %s, %v", body, err)
		}
		out = append(out, in.Text)
	}
	return out
}

// What keeps a person from any answer is theirs to know: they are told the
// cause at every mention, alone. The thread has one line, the same whatever
// the cause, once; and where Slack does not take what is for them alone, one
// at every mention that says what to do, and not that they were told.
func TestALastingCauseIsToldToItsPersonAlone(t *testing.T) {
	t.Parallel()
	const refusal = `{"ok":false,"error":"user_not_in_channel"}`
	for name, tc := range lasting(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := begun(t)
			tc.set(f)
			f.openIDs, f.here.places = nil, nil
			for n, want := range [][]string{{"C0001 " + saidToYou}, {}, {}} {
				asked := len(f.asked)
				if got := f.again(n + 1); !slices.Equal(got, want) {
					t.Errorf("mention %d: the thread has %q, want %q", n+1, got, want)
				}
				if got := f.whispers(t, asked); !slices.Equal(got, []string{tc.says}) {
					t.Errorf("mention %d: told %q, want %q", n+1, got, tc.says)
				}
			}
			if len(f.openIDs) > 3 || len(f.here.places) > 3 {
				t.Errorf("asked %d times, started %d, for 3 mentions", len(f.openIDs), len(f.here.places))
			}
			took := f.api["/chat.postEphemeral"]
			for n, ephemeral := range []string{refusal, refusal, took} {
				var want []string
				if ephemeral == refusal {
					want = []string{"C0001 " + saidAskDirectly}
				}
				f.api["/chat.postEphemeral"] = ephemeral
				if got := f.again(n + 4); !slices.Equal(got, want) {
					t.Errorf("answered %s: the thread has %q, want %q", ephemeral, got, want)
				}
			}
			for i, p := range f.posts {
				if p.Text == "Working on it." && !slices.Contains(f.deleted, "ts-"+strconv.Itoa(i+1)) {
					t.Errorf("a note is left: %+v", f.posts)
				}
			}
			// The same with the first mention refused.
			f = begun(t)
			tc.set(f)
			f.api["/chat.postEphemeral"] = refusal
			if got := f.again(1); !slices.Equal(got, []string{"C0001 " + saidAskDirectly}) {
				t.Errorf("first refused: the thread has %q", got)
			}
		})
	}
	// Once answered there, the line is said again.
	f := begun(t)
	old := lasting(t)["an old chat app"].set
	old(f)
	f.again(1)
	f.openErr, f.openAnswer = nil, chat.Answer{Text: "Monday."}
	f.again(2)
	old(f)
	if got := f.again(3); !slices.Equal(got, []string{"C0001 " + saidToYou}) {
		t.Errorf("after an answer: %q", got)
	}
	// A passing failure is said each time.
	f = begun(t)
	f.open, f.openErr = true, errors.New("overloaded")
	if first, second := f.again(1), f.again(2); len(first) != 1 || len(second) != 1 {
		t.Errorf("a passing one: %q, %q", first, second)
	}
}

// The thread reads the same whatever the cause is, so that it tells nobody
// which.
func TestTheThreadDoesNotTellTheCause(t *testing.T) {
	t.Parallel()
	for _, ephemeral := range []string{`{"ok":true}`, `{"ok":false,"error":"user_not_in_channel"}`} {
		said := map[string][]string{}
		for name, tc := range lasting(t) {
			f := begun(t)
			tc.set(f)
			f.api["/chat.postEphemeral"] = ephemeral
			text := strings.Join(append(f.again(1), f.again(2)...), "\n")
			said[text] = append(said[text], name)
		}
		if len(said) != 1 {
			t.Errorf("the thread differs with the cause: %q", said)
		}
	}
}

// Nobody asked the app with a reply that does not mention it: whatever keeps
// it from an answer, it says nothing, moves nowhere and leaves no note.
func TestAReplyWithoutAnAnswerIsSilent(t *testing.T) {
	t.Parallel()
	causes := lasting(t)
	add := func(name string, set func(*fixture)) {
		causes[name] = struct {
			set  func(*fixture)
			says string
		}{set: set}
	}
	add("an error", func(f *fixture) { f.open, f.openErr = true, errors.New("overloaded") })
	add("nothing said", func(f *fixture) { f.open = true })
	add("no thread", func(f *fixture) { f.api["/conversations.replies"] = `{"ok":false,"error":"missing_scope"}` })
	add("no computer", func(f *fixture) {
		f.open, f.openAnswer, f.here.noStart = true, chat.Answer{Here: true}, problem.New(409, "No machine has room")
	})
	add("work that failed", func(f *fixture) {
		f.open, f.openAnswer, f.here.err = true, chat.Answer{Here: true}, errors.New("closed")
	})
	add("no post", func(f *fixture) { f.open, f.openAnswer, f.refusePosts = true, chat.Answer{Text: "Monday."}, "Monday." })
	file := map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "a.csv"}}}
	for name, tc := range causes {
		for with, extra := range map[string]map[string]any{"": nil, ", with a file": file} {
			for _, noted := range []bool{false, true} {
				if extra != nil && (name == "no computer" || name == "work that failed" || name == "their own key" || name == "no post") {
					continue // the agent there took it as its own, so the file moves it
				}
				t.Run(fmt.Sprintf("%s%s, noted %v", name, with, noted), func(t *testing.T) {
					t.Parallel()
					f := begun(t, func(c *slackbot.Config) { c.NoteAfter = time.Hour })
					tc.set(f)
					if noted {
						f.openWork = func(w chat.Watch) { w.Step(chat.Step{Doing: "Reading"}) }
					}
					posts, ran := f.got()
					asked := len(f.asked)
					f.deliver(spoken("Ev0002", "U0001", "hello?", mergedWith(extra, "ts", f.at(1))), nil)
					for i, p := range f.posts[len(posts):] {
						if p.Channel != "C0001" || p.Text != "Working on it." || !slices.Contains(f.deleted, "ts-"+strconv.Itoa(len(posts)+i+1)) {
							t.Errorf("left %+v", p)
						}
					}
					if _, now := f.got(); len(now) != len(ran) {
						t.Errorf("ran %+v", now[len(ran):])
					}
					for _, a := range f.asked[asked:] {
						if strings.HasPrefix(a, "/chat.postEphemeral ") || strings.HasPrefix(a, "/conversations.open ") {
							t.Errorf("asked %q", a)
						}
					}
				})
			}
		}
	}
}

// mergedWith is m with key set to v.
func mergedWith(m map[string]any, key string, v any) map[string]any {
	out := map[string]any{key: v}
	maps.Copy(out, m)
	return out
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

// unnamedReply is a thread in the open in which alice's reply is answered with
// answer, after what the agent does before.
func unnamedReply(t *testing.T, answer chat.Answer, work func(chat.Watch), extra map[string]any, change ...func(*slackbot.Config)) (*fixture, []string) {
	t.Helper()
	f := begun(t, change...)
	f.open, f.openAnswer, f.openWork = true, answer, work
	posts, _ := f.got()
	f.deliver(spoken("Ev0002", "U0001", "Bob, lunch at 1?", extra), nil)
	return f, f.since(len(posts))
}

// A reply that its agent says is not for it ends in silence, whatever the
// agent wrote: no post anywhere, no private run, no note. So with a file.
func TestAReplyThatIsNotForTheAppIsLeft(t *testing.T) {
	t.Parallel()
	file := map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "menu.pdf"}}}
	for name, extra := range map[string]map[string]any{"words": nil, "a file": file} {
		f, said := unnamedReply(t, chat.Answer{NotForMe: true, Text: "That is for Bob."}, func(w chat.Watch) { w.Step(chat.Step{}) }, extra)
		if _, ran := f.got(); len(said) != 0 || len(ran) != 1 || len(f.here.places) != 0 {
			t.Errorf("%s: posted %q, ran %d", name, said, len(ran))
		}
		if name == "a file" && !strings.Contains(f.openly[1].Text, "Bob, lunch at 1? [menu.pdf]") {
			t.Errorf("asked %q", f.openly[1].Text)
		}
	}
	// One that has a file and is for the app goes to the person's own agent.
	f, said := unnamedReply(t, chat.Answer{Text: "I cannot open it."}, nil, file)
	if _, ran := f.got(); len(ran) != 2 || !strings.Contains(strings.Join(said, "\n"), ">: has files.") {
		t.Errorf("posted %q, ran %d", said, len(ran))
	}
	// Words that say so are an answer, and a mention is always answered.
	if _, said := unnamedReply(t, chat.Answer{Text: "not_for_me"}, nil, nil); !slices.Equal(said, []string{"C0001 not_for_me"}) {
		t.Errorf("posted %q", said)
	}
	f = inChannel(t)
	f.open, f.openAnswer = true, chat.Answer{NotForMe: true, Text: "Hello."}
	f.deliver(mentioned("U0001", "<@U0BOT> hi", nil), nil)
	if f.count("Hello.") != 1 || f.openly[0].Unnamed {
		t.Errorf("posted %+v", f.posts)
	}
}

// The note for a reply without a mention is posted when its agent does
// something, or after a while; it is taken back when the reply is left.
func TestTheNoteForAReplyWaits(t *testing.T) {
	t.Parallel()
	noted := func(f *fixture) func() bool {
		n := len(f.posts)
		return func() bool { return len(f.posts) > n && f.posts[n].Text == "Working on it." }
	}
	for name, tc := range map[string]struct {
		after time.Duration
		step  chat.Step
	}{"a step": {time.Hour, chat.Step{Doing: "Reading the guide"}}, "a while": {time.Millisecond, chat.Step{}}} {
		for _, left := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, left %v", name, left), func(t *testing.T) {
				t.Parallel()
				f := begun(t, func(c *slackbot.Config) { c.NoteAfter = tc.after })
				f.open, f.openAnswer = true, chat.Answer{Text: "At one.", NotForMe: left}
				posts, _ := f.got()
				seen := noted(f)
				f.openWork = func(w chat.Watch) { w.Step(tc.step); f.eventually(seen) }
				f.deliver(spoken("Ev0002", "U0001", "lunch?", nil), nil)
				want := []string{"C0001 Working on it.", "C0001 At one."}
				if left {
					want = want[:1]
				}
				if got := f.since(len(posts)); !slices.Equal(got, want) || !slices.Contains(f.deleted, "ts-"+strconv.Itoa(len(posts)+1)) {
					t.Errorf("posted %q, took back %q", got, f.deleted)
				}
			})
		}
	}
	// Nothing done and quick: no note.
	if _, said := unnamedReply(t, chat.Answer{Text: "At one."}, func(w chat.Watch) { w.Step(chat.Step{}) }, nil); !slices.Equal(said, []string{"C0001 At one."}) {
		t.Errorf("posted %q", said)
	}
}

// A gateway that takes such a reply up ends it as the first would have.
func TestALeftReplyIsLeftAfterARestart(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	left(f, true, `{"public":true,"note":"ts-7","question":"q1","begun":true}`, spoken("Ev0001", "U0001", "lunch?", nil))
	f.late = chat.Answer{NotForMe: true}
	f.h.Resume(ctx)
	f.h.Wait()
	if posts, ran := f.got(); len(ran) != 0 || len(f.openly) != 0 || len(posts) != 0 || !slices.Equal(f.deleted, []string{"ts-7"}) {
		t.Errorf("ran %+v, posts %+v, took back %q", ran, posts, f.deleted)
	}
}

// Slack has an answer in time whatever the event, also when the database is
// slow: a 5xx, and it sends the event again.
func TestASlowDatabaseIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"a direct message": dm("Ev0002", "T0001", "U0001", "and now?", nil),
		"a mention":        strings.Replace(mentioned("U0001", "<@U0BOT> and now?", map[string]any{"ts": "1700000000.000900"}), "Ev0001", "Ev0002", 1),
		"a reply":          spoken("Ev0002", "U0001", "and now?", nil),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := begun(t)
			free := locked(t, f.db)
			began := time.Now()
			w := f.deliver(body, map[string]string{"wait": "no"})
			if took := time.Since(began); w.Code != http.StatusServiceUnavailable || took > 2900*time.Millisecond {
				t.Errorf("answered %d after %s", w.Code, took)
			}
			free()
			f.h.Wait()
			for range 2 {
				if w := f.deliver(body, nil); w.Code != http.StatusOK {
					t.Errorf("sent again: %d", w.Code)
				}
			}
			f.now = f.now.Add(time.Minute)
			f.h.Resume(ctx)
			f.h.Wait()
			if _, ran := f.got(); len(ran) != 2 {
				t.Errorf("ran %d, want it once", len(ran)-1)
			}
		})
	}
}

// Messages go on arriving while a gateway that stops waits for its work: a
// WaitGroup that is waited for meanwhile ends the process.
func TestMessagesThatArriveWhileItWaitsForItsWork(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	until := time.Now().Add(time.Second)
	var senders sync.WaitGroup
	for i := range 2 {
		senders.Go(func() {
			for n := 0; time.Now().Before(until); n++ {
				f.deliver(spoken(fmt.Sprintf("Ev%d%06d", i, n), "U0009", "lunch?", nil), map[string]string{"wait": "no"})
			}
		})
	}
	for time.Now().Before(until) {
		f.h.Wait()
	}
	senders.Wait()
}

// locked keeps every other writer of s waiting until the func it returns is
// called.
func locked(t *testing.T, s *store.Store) func() {
	t.Helper()
	cfg := storetest.ConfigOf(t, s)
	db, err := store.OpenDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err == nil && cfg.Engine == store.EnginePostgres {
		_, err = tx.ExecContext(ctx, "LOCK TABLE slack_events, slack_threads IN ACCESS EXCLUSIVE MODE")
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = tx.Rollback(); _ = db.Close() }
}

// An event whose record was written though its gateway never heard so, and
// answered Slack 503, is answered once: Slack's retry finds it, and it is
// taken up when nobody works on it.
func TestARetryAfterARecordedEventIsAnsweredOnce(t *testing.T) {
	t.Parallel()
	f := begun(t)
	body := spoken("Ev0002", "U0001", "and now?", nil)
	if _, _, err := f.db.SlackEvents().Take(ctx, "Ev0002", []byte(body), store.SlackTurn{Conversation: "C0001/1700000000.000900", Sender: "U0001", Message: "C0001/1700000000.000900"}, f.now, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if w := f.deliver(body, nil); w.Code != http.StatusOK {
			t.Fatalf("answered %d", w.Code)
		}
		f.now = f.now.Add(time.Minute)
		f.h.Resume(ctx)
		f.h.Wait()
	}
	if _, ran := f.got(); len(ran) != 2 {
		t.Errorf("ran %d, want it once", len(ran)-1)
	}
}

// Someone told once that they must connect, who does and later disconnects,
// is told again.
func TestWhoDisconnectsAgainIsToldAgain(t *testing.T) {
	t.Parallel()
	f := begun(t)
	f.open, f.openAnswer = true, chat.Answer{Text: "Monday."}
	n := 0
	told := func() int { n++; return strings.Count(strings.Join(f.again(n), "\n"), saidToYou) }
	for round := range 2 {
		if err := f.db.ConnectorConnections().Delete(ctx, model.Actor{Person: f.alice}, f.conn.ID, f.alice, nil); err != nil {
			t.Fatal(err)
		}
		if first, second := told(), told(); first != 1 || second != 0 {
			t.Errorf("round %d: told %d, then %d", round, first, second)
		}
		f.connect(f.alice, "U0001")
		if told() != 0 || f.count("Monday.") != round+1 {
			t.Errorf("round %d: not answered when connected: %+v", round, f.posts)
		}
	}
}

// That Slack holds events back is logged, once a minute at most. Not
// parallel: it swaps the process's logger.
func TestARateLimitIsLoggedOnceAMinute(t *testing.T) {
	f := inChannel(t)
	var logs bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	limited := `{"token":"verification-1","type":"app_rate_limited","team_id":"T0001","minute_rate_limited":1700000000,"api_app_id":"A0001"}`
	for i, want := range []int{1, 1, 2} {
		if i == 2 {
			f.now = f.now.Add(time.Minute + time.Second)
		}
		if w := f.deliver(limited, nil); w.Code != http.StatusOK {
			t.Errorf("answered %d", w.Code)
		}
		if got := logs.String(); strings.Count(got, "slack.rate_limited") != want || strings.Contains(got, "verification-1") {
			t.Errorf("after %d: logged %q", i+1, got)
		}
	}
	if posts, ran := f.got(); len(posts) != 0 || len(ran) != 0 {
		t.Errorf("posted %+v, ran %+v", posts, ran)
	}
}

// A reply that does not mention the app may not be for it, so one that waits
// its turn says nothing in the channel.
func TestAReplyThatWaitsSaysNothing(t *testing.T) {
	t.Parallel()
	f := begun(t)
	f.hold, f.open, f.openAnswer = make(chan struct{}), true, chat.Answer{NotForMe: true}
	noWait := map[string]string{"wait": "no"}
	for i := range 3 {
		ts := fmt.Sprintf("1700000000.00020%d", i)
		f.deliver(dm(fmt.Sprintf("Ev001%d", i), "T0001", "U0001", ts, in(ts)), noWait)
		f.eventually(func() bool { return len(f.ran) == i+2 })
	}
	f.deliver(spoken("Ev0002", "U0001", "Bob, lunch at 1?", nil), noWait)
	time.Sleep(200 * time.Millisecond)
	if n := f.count("Up next"); n != 0 {
		t.Errorf("said up next %d times", n)
	}
	close(f.hold)
	f.h.Wait()
}
