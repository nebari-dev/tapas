package slackbot_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/store"
)

// proposing is an answered mention in a thread of C0001 whose agent asks to
// post p there, on a Slack that takes files.
func proposing(t *testing.T, files map[string]string, p chat.Post) *fixture {
	t.Helper()
	f := proposal(t, files, p)
	f.askForIt()
	return f
}

// proposal is proposing before the mention.
func proposal(t *testing.T, files map[string]string, p chat.Post) *fixture {
	t.Helper()
	f := inChannel(t)
	f.home = files
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`
	f.api["/files.completeUploadExternal"] = `{"ok":true,"files":[{"id":"F0009"}]}`
	f.api["/upload/1"] = "OK"
	f.answer = chat.Answer{Text: "Press Post.", Posts: []chat.Post{p}}
	f.late = f.answer
	return f
}

func (f *fixture) askForIt() {
	f.deliver(mentioned("U0001", "<@U0BOT> share the video here", map[string]any{"thread_ts": "1700000000.000010"}), nil)
}

// video is a post of a video as a new message.
func video(t *testing.T) *fixture {
	return proposing(t, map[string]string{"out/launch.mp4": "frames"}, chat.Post{
		Text: "The **launch** video is ready.", Files: []string{"out/launch.mp4"}, Place: chat.PlaceChannel,
	})
}

// button is the value of the last button with that action, on a card that
// was changed or as posted; "" when none.
func (f *fixture) button(action string) string {
	for i := len(f.changed) - 1; i >= 0; i-- {
		if v := f.changed[i].Values[action]; v != "" {
			return v
		}
	}
	for i := len(f.posts) - 1; i >= 0; i-- {
		if v := f.shown[i].Values[action]; v != "" {
			return v
		}
	}
	return ""
}

func (f *fixture) pressOn(action string) {
	f.t.Helper()
	v := f.button(action)
	if v == "" {
		f.t.Fatalf("no button %s in %+v", action, f.shown)
	}
	f.press1("U0001", "U0BOT", element{Action: action, Value: v}, nil)
}

// inC are the indexes of the posts in the channel that are no notice of the
// app's own.
func (f *fixture) inC() []int {
	var out []int
	for i, p := range f.posts {
		if p.Channel == "C0001" && p.Text != "Working on it." && !strings.Contains(p.Text, "Replying in DM>: ") {
			out = append(out, i)
		}
	}
	return out
}

func (f *fixture) completed() []string {
	return slices.DeleteFunc(slices.Clone(f.asked), func(a string) bool { return !strings.HasPrefix(a, "/files.completeUploadExternal ") })
}

// said reports whether the person was told text, on a card or in a reply.
func (f *fixture) said(text string) bool {
	posts, _ := f.got()
	return strings.Contains(strings.Join(f.updates, "\n"), text) ||
		slices.ContainsFunc(posts, func(p post) bool { return p.Channel == "D0001" && strings.Contains(p.Text, text) })
}

// What the agent asks to post is shown to the person whole, and is posted
// with its files as a new message once they press Post, not before.
func TestAPostGoesInTheChannelWhenItsPersonPresses(t *testing.T) {
	t.Parallel()
	f := video(t)
	if !strings.Contains(f.questions[0].Text, "I asked this in the Slack channel with the id C0001.") {
		t.Errorf("asked %q", f.questions[0].Text)
	}
	// The file is theirs to open first, in their direct messages.
	if done := f.completed(); len(f.inC()) != 0 || len(done) != 1 || !strings.Contains(done[0], `"channel_id":"D0001"`) {
		t.Fatalf("before the press: %+v, %q", f.posts, done)
	}
	f.asked = nil
	last := len(f.posts) - 1
	card := f.shown[last]
	notes := strings.Join(card.Notes, "\n")
	if f.posts[last].Channel != "D0001" || !strings.Contains(notes, "The **launch** video is ready.") ||
		!strings.Contains(notes, "*Post this in <#C0001>, as a new message?*") || !strings.Contains(notes, "launch.mp4") ||
		!slices.Equal(card.Buttons, []string{"Post " + slackbot.PostAction, "Cancel " + slackbot.CancelAction}) {
		t.Fatalf("card %+v in %+v", card, f.posts[last])
	}
	if len(f.shares()) != 0 {
		t.Error("the answer about the post is offered too")
	}
	f.pressOn(slackbot.PostAction)
	at := f.inC()
	if len(at) != 1 || f.posts[at[0]].Thread != "" || f.shown[at[0]].Markdown != "The **launch** video is ready." ||
		!slices.Contains(f.shown[at[0]].Notes, "Shared by <@U0001>") {
		t.Fatalf("posted %+v", f.posts)
	}
	done := f.completed()
	if len(done) != 1 || !strings.Contains(done[0], `"channel_id":"C0001"`) || strings.Contains(done[0], "thread_ts") ||
		!strings.Contains(done[0], `"title":"launch.mp4"`) || !slices.Contains(f.asked, "/upload/1 frames") {
		t.Fatalf("files %q", f.asked)
	}
	if u := f.updates[len(f.updates)-1]; u != "1700000000.000900 Posted in <#C0001>. <https://team.slack.example/archives/C0001/p1|Open it>" {
		t.Errorf("the card says %q", u)
	}
	// Pressed again, on a card that still shows the button.
	f.pressOn(slackbot.PostAction)
	if len(f.inC()) != 1 || len(f.completed()) != 1 {
		t.Errorf("posted twice: %+v", f.posts)
	}
}

// Asked for in the thread, it goes there, files too.
func TestAPostGoesInTheThread(t *testing.T) {
	t.Parallel()
	f := proposing(t, map[string]string{"a.csv": "1"}, chat.Post{Text: "Numbers", Files: []string{"a.csv"}, Place: "thread"})
	f.pressOn(slackbot.PostAction)
	at, done := f.inC(), f.completed()[1:]
	if len(at) != 1 || f.posts[at[0]].Thread != "1700000000.000010" || len(done) != 1 || !strings.Contains(done[0], `"thread_ts":"1700000000.000010"`) {
		t.Fatalf("posted %+v, %q", f.posts, done)
	}
}

// A file that is not the one shown is not posted, nor is anything else.
func TestAChangedFileIsNotPosted(t *testing.T) {
	t.Parallel()
	f := video(t)
	f.home["out/launch.mp4"] = "salary"
	f.pressOn(slackbot.PostAction)
	if len(f.inC()) != 0 || len(f.completed()) != 1 {
		t.Fatalf("posted %+v, %q", f.posts, f.completed())
	}
	if !f.said("Not posted: launch.mp4 changed after you were shown it.") {
		t.Errorf("said %q", f.updates)
	}
}

// Only its person posts it, with the app's own button, and not once
// canceled.
func TestNothingElsePostsIt(t *testing.T) {
	t.Parallel()
	for name, press := range map[string]func(*fixture){
		"a stranger": func(f *fixture) {
			f.press1("U0009", "U0BOT", element{Action: slackbot.PostAction, Value: f.button(slackbot.PostAction)}, nil)
		},
		"someone else": func(f *fixture) {
			f.press1("U0002", "U0BOT", element{Action: slackbot.PostAction, Value: f.button(slackbot.PostAction)}, nil)
		},
		"a copied button": func(f *fixture) {
			f.press1("U0001", "U0001", element{Action: slackbot.PostAction, Value: f.button(slackbot.PostAction)}, nil)
		},
		"another button's stamp": func(f *fixture) {
			f.press1("U0001", "U0BOT", element{Action: slackbot.PostAction, Value: f.button(slackbot.CancelAction)}, nil)
		},
		"canceled": func(f *fixture) {
			f.pressOn(slackbot.CancelAction)
			if !f.said("Canceled. Nothing was posted.") {
				f.t.Errorf("said %q", f.updates)
			}
			f.pressOn(slackbot.PostAction)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := video(t)
			press(f)
			if len(f.inC()) != 0 || len(f.completed()) != 1 {
				t.Errorf("posted %+v", f.posts)
			}
		})
	}
}

// When Slack refuses, the person reads why, nothing is left in the channel,
// and the button works again.
func TestARefusedPostIsSaidAndCanBeTriedAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ path, code, why string }{
		"not there":     {"/chat.postMessage", "not_in_channel", "the app is not in that channel. Invite it there"},
		"no such scope": {"/files.getUploadURLExternal", "missing_scope", "an admin must give the Slack app the files:write permission"},
		"the files":     {"/files.completeUploadExternal", "restricted_action", "Slack does not let the app post there"},
		"too long":      {"/chat.postMessage", "invalid_arguments", "Slack refused it (invalid_arguments)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := video(t)
			f.next = map[string][]string{tc.path: {`{"ok":false,"error":"` + tc.code + `"}`}}
			f.pressOn(slackbot.PostAction)
			if !f.said("I could not post in <#C0001>: "+tc.why) || !f.said("Nothing was posted.") {
				t.Errorf("said %+v", f.posts)
			}
			for _, i := range f.inC() {
				if ts := "ts-" + strconv.Itoa(i+1); !slices.Contains(f.deleted, ts) {
					t.Errorf("%s is still there; took back %q", ts, f.deleted)
				}
			}
			if b := f.changed[len(f.changed)-1].Buttons; len(b) != 2 {
				t.Errorf("the card has the buttons %q", b)
			}
			before := len(f.inC())
			f.pressOn(slackbot.PostAction)
			if len(f.inC()) != before+1 || !f.said("Posted in <#C0001>.") {
				t.Errorf("pressed again: %+v", f.posts)
			}
		})
	}
}

// A post Slack did not confirm may be there: it is not sent again, and the
// person is told to look. So is one it failed on in words that are no firm
// refusal, and so are files.
func TestAPostSlackDidNotConfirmIsNotRepeated(t *testing.T) {
	t.Parallel()
	failed := func(path, code string) func(*fixture) {
		return func(f *fixture) { f.next = map[string][]string{path: {`{"ok":false,"error":"` + code + `"}`}} }
	}
	for name, fail := range map[string]func(*fixture){
		"no answer":           func(f *fixture) { f.failing = map[string]int{"/chat.postMessage": 1} },
		"fatal_error":         failed("/chat.postMessage", "fatal_error"),
		"internal_error":      failed("/chat.postMessage", "internal_error"),
		"service_unavailable": failed("/chat.postMessage", "service_unavailable"),
		"a new code":          failed("/chat.postMessage", "who_knows"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := video(t)
			fail(f)
			f.pressOn(slackbot.PostAction)
			f.pressOn(slackbot.PostAction)
			if len(f.inC()) != 0 || !f.said("Slack did not confirm the post, so it may be in <#C0001>. Look there before you ask for it again.") {
				t.Errorf("posted %+v, said %q", f.posts, f.updates)
			}
		})
	}
	f := video(t)
	failed("/files.completeUploadExternal", "fatal_error")(f)
	f.pressOn(slackbot.PostAction)
	f.pressOn(slackbot.PostAction)
	if at := f.inC(); len(at) != 1 || slices.Contains(f.deleted, "ts-"+strconv.Itoa(at[0]+1)) || !f.said("Slack did not confirm its files") {
		t.Errorf("posted %+v, said %q", f.posts, f.updates)
	}
}

// A press outlives the gateway that took it: another posts it, unless it may
// be there already.
func TestAPressSurvivesARestart(t *testing.T) {
	t.Parallel()
	for name, sending := range map[string]bool{"before it was sent": false, "while it was sent": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := video(t)
			id, _, _ := strings.Cut(f.button(slackbot.PostAction), ".")
			x := f.db.SlackPosts()
			if ok, err := x.Press(ctx, id, f.alice, "D0001/1700000000.000100/1700000000.000900", f.now, f.now.Add(-time.Minute)); err != nil || !ok {
				t.Fatalf("press: %v, %v", ok, err)
			}
			if sending {
				if _, err := x.Send(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			f.h.Resume(ctx)
			f.h.Wait()
			f.h.Resume(ctx)
			f.h.Wait()
			if sending {
				if len(f.inC()) != 0 || !f.said("so it may be in <#C0001>") {
					t.Errorf("posted %+v, said %q", f.posts, f.updates)
				}
				return
			}
			if len(f.inC()) != 1 || !f.said("Posted in <#C0001>.") {
				t.Errorf("posted %+v, said %q", f.posts, f.updates)
			}
		})
	}
}

// What cannot be posted has no card, and the person is told why.
func TestWhatCannotBePostedHasNoCard(t *testing.T) {
	t.Parallel()
	home := map[string]string{"a.csv": "1", "empty": "", ".ssh/id": "key"}
	for name, tc := range map[string]struct {
		post chat.Post
		why  string
	}{
		"a hidden file":     {chat.Post{Text: "x", Files: []string{".ssh/id"}}, "id is not a file I may send"},
		"no such file":      {chat.Post{Text: "x", Files: []string{"gone.csv"}}, "I could not send you gone.csv to look at first"},
		"an empty file":     {chat.Post{Text: "x", Files: []string{"empty"}}, "I could not send you empty to look at first"},
		"too many":          {chat.Post{Text: "x", Files: []string{"a", "b", "c", "d", "e", "f"}}, "at most 5 files"},
		"no words":          {chat.Post{Text: " \n", Files: []string{"a.csv"}}, "it has no text"},
		"too long":          {chat.Post{Text: strings.Repeat("x", 3001)}, "longer than 3000 characters"},
		"hidden characters": {chat.Post{Text: "Hi\U000e0041"}, "characters that do not show"},
		"a hidden name":     {chat.Post{Text: "x", Files: []string{"a\U000e0101.csv"}}, "is not a file I may send"},
		"blank space":       {chat.Post{Text: "Hi" + strings.Repeat("\u2003\u00a0", 9)}, "blank space"},
		"trailing spaces":   {chat.Post{Text: "Hi" + strings.Repeat(" \t", 9)}, "blank space"},
		"a padded name":     {chat.Post{Text: "x", Files: []string{"a\u2003.csv"}}, "is not a file I may send"},
		"hidden selectors":  {chat.Post{Text: "Hi\U000e0101"}, "characters that do not show"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := proposing(t, home, tc.post)
			if f.button(slackbot.PostAction) != "" || !f.said("I could not prepare the post for <#C0001>: ") || !f.said(tc.why) {
				t.Errorf("posted %+v", f.posts)
			}
		})
	}
}

// A post notifies no group and no person, on the card as in the channel.
func TestAPostNotifiesNoOne(t *testing.T) {
	t.Parallel()
	f := proposing(t, nil, chat.Post{Text: "<!channel> @here <@U0002> <!subteam^S1> look", Place: chat.PlaceChannel})
	card := strings.Join(f.shown[len(f.posts)-1].Notes, "\n")
	f.pressOn(slackbot.PostAction)
	at := f.inC()
	if len(at) != 1 || !strings.Contains(card, f.shown[at[0]].Markdown) {
		t.Fatalf("posted %+v", f.posts)
	}
	for _, bad := range []string{"<!", "<@U0002", "@here"} {
		if strings.Contains(f.shown[at[0]].Markdown, bad) || strings.Contains(f.posts[at[0]].Text, bad) {
			t.Errorf("%q is in %q", bad, card)
		}
	}
}

// Without a channel it was asked in there is nowhere to post.
func TestAPostNeedsTheChannelItWasAskedIn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.answer = chat.Answer{Text: "Press Post.", Posts: []chat.Post{{Text: "x", Place: chat.PlaceChannel}}}
	f.deliver(dm("Ev0001", "T0001", "U0001", "share it in general", nil), nil)
	if f.button(slackbot.PostAction) != "" || !f.said("I can only post in a channel you asked me in. Mention me there and ask again.") {
		t.Errorf("posted %+v", f.posts)
	}
}

// What an agent in the open asks to post is not even offered.
func TestAnOpenAnswerPostsNothing(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.open, f.openAnswer = true, chat.Answer{Text: "Hi", Posts: []chat.Post{{Text: "x", Place: chat.PlaceChannel}}}
	f.deliver(mentioned("U0001", "<@U0BOT> hi", nil), nil)
	if f.button(slackbot.PostAction) != "" || len(f.inC()) != 1 {
		t.Errorf("posted %+v", f.posts)
	}
}

// An answer is shared with its files, in the thread or as a new message, as
// its person presses, once.
func TestAnAnswerIsSharedWithItsFiles(t *testing.T) {
	t.Parallel()
	for action, thread := range map[string]string{slackbot.ShareAction: "1700000000.000010", slackbot.ShareChannelAction: ""} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			f := proposing(t, map[string]string{"a.png": "png", "empty": ""}, chat.Post{})
			f.answer = chat.Answer{Text: "The plot.", Files: []string{"a.png", "empty"}}
			f.late = f.answer
			f.goOn("Ev0002", "plot it")
			last := len(f.posts) - 1
			if n := strings.Join(f.shown[last].Notes, "\n"); !strings.Contains(n, "a.png") || strings.Contains(n, "empty") ||
				!slices.Equal(f.shown[last].Buttons, []string{"Share in thread " + slackbot.ShareAction, "Share in channel " + slackbot.ShareChannelAction}) {
				t.Fatalf("offered %+v", f.shown[last])
			}
			before := len(f.completed())
			// The other button, and the same again, on a card that still shows them.
			for _, a := range []string{action, slackbot.ShareAction, slackbot.ShareChannelAction} {
				f.pressOn(a)
			}
			at, done := f.inC(), f.completed()[before:]
			if len(at) != 1 || f.posts[at[0]].Thread != thread || f.shown[at[0]].Markdown != "The plot." || len(done) != 1 {
				t.Fatalf("posted %+v, %q", f.posts, done)
			}
			var in struct {
				Thread string `json:"thread_ts"`
				Files  []any
			}
			_ = json.Unmarshal([]byte(strings.TrimPrefix(done[0], "/files.completeUploadExternal ")), &in)
			if in.Thread != thread || len(in.Files) != 1 {
				t.Errorf("files %q", done)
			}
		})
	}
}

// An answer whose file changed since is not shared.
func TestAnAnswerWithAChangedFileIsNotShared(t *testing.T) {
	t.Parallel()
	f := proposing(t, map[string]string{"a.png": "png"}, chat.Post{})
	f.answer = chat.Answer{Text: "The plot.", Files: []string{"a.png"}}
	f.late = f.answer
	f.goOn("Ev0002", "plot it")
	f.home["a.png"] = "salary"
	f.pressOn(slackbot.ShareChannelAction)
	if len(f.inC()) != 0 || !f.said("Not posted: a.png changed after you were shown it.") {
		t.Errorf("posted %+v, said %q", f.posts, f.updates)
	}
}

// What is out of sight in a formatted message, such as a link's address or a
// comment, is in view on the card of a post, and what is posted is what was
// written. The offer to share an answer shows it too.
func TestAnAddressBehindWordsIsShown(t *testing.T) {
	t.Parallel()
	text := "See [the plan](https://example.com/?q=salary-10) <img src=x>\n\n[ref]: https://example.org/hidden"
	posted := func(f *fixture) {
		t.Helper()
		if at := f.inC(); len(at) != 1 || f.shown[at[0]].Markdown != text {
			t.Errorf("posted %+v", f.posts)
		}
	}
	f := proposing(t, nil, chat.Post{Text: text, Place: chat.PlaceChannel})
	if b := f.shown[len(f.posts)-1]; !strings.Contains(strings.Join(b.Notes, "\n"), text) || b.Markdown != "" {
		t.Errorf("shown %+v", b)
	}
	f.pressOn(slackbot.PostAction)
	posted(f)
	f = proposing(t, nil, chat.Post{})
	f.answer = chat.Answer{Text: text}
	f.late = f.answer
	f.goOn("Ev0002", "and the plan?")
	if card := f.offered(); !strings.Contains(card, text) {
		t.Errorf("offered %q", card)
	}
	f.pressOn(slackbot.ShareAction)
	posted(f)
}

// An answer Slack may not show all of is on its offer as it is posted, to the
// letter; any other is not repeated there.
func TestWhatSlackMayHideIsOnTheOffer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text   string
		hidden bool
	}{
		"plain":           {"**On track**, see _the plan_:\n\n1. `a`\n2. b", false},
		"a comment":       {"On track.\n\n<!-- salary 10 -->", true},
		"a reference":     {"On track.\n\n[r]: https://example.org/salary", true},
		"a title":         {"On [track](https://example.org \"salary\").", true},
		"a fence's words": {"```go salary\nx\n```", true},
		"another fence":   {"~~~ salary\nx\n~~~", true},
		"a table's cell":  {"| a |\n|---|\n| b | salary |", true},
		"an entity":       {"On track.&#8203;&zwnj;", true},
		"a list's number": {"1. Alice\n12000. Bob", true},
		"in a quote":      {"> 1. Alice\n> 12000) Bob", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := shareable(t)
			f.answer = chat.Answer{Text: tc.text}
			f.late = f.answer
			f.goOn("Ev0002", "and?")
			card := f.offered()
			f.pressOn(slackbot.ShareChannelAction)
			at := f.inC()
			if len(at) != 1 {
				t.Fatalf("posted %+v", f.posts)
			}
			if strings.Contains(card, f.shown[at[0]].Markdown) != tc.hidden || strings.Contains(card, "This is all of the text that goes") != tc.hidden {
				t.Errorf("offered %q", card)
			}
		})
	}
}

// offered is what the last offer to share an answer says.
func (f *fixture) offered() string {
	for i := len(f.posts) - 1; i >= 0; i-- {
		if f.shown[i].Values[slackbot.ShareAction] != "" {
			return strings.Join(f.shown[i].Notes, "\n")
		}
	}
	return ""
}

// stamped is id with the app's stamp for the button action.
func stamped(action, id string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("tapas-slack-button\x00" + action + "\x00D0001\x00" + id))
	return id + "." + hex.EncodeToString(m.Sum(nil))
}

// oldOffer is the id on the share button v as the version before had it, whose
// card said that they see the post first.
func oldOffer(v string) string {
	id, _, _ := strings.Cut(v, ".")
	return strings.TrimSuffix(id, "_now")
}

// An offer of the version before said that they see the post first: a press
// posts nothing yet and shows the offer as it is now.
func TestAnOldOfferIsMadeAnewFirst(t *testing.T) {
	t.Parallel()
	f, v := shareable(t)
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: stamped(slackbot.ShareAction, oldOffer(v))}, nil)
	card := f.changed[len(f.changed)-1]
	if len(f.inC()) != 0 || card.Values[slackbot.ShareAction] != v || !strings.Contains(strings.Join(card.Notes, "\n"), "One press posts it") {
		t.Fatalf("posted %+v, the card is %+v", f.posts, card)
	}
	f.pressOn(slackbot.ShareAction)
	if len(f.inC()) != 1 {
		t.Errorf("posted %+v", f.posts)
	}
}

// waiting is an answer whose card of the version before, with Post and
// Cancel, waits; it has the buttons' values.
func waiting(t *testing.T) (f *fixture, post, cancel string) {
	t.Helper()
	f, v := shareable(t)
	b, _ := json.Marshal(map[string]string{"text": "You agreed on Monday.", "channel": "C0001", "thread": "1700000000.000010", "user": "U0001", "offer": oldOffer(v)})
	if _, err := f.db.SlackPosts().Add(ctx, "p1", f.alice, b, f.now); err != nil {
		t.Fatal(err)
	}
	return f, stamped(slackbot.PostAction, "p1"), stamped(slackbot.CancelAction, "p1")
}

// A shared answer's card of the version before still posts it, once, or
// offers it again, also after a failure.
func TestAnOldCardOfASharedAnswerStillWorks(t *testing.T) {
	t.Parallel()
	press := func(f *fixture, action, v string) { f.press1("U0001", "U0BOT", element{Action: action, Value: v}, nil) }
	f, post, _ := waiting(t)
	press(f, slackbot.PostAction, post)
	press(f, slackbot.PostAction, post)
	if at := f.inC(); len(at) != 1 || f.posts[at[0]].Thread != "1700000000.000010" || !f.said("Posted in <#C0001>.") {
		t.Errorf("posted %+v", f.posts)
	}
	for name, do := range map[string]func(f *fixture, post, cancel string){
		"canceled": func(f *fixture, _, cancel string) { press(f, slackbot.CancelAction, cancel) },
		"refused": func(f *fixture, post, _ string) {
			f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"not_in_channel"}`}}
			press(f, slackbot.PostAction, post)
		},
	} {
		f, post, cancel := waiting(t)
		do(f, post, cancel)
		if b := f.changed[len(f.changed)-1]; len(b.Buttons) != 2 || b.Values[slackbot.ShareAction] == "" || len(f.inC()) != 0 {
			t.Fatalf("%s: the card is %+v", name, b)
		}
		f.pressOn(slackbot.ShareChannelAction)
		press(f, slackbot.PostAction, post)
		if at := f.inC(); len(at) != 1 || f.posts[at[0]].Thread != "" {
			t.Errorf("%s: posted %+v", name, f.posts)
		}
	}
}

// When Slack refuses a shared answer, the person reads why and both buttons
// are back: one press tries again, in the place then pressed.
func TestARefusedShareCanBeTriedAgain(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"not_in_channel"}`}}
	f.pressOn(slackbot.ShareAction)
	if b := f.changed[len(f.changed)-1]; len(f.inC()) != 0 || !f.said("the app is not in that channel. Invite it there") ||
		!slices.Equal(b.Buttons, []string{"Share in thread " + slackbot.ShareAction, "Share in channel " + slackbot.ShareChannelAction}) {
		t.Fatalf("posted %+v, the card is %+v", f.posts, b)
	}
	f.pressOn(slackbot.ShareChannelAction)
	f.pressOn(slackbot.ShareAction)
	if at := f.inC(); len(at) != 1 || f.posts[at[0]].Thread != "" || !f.said("Posted in <#C0001>.") {
		t.Errorf("posted %+v", f.posts)
	}
}

// A pressed share outlives the gateway that took it: the next posts it, or
// offers it again when the press is too old.
func TestAPressedShareSurvivesARestart(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]bool{"soon": false, "late": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, post, _ := waiting(t)
			id, _, _ := strings.Cut(post, ".")
			if ok, err := f.db.SlackPosts().Press(ctx, id, f.alice, "D0001/1700000000.000100/1700000000.000900", f.now, f.now.Add(-time.Minute)); err != nil || !ok {
				t.Fatalf("press: %v, %v", ok, err)
			}
			if late {
				f.now = f.now.Add(61 * time.Minute)
			}
			for range 2 {
				f.h.Resume(ctx)
				f.h.Wait()
			}
			if !late {
				if len(f.inC()) != 1 || !f.said("Posted in <#C0001>.") {
					t.Errorf("posted %+v", f.posts)
				}
				return
			}
			if len(f.inC()) != 0 || !f.said("your press was over an hour ago") {
				t.Fatalf("posted %+v", f.posts)
			}
			f.pressOn(slackbot.ShareAction)
			if len(f.inC()) != 1 || len(f.changed[len(f.changed)-1].Buttons) != 0 {
				t.Errorf("pressed again: %+v", f.posts)
			}
		})
	}
}

// While a refused press puts the buttons back, no other press is taken: what
// that one says on the card would be gone.
func TestTheButtonsAreBackBeforeAnotherPressIsTaken(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"not_in_channel"}`}}
	drawn := 0
	f.onUpdate = func(b blocks) {
		if len(b.Buttons) == 0 {
			return
		}
		drawn++
		if held, err := f.db.SlackPosts().Claim(ctx, f.now.Add(time.Hour), f.now.Add(2*time.Hour), 10); err != nil || len(held) != 1 {
			t.Errorf("another press would be taken: %+v, %v", held, err)
		}
	}
	f.pressOn(slackbot.ShareAction)
	if drawn != 1 {
		t.Errorf("drawn %d times", drawn)
	}
}

// An old offer pressed again once its answer was shared does not get its
// buttons back.
func TestAnOldOfferIsNotMadeAnewOnceShared(t *testing.T) {
	t.Parallel()
	f, v := shareable(t)
	f.pressOn(slackbot.ShareAction)
	n := len(f.updates)
	f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: stamped(slackbot.ShareAction, oldOffer(v))}, nil)
	if len(f.updates) != n {
		t.Errorf("the card became %q", f.updates[n:])
	}
}

// Only someone in the channel posts there, as Slack says when they press;
// when it cannot say, nothing is posted. The buttons work again.
func TestOnlySomeoneInTheChannelPostsThere(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fail func(*fixture)
		why  string
	}{
		"left": {func(f *fixture) {
			f.next = map[string][]string{"/chat.postEphemeral": {`{"ok":false,"error":"user_not_in_channel"}`}}
		}, "you are not in that channel. Join it first"},
		"no answer": {func(f *fixture) { f.failing = map[string]int{"/chat.postEphemeral": 1} }, "Slack did not answer"},
	} {
		for kind, action := range map[string]string{"an answer": slackbot.ShareAction, "a post": slackbot.PostAction} {
			t.Run(name+", "+kind, func(t *testing.T) {
				t.Parallel()
				var f *fixture
				if action == slackbot.PostAction {
					f = video(t)
				} else {
					f, _ = shareable(t)
				}
				files := len(f.asked)
				tc.fail(f)
				f.pressOn(action)
				if len(f.inC()) != 0 || !f.said("I could not post in <#C0001>: "+tc.why+". Nothing was posted.") || len(f.changed[len(f.changed)-1].Buttons) != 2 ||
					slices.ContainsFunc(f.asked[files:], func(a string) bool { return strings.HasPrefix(a, "/files.") }) {
					t.Fatalf("posted %+v, asked %q", f.posts, f.asked[files:])
				}
				f.pressOn(action)
				if len(f.inC()) != 1 || !slices.ContainsFunc(f.asked, func(a string) bool {
					return strings.HasPrefix(a, "/chat.postEphemeral ") && strings.Contains(a, `"channel":"C0001"`) && strings.Contains(a, `"user":"U0001"`)
				}) {
					t.Errorf("pressed again: %+v", f.posts)
				}
			})
		}
	}
}

// Both buttons pressed at once post one answer.
func TestPressesAtOnceShareOnce(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	values := map[string]string{}
	for _, a := range []string{slackbot.ShareAction, slackbot.ShareChannelAction} {
		values[a] = f.button(a)
	}
	var wg sync.WaitGroup
	for range 4 {
		for a, v := range values {
			wg.Go(func() { f.press1("U0001", "U0BOT", element{Action: a, Value: v}, nil) })
		}
	}
	wg.Wait()
	if len(f.inC()) != 1 {
		t.Errorf("posted %+v", f.posts)
	}
}

// A share Slack did not confirm is not sent again, whichever button is
// pressed.
func TestAShareSlackDidNotConfirmIsNotRepeated(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	f.failing = map[string]int{"/chat.postMessage": 1}
	f.pressOn(slackbot.ShareAction)
	f.pressOn(slackbot.ShareChannelAction)
	if len(f.inC()) != 0 || !f.said("Slack did not confirm the post, so it may be in <#C0001>.") {
		t.Errorf("posted %+v, said %q", f.posts, f.updates)
	}
}

// An answer of which the person was not shown all is not offered: its words
// or its question could not be posted, or only as plain text.
func TestAnAnswerThatWasNotShownIsNotOffered(t *testing.T) {
	t.Parallel()
	which := &chat.Asked{Question: "Which?", Fields: []chat.AskedField{{Name: "s", Label: "Time", Kind: chat.OneOf, Options: []chat.AskedOption{{Label: "a"}, {Label: "b"}}}}}
	refuse := func(text string) func(*fixture) { return func(f *fixture) { f.refusePosts = text } }
	// The note is posted first.
	plain := func(posted int) func(*fixture) {
		return func(f *fixture) { f.refuseBlocks = len(f.posts) + 1 + posted }
	}
	for name, tc := range map[string]struct {
		answer chat.Answer
		fail   func(*fixture)
		posted string
	}{
		"the words":          {chat.Answer{Text: "Unseen.", Question: which}, refuse("Unseen"), "Which?\n• a\n• b"},
		"the question":       {chat.Answer{Text: "Pick one.", Question: which}, refuse("Which?"), "Pick one."},
		"only a question":    {chat.Answer{Question: which}, refuse("Which?"), ""},
		"plain words":        {chat.Answer{Text: "Plain."}, plain(0), "Plain."},
		"plain words, asked": {chat.Answer{Text: "Plain.", Question: which}, plain(0), "Plain."},
		"a plain question":   {chat.Answer{Text: "Pick one.", Question: which}, plain(1), "Which?\n• a\n• b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := shareable(t)
			f.answer, f.late = tc.answer, tc.answer
			tc.fail(f)
			f.goOn("Ev0002", "and?")
			if len(f.shares()) != 1 || tc.posted != "" && f.count(tc.posted) != 1 {
				t.Errorf("offered %q in %+v", f.shares(), f.posts)
			}
		})
	}
}

// An answer is offered also when the note before it could not be posted.
func TestAnAnswerWithoutANoteIsOffered(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"fatal_error"}`}}
	f.goOn("Ev0002", "and?")
	if len(f.shares()) != 2 {
		t.Errorf("offered %q in %+v", f.shares(), f.posts)
	}
}

// An answer with characters that do not show, anywhere, is not offered, and
// one offered by a version before is not shared.
func TestAnAnswerWithHiddenCharactersIsNotShared(t *testing.T) {
	t.Parallel()
	ask := func(q, o string) *chat.Asked {
		return &chat.Asked{Question: q, Fields: []chat.AskedField{{Name: "s", Label: "Time", Kind: chat.OneOf, Options: []chat.AskedOption{{Label: o}, {Label: "x"}}}}}
	}
	const why = "characters that do not show"
	for name, a := range map[string]chat.Answer{
		"text":     {Text: "Hi\U000e0101"},
		"blanks":   {Text: "Hi\u2003 there"},
		"trailing": {Text: "Hi \t \t"},
		"file":     {Text: "Hi", Files: []string{"a\U000e0101.csv"}},
		"question": {Text: "Hi", Question: ask("Which\u034f?", "a")},
		"padding":  {Text: "Hi", Question: ask("Which?", "a\u2003b")},
		"option":   {Text: "Hi", Question: ask("Which?", "a\ufe01")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, v := shareable(t)
			f.answer, f.late = a, a
			before := len(f.shares())
			f.goOn("Ev0002", "hi")
			if len(f.shares()) != before || !f.said(why) {
				t.Errorf("offered %q, posted %+v", f.shares(), f.posts)
			}
			// A button without the answer's digest.
			id := oldOffer(v)
			id = id[:strings.LastIndex(id, "_")]
			n := len(f.posts)
			f.press1("U0001", "U0BOT", element{Action: slackbot.ShareAction, Value: stamped(slackbot.ShareAction, id)}, nil)
			if len(f.inC()) != 0 || len(f.posts) != n+1 || !strings.Contains(f.posts[n].Text, why) {
				t.Errorf("posted %+v", f.posts[n:])
			}
		})
	}
	// "@channel" is no hidden character once it is made to notify no one.
	f, _ := shareable(t)
	f.answer = chat.Answer{Text: "@channel", Question: ask("@here?", "@channel")}
	f.late = f.answer
	f.goOn("Ev0002", "hi")
	f.pressOn(slackbot.ShareAction)
	at := f.inC()
	if len(at) != 1 || strings.Contains(f.raw[at[0]], "@channel") || strings.Contains(f.raw[at[0]], "@here") {
		t.Errorf("posted %d: %s", len(at), f.raw[at[len(at)-1]])
	}
}

// Work done again after a restart shows what was kept, all of it: the card
// is what is posted, also when the agent then asks for something else.
func TestTheCardShowsWhatIsKept(t *testing.T) {
	t.Parallel()
	first := proposing(t, nil, chat.Post{Text: "First", Place: chat.PlaceChannel})
	id, _, _ := strings.Cut(first.button(slackbot.PostAction), ".")
	kept, err := first.db.SlackPosts().Get(ctx, id, first.alice)
	if err != nil {
		t.Fatal(err)
	}
	f := proposal(t, map[string]string{"a.csv": "1"}, chat.Post{Text: "Second", Files: []string{"a.csv"}, Place: "thread"})
	if _, err := f.db.SlackPosts().Add(ctx, id, f.alice, kept.Post, f.now); err != nil {
		t.Fatal(err)
	}
	f.askForIt()
	card := f.shown[len(f.posts)-1]
	if got, _, _ := strings.Cut(card.Values[slackbot.PostAction], "."); got != id {
		t.Fatalf("another post: %+v", card)
	}
	if n := strings.Join(card.Notes, "\n"); !strings.Contains(n, "First") || strings.Contains(n, "a.csv") || !strings.Contains(n, "as a new message?") {
		t.Errorf("shown %q", n)
	}
}

// A card is good for a day; a press found over an hour late is not acted on,
// and the person is told.
func TestAnOldPressPostsNothing(t *testing.T) {
	t.Parallel()
	f := video(t)
	f.now = f.now.Add(25 * time.Hour)
	f.pressOn(slackbot.PostAction)
	if len(f.inC()) != 0 || !f.said("That card is too old. Ask for the post again.") {
		t.Errorf("posted %+v", f.posts)
	}
	f = video(t)
	id, _, _ := strings.Cut(f.button(slackbot.PostAction), ".")
	if ok, err := f.db.SlackPosts().Press(ctx, id, f.alice, "D0001/1700000000.000100/1700000000.000900", f.now, f.now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("press: %v, %v", ok, err)
	}
	f.now = f.now.Add(61 * time.Minute)
	f.h.Resume(ctx)
	f.h.Wait()
	if len(f.inC()) != 0 || !f.said("your press was over an hour ago") {
		t.Fatalf("posted %+v", f.posts)
	}
	f.pressOn(slackbot.PostAction)
	if len(f.inC()) != 1 {
		t.Errorf("pressed again: %+v", f.posts)
	}
}

// The notification's text, which has no marks, names no group either.
func TestANotificationNotifiesNoOne(t *testing.T) {
	t.Parallel()
	f := proposing(t, nil, chat.Post{Text: "@**channel** and @`here`", Place: chat.PlaceChannel})
	f.pressOn(slackbot.PostAction)
	at := f.inC()
	if len(at) != 1 || strings.Contains(f.posts[at[0]].Text, "@channel") || strings.Contains(f.posts[at[0]].Text, "@here") {
		t.Errorf("posted %+v", f.posts)
	}
}

// Only the app's own message says where a thread began: a copy of its block
// in a message of the person's, whose agent can post as them, does not.
func TestACopiedStartIsNoPlaceToPost(t *testing.T) {
	t.Parallel()
	f, _ := shareable(t)
	before := len(f.shares())
	f.rootBy = "U0001"
	f.goOn("Ev0002", "and?")
	if len(f.shares()) != before {
		t.Errorf("offered %q", f.shares())
	}
}

// Each file is on a line of its own, and the text in a box that shows it as
// it is.
func TestTheCardIsPlain(t *testing.T) {
	t.Parallel()
	f := proposing(t, map[string]string{"a, b.csv": "1", "c.csv": "2"}, chat.Post{Text: "[x]: # (hidden)\n```secret\n```", Files: []string{"a, b.csv", "c.csv"}, Place: chat.PlaceChannel})
	last := len(f.posts) - 1
	notes := f.shown[last].Notes
	if !slices.Contains(notes, "a, b.csv") || !slices.Contains(notes, "c.csv") || !slices.Contains(notes, "[x]: # (hidden)") || !slices.Contains(notes, "```secret") {
		t.Errorf("shown %q", notes)
	}
	if !strings.Contains(f.raw[last], "rich_text_preformatted") || !strings.Contains(strings.Join(notes, "\n"), "See more") {
		t.Errorf("card %s", f.raw[last])
	}
}

// The audit log says who had what posted where, by the files' names and
// digests and never the text, and what became of each press and cancel.
func TestAPostIsAudited(t *testing.T) {
	t.Parallel()
	sum := sha256.Sum256([]byte("frames"))
	shown := map[string]any{"channel": "C0001", "place": "channel", "files": []any{map[string]any{"name": "launch.mp4", "sha256": hex.EncodeToString(sum[:])}}}
	for name, tc := range map[string]struct {
		do     func(*fixture)
		action string
		with   map[string]any
	}{
		"posted":   {func(f *fixture) { f.pressOn(slackbot.PostAction) }, "slack_post.post", map[string]any{"outcome": "posted"}},
		"canceled": {func(f *fixture) { f.pressOn(slackbot.CancelAction) }, "slack_post.cancel", nil},
		"changed": {func(f *fixture) {
			f.home["out/launch.mp4"] = "salary"
			f.pressOn(slackbot.PostAction)
		}, "slack_post.post", map[string]any{"outcome": "changed"}},
		"refused": {func(f *fixture) {
			f.next = map[string][]string{"/chat.postMessage": {`{"ok":false,"error":"not_in_channel"}`}}
			f.pressOn(slackbot.PostAction)
		}, "slack_post.post", map[string]any{"outcome": "refused", "reason": "not_in_channel"}},
		"unconfirmed": {func(f *fixture) {
			f.failing = map[string]int{"/chat.postMessage": 1}
			f.pressOn(slackbot.PostAction)
		}, "slack_post.post", map[string]any{"outcome": "unconfirmed", "reason": "no_answer"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := video(t)
			tc.do(f)
			events, err := f.db.Audit().Page(ctx, store.AuditFilter{ObjectKind: "slack_post"}, store.AuditCursor{}, 10)
			if err != nil || len(events) != 1 || events[0].Action != tc.action || events[0].Actor != f.alice {
				t.Fatalf("audited %+v, %v", events, err)
			}
			var got map[string]any
			if err := json.Unmarshal(events[0].Detail, &got); err != nil {
				t.Fatal(err)
			}
			if ts, ok := got["ts"].(string); ok != (name == "posted") || ok && !strings.HasPrefix(ts, "ts-") {
				t.Errorf("ts %v", got["ts"])
			}
			delete(got, "ts")
			want := maps.Clone(shown)
			maps.Copy(want, tc.with)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("detail %v, want %v", got, want)
			}
		})
	}
}

// Of an answer too long for one message the part that was shown is posted,
// and no more, and the offer and the post say so.
func TestOnlyTheShownPartOfALongAnswerIsShared(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text string
		part bool
	}{
		"short": {strings.Repeat("x", 100), false},
		"long":  {strings.Repeat("x", 10001), true},
		// Taking the marks out of the names moves where a line ends.
		"names": {strings.Repeat("é", 3400) + "\n" + strings.Repeat("x", 2500) + strings.Repeat("@here ", 300) + strings.Repeat("y", 5000), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := shareable(t)
			f.answer = chat.Answer{Text: tc.text}
			f.late = f.answer
			f.goOn("Ev0002", "hi")
			shown := f.shown[len(f.posts)-2].Markdown
			if card := f.offered(); strings.Contains(card, "Only the part shown above goes.") != tc.part {
				t.Errorf("offered %q", card)
			}
			f.pressOn(slackbot.ShareAction)
			b := f.shown[f.inC()[0]]
			if got := strings.ReplaceAll(b.Markdown, "\u2060", ""); got != shown {
				t.Errorf("shown %d characters, posted %d", len(shown), len(got))
			}
			if notes := strings.Join(b.Notes, "\n"); strings.Contains(notes, "first part of a longer answer") != tc.part || strings.Contains(notes, "open it") {
				t.Errorf("notes %q", notes)
			}
		})
	}
}
