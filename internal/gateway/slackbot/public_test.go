package slackbot_test

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// A question that takes nothing private is answered in the channel's
// thread, by an agent asked to have nothing of the person's; it names no
// one, opens no file and links to no chat.
func TestAMentionIsAnsweredInTheChannel(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.open, f.home = true, map[string]string{"pay.csv": "secret"}
	f.openAnswer = chat.Answer{Text: "It runs apps. <!channel> [pay](/files/view?path=pay.csv)"}
	f.deliver(mentioned("U0001", "<@U0BOT> how does it work?", map[string]any{"thread_ts": "1700000000.000010"}), nil)
	posts, ran := f.got()
	if len(ran) != 0 || len(f.openly) != 1 || !f.openly[0].Public || !strings.Contains(f.openly[0].Text, `"Carol": The export is broken`) {
		t.Fatalf("ran %+v, openly %+v", ran, f.openly)
	}
	if len(posts) != 2 || posts[1].Channel != "C0001" || posts[1].Thread != "1700000000.000010" || !strings.Contains(f.shown[1].Markdown, "It runs apps.") {
		t.Fatalf("posted %+v", posts)
	}
	if strings.Contains(f.raw[1], `<!channel`) || strings.Contains(f.raw[1], `\u003c!channel`) || strings.Contains(f.raw[1], "/chat/") {
		t.Errorf("posted %s", f.raw[1])
	}
	if !slices.Equal(f.deleted, []string{"ts-1"}) || slices.ContainsFunc(f.asked, func(a string) bool {
		return strings.HasPrefix(a, "/files.") || strings.HasPrefix(a, "/chat.postEphemeral")
	}) {
		t.Errorf("deleted %v, asked %v", f.deleted, f.asked)
	}
}

// noWay is a network that a post finds no way into while left is above
// zero: nothing of it reaches Slack.
type noWay struct{ left atomic.Int32 }

func (n *noWay) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/chat.postMessage") && n.left.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EADDRNOTAVAIL}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A post that never left is sent again: Slack cannot have taken it.
func TestAPostThatNeverLeftIsSentAgain(t *testing.T) {
	t.Parallel()
	slack := &noWay{}
	f := inChannel(t, func(c *slackbot.Config) { c.HTTP = &http.Client{Transport: slack} })
	f.open, f.openAnswer = true, chat.Answer{Text: "It runs apps."}
	slack.left.Store(1)
	f.deliver(mentioned("U0001", "<@U0BOT> how does it work?", nil), nil)
	if posts, _ := f.got(); len(posts) != 2 || posts[0].Channel != "C0001" || posts[1].Channel != "C0001" {
		t.Errorf("posted %+v", posts)
	}
}

// What goes wrong in the open is answered in private, and the channel is
// told why in the app's own words, and nothing else.
func TestWhatCannotBeAnsweredInTheOpenIsAnsweredInPrivate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set func(*fixture)
		why string
	}{
		"handed over": {func(f *fixture) { f.openAnswer = chat.Answer{Private: true, Text: "Dana earns 10"} }, "uses your own access"},
		"an old chat": {func(f *fixture) { f.openErr = errors.New("no such address") }, "could not answer here"},
		"half": {func(f *fixture) {
			f.openAnswer, f.openErr, f.lateErr = chat.Answer{Text: "Half"}, chat.ErrReplyBroken, chat.ErrReplyBroken
		}, "could not answer here"},
		"a change":     {func(f *fixture) { f.openAnswer = chat.Answer{Text: "x", Plans: []string{"p-1"}} }, "changes are made with your account"},
		"nothing said": {func(*fixture) {}, "could not answer here"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := inChannel(t)
			f.open = true
			tc.set(f)
			f.answer = chat.Answer{Text: "The private answer"}
			f.deliver(mentioned("U0001", "<@U0BOT> what did we agree?", nil), nil)
			posts, ran := f.got()
			if len(ran) != 1 || f.ids[0] == f.openIDs[0] {
				t.Fatalf("ran %+v in %v, openly in %v", ran, f.ids, f.openIDs)
			}
			var said []string
			for i, p := range posts {
				if p.Channel == "C0001" && !slices.Contains(f.deleted, "ts-"+string(rune('1'+i))) {
					said = append(said, p.Text)
				}
			}
			if want := inDM("ts-2") + tc.why + "."; !slices.Equal(said, []string{want}) {
				t.Errorf("left %q in the channel, want %q", said, want)
			}
			if f.count("The private answer") != 1 {
				t.Errorf("posted %+v", posts)
			}
		})
	}
}

// used has f's own agent use these, with the connectors there are: the wiki,
// one that is off and one the person may not use.
func (f *fixture) used(uses ...chat.Use) {
	f.t.Helper()
	for slug, c := range map[string]store.Connector{
		"wiki": {Name: "Team <!here> Wiki", Enabled: true, AllowedGroups: []string{"*"}}, "gcalendar": {Name: "Google Calendar", Enabled: true, AllowedGroups: []string{"*"}},
		"gmail": {Name: "Gmail", AllowedGroups: []string{"*"}}, "payroll": {Name: "Payroll", Enabled: true, AllowedGroups: []string{"finance"}},
	} {
		c.Slug, c.URL, c.OAuthRegistration, c.OAuthClientID = slug, "https://"+slug+".example/mcp", "static", "client-1"
		if _, err := f.db.Connectors().Create(ctx, model.Actor{Person: "admin"}, c, func(string) ([]byte, error) { return []byte("sealed"), nil }); err != nil {
			f.t.Fatal(err)
		}
	}
	f.uses = uses
}

// reasons are what the post in the channel that says why an answer is private
// said, in order.
func (f *fixture) reasons() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []string
	at := "?"
	for i, p := range f.posts {
		if p.Channel == "C0001" && strings.Contains(p.Text, "Replying in DM>: ") {
			at, got = "ts-"+strconv.Itoa(i+1)+" ", append(got, p.Text)
		}
	}
	for _, u := range f.updates {
		if text, ok := strings.CutPrefix(u, at); ok {
			got = append(got, text)
		}
	}
	return got
}

// When the answer is there, the channel reads which private things it took,
// at most three, once and as the platform names them. One that is off, that
// the person may not use or that is unknown is not named.
func TestTheChannelIsToldWhatTheAnswerTook(t *testing.T) {
	t.Parallel()
	wiki, calendar, files, apps := chat.Use{Connector: "wiki"}, chat.Use{Connector: "gcalendar"}, chat.Use{Own: chat.UsesFiles}, chat.Use{Own: chat.UsesApps}
	const named = "Team &lt; !here&gt; Wiki"
	for name, tc := range map[string]struct {
		uses []chat.Use
		want string
	}{
		"a connector":      {[]chat.Use{wiki, wiki}, "needs " + named + " access"},
		"two":              {[]chat.Use{calendar, wiki, calendar}, "needs Google Calendar and " + named + " access"},
		"in another order": {[]chat.Use{wiki, calendar}, "needs Google Calendar and " + named + " access"},
		"files":            {[]chat.Use{files}, "needs file access"},
		"apps":             {[]chat.Use{apps}, "needs app access"},
		"more than three":  {[]chat.Use{calendar, files, apps, wiki}, "needs Google Calendar, app and file access"},
		"some not to name": {[]chat.Use{{Connector: "her_salary_is_10"}, {Connector: "gmail"}, {Connector: "payroll"}, files}, "needs file access"},
		"nothing to name":  {[]chat.Use{{Connector: "payroll"}}, ""},
		"nothing private":  {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := inChannel(t)
			f.open, f.openAnswer = true, chat.Answer{Private: true}
			f.used(tc.uses...)
			// The answer is there before Slack says where it is.
			f.slow = map[string]time.Duration{"/chat.getPermalink": 100 * time.Millisecond}
			f.deliver(mentioned("U0001", "<@U0BOT> what is our policy?", nil), nil)
			want := []string{inDM("ts-2") + "uses your own access."}
			if tc.want != "" {
				want = append(want, inDM("ts-2")+tc.want+".")
			}
			if got := f.reasons(); !slices.Equal(got, want) {
				t.Errorf("the channel read %q, want %q", got, want)
			}
		})
	}
}

// It is said too of an answer that failed, and not where another reason
// brought the question to the person's agent.
func TestWhatAFailedAnswerTookIsSaid(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.open, f.openAnswer, f.err = true, chat.Answer{Private: true}, errors.New("closed")
	f.used(chat.Use{Own: chat.UsesFiles})
	f.deliver(mentioned("U0001", "<@U0BOT> what is our policy?", nil), nil)
	if got := f.reasons(); len(got) != 2 || got[1] != inDM("ts-2")+"needs file access." {
		t.Errorf("the channel read %q", got)
	}
	f = inChannel(t)
	f.open, f.openErr = true, errors.New("closed")
	f.used(chat.Use{Own: chat.UsesFiles})
	f.deliver(mentioned("U0001", "<@U0BOT> what is our policy?", nil), nil)
	if got := f.reasons(); !slices.Equal(got, []string{inDM("ts-2") + "could not answer here."}) {
		t.Errorf("the channel read %q", got)
	}
	// Its agent is not told that none failed, for one did.
	if _, ran := f.got(); len(ran) != 1 || strings.Contains(ran[0].Text, noneFailed) {
		t.Errorf("asked %+v", ran)
	}
}

// When their direct messages take no post, the thread says so: else the
// question would seem unheard.
func TestAnAnswerThatCannotBeWrittenInPrivateIsSaid(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.refusePosts = "About "
	f.deliver(mentioned("U0001", "<@U0BOT> what did we agree?", nil), nil)
	if _, ran := f.got(); len(ran) != 0 || f.count("I could not write to <@U0001> in a direct message to answer this in private. Send me a direct message instead.") != 1 {
		t.Errorf("ran %+v, posted %+v", ran, f.posts)
	}
}

// shareable is an answered mention whose answer waits to be shared, with
// the value of its button.
func shareable(t *testing.T) (*fixture, string) {
	f := inChannel(t)
	f.answer = chat.Answer{Text: "You agreed on Monday."}
	f.late = f.answer
	f.deliver(mentioned("U0001", "<@U0BOT> what did we agree?", map[string]any{"thread_ts": "1700000000.000010"}), nil)
	for i := range f.posts {
		if v := f.shown[i].Values[slackbot.ShareAction]; v != "" {
			if f.posts[i].Channel != "D0001" {
				t.Fatalf("offered %+v", f.posts[i])
			}
			return f, v
		}
	}
	t.Fatalf("no share button in %+v", f.posts)
	return nil, ""
}

// A private answer to a mention is posted in the channel's thread by one
// press of its person's, and the card then links to it.
func TestAPrivateAnswerIsSharedByItsPerson(t *testing.T) {
	t.Parallel()
	f, v := shareable(t)
	before := len(f.posts)
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: v}, nil)
	posts, _ := f.got()
	if len(posts) != before+1 || posts[before].Channel != "C0001" || posts[before].Thread != "1700000000.000010" ||
		f.shown[before].Markdown != "You agreed on Monday." || !slices.Contains(f.shown[before].Notes, "Shared by <@U0001>") {
		t.Fatalf("posted %+v %+v", posts[before:], f.shown[before])
	}
	last := len(f.updates) - 1
	if f.updates[last] != "1700000000.000900 Posted in <#C0001>. <https://team.slack.example/archives/C0001/p1|Open it>" || len(f.changed[last].Buttons) != 0 {
		t.Errorf("updates %q", f.updates)
	}
}

// No one else, no button the app did not make, and no answer that cannot
// be read posts anything in the channel.
func TestNothingElseIsShared(t *testing.T) {
	t.Parallel()
	for name, press := range map[string]func(f *fixture, v string){
		"a stranger": func(f *fixture, v string) {
			f.press1("U0009", "U0BOT", element{Action: slackbot.ShareAction, Value: v}, nil)
		},
		"a copied button": func(f *fixture, v string) {
			f.press1("U0001", "U0001", element{Action: slackbot.ShareAction, Value: v}, nil)
		},
		"another channel": func(f *fixture, v string) {
			f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: strings.Replace(v, "C0001", "C0002", 1)}, nil)
		},
		"unreadable": func(f *fixture, v string) {
			f.late, f.lateErr = chat.Answer{}, chat.ErrNotAsked
			f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: v}, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, v := shareable(t)
			before := len(f.posts)
			press(f, v)
			posts, _ := f.got()
			for _, p := range posts[before:] {
				if p.Channel != "D0001" {
					t.Errorf("posted %+v", p)
				}
			}
		})
	}
}

// goOn is the person's next message in the thread their mention was
// answered in, whose first message is as the app posted it.
func (f *fixture) goOn(event, text string) {
	f.t.Helper()
	var root struct {
		Blocks json.RawMessage `json:"blocks"`
	}
	for i, p := range f.posts {
		if strings.HasPrefix(p.Text, "About <") {
			_ = json.Unmarshal([]byte(f.raw[i]), &root)
		}
	}
	if root.Blocks == nil {
		root.Blocks = json.RawMessage("[]")
	}
	by := f.rootBy
	if by == "" {
		by = "U0BOT"
	}
	f.api["/conversations.replies"] = `{"ok":true,"messages":[{"user":"` + by + `","ts":"1700000000.000200","text":"About","blocks":` + string(root.Blocks) + `}]}`
	f.deliver(dm(event, "T0001", "U0001", text, map[string]any{"thread_ts": "1700000000.000200", "ts": "1700000000.000300"}), nil)
}

// shares are the values of the share buttons posted so far.
func (f *fixture) shares() []string {
	var out []string
	for i := range f.posts {
		if v := f.shown[i].Values[slackbot.ShareAction]; v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Every answer in the thread of a mention can be shared, not only the first.
func TestALaterAnswerIsSharedToo(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	f.answer = chat.Answer{Text: "It is on Tuesday."}
	f.late = f.answer
	f.goOn("Ev0002", "and the call?")
	all := f.shares()
	if len(all) != 2 {
		t.Fatalf("offered %q", all)
	}
	before := len(f.posts)
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: all[1]}, nil)
	if posts, _ := f.got(); len(posts) != before+1 || posts[before].Channel != "C0001" || posts[before].Thread != "1700000000.000010" || f.shown[before].Markdown != "It is on Tuesday." {
		t.Fatalf("posted %+v", posts[before:])
	}
}

// A question is shared with its choices, each reader's time in their zone.
func TestAQuestionIsSharedWithItsChoices(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	var asked chat.Asked
	if err := json.Unmarshal([]byte(`{"question":"Which time?","fields":[{"name":"s","label":"Time","kind":"choice","options":[{"start":"2026-01-05T14:00:00Z","end":"2026-01-05T14:30:00Z"}]}]}`), &asked); err != nil {
		t.Fatal(err)
	}
	f.answer = chat.Answer{Text: "Both are free:", Question: &asked}
	f.late = f.answer
	f.deliver(mentioned("U0001", "<@U0BOT> find a time", nil), nil)
	all := f.shares()
	if len(all) != 1 {
		t.Fatalf("offered %q", all)
	}
	before := len(f.posts)
	if card := f.offered(); !strings.Contains(card, "Its question and choices go with it.") {
		t.Errorf("offered %q", card)
	}
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: all[0]}, nil)
	posts, _ := f.got()
	if len(posts) != before+1 || posts[before].Channel != "C0001" || f.shown[before].Markdown != "Both are free:" ||
		!strings.Contains(strings.Join(f.shown[before].Notes, "\n"), "Which time?\n• *<!date^1767621600^{date_long}|") {
		t.Fatalf("posted %+v %+v", posts[before:], f.shown[before])
	}
}

// A thread the app did not start for a mention, whatever it says, has
// nowhere to share to.
func TestAForgedThreadIsNotShared(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.api["/conversations.replies"] = `{"ok":true,"messages":[{"user":"U0001","ts":"1700000000.000200","text":"About","blocks":[{"type":"section","block_id":"C0001_1700000000-000010.` + strings.Repeat("0", 64) + `"}]}]}`
	f.deliver(dm("Ev0002", "T0001", "U0001", "hi", map[string]any{"thread_ts": "1700000000.000200"}), nil)
	if all := f.shares(); len(all) != 0 || f.count("Done.") != 1 {
		t.Errorf("offered %q", all)
	}
}

// The same words asked again have another answer: the button under the
// first does not share the second.
func TestOnlyTheAnswerAboveTheButtonIsShared(t *testing.T) {
	t.Parallel()
	f, v := shareable(t)
	f.late = chat.Answer{Text: "Her salary is 10."}
	before := len(f.posts)
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: v}, nil)
	posts, _ := f.got()
	for _, p := range posts[before:] {
		if p.Channel != "D0001" {
			t.Errorf("posted %+v", p)
		}
	}
}

// The card that shares an answer names the private things its whole
// conversation took, as an answer may repeat what an earlier one found, also
// when the card comes back after a press; and says so when that is not all
// that can be told.
func TestTheShareCardSaysWhatTheConversationTook(t *testing.T) {
	t.Parallel()
	const unsure = "I cannot tell everything this conversation used, so the answer may hold private things."
	card := func(b blocks) string {
		if b.Values[slackbot.ShareAction] == "" {
			return ""
		}
		return strings.Join(b.Notes, "\n")
	}
	last := func(f *fixture) string { return card(f.shown[len(f.posts)-1]) }
	begin := func(uses ...chat.Use) *fixture {
		f := inChannel(t)
		f.used(uses...)
		f.answer = chat.Answer{Text: "You agreed on Monday."}
		f.late = f.answer
		f.deliver(mentioned("U0001", "<@U0BOT> what did we agree?", map[string]any{"thread_ts": "1700000000.000010"}), nil)
		return f
	}
	wiki, calendar := chat.Use{Connector: "wiki"}, chat.Use{Connector: "gcalendar"}
	f := begin(wiki, calendar, chat.Use{Own: chat.UsesApps})
	const first = "This conversation used your Google Calendar, Team &lt; !here&gt; Wiki and app access."
	if got := last(f); !strings.Contains(got, first) || strings.Contains(got, unsure) {
		t.Errorf("the card says %q", got)
	}
	f.uses = []chat.Use{{Own: chat.UsesFiles}}
	f.goOn("Ev0002", "and the call?")
	f.uses = nil
	f.goOn("Ev0003", "shorter")
	const all = "This conversation used your Google Calendar, Team &lt; !here&gt; Wiki, app and file access."
	if got := last(f); !strings.Contains(got, all) || strings.Contains(got, unsure) {
		t.Errorf("the later card says %q", got)
	}
	if !slices.Equal(f.usesOf, f.ids) {
		t.Errorf("read %q, asked in %q", f.usesOf, f.ids)
	}
	f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"not_in_channel"}`}}
	f.pressOn(slackbot.ShareAction)
	if got := card(f.changed[len(f.changed)-1]); !strings.Contains(got, all) {
		t.Errorf("the card, back, says %q", got)
	}
	f = begin()
	if got := last(f); got == "" || strings.Contains(got, "This conversation used") || strings.Contains(got, unsure) {
		t.Errorf("nothing used: the card says %q", got)
	}
	for name, tc := range map[string]struct {
		uses   []chat.Use
		change func(*fixture)
		want   string
	}{
		"a shortened one":        {[]chat.Use{calendar}, func(f *fixture) { f.shortened = true }, "This conversation used your Google Calendar access."},
		"one that is not read":   {[]chat.Use{calendar}, func(f *fixture) { f.unread = true }, ""},
		"a connector turned off": {[]chat.Use{{Connector: "gmail"}}, func(*fixture) {}, ""},
	} {
		f := begin(tc.uses...)
		tc.change(f)
		f.uses = nil
		f.goOn("Ev0002", "shorter")
		if got := last(f); !strings.Contains(got, unsure) || !strings.Contains(got, tc.want) {
			t.Errorf("%s: the card says %q", name, got)
		}
	}
}

// An answer is shared within a day of its card, as a post is posted: what it
// says may be over by then.
func TestAShareButtonWorksForADay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		after  time.Duration
		posted int
	}{"within a day": {23 * time.Hour, 1}, "after a day": {25 * time.Hour, 0}} {
		for _, action := range []string{slackbot.ShareAction, slackbot.ShareChannelAction} {
			f, _ := shareable(t)
			f.now = f.now.Add(tc.after)
			f.pressOn(action)
			if n := len(f.inC()); n != tc.posted || f.said("That answer is over a day old, so I shared nothing. Ask again to share a new one.") != (tc.posted == 0) {
				t.Errorf("%s, %s: posted %d, %+v", name, action, n, f.posts)
			}
		}
	}
}
