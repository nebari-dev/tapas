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
	Upload(ctx context.Context, id, name string, size int64, body io.Reader) (chat.ChatUpload, error)
	OpenFile(ctx context.Context, path string) (io.ReadCloser, int64, error)
	// OpenShown is OpenFile for what others read, of the answer in the
	// conversation id: only one Within has.
	OpenShown(ctx context.Context, id, path string) (io.ReadCloser, int64, error)
	// ConfinedSince are the person's apps that were held to their own folder
	// since at, because their agent worked on them where others read.
	ConfinedSince(ctx context.Context, at time.Time) ([]string, error)
	// Within reports whether others may be given the file path, in an answer
	// in the conversation id.
	Within(ctx context.Context, id, path string) (bool, error)
	Stop(ctx context.Context, id string) error
}

// Notes posted before the answer, which replaces them: the work started, or
// waits for an earlier message's.
const (
	working = "Working on it."
	upNext  = "Up next: I am still on your earlier messages."
	// wentWrong is said for an error of the gateway's own.
	wentWrong = "Something went wrong. Try again in a minute."
)

// replyTimeout bounds the last reply, posted also when the work ran out of
// time.
const replyTimeout = 30 * time.Second

// turn runs m, from the person m.Person whose connection to the Slack
// connector c says who they are, in their own chat as them, and posts the
// answer in m's thread, or, for a mention answered in its channel, where
// its stage has it then. Nothing here decides a plan: a change the agent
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
	id, err := h.chatOf(ctx, m)
	if err != nil {
		slog.Error("slack.open_run", "err", err)
		h.reply(ctx, m, wentWrong)
		return !left()
	}
	if m.stage == nil && m.at.Conversation != "" {
		// What is written in this thread goes on in the same conversation.
		if err := h.c.DB.OpenRuns().Moved(ctx, id, m.Channel, m.ThreadTS); err != nil {
			slog.Error("slack.open_run", "err", err)
		}
	}
	if m.at.Started.IsZero() {
		m.at.Started = h.c.Now() // kept with the note, below
	}
	chatLink := link(strings.TrimRight(h.c.PublicURL, "/")+"/chat/"+id, "Open in "+h.c.Product)
	doing := &status{}
	if !m.goesOn {
		doing.chat = chatLink
	}
	if first := doing.note(0, 0, false); m.at.note() == "" {
		ts := h.post(ctx, m, first)
		h.keep(ctx, m, func(p *progress) { p.Note = ts })
	} else if !m.asked {
		h.update(ctx, m.inThread(), m.at.note(), first)
	}
	stop := h.follow(m, doing)
	give := h.giveWay(pctx, m, id)
	answer, err := h.answer(ctx, pctx, m, id, func() chat.Question { return h.question(ctx, pctx, m, id) }, chat.Watch{
		Plan: func(plan string) {
			give.add(plan)
			m.stage.heard(nil)
			if m.at.has(plan) {
				return
			}
			// One with a card in another thread is named with the answer.
			posted := card{Plan: plan}
			if h.first(ctx, m, plans.StoredID(plan)) {
				posted = h.propose(pctx, m, plan)
			}
			h.keep(ctx, m, func(p *progress) { p.Cards = append(p.Cards, posted) })
		},
		Step: func(s chat.Step) {
			if !m.at.begun() {
				h.keep(ctx, m, func(p *progress) { p.Begun = true })
			}
			doing.set(s)
			give.waiting.Store(s.Waiting)
		},
	})
	gave := give.end()
	stop()
	if err != nil && left() {
		return false
	}
	// What follows is posted also when the work ran out of time.
	ctx, pctx = context.WithoutCancel(ctx), context.WithoutCancel(pctx)
	if err == nil && !gave {
		h.keep(ctx, m, func(p *progress) { p.Answered = true })
	}
	h.holdFiles(pctx, m, id, answer.Files)
	h.proposeRest(pctx, m)
	var notes []string
	if answer.ImagesByPath {
		notes = append(notes, "The model cannot see images, so it opened them as files.")
	}
	if m.at.Conversation != "" {
		held, err := h.c.Chat.ConfinedSince(pctx, m.at.Started)
		if err != nil {
			slog.Error("slack.confined", "err", err)
		}
		for _, app := range held {
			notes = append(notes, escape(quiet("The app "+app+" now opens only its own folder, because I worked on it here. You can change that on the app's page.")))
		}
	}
	for _, c := range m.at.Cards {
		// A change decided in the browser meanwhile has no buttons any more;
		// one whose card could not be posted is named with the answer.
		if !h.settle(pctx, m, c) && c.TS == "" {
			notes = append(notes, h.waits(c.Plan))
		}
	}
	if gave {
		// Their next message is answered instead.
		return true
	}
	rctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	// The chat is linked only where its person alone reads: no one else can
	// open it. What the agent wrote names no one where others read.
	say := func(what func(at Message) message, instead string) bool {
		if _, ts := h.postAt(rctx, m, what); ts == "" {
			at := m.inThread()
			if at.inRoom() {
				instead = "I have an answer but could not post it here."
			}
			h.update(ctx, at, m.at.note(), message{text: instead})
			h.keep(ctx, m, func(p *progress) { p.Note = "" })
			return false
		}
		return true
	}
	failed := func(why string) {
		text := func(at Message) string {
			said := escape(why)
			if !at.inRoom() {
				said += " " + chatLink
			}
			return strings.Join(append([]string{said}, notes...), "\n\n")
		}
		say(func(at Message) message { return message{text: text(at)} }, text(Message{}))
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
	// After the answer, which says what they are.
	defer h.share(ctx, pctx, m, answer.Files)
	// The chat is linked once in a thread of the person's own, and wherever an
	// answer is cut: only the person can open it.
	said := func(at Message) message {
		shown := text
		if at.inRoom() {
			shown = quiet(text)
		}
		var links []string
		if utf8.RuneCountInString(shown) > maxAnswer || !at.inRoom() && !m.goesOn {
			links = []string{chatLink}
		}
		return answerMessage(shown, notes, links)
	}
	if answer.Question != nil {
		if text != "" || len(notes) > 0 {
			say(said, "I have an answer but could not post it here. "+chatLink)
		}
		if at, ok := h.here(rctx, m); ok && !at.inRoom() && text == "" && len(notes) == 0 && !m.goesOn {
			// Nothing else in the thread links to the chat.
			h.reply(rctx, m, chatLink)
		}
		h.ask(rctx, m, answer.Question)
		if err == nil {
			h.offer(rctx, m, answer)
		}
		return true
	}
	if text == "" {
		text = "(No text in the answer.)"
	}
	posted := say(said,
		strings.Join(append([]string{"I have an answer but could not post it here. " + chatLink}, notes...), "\n\n"))
	if posted && err == nil && answer.Text != "" {
		h.offer(rctx, m, answer)
	}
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
)

// nothingToRead is said of a message with neither words nor files.
const nothingToRead = "Your message had no words or files I could read. Tell me in words what you need."

// question is what m asks the chat, in the conversation id of the person
// whose context is pctx: its words, the thread it was asked in, and every
// file sent with it or shared in that thread, saved in their home as the
// browser's uploads are. What Slack heard in the sender's own files, and
// any file that could not be used, they are told.
func (h *Handler) question(ctx, pctx context.Context, m Message, id string) chat.Question {
	text, shared := h.withThread(ctx, m)
	where := m.Channel
	if m.from.channel != "" {
		where = m.from.channel
	}
	var list []found
	for _, f := range m.files {
		list = append(list, found{file: f, channel: where})
	}
	list = append(list, shared...)
	keys, err := h.keys.load()
	if len(list) == 0 || err != nil {
		return chat.Question{Text: text}
	}
	// Transcripts get what the chat takes in one message (chatbridge.
	// MaxMessage) less the text and the files' lines and paths, so it never
	// refuses the message once its files are saved; at most as much as a
	// thread.
	room := min(maxThread, chatbridge.MaxMessage-utf8.RuneCountInString(text)-min(len(list), maxFiles)*fileRoom-utf8.RuneCountInString(filesIntro))
	a := h.attach(ctx, pctx, keys.token, id, list, room)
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
	text += filesIntro + strings.Join(a.lines, "\n")
	return chat.Question{Text: text, Files: a.files, Images: a.images}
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
