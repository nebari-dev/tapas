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
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/store"
)

// The buttons under a private answer to a mention that post it for the
// channel: ShareAction in the thread it was asked in, ShareChannelAction as
// a new message. Their value is where that is, the question's digest, the
// answer's, and for each of its files the SHA-256 of what the person was
// sent, "x" for one they were not, with the app's stamp: "<channel>_
// <seconds>-<micros>_<digest>_<the answer's>_<a file's>..."; a button of an
// earlier version ends before the files, or before the answer's.
const (
	ShareAction        = "answer_share"
	ShareChannelAction = "answer_share_channel"
)

var sharePattern = regexp.MustCompile(`^([CG][A-Z0-9]{2,30})_([0-9]{1,20})-([0-9]{1,10})_([0-9a-f]{64})(?:_([0-9a-f]{32}))?((?:_(?:x|[0-9a-f]{64})){0,5})$`)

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
	by, ids, err := h.api.firstBlocks(ctx, keys.token, m.Channel, m.ThreadTS)
	if err != nil {
		slog.Warn("slack.thread_start_unread", "channel", m.Channel, "err", err)
		return ""
	}
	// Only the app and the person write in their direct messages. A copy of
	// the app's block in a message of theirs, which a tool of their agent can
	// send, says nothing.
	if by == "" || m.user == "" || by == m.user {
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

// firstBlocks are who wrote the message that starts the thread ts of
// channel, and the ids of its blocks (conversations.replies).
func (c *client) firstBlocks(ctx context.Context, token, channel, ts string) (by string, ids []string, err error) {
	var out struct {
		Messages []struct {
			User   string `json:"user"`
			Blocks []struct {
				ID string `json:"block_id"`
			} `json:"blocks"`
		} `json:"messages"`
	}
	err = c.call(ctx, token, "conversations.replies", url.Values{"channel": {channel}, "ts": {ts}, "limit": {"1"}}, &out)
	if err != nil || len(out.Messages) == 0 {
		return "", nil, err
	}
	for _, b := range out.Messages[0].Blocks {
		ids = append(ids, b.ID)
	}
	return out.Messages[0].User, ids, nil
}

// printOf tells a's text and question, and the paths of the files shared
// with them, from another answer's to the same words.
func printOf(a chat.Answer, paths []string) string {
	parts := []any{a.Text, a.Question}
	if len(paths) > 0 {
		parts = append(parts, paths)
	}
	b, _ := json.Marshal(parts)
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
// is then asked again in their direct messages, as if it had not been. One
// that does not mention the app is done, without a word, when that agent says
// that it is not for it (chat.Answer.NotForMe). ok is false when ctx was canceled meanwhile.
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
	case len(m.files) > 0 && !m.unnamed:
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
	asks := m
	for _, f := range m.files {
		// Named as those of the thread are. The agent here cannot open them,
		// but it may say that the message is not for it.
		asks.Text += " [" + strings.Map(oneLine, f.Name) + "]"
	}
	text, _, err := h.threaded(ctx, asks)
	if err != nil {
		return stay(whyNoThread)
	}
	m.Person, m.user = person, user
	there := m.open()
	doing := &status{}
	var wait time.Duration
	if m.unnamed {
		wait = h.c.NoteAfter
	}
	if m.at.Note == "" {
		m.at.Public = true
		if wait == 0 {
			m.at.Note = h.post(ctx, there, doing.note(0))
		}
		h.keep(ctx, m)
	}
	note := h.noteOf(ctx, there, m.at.Note, doing, wait)
	defer note.stop()
	noted := func() {
		if ts := note.posted(); ts != m.at.Note {
			m.at.Note = ts
			h.keep(ctx, m)
		}
	}
	watch := chat.Watch{Step: func(s chat.Step) {
		if !m.at.Begun {
			m.at.Begun = true
			h.keep(ctx, m)
		}
		doing.set(s)
		if s.Doing != "" {
			note.now()
		}
		noted()
	}}
	var answer chat.Answer
	if !m.at.Here {
		wctx, cancel := context.WithTimeout(pctx, h.c.WorkTimeout)
		// Its own conversation: what is private never gets into it.
		answer, err = h.answer(wctx, wctx, m, conversationID(person+"\x00public", there.at1()), func() chat.Question {
			return chat.Question{Text: text, Public: true, Unnamed: m.unnamed}
		}, watch)
		cancel()
		if err == nil && answer.Here && !answer.Private && len(m.files) == 0 {
			note.now()
			m.at.Here, m.at.Question, m.at.Begun = true, "", false
			h.keep(ctx, m)
		}
	}
	if m.at.Here && ctx.Err() == nil {
		pctx, answer, err = h.here(ctx, pctx, m, text, doing, watch)
	}
	note.stop()
	noted()
	if errors.Is(ctx.Err(), context.Canceled) {
		return stay("")
	}
	if m.unnamed && err == nil && answer.NotForMe && !answer.Private && !answer.Here {
		h.unpost(ctx, there, m.at.Note)
		return true, true
	}
	if len(m.files) > 0 {
		return stay(whyFiles)
	}
	if err == nil && !answer.Private && answer.Question == nil && len(answer.Plans) == 0 && answer.Text != "" {
		if h.post(context.WithoutCancel(ctx), there, answerMessage(quiet(answer.Text), nil, nil)) != "" {
			h.unpost(ctx, there, m.at.Note)
			if m.at.Here {
				// Of the channel's volume. The agent in the open has no files, and
				// what it names would be opened in the person's home.
				there.Person = person
				h.share(context.WithoutCancel(ctx), context.WithoutCancel(pctx), there, answer.Files)
			}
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
// channel, when m's thread began with a mention there. They see what is
// posted before it is (shareAnswer). sums are the SHA-256 of the files the
// person was sent with it, by path: those go with it.
func (h *Handler) offer(ctx context.Context, m Message, answer chat.Answer, sums map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	paths, names, files := sharedPaths(answer), []string(nil), ""
	for _, p := range paths {
		if sums[p] == "" {
			files += "_x"
			continue
		}
		files += "_" + sums[p]
		names = append(names, nameOf(p))
	}
	if len(names) == 0 {
		paths, files = nil, ""
	}
	from := h.source(ctx, keys, m)
	id := from + "_" + m.at.Question + "_" + printOf(answer, paths) + files
	if !sharePattern.MatchString(id) {
		return
	}
	channel, _, _ := strings.Cut(from, "_")
	if concealed(answer) {
		h.reply(ctx, m, "This answer has characters that do not show, so I do not offer to share it in <#"+channel+">.")
		return
	}
	h.post(ctx, m, offerCard(channel, id, names, m.Channel, keys.signing))
}

// concealed reports whether a, what it asks or a file of it has characters
// or blank space that do not show (hides, padded).
func concealed(a chat.Answer) bool {
	unseen := func(s string) bool { return hides(s) || padded(s) }
	if unseen(a.Text) || slices.ContainsFunc(sharedPaths(a), func(p string) bool { return unseen(path.Base(p)) }) {
		return true
	}
	return a.Question != nil && (unseen(a.Question.Question) || slices.ContainsFunc(a.Question.Fields, func(f chat.AskedField) bool {
		return slices.ContainsFunc(f.Options, func(o chat.AskedOption) bool { return unseen(o.Label) })
	}))
}

// sharedPaths are the files of a that share posts, which may go with it.
func sharedPaths(a chat.Answer) []string {
	paths := sendables(a.Files)
	return paths[:min(len(paths), maxShared)]
}

// offerCard offers to share the answer id with the files called names in
// channel, with buttons stamped with key for the direct messages direct.
func offerCard(channel, id string, names []string, direct string, key []byte) message {
	where := "<#" + channel + ">"
	all := "all of it"
	if len(names) > 0 {
		all += ", with " + escape(strings.Join(names, ", ")) + ","
	}
	button := func(action, label string) map[string]any {
		return map[string]any{"type": "button", "action_id": action, "text": plain(label), "value": stamp(key, action, direct, id)}
	}
	return message{text: "Only you see this answer. Share it in " + where + "?", blocks: []any{
		footnote(mrkdwn("Only you see this answer. Sharing posts " + all + " in " + where + ", where everyone can read it. You see what is posted first.")),
		map[string]any{"type": "actions", "elements": []any{
			button(ShareAction, "Share in thread"),
			button(ShareChannelAction, "Share in channel"),
		}},
	}}
}

// shareAnswer has the message ts, whose button the person with the Slack
// account user pressed, show what sharing the answer named by id posts in the
// channel, as a new message (anew) or in the thread it was asked in, for them
// to press Post (post.go). The answer is read from their own
// chat, as they were shown it, and its files are those they were sent.
func (h *Handler) shareAnswer(ctx context.Context, m Message, user, id, ts string, anew bool) {
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return
	}
	m.Person, m.user = person, user
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return
	}
	p := sharePattern.FindStringSubmatch(id)
	answer, err := h.c.Chat.Rejoin(pctx, conversationID(person, m), p[4], chat.Watch{})
	if err != nil || answer.Text == "" && answer.Question == nil {
		slog.Warn("slack.share_unread", "person", person, "err", err)
		h.reply(ctx, m, "I could not read that answer from your chat, so I shared nothing. Try again in a minute.")
		return
	}
	var paths, sums []string
	if p[6] != "" {
		paths, sums = sharedPaths(answer), strings.Split(p[6][1:], "_")
	}
	if p[5] != "" && p[5] != printOf(answer, paths) || len(paths) != len(sums) {
		h.reply(ctx, m, "You asked the same words again since, and I can only read the later answer. Share that one, or copy this one.")
		return
	}
	out := outgoing{Text: answer.Text, Question: answer.Question, Channel: p[1], User: user, Offer: id}
	if !anew {
		out.Thread = p[2] + "." + p[3]
	}
	for i, sum := range sums {
		if sum != "x" {
			out.Files = append(out.Files, homeFile{paths[i], sum})
		}
	}
	if concealed(answer) {
		h.reply(ctx, m, "I cannot share that answer: its text has characters that do not show.")
		return
	}
	// The same for the same button, so that the card shows what is posted.
	row, err := h.addPost(ctx, postID(m.Channel, ts, id, out.Thread), person, out)
	keys, kerr := h.keys.load()
	switch {
	case err != nil || kerr != nil:
		slog.Error("slack.post_record", "err", errors.Join(err, kerr))
		h.reply(ctx, m, wentWrong)
	case row.State == store.SlackPostEnded:
		h.reply(ctx, m, "That was posted or canceled already.")
	case row.State == store.SlackPostWaiting:
		out, err := kept(row)
		if err != nil {
			slog.Error("slack.post_unread", "post", row.ID, "err", err)
			h.reply(ctx, m, wentWrong)
			return
		}
		if err := h.api.update(ctx, keys.token, m.Channel, ts, postCard(out, row.ID, m.Channel, keys.signing)); err != nil {
			slog.Warn("slack.update_failed", "channel", m.Channel, "err", err)
			h.reply(ctx, m, "I could not show you what would be posted, so I shared nothing. Try again in a minute.")
		}
	}
}

// sharedBy says who had the app post something in a channel.
func sharedBy(user string) string { return "Shared by <@" + user + ">" }

// sharedMessage is an answer, Markdown, and what it asks, if anything, for
// everyone in a channel: a time shows in the zone of whoever reads it.
func sharedMessage(markdown string, q *chat.Asked, user string) message {
	by := sharedBy(user)
	if q == nil {
		return answerMessage(markdown, nil, []string{by})
	}
	var out message
	if markdown != "" {
		out = answerMessage(markdown, nil, nil)
	}
	lines := askedLines(q)
	out.text = strings.TrimSpace(out.text + "\n\n" + lines + "\n\n" + by)
	out.blocks = append(out.blocks, map[string]any{"type": "section", "expand": true, "text": mrkdwn(lines)}, footnote(mrkdwn(by)))
	return out
}

// askedLines is q and its choices, a line each, in Slack's markup.
func askedLines(q *chat.Asked) string {
	question, _ := cut(strings.TrimSpace(q.Question), maxQuestion)
	lines := escape(quiet(question))
	for _, f := range q.Fields[:min(len(q.Fields), maxFields)] {
		for _, o := range f.Options[:min(len(f.Options), maxOptions)] {
			o.Label = quiet(o.Label)
			line := "\n• " + shownOf(o, nil)
			if utf8.RuneCountInString(lines+line) > maxSection-10 {
				break
			}
			lines += line
		}
	}
	return lines
}
