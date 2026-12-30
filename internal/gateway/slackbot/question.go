package slackbot

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // The image has no time zones of its own.

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// The buttons of a question the agent asks (chat.Asked): PickAction and a
// number answer it with one press, SendAction sends its form. A button's
// value is what the press needs, with the app's stamp.
const (
	PickAction = "ask_pick_"
	SendAction = "ask_send"
)

// What of a question is shown; chat-ask.mjs refuses to ask for more, but
// the chat app is not trusted.
const (
	maxFields    = 8
	maxOptions   = 50
	maxButtons   = 10
	maxZones     = 3
	maxQuestion  = 700
	maxLabel     = 75 // Slack's limit for a button's and an option's words
	maxDetail    = 200
	workdayStart = 8
	workdayEnd   = 18
)

// pressed is what a question's button carries: the question, and for a
// choice, what the agent is told (Answer) and what the person sees (Shown,
// in Slack's markup).
type pressed struct {
	Question string `json:"q"`
	Answer   string `json:"a,omitempty"`
	Shown    string `json:"s,omitempty"`
	// Mention is the ts of the mention it was asked for, in a channel.
	Mention string `json:"m,omitempty"`
}

// value is p for a button action in channel, stamped with key.
func (p pressed) value(key []byte, action, channel string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(p)
	return stamp(key, action, channel, strings.TrimSpace(b.String()))
}

// readPressed is what value carries, when the app stamped it for action in
// channel.
func readPressed(key []byte, action, channel, value string) (p pressed, ok bool) {
	i := strings.LastIndexByte(value, '.')
	if i < 0 || !hmac.Equal([]byte(value), []byte(stamp(key, action, channel, value[:i]))) {
		return p, false
	}
	return p, json.Unmarshal([]byte(value[:i]), &p) == nil
}

// brief is s on one line, of at most limit characters.
func brief(s string, limit int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > limit {
		return string(r[:limit-1]) + "…"
	}
	return string(r)
}

func mrkdwn(s string) map[string]any { return map[string]any{"type": "mrkdwn", "text": s} }

// answerOf is o as the agent is told it. A time is in UTC, which it can
// take only one way.
func answerOf(o chat.AskedOption) string {
	if o.Start.IsZero() {
		return brief(o.Label, maxLabel)
	}
	start := o.Start.UTC()
	s := start.Format("Mon 2 Jan 2006, 15:04")
	switch end := o.End.UTC(); {
	case o.End.IsZero():
	case end.YearDay() == start.YearDay() && end.Year() == start.Year():
		s += end.Format(" to 15:04")
	default:
		s += end.Format(" to Mon 2 Jan 15:04")
	}
	return s + " UTC"
}

// zoneName is what t's time zone is called then, such as EST, or its
// distance from GMT where it has no name.
func zoneName(t time.Time) string {
	name, offset := t.Zone()
	if !strings.HasPrefix(name, "+") && !strings.HasPrefix(name, "-") {
		return name
	}
	sign := "+"
	if offset < 0 {
		sign, offset = "-", -offset
	}
	name = "GMT" + sign + strconv.Itoa(offset/3600)
	if m := offset / 60 % 60; m > 0 {
		name += fmt.Sprintf(":%02d", m)
	}
	return name
}

// shownOf is o in Slack's markup. A time is in you, the reader's zone, and
// names it; without one, Slack shows it in the zone of whoever reads it.
func shownOf(o chat.AskedOption, you *time.Location) string {
	if o.Start.IsZero() {
		return "*" + strings.ReplaceAll(escape(brief(o.Label, maxLabel)), "*", "∗") + "*"
	}
	if you != nil {
		s := o.Start.In(you).Format("*Monday 2 January* 3:04 PM")
		if !o.End.IsZero() {
			s += o.End.In(you).Format(" to 3:04 PM")
		}
		return s + " " + zoneName(o.Start.In(you)) + " (you)"
	}
	at := func(t time.Time, token, instead string) string {
		return fmt.Sprintf("<!date^%d^{%s}|%s>", t.Unix(), token, t.UTC().Format(instead))
	}
	s := "*" + at(o.Start, "date_long", "Mon 2 Jan 2006") + "* " + at(o.Start, "time", "15:04 UTC")
	if !o.End.IsZero() {
		s += " to " + at(o.End, "time", "15:04 UTC")
	}
	return s + " your time"
}

// zone is a clock some of the people a time is for go by.
type zone struct {
	offset int
	names  []string
	at     time.Time
	// off is set when the time is outside their work hours.
	off bool
}

// zonesOf says what o's time is for the people of q: those whose clocks
// agree together, those for whom it is outside work hours first, and at
// most maxZones of them, so a call of many stays readable. "" when o is not
// a time or q names nobody.
func zonesOf(q *chat.Asked, o chat.AskedOption) string {
	if o.Start.IsZero() {
		return ""
	}
	var zones []*zone
	for _, p := range q.People {
		loc, err := time.LoadLocation(p.Zone)
		if err != nil || p.Zone == "" || p.Zone == "Local" {
			continue
		}
		at := o.Start.In(loc)
		_, offset := at.Zone()
		i := slices.IndexFunc(zones, func(z *zone) bool { return z.offset == offset })
		if i < 0 {
			i = len(zones)
			end := at
			if !o.End.IsZero() {
				end = o.End.In(loc)
			}
			zones = append(zones, &zone{offset: offset, at: at, off: !inWorkHours(at, end)})
		}
		zones[i].names = append(zones[i].names, brief(p.Name, 30))
	}
	slices.SortStableFunc(zones, func(a, b *zone) int {
		if a.off != b.off {
			if a.off {
				return -1
			}
			return 1
		}
		return cmp.Compare(len(b.names), len(a.names))
	})
	var said []string
	for i, z := range zones {
		if i == maxZones {
			said = append(said, fmt.Sprintf("and %d more time zones", len(zones)-i))
			if len(zones)-i == 1 {
				said[i] = "and 1 more time zone"
			}
			break
		}
		names := z.names
		if len(names) > 3 {
			names = append(slices.Clone(names[:2]), "+"+strconv.Itoa(len(z.names)-2))
		}
		s := fmt.Sprintf("%s %s (%s)", z.at.Format("Mon 3:04 PM"), zoneName(z.at), strings.Join(names, ", "))
		if z.off {
			s += ", outside work hours"
		}
		said = append(said, escape(s))
	}
	return strings.Join(said, "\n")
}

// inWorkHours reports whether start to end is on a weekday between
// workdayStart and workdayEnd.
func inWorkHours(start, end time.Time) bool {
	open := time.Date(start.Year(), start.Month(), start.Day(), workdayStart, 0, 0, 0, start.Location())
	shut := time.Date(start.Year(), start.Month(), start.Day(), workdayEnd, 0, 0, 0, start.Location())
	return start.Weekday() != time.Saturday && start.Weekday() != time.Sunday && !start.Before(open) && !end.After(shut)
}

// detailOf is what helps to choose o, under it, in Slack's markup.
func detailOf(q *chat.Asked, o chat.AskedOption) string {
	var said []string
	for _, s := range []string{escape(brief(o.Detail, maxDetail)), zonesOf(q, o)} {
		if s != "" {
			said = append(said, s)
		}
	}
	return strings.Join(said, "\n")
}

// questionCard asks q, for the mention sent at mention when that was in a
// channel, in the time zone you (nil when unknown), with buttons stamped
// with key for channel (askerOf): one choice is answered with one press,
// anything else is a form.
func questionCard(q *chat.Asked, you *time.Location, mention, channel string, key []byte) message {
	question, _ := cut(strings.TrimSpace(q.Question), maxQuestion)
	fields := q.Fields[:min(len(q.Fields), maxFields)]
	text := escape(question)
	for _, f := range fields {
		for _, o := range f.Options[:min(len(f.Options), maxOptions)] {
			text += "\n• " + escape(answerOf(o))
		}
	}
	blocks := []any{section(question)}
	if f := fields[0]; len(fields) == 1 && f.Kind == chat.OneOf && !f.Optional && len(f.Options) <= maxButtons {
		blocks = append(blocks, choiceBlocks(q, you, pressed{Question: question, Mention: mention}, f, channel, key)...)
	} else {
		for i, f := range fields {
			blocks = append(blocks, inputBlock(i, f, you))
			if s := zonesOfAll(q, f, you); s != "" {
				blocks = append(blocks, footnote(mrkdwn(s)))
			}
		}
		blocks = append(blocks, map[string]any{"type": "actions", "elements": []any{map[string]any{"type": "button", "style": "primary",
			"text": plain("Send"), "action_id": SendAction, "value": pressed{Question: question, Mention: mention}.value(key, SendAction, channel)}}})
	}
	or := "Or answer in your own words in this thread."
	if mention != "" {
		or = "Only the person who asked can answer: here, or by mentioning me in this thread."
	}
	return message{text: text, blocks: append(blocks, footnote(plain(or)))}
}

// choiceBlocks are f's options as buttons: in a row when their words say
// all, else each beside what helps to choose it.
func choiceBlocks(q *chat.Asked, you *time.Location, asked pressed, f chat.AskedField, channel string, key []byte) []any {
	var row, rows []any
	list := false
	for i, o := range f.Options {
		action := PickAction + strconv.Itoa(i)
		asked.Answer, asked.Shown = answerOf(o), shownOf(o, you)
		button := map[string]any{"type": "button", "action_id": action, "text": plain(answerOf(o)),
			"value": asked.value(key, action, channel)}
		row = append(row, button)
		detail := detailOf(q, o)
		list = list || detail != "" || !o.Start.IsZero()
		beside := map[string]any{}
		for k, v := range button {
			beside[k] = v
		}
		beside["text"] = plain("Choose")
		beside["accessibility_label"] = "Choose " + brief(answerOf(o), maxLabel-len("Choose "))
		rows = append(rows, map[string]any{"type": "section", "expand": true, "text": mrkdwn(strings.TrimSpace(shownOf(o, you) + "\n" + detail)), "accessory": beside})
	}
	if list {
		return rows
	}
	return []any{map[string]any{"type": "actions", "elements": row}}
}

// shortTime is o's time in Slack's markup, in the maxLabel characters an
// option of a form may have, so with how long it takes instead of its end.
func shortTime(o chat.AskedOption, you *time.Location) string {
	s := fmt.Sprintf("<!date^%d^{date_long} {time}|%s> your time", o.Start.Unix(), o.Start.UTC().Format("2 Jan 15:04 UTC"))
	if you != nil {
		s = o.Start.In(you).Format("Monday 2 January 3:04 PM ") + zoneName(o.Start.In(you))
	}
	if d := int(o.End.Sub(o.Start).Minutes()); !o.End.IsZero() && d > 0 {
		s += fmt.Sprintf(" (%d min)", d)
	}
	return s
}

// zonesOfAll says what each of f's times is for the people of q, for under
// the field: an option has no room for it.
func zonesOfAll(q *chat.Asked, f chat.AskedField, you *time.Location) string {
	var said []string
	for _, o := range f.Options[:min(len(f.Options), maxButtons)] {
		if z := zonesOf(q, o); z != "" {
			said = append(said, shortTime(o, you)+": "+strings.ReplaceAll(z, "\n", " · "))
		}
	}
	text, _ := cut(strings.Join(said, "\n"), maxSection-10)
	return text
}

// inputBlock is f, the ith field of q's form. Its block's id says whether
// it must be filled in, and its label, for readForm.
func inputBlock(i int, f chat.AskedField, you *time.Location) map[string]any {
	label := brief(f.Label, maxLabel)
	el := map[string]any{"action_id": "ask_field"}
	var options []any
	// Only radio buttons and checkboxes show markup, so times; Slack takes
	// at most maxButtons of them.
	times := len(f.Options) <= maxButtons && slices.ContainsFunc(f.Options, func(o chat.AskedOption) bool { return !o.Start.IsZero() })
	for _, o := range f.Options[:min(len(f.Options), maxOptions)] {
		option := map[string]any{"text": plain(answerOf(o)), "value": answerOf(o)}
		if times && !o.Start.IsZero() {
			option["text"] = mrkdwn(shortTime(o, you))
		}
		if d := brief(o.Detail, maxLabel); d != "" {
			option["description"] = plain(d)
		}
		options = append(options, option)
	}
	switch {
	case f.Kind == chat.OneOf && times:
		el["type"], el["options"] = "radio_buttons", options
	case f.Kind == chat.OneOf:
		el["type"], el["options"], el["placeholder"] = "static_select", options, plain("Choose one")
	case f.Kind == chat.AnyOf && len(options) <= maxButtons:
		el["type"], el["options"] = "checkboxes", options
	case f.Kind == chat.AnyOf:
		el["type"], el["options"], el["placeholder"] = "multi_static_select", options, plain("Choose any")
	case f.Kind == chat.DayOnly:
		el["type"] = "datepicker"
	default:
		el["type"], el["multiline"], el["max_length"] = "plain_text_input", f.Long, maxSection
	}
	need := "must"
	if f.Optional {
		need = "may"
	}
	return map[string]any{"type": "input", "block_id": fmt.Sprintf("ask:%d:%s:%s", i, need, label), "label": plain(label), "optional": f.Optional, "element": el}
}

// chosen is an option of a form as Slack sends it back.
type chosen struct {
	Text struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"text"`
	Value string `json:"value"`
}

// filled is what a form's field holds, as Slack sends it.
type filled struct {
	Value    string   `json:"value"`
	Date     string   `json:"selected_date"`
	Option   *chosen  `json:"selected_option"`
	Selected []chosen `json:"selected_options"`
}

// readForm is what the form's fields hold, a line each, for the agent and,
// in Slack's markup, for the person; missing is the label of one that must
// be filled in and is not.
func readForm(state map[string]map[string]filled) (answer, shown, missing string) {
	ids := make([]string, 0, len(state))
	for id := range state {
		if strings.HasPrefix(id, "ask:") {
			ids = append(ids, id)
		}
	}
	// At most maxFields, so their numbers are one digit and sort as text.
	slices.Sort(ids)
	var answers, shows []string
	for _, id := range ids {
		part := strings.SplitN(id, ":", 4)
		if len(part) != 4 {
			continue
		}
		label, v := part[3], state[id]["ask_field"]
		all := v.Selected
		if v.Option != nil {
			all = append(all, *v.Option)
		}
		var said, show []string
		for _, o := range all {
			said = append(said, o.Value)
			if o.Text.Type == "mrkdwn" {
				show = append(show, o.Text.Text)
			} else {
				show = append(show, escape(o.Value))
			}
		}
		if s := strings.TrimSpace(v.Value + v.Date); s != "" {
			said, show = append(said, s), append(show, escape(s))
		}
		if len(said) == 0 {
			if part[2] == "must" && missing == "" {
				missing = label
			}
			continue
		}
		answers = append(answers, label+": "+strings.Join(said, ", "))
		shows = append(shows, escape(label)+": "+strings.Join(show, ", "))
	}
	return strings.Join(answers, "\n"), strings.Join(shows, "\n"), missing
}

// ask posts q in m's thread, or, without buttons, its words.
func (h *Handler) ask(ctx context.Context, m Message, q *chat.Asked) {
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	var you *time.Location
	if slices.ContainsFunc(q.Fields, func(f chat.AskedField) bool {
		return slices.ContainsFunc(f.Options, func(o chat.AskedOption) bool { return !o.Start.IsZero() })
	}) {
		you = h.api.zone(ctx, keys.token, m.user)
	}
	h.postAt(ctx, m, func(at Message) message {
		if !at.inRoom() {
			return questionCard(q, you, "", at.Channel, keys.signing)
		}
		// Each reads a time in their own zone.
		return questionCard(q, nil, m.from.ts, askerOf(at, m.user), keys.signing)
	})
}

// answered takes a press of a question's button, on the message ts in m's
// thread, by the Slack account user: the answer is their next message in
// the thread, kept until it is answered as any other, and taken once. The
// question then says what they answered.
func (h *Handler) answered(ctx context.Context, key []byte, m Message, user, ts, action, value string, state map[string]map[string]filled) {
	p, ok := readPressed(key, action, askerOf(m, user), value)
	if !ok {
		slog.Warn("slack.button_refused", "channel", m.Channel, "reason", "stamp")
		if m.inRoom() {
			return
		}
		h.reply(ctx, m, "That button does not work any more. Answer in your own words in this thread.")
		return
	}
	answer, shown := p.Answer, p.Shown
	if action == SendAction {
		var missing string
		if answer, shown, missing = readForm(state); missing != "" {
			h.reply(ctx, m, escape("Fill in "+missing+" first, then press Send again."))
			return
		}
	}
	if answer == "" {
		h.reply(ctx, m, "Fill in at least one field, then press Send again.")
		return
	}
	sum := sha256.Sum256([]byte(m.Channel + "\x00" + ts))
	env := envelope{Type: "event_callback", TeamID: h.c.TeamID, EventID: "Ev" + hex.EncodeToString(sum[:16]), Event: event{
		Type: "message", ChannelType: "im", Channel: m.Channel, User: user, Text: escape(answer), TS: m.ThreadTS, ThreadTS: m.ThreadTS,
	}}
	if m.inRoom() {
		// The mention again, so it goes on in the same conversation.
		env.Event.Type, env.Event.ChannelType, env.Event.TS = "app_mention", "", p.Mention
	}
	next, ok := h.message(env)
	if !ok {
		return
	}
	kept, err := json.Marshal(env)
	if err != nil {
		return
	}
	holder, first, err := h.c.DB.SlackEvents().Take(ctx, env.EventID, kept, next.turnOf(user), h.c.Now(), holdFor)
	if err != nil {
		slog.Error("slack.event_record", "err", err)
		h.reply(ctx, m, wentWrong)
		return
	}
	if !first {
		return
	}
	next.event, next.holder = env.EventID, holder
	h.start(next, user, func() {})
	question := escape(p.Question)
	h.update(ctx, m, ts, message{text: question + "\n" + shown,
		blocks: []any{map[string]any{"type": "section", "expand": true, "text": mrkdwn(question)}, footnote(mrkdwn(shown))}})
}
