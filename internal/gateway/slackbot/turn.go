package slackbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/store"
)

// Persons makes the context a person's request runs in;
// *authn.Authenticator is one.
type Persons interface {
	PersonContext(ctx context.Context, name string) (context.Context, error)
}

// Asker runs a message in the caller's own chat, saves the files that go
// with it in their home, and opens those its answer links to; *chat.API is one.
type Asker interface {
	Ask(ctx context.Context, id string, q chat.Question, w chat.Watch) (chat.Answer, error)
	Rejoin(ctx context.Context, id, question string, w chat.Watch) (chat.Answer, error)
	// Used are the private things the conversation took up to its answer to
	// question, and whether those are known to be all.
	Used(ctx context.Context, id, question string) (uses []chat.Use, all bool, err error)
	Upload(ctx context.Context, id, name string, size int64, body io.Reader) (chat.ChatUpload, error)
	OpenFile(ctx context.Context, path string) (io.ReadCloser, int64, error)
	Stop(ctx context.Context, id string) error
	// Forget deletes a conversation, whose reply it stops first; it keeps
	// trying while the chat is away or busy, until ctx ends.
	Forget(ctx context.Context, id string) error
	// Channel is ctx for the caller's agent that works for the Slack channel
	// place, which it starts, calling starting while that takes; Ask, Rejoin
	// and OpenFile with it are that one's.
	Channel(ctx context.Context, place string, starting func()) (context.Context, error)
}

// Notes posted before the answer, which replaces them: the work started, or
// waits for an earlier message's.
const (
	working = "Working on it."
	upNext  = "Up next: I start on this as soon as I am free."
	// wentWrong is said for an error of the gateway's own.
	wentWrong = "Something went wrong. Try again in a minute."
)

// replyTimeout bounds the last reply, posted also when the work ran out of
// time.
const replyTimeout = 30 * time.Second

// turn runs m, from the person m.Person whose connection to the Slack
// connector c says who they are, in their own chat as them, and posts the
// answer in m's thread. Nothing here decides a plan: a change the agent
// proposes waits for the person, on a card (decide.go) or in the browser.
// m.at.Note is the note posted for m so far; turn posts one when there is
// none, and the caller takes it back, unless turn has it stand for an answer
// that could not be posted and leaves it "". False when ctx was canceled
// before the answer came: the event is then another gateway's to finish.
func (h *Handler) turn(ctx context.Context, c store.Connector, m Message) bool {
	left := func() bool { return errors.Is(ctx.Err(), context.Canceled) }
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return !left()
	}
	if m.Text == "" && len(m.files) == 0 {
		h.reply(ctx, m, nothingToRead)
		return !left()
	}
	id := conversationID(m.Person, m)
	if m.at.Started.IsZero() {
		m.at.Started = h.c.Now() // kept with the note, below
	}
	chatLink := link(strings.TrimRight(h.c.PublicURL, "/")+"/chat/"+id, "Open in "+h.c.Product)
	doing := &status{on: m.first()}
	if !m.goesOn {
		doing.chat = chatLink
	}
	if first := doing.note(0); m.at.Note == "" {
		m.at.Note = h.post(ctx, m, first)
		h.keep(ctx, m)
	} else if !m.asked {
		h.update(ctx, m, m.at.Note, first)
	}
	stop := h.follow(m, m.at.Note, doing)
	defer stop()
	give := h.giveWay(pctx, m, id)
	// given are the files saved for the question, once it is made: those of
	// earlier messages are tried again until the agent had one that names
	// them.
	var given []found
	answer, err := h.answer(ctx, pctx, m, id, func() (q chat.Question, _ error) {
		q, given = h.question(ctx, pctx, m, id, doing)
		return q, nil
	}, chat.Watch{
		Plan: func(plan string) {
			give.add(plan)
			if m.at.has(plan) {
				return
			}
			// One with a card in another thread is named with the answer.
			ts := ""
			if h.first(ctx, m, plans.StoredID(plan)) {
				ts = h.propose(pctx, m, plan)
			}
			m.at.Cards = append(m.at.Cards, card{plan, ts})
			h.keep(ctx, m)
		},
		Step: func(s chat.Step) {
			if !m.at.Begun {
				m.at.Begun = true
				h.keep(ctx, m)
				h.forget(ctx, m, id, given)
			}
			doing.set(s)
			give.waiting.Store(s.Waiting)
		},
		Stage: doing.stage,
		Uses:  func(u chat.Use) { h.uses(ctx, pctx, m, u) },
	})
	gave := give.end()
	stop()
	if err != nil && left() {
		return false
	}
	// What follows is posted also when the work ran out of time.
	ctx, pctx = context.WithoutCancel(ctx), context.WithoutCancel(pctx)
	if err == nil {
		h.forget(ctx, m, id, given)
	}
	h.tellUsed(ctx, m)
	h.proposeRest(pctx, m)
	var notes []string
	if answer.ImagesByPath {
		notes = append(notes, "The model cannot see images, so it opened them as files.")
	}
	for _, c := range m.at.Cards {
		// A change decided in the browser meanwhile has no buttons any more;
		// one whose card could not be posted is named with the answer.
		if !h.settle(pctx, m, c.Plan, c.TS) && c.TS == "" {
			notes = append(notes, h.waits(c.Plan))
		}
	}
	if gave {
		// Their next message is answered instead.
		return true
	}
	rctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	// say reports whether they were shown all of what.
	say := func(what message, instead string) bool {
		ts, whole := h.show(rctx, m, what)
		if ts == "" {
			h.update(ctx, m, m.at.Note, message{text: instead})
			m.at.Note = ""
		}
		return whole
	}
	failed := func(why string) {
		text := strings.Join(append([]string{escape(why) + " " + chatLink}, notes...), "\n\n")
		say(message{text: text}, text)
	}
	var d *problem.Details
	switch {
	case errors.As(err, &d):
		failed(d.Error())
		return true
	case errors.Is(err, chat.ErrNotAsked):
		failed("I lost track of this message while answering it. Look in the chat, or send it again.")
		return true
	case err != nil && answer.Text == "":
		slog.Warn("slack.turn_failed", "person", m.Person, "err", err)
		failed("The answer did not finish.")
		return true
	case err != nil:
		slog.Warn("slack.turn_failed", "person", m.Person, "err", err)
		notes = append(notes, "The answer did not finish.")
	}
	text := answer.Text
	// after is what follows the answer, which says what the files are.
	after := func(whole bool) {
		sums := h.share(ctx, pctx, m, answer.Files)
		if len(answer.Posts) > 0 {
			h.proposePosts(ctx, pctx, m, answer.Posts, sums)
		} else if whole && err == nil {
			h.offer(ctx, pctx, m, answer, sums)
		}
	}
	// The chat is linked once in a thread, and where an answer is cut.
	var links []string
	if !m.goesOn || utf8.RuneCountInString(text) > maxAnswer {
		links = []string{chatLink}
	}
	if answer.Question != nil {
		said := true
		if text != "" || len(notes) > 0 {
			said = say(answerMessage(text, notes, links), "I have an answer but could not post it here. "+chatLink)
		}
		if text == "" && len(notes) == 0 && !m.goesOn {
			// Nothing else in the thread links to the chat.
			h.reply(rctx, m, chatLink)
		}
		asked := h.ask(rctx, m, answer.Question)
		after(said && asked)
		return true
	}
	if text == "" {
		text = "(No text in the answer.)"
	}
	said := say(answerMessage(text, notes, links),
		strings.Join(append([]string{"I have an answer but could not post it here. " + chatLink}, notes...), "\n\n"))
	after(said && answer.Text != "")
	return true
}

// filesIntro starts the lines on a message's files; fileRoom is the most
// one file's line and its two paths in the chat's list of files take,
// besides its transcript: a quoted name of Slack's (at most 255
// characters, doubled when quoted) and two paths in the conversation's
// uploads (chat.UploadsDir, its id, a name of at most 200 bytes).
const (
	filesIntro = "\n\nThe files with this message, saved in my home folder:\n"
	fileRoom   = 2 << 10
	// earlierIntro starts the lines on the files of earlier messages.
	earlierIntro = "\n\nFiles of earlier messages here that were not saved then, tried again now:\n"
)

// nothingToRead is said of a message with neither words nor files.
const nothingToRead = "Your message had no words or files I could read. Tell me in words what you need."

// passedOn ends what a mention asks the person's agent. Without it the agent
// went to read the channel, took the app's own note there for an answer that
// had failed, and said so in an answer that was then shared. noneFailed is in
// it only when the agent there handed the question over (whyOwn).
const (
	passedOn = ". The app passed it on to you, as you have my access. " +
		"Its note there, \"Replying in DM\", announces the answer you give now."
	noneFailed = " No answer to it failed before."
	isWhole    = " My question is the text at the top, whole as it is: read that channel only if I ask about it. " +
		"I see your answer first and may share it there as it is, so do not say in it how the question reached you."
)

// question is what m asks the chat, in the conversation id of the person
// whose context is pctx: its words, the thread it was asked in, the channel's
// id (for what the agent is asked to do there, chat.PostTool) and how it was
// passed on, and every file sent with it or shared in that thread, saved in
// their home as the browser's uploads are. What Slack heard in the sender's
// own files, and any file that could not be used, they are told. The files of
// earlier messages that could not be saved then are tried again (retry.go).
// saved are all that were saved now. doing says what it waits on.
func (h *Handler) question(ctx, pctx context.Context, m Message, id string, doing *status) (q chat.Question, saved []found) {
	text, shared := h.withThread(ctx, m)
	where, asked := m.Channel, ""
	if m.from.channel != "" {
		where = m.from.channel
		asked = "\n\nI asked this in the Slack channel with the id " + where + passedOn
		if m.at.Why == whyOwn {
			asked += noneFailed
		}
		asked += isWhole
	}
	var list []found
	for _, f := range m.files {
		list = append(list, found{file: f, channel: where, asked: m.from.ts})
	}
	list = append(list, shared...)
	keys, err := h.keys.load()
	if err != nil {
		return chat.Question{Text: text + asked}, nil
	}
	until := time.Now().Add(h.c.FilesFor)
	list = append(list, h.earlier(ctx, m, id, list)...)
	if len(list) == 0 {
		return chat.Question{Text: text + asked}, nil
	}
	// Transcripts get what the chat takes in one message (chatbridge.
	// MaxMessage) less the text and the files' lines and paths, so it never
	// refuses the message once its files are saved; at most as much as a
	// thread.
	room := min(maxThread, chatbridge.MaxMessage-utf8.RuneCountInString(text+asked)-min(len(list), maxFiles)*fileRoom-utf8.RuneCountInString(filesIntro+earlierIntro))
	doing.waitsOn(gettingFiles)
	a := h.attach(ctx, pctx, keys.token, id, list, room, until, doing)
	h.remember(ctx, m, id, a)
	if len(a.heard) > 0 {
		h.reply(ctx, m, strings.Join(a.heard, "\n"))
	}
	if len(a.failed) > 0 {
		lines := make([]string, len(a.failed))
		for i, f := range a.failed {
			lines[i] = escape("I could not use " + f)
		}
		h.reply(ctx, m, strings.Join(lines, "\n"))
	}
	if strings.TrimSpace(text) == "" {
		text = "(No words: only the files below.)"
	}
	text += asked
	if len(a.lines) > 0 {
		text += filesIntro + strings.Join(a.lines, "\n")
	}
	if len(a.again) > 0 {
		text += earlierIntro + strings.Join(a.again, "\n")
	}
	return chat.Question{Text: text, Files: a.files, Images: a.images}, a.saved
}

// as is the context of m's person, when they may act now; else they are
// told what to do first, and false. The connection to c stands for the
// person only while they may use c.
func (h *Handler) as(ctx context.Context, c store.Connector, m Message) (context.Context, bool) {
	pctx, err := h.c.Persons.PersonContext(ctx, m.Person)
	switch {
	case errors.Is(err, authn.ErrSignInAgain):
		h.reply(ctx, m, escape("Sign in to "+h.c.Product+" again, then send your message again: ")+link(h.c.PublicURL, h.c.Product))
		return nil, false
	case errors.Is(err, store.ErrNotFound):
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return nil, false
	case err != nil:
		slog.Error("slack.person", "err", err)
		h.reply(ctx, m, wentWrong)
		return nil, false
	}
	if !h.mayUse(pctx, c) {
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return nil, false
	}
	return pctx, true
}

// mayUse reports whether the person in pctx may use the connector c.
func (h *Handler) mayUse(pctx context.Context, c store.Connector) bool {
	p := authn.User(pctx)
	return authz.Decide(p, authz.RolesOf(p, h.c.Roles), authz.ActUseConnector, authz.Object{
		Connector: &authz.ConnectorAsk{Enabled: c.Enabled, Groups: c.AllowedGroups},
	}).Allowed
}

// conversationID is person's chat conversation of m's thread: the same for
// every message of the thread, and bound to the person, so no one else's
// message ever lands in it.
func conversationID(person string, m Message) string {
	sum := sha256.Sum256([]byte("slack\x00" + person + "\x00" + m.Channel + "\x00" + m.ThreadTS))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x80 // version 8: made by the caller (RFC 9562)
	b[8] = b[8]&0x3f | 0x80 // the RFC 9562 variant
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}
