package slackbot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// ShareAction is the button under a private answer to a mention that posts
// it in the channel's thread. Its value is where, and the question's
// digest, with the app's stamp: "<channel>_<seconds>-<micros>_<digest>_
// <the answer's>"; a button of an earlier version has not the last.
const ShareAction = "answer_share"

var sharePattern = regexp.MustCompile(`^([CG][A-Z0-9]{2,30})_([0-9]{1,20})-([0-9]{1,10})_([0-9a-f]{64})(?:_([0-9a-f]{32}))?$`)

// aboutAction stamps the id of the block that starts the thread a mention
// is answered in: where in the channel it was asked, for what is said later
// in the thread to be shared there too.
const aboutAction = "about_mention"

var placePattern = regexp.MustCompile(`^([CG][A-Z0-9]{2,30})_([0-9]{1,20})-([0-9]{1,10})$`)

// place is m's channel and thread as ShareAction's value and a block's id
// have it.
func (m Message) place() string {
	return m.Channel + "_" + strings.Replace(m.ThreadTS, ".", "-", 1)
}

// aboutMessage starts the thread m, a mention, is answered in with text.
func aboutMessage(key []byte, m Message, text string) message {
	return message{text: text, blocks: []any{map[string]any{
		"type": "section", "text": mrkdwn(text), "block_id": stamp(key, aboutAction, m.Channel, m.open().place()),
	}}}
}

// source is where in a channel the thread of m began, as place says it; ""
// when it did not begin with a mention, or that cannot be told.
func (h *Handler) source(ctx context.Context, keys secrets, m Message) string {
	if m.from.channel != "" {
		return m.open().place()
	}
	if !m.goesOn {
		return ""
	}
	ids, err := h.api.firstBlocks(ctx, keys.token, m.Channel, m.ThreadTS)
	if err != nil {
		slog.Warn("slack.thread_start_unread", "channel", m.Channel, "err", err)
		return ""
	}
	for _, id := range ids {
		where, _, _ := strings.Cut(id, ".")
		if placePattern.MatchString(where) && hmac.Equal([]byte(id), []byte(stamp(keys.signing, aboutAction, m.Channel, where))) {
			return where
		}
	}
	return ""
}

// firstBlocks are the ids of the blocks of the message that starts the
// thread ts of channel (conversations.replies).
func (c *client) firstBlocks(ctx context.Context, token, channel, ts string) ([]string, error) {
	var out struct {
		Messages []struct {
			Blocks []struct {
				ID string `json:"block_id"`
			} `json:"blocks"`
		} `json:"messages"`
	}
	err := c.call(ctx, token, "conversations.replies", url.Values{"channel": {channel}, "ts": {ts}, "limit": {"1"}}, &out)
	if err != nil || len(out.Messages) == 0 {
		return nil, err
	}
	var ids []string
	for _, b := range out.Messages[0].Blocks {
		ids = append(ids, b.ID)
	}
	return ids, nil
}

// printOf tells a's text and question from another answer's to the same words.
func printOf(a chat.Answer) string {
	b, _ := json.Marshal([]any{a.Text, a.Question})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// needs says, for everyone in a channel, why a question asked there is
// answered in private, by what the agent said it takes (chat.Answer.Needs).
// The words are ours, never the agent's: a thread's text could have it say
// anything.
var needs = map[string]string{
	"":                  "needs private access",
	"calendar":          "needs connector access",
	"mail":              "needs connector access",
	"messages":          "needs connector access",
	"files":             "needs file access",
	"private_code":      "needs connector access",
	"connected_account": "needs connector access",
	"apps":              "needs app access",
	"history":           "needs chat history",
	"action":            "changes are made with your account",
}

// Why else a mention is answered in private.
const (
	whyFiles      = "has files"
	whyNoThread   = "could not read this thread"
	whyNotAnswer  = "could not answer here"
	whyNotStarted = "could not start here"
	whyNotKnown   = "Slack account not connected"
	whySignIn     = "sign-in expired"
	whyNotAllowed = "not allowed here"
)

// open is m, a mention, in the channel's thread it was sent in, or that it
// starts: where everyone in the channel reads.
func (m Message) open() Message {
	m.Channel, m.ThreadTS = m.from.channel, m.from.thread
	if m.ThreadTS == "" {
		m.ThreadTS = m.from.ts
	}
	return m
}

// openly answers m, a mention, in the channel's thread, by an agent that
// has nothing of the person's (chat.Question.Public), so there is nothing
// of theirs it could say there. Not done when the question takes their
// access, comes with files, or could not be answered so for any reason: it
// is then asked again in their direct messages, as if it had not been. ok
// is false when ctx was canceled meanwhile.
func (h *Handler) openly(ctx context.Context, m Message, user string) (done, ok bool) {
	stay := func(why string) (bool, bool) {
		if errors.Is(ctx.Err(), context.Canceled) {
			return false, false
		}
		m.at.Why = why
		h.closeOpen(ctx, m)
		return false, true
	}
	c, person, err := h.sender(ctx, user)
	switch {
	case errors.Is(err, errUnmapped), errors.Is(err, errAmbiguous):
		return stay(whyNotKnown)
	case err != nil:
		return stay(whyNotAnswer)
	case len(m.files) > 0:
		return stay(whyFiles)
	case m.Text == "":
		return stay(whyNotAnswer)
	}
	pctx, err := h.c.Persons.PersonContext(ctx, person)
	switch {
	case errors.Is(err, authn.ErrSignInAgain):
		return stay(whySignIn)
	case err != nil:
		return stay(whyNotAnswer)
	case !h.mayUse(pctx, c):
		return stay(whyNotAllowed)
	}
	text, _, err := h.threaded(ctx, m)
	if err != nil {
		return stay(whyNoThread)
	}
	m.Person, m.user = person, user
	there := m.open()
	doing := &status{}
	if m.at.Note == "" {
		m.at.Public, m.at.Note = true, h.post(ctx, there, doing.note(0))
		h.keep(ctx, m)
	}
	stop := h.follow(there, m.at.Note, doing)
	watch := chat.Watch{Step: func(s chat.Step) {
		if !m.at.Begun {
			m.at.Begun = true
			h.keep(ctx, m)
		}
		doing.set(s)
	}}
	var answer chat.Answer
	if !m.at.Here {
		wctx, cancel := context.WithTimeout(pctx, h.c.WorkTimeout)
		// Its own conversation: what is private never gets into it.
		answer, err = h.answer(wctx, wctx, m, conversationID(person+"\x00public", there.at1()), func() chat.Question {
			return chat.Question{Text: text, Public: true}
		}, watch)
		cancel()
		if err == nil && answer.Here && !answer.Private {
			m.at.Here, m.at.Question, m.at.Begun = true, "", false
			h.keep(ctx, m)
		}
	}
	if m.at.Here && ctx.Err() == nil {
		pctx, answer, err = h.here(ctx, pctx, m, text, doing, watch)
	}
	stop()
	if errors.Is(ctx.Err(), context.Canceled) {
		return stay("")
	}
	if err == nil && !answer.Private && answer.Question == nil && len(answer.Plans) == 0 && answer.Text != "" {
		if h.post(context.WithoutCancel(ctx), there, answerMessage(quiet(answer.Text), nil, nil)) != "" {
			h.unpost(ctx, there, m.at.Note)
			there.Person = person
			h.share(context.WithoutCancel(ctx), context.WithoutCancel(pctx), there, answer.Files)
			return true, true
		}
	} else if err != nil {
		slog.Warn("slack.public_answer_failed", "person", person, "err", err)
	}
	why := whyNotAnswer
	switch {
	case errors.Is(err, errNotStarted):
		why = whyNotStarted
	case answer.Private:
		if why = needs[answer.Needs]; why == "" {
			why = needs[""]
		}
	case len(answer.Plans) > 0:
		why = needs["action"]
	}
	return stay(why)
}

// at1 is m with its own message as the thread: each mention is asked in a
// conversation of its own, whatever the thread it was sent in.
func (m Message) at1() Message {
	m.ThreadTS = m.from.ts
	return m
}

// closeOpen ends what m left in the channel, so that it starts afresh in
// the person's direct messages.
func (h *Handler) closeOpen(ctx context.Context, m Message) {
	if m.at == nil || !m.at.Public || m.at.Thread != "" {
		return
	}
	h.unpost(ctx, m.open(), m.at.Note)
	m.at.Note, m.at.Question, m.at.Begun, m.at.Here, m.at.GoneOn = "", "", false, false, 0
}

// quiet is an answer's text that names no one and no group so that Slack
// would notify them: a thread's text may have asked for it.
func quiet(s string) string {
	return strings.NewReplacer("<!", "< !", "<@", "< @", "@channel", "@\u2060channel", "@here", "@\u2060here", "@everyone", "@\u2060everyone").Replace(s)
}

// offer asks, under the private answer to m, whether to share it in the
// channel, when m's thread began with a mention there. Slack asks once more
// before it is.
func (h *Handler) offer(ctx context.Context, m Message, answer chat.Answer) {
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	from := h.source(ctx, keys, m)
	id := from + "_" + m.at.Question + "_" + printOf(answer)
	if !sharePattern.MatchString(id) {
		return
	}
	channel, _, _ := strings.Cut(from, "_")
	where := "<#" + channel + ">"
	h.post(ctx, m, message{text: "Only you see this answer. Share it in " + where + "?", blocks: []any{
		footnote(mrkdwn("Only you see this answer. Sharing posts all of it in " + where + ", where everyone can read it.")),
		map[string]any{"type": "actions", "elements": []any{map[string]any{
			"type": "button", "action_id": ShareAction, "text": plain("Share in channel"), "value": stamp(keys.signing, ShareAction, m.Channel, id),
			"confirm": map[string]any{
				"title": plain("Share this answer?"), "text": mrkdwn("Everyone in " + where + " will read the whole answer above. Check it for anything private first."),
				"confirm": plain("Share"), "deny": plain("Cancel"),
			},
		}}},
	}})
}

// shareAnswer posts the answer named by id in the channel's thread, for
// the person whose Slack account user pressed ShareAction on the message
// ts. The answer is read from their own chat, as they were shown it; its
// files are not shared.
func (h *Handler) shareAnswer(ctx context.Context, m Message, user, id, ts string) {
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return
	}
	m.Person = person
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return
	}
	p := sharePattern.FindStringSubmatch(id)
	there := Message{Channel: p[1], ThreadTS: p[2] + "." + p[3]}
	where := "<#" + there.Channel + ">"
	answer, err := h.c.Chat.Rejoin(pctx, conversationID(person, m), p[4], chat.Watch{})
	if err != nil || answer.Text == "" && answer.Question == nil {
		slog.Warn("slack.share_unread", "person", person, "err", err)
		h.reply(ctx, m, "I could not read that answer from your chat, so I shared nothing. Try again in a minute.")
		return
	}
	if p[5] != "" && p[5] != printOf(answer) {
		h.reply(ctx, m, "You asked the same words again since, and I can only read the later answer. Share that one, or copy this one.")
		return
	}
	if h.post(ctx, there, sharedMessage(quiet(answer.Text), answer.Question, user)) == "" {
		h.reply(ctx, m, "I could not post in "+where+". The app may need to be invited there.")
		return
	}
	h.update(ctx, m, ts, message{text: "Shared in " + where + "."})
}

// sharedMessage is an answer, Markdown, and what it asks, if anything, for
// everyone in a channel: a time shows in the zone of whoever reads it.
func sharedMessage(markdown string, q *chat.Asked, user string) message {
	by := "Shared by <@" + user + ">"
	if q == nil {
		return answerMessage(markdown, nil, []string{by})
	}
	var out message
	if markdown != "" {
		out = answerMessage(markdown, nil, nil)
	}
	question, _ := cut(strings.TrimSpace(q.Question), maxQuestion)
	lines := escape(quiet(question))
	for _, f := range q.Fields[:min(len(q.Fields), maxFields)] {
		for _, o := range f.Options[:min(len(f.Options), maxOptions)] {
			line := "\n• " + shownOf(o, nil)
			if utf8.RuneCountInString(lines+line) > maxSection-10 {
				break
			}
			lines += line
		}
	}
	out.text = strings.TrimSpace(out.text + "\n\n" + lines + "\n\n" + by)
	out.blocks = append(out.blocks, map[string]any{"type": "section", "expand": true, "text": mrkdwn(lines)}, footnote(mrkdwn(by)))
	return out
}
