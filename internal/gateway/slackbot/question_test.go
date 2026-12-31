package slackbot_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// asking is a fixture whose agent asks q, in JSON, once.
func asking(t *testing.T, q string) *fixture {
	t.Helper()
	f := newFixture(t, nil)
	var asked chat.Asked
	if err := json.Unmarshal([]byte(q), &asked); err != nil {
		t.Fatal(err)
	}
	f.answer = chat.Answer{Question: &asked}
	f.deliver(dm("Ev0001", "T0001", "U0001", "ask me", nil), nil)
	f.answer = chat.Answer{Text: "Done."}
	return f
}

// element is a part of a post a person can press or fill in, with the id of
// the block it is in.
type element struct {
	Block, Action, Type, Value string
	Raw                        string
}

// elements are those of the last post.
func (f *fixture) elements() []element {
	f.t.Helper()
	type el struct {
		Type     string `json:"type"`
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	}
	var in struct {
		Blocks []struct {
			BlockID   string            `json:"block_id"`
			Accessory json.RawMessage   `json:"accessory"`
			Element   json.RawMessage   `json:"element"`
			Elements  []json.RawMessage `json:"elements"`
			Type      string            `json:"type"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(f.raw[len(f.raw)-1]), &in); err != nil {
		f.t.Fatal(err)
	}
	var out []element
	for _, b := range in.Blocks {
		all := []json.RawMessage{b.Accessory, b.Element}
		if b.Type == "actions" {
			all = append(all, b.Elements...)
		}
		for _, raw := range all {
			var e el
			if json.Unmarshal(raw, &e) == nil && e.ActionID != "" {
				out = append(out, element{b.BlockID, e.ActionID, e.Type, e.Value, string(raw)})
			}
		}
	}
	return out
}

// answer is Slack's request for the button e pressed by user on the last
// post, with what the form's fields hold.
func (f *fixture) press1(user, author string, e element, state map[string]any) {
	f.t.Helper()
	b, _ := json.Marshal(map[string]any{
		"type": "block_actions", "team": map[string]any{"id": "T0001"}, "user": map[string]any{"id": user, "team_id": "T0001"},
		"channel": map[string]any{"id": "D0001"}, "message": map[string]any{"ts": "1700000000.000900", "thread_ts": "1700000000.000100", "user": author},
		"actions": []any{map[string]any{"action_id": e.Action, "value": e.Value, "type": "button"}},
		"state":   map[string]any{"values": state},
	})
	f.press("payload="+url.QueryEscape(string(b)), nil)
}

const colours = `{"question":"Which colour?","fields":[{"name":"c","label":"Colour","kind":"choice","options":[{"label":"Red"},{"label":"Blue <b>"}]}]}`

// One choice is a row of buttons; a press is the person's next message in
// the same conversation, and the question then says what they chose.
func TestAChoiceIsAnsweredWithOnePress(t *testing.T) {
	t.Parallel()
	f := asking(t, colours)
	els := f.elements()
	if len(els) != 2 || els[1].Type != "button" || f.count("(No text") != 0 {
		t.Fatalf("elements %+v", els)
	}
	f.press1("U0001", "U0BOT", els[1], nil)
	_, ran := f.got()
	if len(ran) != 2 || ran[1].Person != f.alice || ran[1].Text != "Blue <b>" || f.ids[0] != f.ids[1] {
		t.Fatalf("ran %+v in %v", ran, f.ids)
	}
	if got := f.updates; !strings.Contains(strings.Join(got, "|"), "1700000000.000900 Which colour?\n*Blue &lt;b&gt;*") {
		t.Errorf("the question became %q", got)
	}
	// Pressed twice, it is answered once.
	f.press1("U0001", "U0BOT", els[0], nil)
	if _, ran = f.got(); len(ran) != 2 {
		t.Errorf("answered again: %+v", ran)
	}
}

// Only the app's own buttons answer: not one changed, or in a message the
// person's agent posted as them.
func TestAForgedAnswerIsNotTaken(t *testing.T) {
	t.Parallel()
	f := asking(t, colours)
	good := f.elements()[0]
	bad := good
	bad.Value = strings.Replace(good.Value, "Red", "Rod", 1)
	f.press1("U0001", "U0BOT", bad, nil)
	f.press1("U0001", "U0001", good, nil)
	if _, ran := f.got(); len(ran) != 1 {
		t.Fatalf("ran %+v", ran)
	}
}

// A time is shown in the reader's own zone by Slack, and in the zones of
// the others it is for: people in one zone together, those for whom it is
// outside work hours first, and the rest counted.
func TestATimeIsShownInEveryonesZone(t *testing.T) {
	t.Parallel()
	f := asking(t, `{"question":"Which time?","people":[
		{"name":"Ann","zone":"America/New_York"},{"name":"Bea","zone":"America/Toronto"},{"name":"Cy","zone":"Asia/Kolkata"},
		{"name":"Di","zone":"Europe/Paris"},{"name":"Ed","zone":"Africa/Cairo"},{"name":"Flo","zone":"Atlantic/Azores"},{"name":"Gus","zone":"No/Where"}],
		"fields":[{"name":"s","label":"Time","kind":"choice","options":[{"start":"2026-01-05T14:00:00Z","end":"2026-01-05T14:30Z"}]}]}`)
	raw := f.raw[len(f.raw)-1]
	var in struct {
		Blocks []struct {
			Text struct{ Text string }
		}
	}
	_ = json.Unmarshal([]byte(raw), &in)
	var shown string
	for _, b := range in.Blocks {
		shown += b.Text.Text + "\n"
	}
	for _, want := range []string{
		"<!date^1767621600^{date_long}|Mon 5 Jan 2026>", "<!date^1767621600^{time}|14:00 UTC>", "<!date^1767623400^{time}|14:30 UTC>",
		"Mon 7:30 PM IST (Cy), outside work hours", "Mon 9:00 AM EST (Ann, Bea)", "and 2 more time zones",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("no %q in\n%s", want, shown)
		}
	}
	f.press1("U0001", "U0BOT", f.elements()[0], nil)
	if _, ran := f.got(); len(ran) != 2 || ran[1].Text != "Mon 5 Jan 2026, 14:00 to 14:30 UTC" {
		t.Fatalf("ran %+v", ran)
	}
}

const form = `{"question":"Tell me about the call","fields":[
	{"name":"who","label":"Who","kind":"choices","options":[{"label":"Ann"},{"label":"Bea"}]},
	{"name":"len","label":"Length","kind":"choice","options":[{"label":"30 min"},{"label":"1 hour"}]},
	{"name":"day","label":"Day","kind":"date"},
	{"name":"note","label":"Note","kind":"text","optional":true,"long":true}]}`

// Several fields are a form with a button to send it; what must be filled
// in is asked for before anything is sent.
func TestAFormIsSentWhole(t *testing.T) {
	t.Parallel()
	f := asking(t, form)
	els := f.elements()
	if len(els) != 5 || els[4].Action != slackbot.SendAction || els[2].Type != "datepicker" || els[3].Type != "plain_text_input" {
		t.Fatalf("elements %+v", els)
	}
	option := func(s string) map[string]any {
		return map[string]any{"text": map[string]any{"type": "plain_text", "text": s}, "value": s}
	}
	state := map[string]any{
		els[0].Block: map[string]any{els[0].Action: map[string]any{"type": els[0].Type, "selected_options": []any{option("Ann"), option("Bea")}}},
		els[1].Block: map[string]any{els[1].Action: map[string]any{"type": els[1].Type, "selected_option": nil}},
		els[2].Block: map[string]any{els[2].Action: map[string]any{"type": "datepicker", "selected_date": "2026-01-05"}},
		els[3].Block: map[string]any{els[3].Action: map[string]any{"type": "plain_text_input", "value": "Bring <notes>"}},
	}
	f.press1("U0001", "U0BOT", els[4], state)
	if _, ran := f.got(); len(ran) != 1 || f.count("Fill in Length first") != 1 {
		t.Fatalf("ran %+v", ran)
	}
	state[els[1].Block] = map[string]any{els[1].Action: map[string]any{"type": els[1].Type, "selected_option": option("1 hour")}}
	f.press1("U0001", "U0BOT", els[4], state)
	if _, ran := f.got(); len(ran) != 2 || ran[1].Text != "Who: Ann, Bea\nLength: 1 hour\nDay: 2026-01-05\nNote: Bring <notes>" {
		t.Fatalf("ran %+v", ran)
	}
}

// A question Slack cannot show is still asked, with its choices in words.
func TestAQuestionWithoutBlocksIsAskedInWords(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.noBlocks = true
	var q chat.Asked
	_ = json.Unmarshal([]byte(colours), &q)
	f.answer = chat.Answer{Text: "Two are left.", Question: &q}
	f.deliver(dm("Ev0001", "T0001", "U0001", "ask me", nil), nil)
	if f.count("Two are left.") != 1 || f.count("Which colour?\n• Red\n• Blue &lt;b&gt;") != 1 {
		t.Fatalf("posts %+v", f.posts)
	}
}

// Slack refuses a message with an option over its limits, so a form's times
// are short, with what they are for the others under the field.
func TestAFormsOptionsFitSlack(t *testing.T) {
	t.Parallel()
	f := asking(t, `{"question":"Plan the call","people":[{"name":"Cy","zone":"Asia/Kolkata"}],"fields":[
		{"name":"s","label":"Time","kind":"choice","options":[
			{"start":"2026-01-05T14:00:00Z","end":"2026-01-05T15:30:00Z","detail":"`+strings.Repeat("long ", 30)+`"},{"start":"2026-12-31T14:00:00Z","end":"2026-12-31T14:30:00Z"}]},
		{"name":"n","label":"Note","kind":"text"}]}`)
	var radio struct {
		Type    string
		Options []struct {
			Text, Description struct{ Type, Text string }
			Value             string
		}
	}
	_ = json.Unmarshal([]byte(f.elements()[0].Raw), &radio)
	if radio.Type != "radio_buttons" || len(radio.Options) != 2 {
		t.Fatalf("%+v", radio)
	}
	for _, o := range radio.Options {
		if n := len([]rune(o.Text.Text)); n > 75 || o.Text.Type != "mrkdwn" || len([]rune(o.Description.Text)) > 75 || len(o.Value) > 75 {
			t.Errorf("%d characters: %+v", n, o)
		}
	}
	if got := radio.Options[0].Text.Text; got != "<!date^1767621600^{date_long} {time}|5 Jan 14:00 UTC> your time (90 min)" {
		t.Errorf("shown as %q", got)
	}
	if raw := f.raw[len(f.raw)-1]; !strings.Contains(raw, "Mon 7:30 PM IST (Cy), outside work hours") {
		t.Errorf("no zones in %s", raw)
	}
}

// Where Slack says which zone the person is in, their own time names it, as
// the others' do.
func TestTheReadersOwnZoneIsNamed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.api = map[string]string{"/users.info": `{"ok":true,"user":{"name":"alice","tz":"Europe/London"}}`}
	ask := func(event, fields string) string {
		var q chat.Asked
		if err := json.Unmarshal([]byte(`{"question":"When?","people":[{"name":"Ann","zone":"America/New_York"},{"name":"Bo","zone":"Asia/Dubai"}],"fields":[`+fields+`]}`), &q); err != nil {
			t.Fatal(err)
		}
		f.answer = chat.Answer{Question: &q}
		f.deliver(dm(event, "T0001", "U0001", "ask me", nil), nil)
		return f.raw[len(f.raw)-1]
	}
	// In July, so London is an hour from UTC.
	slot := `{"name":"s","label":"Time","kind":"choice","options":[{"start":"2027-07-05T15:30:00Z","end":"2027-07-05T16:00:00Z"}]}`
	raw := ask("Ev0001", slot)
	if want := `*Monday 5 July* 4:30 PM to 5:00 PM BST (you)\nMon 7:30 PM GMT+4 (Bo), outside work hours\nMon 11:30 AM EDT (Ann)`; !strings.Contains(raw, want) {
		t.Errorf("no %q in %s", want, raw)
	}
	if raw = ask("Ev0002", slot+`,{"name":"n","label":"Note","kind":"text"}`); !strings.Contains(raw, `"Monday 5 July 4:30 PM BST (30 min)"`) {
		t.Errorf("the form shows %s", raw)
	}
	for _, a := range f.asked {
		if a != "/users.info user=U0001" {
			t.Errorf("asked %q", a)
		}
	}
}
