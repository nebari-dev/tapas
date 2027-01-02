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
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// The buttons under a private answer to a mention that post it for the
// channel: ShareAction in the thread it was asked in, ShareChannelAction as
// a new message. Their value is where that is, the question's digest, the
// answer's, and for each of its files the SHA-256 of what the person was
// sent, "x" for one they were not, then atOnce, with the app's stamp:
// "<channel>_<seconds>-<micros>_<digest>_<the answer's>_<a file's>..._now".
const (
	ShareAction        = "answer_share"
	ShareChannelAction = "answer_share_channel"
)

// atOnce marks a button whose card says that a press posts. One without it,
// of an earlier version, said that they see the post first; the oldest have
// no digest of the answer either.
const atOnce = "_now"

var sharePattern = regexp.MustCompile(`^([CG][A-Z0-9]{2,30})_([0-9]{1,20})-([0-9]{1,10})_([0-9a-f]{64})(?:_([0-9a-f]{32}))?((?:_(?:x|[0-9a-f]{64})){0,5})(?:_now)?$`)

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

// Why a mention is answered in private, for everyone in its channel: there is
// no other reason (own). The words are the platform's, by what it sees, never
// the agent's: a thread's text could have it say anything. whyOwn is true of
// whatever is handed over, public or not, and becomes what the answer took
// (tellUsed).
const (
	whyOwn    = "uses your own access"
	whyAction = "changes are made with your account"
	// whyFiles is for as long as the channel's own agent is not given the files
	// of a message.
	whyFiles = "has files"
)

// own is why m, a mention that answer is for, is to be answered with its
// person's access in their direct messages; "" when it is not.
func (m Message) own(answer chat.Answer) string {
	switch {
	case len(m.files) > 0:
		return whyFiles
	case answer.Private:
		return whyOwn
	case len(answer.Plans) > 0:
		return whyAction
	}
	return ""
}

// takesTheirs reports whether answer itself says that m takes what is its
// person's.
func (m Message) takesTheirs(answer chat.Answer) bool {
	return answer.Private || len(answer.Plans) > 0
}

// What the channel's thread says when a mention there has no answer. To
// mention the app there again is enough: it reads the thread (emptyMention).
const (
	cannotAnswer = "I could not answer this. Mention me here again in a few minutes. If it stays so, send me a direct message."
	halfDone     = "I could not finish this, and part of it may be done. Mention me here again to go on with it."
	notStarted   = "I could not start a computer for this channel. Mention me here again in a few minutes, and tell an admin if it stays so."
	noThread     = "I could not read this thread, so I did not answer. The Slack app may need to be invited to this channel. Then mention me here again."
	tooLate      = "I got to this message over an hour after you wrote it, and by then I do not read a thread any more. Mention me here again."
	notNow       = "I cannot take this now. Mention me here again in a few minutes."
	notPosted    = "I could not post my answer in this channel. The Slack app may need to be invited to it, or allowed to post."
)

// What the thread says to who gets no answer in any channel until they do
// something (lasting): the same whatever keeps them, as that is theirs to
// know, and everyone there reads it. askDirectly is for when Slack did not
// take what is for them alone.
const (
	toldYou     = "I cannot answer you here. I sent the reason only to you."
	askDirectly = "I cannot answer you here. Send me a direct message instead."
)

// errNoThread is why nothing was asked in the open: the thread could not be
// read. errNotAllowed is why nothing was: who wrote m may not use the app.
var (
	errNoThread   = errors.New("slackbot: the thread could not be read")
	errNotAllowed = errors.New("slackbot: the sender may not use the connector")
)

// lasting is what its person alone is told of err when it keeps them from an
// answer in any channel until they do something; "" when it does not.
func (h *Handler) lasting(err error) string {
	const again = ". Then mention me here again."
	var d *problem.Details
	switch {
	case errors.Is(err, errUnmapped), errors.Is(err, errNotAllowed), errors.Is(err, store.ErrNotFound):
		return connectFirst(h.c.Product, h.c.PublicURL) + again
	case errors.Is(err, errAmbiguous):
		return connectedTwice(h.c.Product, h.c.PublicURL) + again
	case errors.Is(err, authn.ErrSignInAgain):
		return escape("Sign in to "+h.c.Product+" again: ") + link(h.c.PublicURL, h.c.Product) + again
	case !errors.As(err, &d):
		return ""
	}
	switch d.Title {
	case reasons.Msg(reasons.MsgChannelOwnKey):
		return "This takes a computer for this channel, and your agent uses your own model key, which such a computer never gets. Send me a direct message instead."
	case reasons.Msg(reasons.MsgChatOwnSignInOnly):
		return "Your agent has only a model that you signed in to yourself, and that is never used in a channel. Send me a direct message instead."
	case reasons.Msg(reasons.MsgChatAppOutdated):
		return escape("Your chat app started before the last update of " + h.c.Product + ". Stop and start it there under Apps, then mention me here again.")
	}
	return ""
}

// unanswered is what the thread of m says when the work on it ended with err,
// nil for an answer with nothing in it.
func (m Message) unanswered(err error) string {
	switch {
	case errors.Is(err, errLate):
		return tooLate
	case errors.Is(err, errNoThread):
		return noThread
	case errors.Is(err, errNotStarted):
		return notStarted
	case m.at.Here:
		return halfDone
	}
	return cannotAnswer
}

// tellThere says text in the channel's thread of m, a message there by the
// Slack user user, or to them alone where the app may not post, and returns
// the post's id, "" when there is none.
func (h *Handler) tellThere(ctx context.Context, m Message, user, text string) string {
	ts := h.reply(ctx, m.open(), text)
	if ts == "" {
		h.whisper(ctx, m, user, text)
	}
	return ts
}

// whisper shows text to the Slack user user alone where they wrote m, a
// message in a channel, and reports whether Slack took it.
func (h *Handler) whisper(ctx context.Context, m Message, user, text string) bool {
	keys, err := h.keys.load()
	if err != nil {
		return false
	}
	args := map[string]any{"channel": m.from.channel, "user": user, "text": text}
	if m.from.thread != "" {
		args["thread_ts"] = m.from.thread
	}
	if err := h.api.call(ctx, keys.token, "chat.postEphemeral", args, nil); err != nil {
		slog.Warn("slack.mention_notice_failed", "channel", m.from.channel, "err", err)
		return false
	}
	return true
}

// endThere ends m, a message in a channel, in its thread with text. When err
// keeps its sender from any answer there (lasting), they alone are told so,
// each time, and the thread that they were, once. A reply that did not mention
// the app ends without a word: nobody asked it. Why, in err, when that is in
// words of ours, is for its person alone.
func (h *Handler) endThere(ctx context.Context, m Message, user, text string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	defer h.closeOpen(ctx, m)
	if m.unnamed {
		return
	}
	if why := h.lasting(err); why != "" {
		first, err := h.c.DB.SlackThreads().Tell(ctx, h.at(m, user), m.event)
		if err != nil {
			slog.Error("slack.thread_record", "err", err)
		}
		if !h.whisper(ctx, m, user, why) {
			h.reply(ctx, m.open(), askDirectly)
		} else if first || err != nil {
			h.reply(ctx, m.open(), toldYou)
		}
		return
	}
	h.mayAgain(ctx, m, user)
	h.tellThere(ctx, m, user, text)
	var d *problem.Details
	if errors.As(err, &d) {
		h.whisper(ctx, m, user, escape("Why: "+d.Error()))
	}
}

// mayAgain records that nothing lasting kept m's sender, the Slack user user,
// from an answer: should it again, the thread says so again.
func (h *Handler) mayAgain(ctx context.Context, m Message, user string) {
	if err := h.c.DB.SlackThreads().Answered(ctx, h.at(m, user)); err != nil {
		slog.Error("slack.thread_record", "err", err)
	}
}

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
// of theirs it could say there. Whatever keeps it from an answer is said
// there too; what was asked is tried once more first where that runs nothing
// twice. Not done only when it takes what is the person's, for the reason
// m.at.Why then has (own): it is then asked again in their direct messages, as
// if it had not been. One that does not mention the app is done, without a
// word, when that agent says that it is not for it (chat.Answer.NotForMe). ok
// is false when ctx was canceled meanwhile.
func (h *Handler) openly(ctx context.Context, m Message, user string) (done, ok bool) {
	canceled := func() bool { return errors.Is(ctx.Err(), context.Canceled) }
	say := func(text string, err error) (bool, bool) {
		if canceled() {
			return false, false
		}
		h.endThere(ctx, m, user, text, err)
		return true, true
	}
	move := func(why string) (bool, bool) {
		if canceled() {
			return false, false
		}
		m.at.Why = why
		h.mayAgain(ctx, m, user)
		h.closeOpen(ctx, m)
		return false, true
	}
	c, person, err := h.sender(ctx, user)
	var pctx context.Context
	if err == nil {
		pctx, err = h.c.Persons.PersonContext(ctx, person)
	}
	if err == nil && !h.mayUse(pctx, c) {
		err = errNotAllowed
	}
	switch {
	case h.lasting(err) != "":
		return say("", err)
	case err != nil:
		slog.Error("slack.sender", "err", err)
		return say(cannotAnswer, nil)
	case len(m.files) > 0 && !m.unnamed:
		return move(m.own(chat.Answer{}))
	}
	m.Person, m.user = person, user
	there := m.open()
	doing := &status{on: m.first()}
	if first := doing.note(0); m.at.Note == "" {
		m.at.Public = true
		if !m.unnamed {
			m.at.Note = h.post(ctx, there, first)
		}
		h.keep(ctx, m)
	} else if !m.asked {
		h.update(ctx, there, m.at.Note, first)
	}
	var note *theNote
	defer func() {
		if note != nil {
			note.stop()
		}
	}()
	if !m.unnamed {
		note = h.noteOf(ctx, there, m.at.Note, doing, 0)
	}
	asks := m
	for _, f := range m.files {
		// Named as those of the thread are. The agent here cannot open them,
		// but it may say that the message is not for it.
		asks.Text += " [" + strings.Map(oneLine, f.Name) + "]"
	}
	// Read only for a question that is still to be asked: an answer written
	// already is posted however late.
	text := func() (string, error) {
		words, _, err := h.threaded(ctx, asks)
		if err != nil {
			err = errors.Join(errNoThread, err)
		}
		return words, err
	}
	if !m.asked {
		if _, err := text(); err != nil {
			if note != nil {
				note.stop()
			}
			slog.Warn("slack.thread_unread", "channel", m.from.channel, "err", err)
			return say(m.unanswered(err), nil)
		}
	}
	if note == nil {
		// Its wait is for the agent alone.
		note = h.noteOf(ctx, there, m.at.Note, doing, h.c.NoteAfter)
	}
	noted := func() {
		if ts := note.posted(); ts != m.at.Note {
			m.at.Note = ts
			h.keep(ctx, m)
		}
	}
	watch := chat.Watch{Stage: doing.stage, Step: func(s chat.Step) {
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
	for !m.at.Here {
		wctx, cancel := context.WithTimeout(pctx, h.c.WorkTimeout)
		// Its own conversation: what is private never gets into it.
		answer, err = h.answer(wctx, wctx, m, openID(person, m, m.at.Again), func() (chat.Question, error) {
			words, err := text()
			return chat.Question{Text: words, Public: true, Unnamed: m.unnamed}, err
		}, watch)
		timely := wctx.Err() == nil
		cancel()
		if h.lasting(err) != "" || m.at.Again || !timely || errors.Is(err, errNoThread) || m.takesTheirs(answer) || err == nil && (answer.Here || m.unnamed && answer.NotForMe || !m.nothing(answer)) {
			break
		}
		slog.Warn("slack.public_answer_again", "person", person, "err", err)
		if !h.pause(ctx) {
			break
		}
		// This agent only reads what is public, so nothing is done twice. Its
		// conversation takes one message: it is asked in another.
		m.at.Again, m.at.Question, m.at.Begun, m.asked = true, "", false, false
		h.keep(ctx, m)
	}
	if !m.at.Here && ctx.Err() == nil {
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
	if canceled() {
		return false, false
	}
	if m.unnamed && err == nil && answer.NotForMe && !answer.Private && !answer.Here {
		h.unpost(ctx, there, m.at.Note)
		return true, true
	}
	// Of a reply that does not mention the app its agent alone says that it is
	// for it: without its word, files do not move one.
	if why := m.own(answer); why != "" && (m.takesTheirs(answer) || err == nil && (answer.Here || !m.nothing(answer))) {
		return move(why)
	}
	if err != nil || m.nothing(answer) {
		slog.Warn("slack.public_answer_failed", "person", person, "err", err)
		return say(m.unanswered(err), err)
	}
	if (answer.Text != "" || answer.Question != nil) && h.post(context.WithoutCancel(ctx), there, openMessage(answer)) == "" {
		return say(notPosted, nil)
	}
	h.mayAgain(context.WithoutCancel(ctx), m, user)
	h.unpost(ctx, there, m.at.Note)
	if m.at.Here {
		// Of the channel's volume. The agent in the open has no files, and
		// what it names would be opened in the person's home.
		there.Person = person
		h.share(context.WithoutCancel(ctx), context.WithoutCancel(pctx), there, answer.Files)
	}
	return true, true
}

// nothing reports whether a, the answer to m, has nothing in it for its
// thread. Only the channel's own agent has files.
func (m Message) nothing(a chat.Answer) bool {
	return a.Text == "" && a.Question == nil && (!m.at.Here || len(a.Files) == 0)
}

// openMessage is a, written in the open, for everyone in its channel. What it
// asks is answered there in words, as any reply.
func openMessage(a chat.Answer) message {
	if a.Question == nil {
		return answerMessage(quiet(a.Text), nil, nil)
	}
	return asksMessage(a.Text, nil, a.Question)
}

// pause waits before something that failed is tried again; false when ctx
// ended meanwhile.
func (h *Handler) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(h.c.RetryWait):
		return true
	}
}

// openID is the conversation m, a mention by person, is asked in the open in;
// again is its second try's.
func openID(person string, m Message, again bool) string {
	of := "\x00public"
	if again {
		of += "\x00again"
	}
	return conversationID(person+of, m.open().at1())
}

// forgetFor is how long a chat app that is away or busy is asked again to
// delete a conversation. What is left then, or when this gateway stops, the
// chat app deletes itself after some days (chatbridge.PublicKept).
const forgetFor = 5 * time.Minute

// forgetOpen deletes the conversations m, whose event is done, was asked in the
// open in, if it was: they have the channel's thread, and nothing reads them again.
// Not before that: a gateway that takes the event up reads the answer there.
func (h *Handler) forgetOpen(m Message, user string) {
	if m.from.channel == "" || m.at == nil || !m.at.Public {
		return
	}
	h.wg.Go("delete an open conversation", func() {
		ctx, cancel := context.WithTimeout(h.working, forgetFor)
		defer cancel()
		_, person, err := h.sender(ctx, user)
		if err == nil {
			ctx, err = h.c.Persons.PersonContext(ctx, person)
		}
		if err == nil {
			err = h.c.Chat.Forget(ctx, openID(person, m, false))
			if m.at.Again {
				err = errors.Join(err, h.c.Chat.Forget(ctx, openID(person, m, true)))
			}
		}
		if err != nil {
			slog.Warn("slack.open_conversation_kept", "err", err)
		}
	}, nil)
}

// at1 is m with its own message as the thread: each mention is asked in a
// conversation of its own, whatever the thread it was sent in.
func (m Message) at1() Message {
	m.ThreadTS = m.from.ts
	return m
}

// closeOpen ends what m left in the channel: its note, and what was kept of
// the work there, so that it may start afresh in the person's direct messages.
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

// offer asks, under the private answer to m, which they were shown all of,
// whether to share it in the channel, when m's thread began with a mention there. sums are the SHA-256
// of the files the person was sent with it, by path: those go with it.
func (h *Handler) offer(ctx, pctx context.Context, m Message, answer chat.Answer, sums map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	paths, digests := sharedPaths(answer), ""
	out := outgoing{Text: answer.Text, Question: answer.Question}
	for _, p := range paths {
		if sums[p] == "" {
			digests += "_x"
			continue
		}
		digests += "_" + sums[p]
		out.Files = append(out.Files, homeFile{p, sums[p]})
	}
	if len(out.Files) == 0 {
		paths, digests = nil, ""
	}
	from := h.source(ctx, keys, m)
	out.Offer = from + "_" + m.at.Question + "_" + printOf(answer, paths) + digests
	if !sharePattern.MatchString(out.Offer) {
		return
	}
	out.Channel, _, _ = strings.Cut(from, "_")
	if concealed(answer) {
		h.reply(ctx, m, "This answer has characters that do not show, so I do not offer to share it in <#"+out.Channel+">.")
		return
	}
	out.Used, out.Unsure = h.sources(ctx, pctx, m, m.at.Question, m.at.Used)
	h.post(ctx, m, offerCard(out, m.Channel, keys.signing))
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

// mayHide finds what Slack may not show all of: comments and other HTML,
// links, references and their titles, entities, cells past a table's last
// column, the words after a code fence, and a list's own numbers. It finds
// more than that, such as any table: the text is then shown twice.
var mayHide = regexp.MustCompile("[<\\[&|]|```|~~~|(?m:^[ \\t>*+.)0-9-]*[0-9]{2,}[.)])")

// offerCard offers to share out, an answer shown above it, with buttons
// stamped with key for the direct messages direct. A text Slack may not have
// shown all of is on it as it is posted, and so are the private things its
// conversation took, as far as the gateway knows, and whether it knows all.
func offerCard(out outgoing, direct string, key []byte) message {
	where := "<#" + out.Channel + ">"
	said := "Only you see this answer. One press posts it in " + where + ", where everyone can read it."
	shown, whole := cut(out.Text, maxAnswer)
	if !whole {
		said += " Only the part shown above goes."
	}
	if out.Question != nil {
		said += " Its question and choices go with it."
	}
	hidden := mayHide.MatchString(shown)
	if hidden {
		said += " Slack may hide some of it above, such as a link's address. This is all of the text that goes. If Slack folds it, press _See more_:"
	}
	blocks := []any{footnote(mrkdwn(said))}
	if hidden {
		blocks = append(blocks, richText("rich_text_preformatted", quiet(shown)))
	}
	if len(out.Files) > 0 {
		blocks = append(blocks, lined("With the files you were sent here:\n"+strings.Join(namesOf(out.Files), "\n")))
	}
	if len(out.Used) > 0 {
		blocks = append(blocks, footnote(mrkdwn("This conversation used your "+listed(out.Used)+" access.")))
	}
	if out.Unsure {
		blocks = append(blocks, footnote(mrkdwn("I cannot tell everything this conversation used, so the answer may hold private things.")))
	}
	button := func(action, label string) map[string]any {
		return map[string]any{"type": "button", "action_id": action, "text": plain(label), "value": stamp(key, action, direct, out.Offer+atOnce)}
	}
	return message{text: "Only you see this answer. Share it in " + where + "?", blocks: append(blocks,
		map[string]any{"type": "actions", "elements": []any{
			button(ShareAction, "Share in thread"),
			button(ShareChannelAction, "Share in channel"),
		}},
	)}
}

// shareAnswer posts the answer named by id in the channel, as a new message
// (anew) or in the thread it was asked in, for the person with the Slack
// account user, who pressed a button of its offer ts. The answer is read
// from their own chat and must be the one they were shown, and its files
// those they were sent.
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
	// The card is as old as its ts, which Slack gives with the press.
	if h.c.Now().Unix()-secondOf(ts) > int64(store.SlackPostsKept/time.Second) {
		h.reply(ctx, m, "That answer is over a day old, so I shared nothing. Ask again to share a new one.")
		return
	}
	p := sharePattern.FindStringSubmatch(id)
	answer, err := h.c.Chat.Rejoin(pctx, conversationID(person, m), p[4], chat.Watch{})
	if err != nil || answer.Text == "" && answer.Question == nil {
		slog.Warn("slack.share_unread", "person", person, "err", err)
		h.reply(ctx, m, "I could not read that answer from your chat, so I shared nothing. Try again in a minute.")
		return
	}
	if concealed(answer) {
		h.reply(ctx, m, "I cannot share that answer: its text has characters that do not show.")
		return
	}
	var paths, sums []string
	if p[6] != "" {
		paths, sums = sharedPaths(answer), strings.Split(p[6][1:], "_")
	}
	if p[5] != printOf(answer, paths) || len(paths) != len(sums) {
		h.reply(ctx, m, "I can only read the latest answer to those words, and cannot tell that it is the one above, so I shared nothing. Share the latest one, or copy this one.")
		return
	}
	offer, now := strings.CutSuffix(id, atOnce)
	out := outgoing{Text: answer.Text, Question: answer.Question, Channel: p[1], User: user, Offer: offer}
	out.Used, out.Unsure = h.sources(ctx, pctx, m, p[4], nil)
	if !anew {
		out.Thread = p[2] + "." + p[3]
	}
	for i, sum := range sums {
		if sum != "x" {
			out.Files = append(out.Files, homeFile{paths[i], sum})
		}
	}
	// The same for both buttons: one of them posts it.
	post := postID(m.Channel, ts, offer)
	if !now {
		keys, err := h.keys.load()
		if _, there := h.c.DB.SlackPosts().Get(ctx, post, person); err == nil && errors.Is(there, store.ErrNotFound) {
			h.update(ctx, m, ts, offerCard(out, m.Channel, keys.signing))
		}
		return
	}
	b, err := json.Marshal(out)
	first := false
	if err == nil {
		first, err = h.c.DB.SlackPosts().AddPressed(ctx, post, person, b, m.thread()+"/"+ts, h.c.Now(), h.c.Now().Add(postHold))
	}
	h.taken(ctx, pctx, m, post, ts, first, err)
}

// sharedBy says who had the app post something in a channel.
func sharedBy(user string) string { return "Shared by <@" + user + ">" }

// sharedMessage is out for everyone in its channel, with who had it posted.
// Of a long text it has the part an answer shows in a message. A time in what
// it asks shows in the zone of whoever reads it.
func sharedMessage(out outgoing) message {
	shown, whole := cut(out.Text, maxAnswer)
	var notes []string
	if !whole {
		notes = []string{"This is the first part of a longer answer."}
	}
	by := sharedBy(out.User)
	if out.Question == nil {
		return answerMessage(quiet(shown), notes, []string{by})
	}
	said := asksMessage(shown, notes, out.Question)
	said.text += "\n\n" + by
	said.blocks = append(said.blocks, footnote(mrkdwn(by)))
	return said
}

// asksMessage is text, with notes, and the question q, whose choices are only
// named, for everyone in a channel.
func asksMessage(text string, notes []string, q *chat.Asked) message {
	var said message
	if text != "" {
		said = answerMessage(quiet(text), notes, nil)
	}
	lines := askedLines(q)
	said.text = strings.TrimSpace(said.text + "\n\n" + lines)
	said.blocks = append(said.blocks, map[string]any{"type": "section", "expand": true, "text": mrkdwn(lines)})
	return said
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
