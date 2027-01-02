// Package slackbot receives the Slack app's events (POST /slack/events): a
// person's direct message to the app, or their mention of it in a channel,
// becomes a request of theirs. A mention is answered in its thread, by an
// agent with nothing of theirs (public.go); only what takes their own access
// is answered in a thread of their direct messages, never in the channel.
//
// Who sent a message is only ever decided from data Tapas verified itself:
// every request must carry Slack's v0 signature over its raw body, made
// with the app's signing secret within the last five minutes, and the
// sender is the one person whose Slack connection was made with that
// Slack account (the team and user ids Slack's token endpoint named when
// they connected; package oauth). Never an email, a display name or
// anything a message says. Anyone else gets only a link to connect their
// account. Events of another workspace, of a bot (this app's own replies
// included), edits and deletions, and anything else are ignored, as is an event id seen before (a retry
// or a replay).
//
// The message then runs as that person, exactly as one they type in the
// browser's chat: in their own chat app, with the groups of their last
// sign-in and never an admin's roles. A change the agent proposes becomes
// a plan they decide in the browser or with a card's buttons (decide.go).
// The files sent with it, or shared in the thread it was asked in, are
// saved in their home as the browser's uploads are (files.go).
//
// An event taken is kept in the database until it is answered, so one a
// gateway was working on when it stopped is taken up again (Run).
//
// The endpoint sits outside /api, so no session, origin or token check
// applies: the signature is the credential. It answers Slack at once and
// does the work afterwards.
//
// The signing secret and the bot token are read from their files when
// requests come, not at start (secrets.go): Slack may be turned on before
// the Slack app's Secret exists. Until both files hold usable secrets,
// every signed-looking request is answered 503, which Slack retries, and
// nothing is accepted.
package slackbot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Route is where Slack delivers the app's events.
const Route = "/slack/events"

// MaxAge is how old a request's timestamp may be, either way (Slack's
// advice), so a captured request cannot be sent again later.
const MaxAge = 5 * time.Minute

// recordFor is how long the database may take to record an event: Slack
// waits three seconds for its answer, and then counts the delivery as failed.
const recordFor = 2500 * time.Millisecond

// maxBody is the largest request read. Slack's events are a few KiB.
const maxBody = 1 << 20

// workTimeout bounds the work for one message after Slack was answered,
// by default.
const workTimeout = 15 * time.Minute

// Message is a direct message to the app.
type Message struct {
	// Person is the name of the Tapas person who sent it, once known.
	Person string
	// user is their Slack account.
	user string
	// Channel is the direct message channel and ThreadTS the thread the
	// answer goes in: the message's own, or the thread it was sent in.
	Channel, ThreadTS string
	// Text is the message as the person wrote it, Slack's escapes undone.
	Text string
	// goesOn is set for a reply in a thread of the direct messages, which
	// already links to its chat.
	goesOn bool
	// unnamed is set for a reply in a channel's thread that does not mention
	// the app: it is taken when its sender did there before (reply.go).
	unnamed bool
	// from is where in a channel it was sent; Channel and ThreadTS are then
	// the person's direct messages with the app (mention.go).
	from mention
	// files are the files sent with it (files.go).
	files []slackFile
	// event is the id of the event it came in, and holder the token this
	// gateway holds it by (slack_events).
	event, holder string
	// asked is set when its question went to the chat before this gateway
	// took it up, and at is how far the work on it came.
	asked bool
	at    *progress
}

// Config wires a Handler.
type Config struct {
	// Enabled is slack.enabled; off, every request answers 404.
	Enabled bool
	// SigningSecretFile holds the signing secret, which checks every
	// request; BotTokenFile the bot token, which posts the replies. Both
	// are read when needed, and again every ReloadEvery.
	SigningSecretFile, BotTokenFile string
	// TeamID is the only workspace whose events are taken.
	TeamID string
	// Connector is the slug of the Slack connector whose connections say
	// who a sender is.
	Connector string
	// PublicURL is where people open Tapas (mcp.publicURL).
	PublicURL string
	// Product is the name people know Tapas by, in one word
	// (branding.Branding.ShortName).
	Product string
	DB      *store.Store
	// Roles binds groups to roles, for whether the sender may use the
	// Slack connector.
	Roles config.Roles
	// Persons makes the context a sender's message runs in, and Chat runs
	// it in their own chat. Both are required when Enabled.
	Persons Persons
	Chat    Asker
	// Plans decides the changes a person approves or denies on a card; nil
	// links to them instead.
	Plans Plans
	// Questions are what workflows ask people, sent to them as cards; nil
	// sends none.
	Questions Questions
	// SlackAPI is Slack's Web API; "" is https://slack.com/api.
	SlackAPI string
	// HTTP reaches Slack; nil is a client of its own.
	HTTP *http.Client
	// Now is the clock; nil is the real one.
	Now func() time.Time
	// WorkTimeout bounds the work for one message; zero is 15 minutes.
	WorkTimeout time.Duration
	// StatusEvery is how often the note of a running answer says what is
	// happening; zero is 8 seconds.
	StatusEvery time.Duration
	// NoteAfter is how long the agent may think about a reply that did not
	// mention the app before the note says it works; zero is 3 seconds.
	NoteAfter time.Duration
	// TranscriptWait is how long Slack's transcript of a file is waited
	// for while Slack makes it; zero is a minute.
	TranscriptWait time.Duration
	// FilesFor is how long the files of earlier messages may take of one
	// message, and SlowFile how long one may take to fail before it is left
	// alone for a while; zero is 5 minutes and 10 seconds.
	FilesFor, SlowFile time.Duration
	// RetryWait is the first wait before a call to Slack that failed for
	// a while is tried again, doubled each time; zero is a second.
	RetryWait time.Duration
}

// Handler serves Route.
type Handler struct {
	c       Config
	api     *client
	keys    *secretFiles
	wg      work
	line    line
	replies replies
	// limited is when it was last logged that Slack holds events back.
	limited seldom
	// notes is how many notes are kept up to date now (follow).
	notes atomic.Int64
	// working ends, by stop, when the gateway stops: the work under way is
	// then left to the next one.
	working context.Context
	stop    context.CancelFunc
}

// New returns the Handler over c.
func New(c Config) *Handler {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	if c.SlackAPI == "" {
		c.SlackAPI = "https://slack.com/api"
	}
	if c.WorkTimeout == 0 {
		c.WorkTimeout = workTimeout
	}
	if c.StatusEvery == 0 {
		c.StatusEvery = statusEvery
	}
	if c.NoteAfter == 0 {
		c.NoteAfter = noteAfter
	}
	if c.TranscriptWait == 0 {
		c.TranscriptWait = transcriptWait
	}
	if c.FilesFor == 0 {
		c.FilesFor = filesFor
	}
	if c.SlowFile == 0 {
		c.SlowFile = slowFile
	}
	if c.RetryWait == 0 {
		c.RetryWait = time.Second
	}
	working, stop := context.WithCancel(context.Background())
	return &Handler{
		working: working, stop: stop,
		replies: replies{slots: make(chan struct{}, maxLookups)},
		c:       c, api: &client{base: c.SlackAPI, http: c.HTTP, wait: c.RetryWait},
		keys: &secretFiles{signingFile: c.SigningSecretFile, tokenFile: c.BotTokenFile, now: c.Now},
	}
}

// Wait waits for the work already started.
func (h *Handler) Wait() { h.wg.Wait() }

// envelope is the part of an event delivery read; everything else is
// ignored.
type envelope struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	TeamID    string `json:"team_id"`
	EventID   string `json:"event_id"`
	Event     event  `json:"event"`
}

type event struct {
	Type        string      `json:"type"`
	Subtype     string      `json:"subtype"`
	ChannelType string      `json:"channel_type"`
	Channel     string      `json:"channel"`
	User        string      `json:"user"`
	Team        string      `json:"team"`
	UserTeam    string      `json:"user_team"`
	Text        string      `json:"text"`
	TS          string      `json:"ts"`
	ThreadTS    string      `json:"thread_ts"`
	Files       []slackFile `json:"files"`
	appMarks
}

// appMarks are what Slack puts on a message an app posted, for a person too:
// some of them, as it seems fit.
type appMarks struct {
	BotID      string          `json:"bot_id,omitempty"`
	AppID      string          `json:"app_id,omitempty"`
	BotProfile json.RawMessage `json:"bot_profile,omitempty"`
}

// byApp reports whether an app posted the message with these marks: its
// words are then not those of the person it is from.
func (a appMarks) byApp() bool {
	return a.BotID != "" || a.AppID != "" || len(a.BotProfile) > 0 && string(a.BotProfile) != "null"
}

// appsFile reports whether an app made one of files, a message's. Slack does
// not say whose the words beside it are: a person shares such a file, from a
// drive for one, and an app uploads one with words in a person's name.
func appsFile(files []slackFile) bool {
	return slices.ContainsFunc(files, func(f slackFile) bool { return f.BotID != "" || f.AppID != "" })
}

// notSure is said to who sent a message with a file of an app's, which is not
// run.
const notSure = "Your message has a file that an app put into Slack. An app can also post a message in your name, so I cannot tell that this one is yours and did nothing. Send your words again without that file, or upload the file yourself."

// tellNotSure says notSure where m was sent, by the Slack user user; not to a
// bot, or who may be one: the app's own uploads come here too.
func (h *Handler) tellNotSure(ctx context.Context, m Message, user string) {
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	if bot, err := h.api.isBot(ctx, keys.token, user); err != nil || bot {
		if err != nil {
			slog.Warn("slack.sender_unread", "err", err)
		}
		return
	}
	if m.from.channel != "" {
		m = m.open()
	}
	h.reply(ctx, m, notSure)
}

// written are the subtypes of the messages a person writes: a plain one,
// one with files (a voice clip is one), a reply also sent to the channel,
// and /me. The others are Slack's own, bots', edits and deletions.
var written = []string{"", "file_share", "thread_broadcast", "me_message"}

var (
	userPattern    = regexp.MustCompile(`^[UW][A-Z0-9]{2,30}$`)
	channelPattern = regexp.MustCompile(`^D[A-Z0-9]{2,30}$`)
	tsPattern      = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,8}$`)
	eventIDPattern = regexp.MustCompile(`^Ev[A-Za-z0-9]{2,40}$`)
)

// ServeHTTP answers url_verification, or takes a direct message and answers
// 200 before doing its work.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, ok := h.verified(w, r)
	if !ok {
		return
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	if env.Type == "url_verification" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, env.Challenge)
		return
	}
	if env.Type == "app_rate_limited" && h.limited.due(h.c.Now()) {
		// Slack says so every minute while it holds events back.
		slog.Warn("slack.rate_limited")
	}
	m, ok := h.message(env)
	if !ok {
		w.WriteHeader(http.StatusOK)
		return
	}
	// Not waited for longer than Slack waits: SQLite's driver, for one, does
	// not stop at the context's end. What is taken after that is still worked
	// on here; Slack sends the event again, which is then not the first.
	ctx, cancel := context.WithTimeout(r.Context(), recordFor)
	defer cancel()
	answer := make(chan int, 1)
	h.wg.Go("take a message", func() {
		holder, first, err := h.take(ctx, m, env)
		switch {
		case err != nil:
			// Slack retries a 5xx: the event is taken then. One recorded all
			// the same is not taken again, and Resume finds it.
			answer <- http.StatusServiceUnavailable
		case !first:
			answer <- http.StatusOK
		default:
			m.event, m.holder = env.EventID, holder
			h.start(m, env.Event.User, func() { answer <- http.StatusOK })
		}
	}, nil) // not answered, Slack sends the event again
	status := http.StatusServiceUnavailable
	select {
	case status = <-answer:
	case <-ctx.Done():
	}
	if status != http.StatusOK {
		problem.Write(w, status, reasons.Msg(reasons.MsgServerError))
		return
	}
	w.WriteHeader(status)
}

// take records env, which carries m, for this gateway to work on, and
// reports whether it is the first to: not when m is not for the app
// (addressed). The event is kept until it is answered, so a gateway that
// stops before then leaves it to the next pass (Resume). Only what is read of
// it is kept: not Slack's verification token or its authorizations.
func (h *Handler) take(ctx context.Context, m Message, env envelope) (holder string, first bool, err error) {
	if ok, err := h.addressed(ctx, m, env.Event.User); err != nil || !ok {
		return "", false, err
	}
	kept, err := json.Marshal(env)
	if err != nil {
		return "", false, err
	}
	holder, first, err = h.c.DB.SlackEvents().Take(ctx, env.EventID, kept, m.turnOf(env.Event.User), h.c.Now(), holdFor)
	if err != nil {
		slog.Error("slack.event_record", "err", err)
	}
	return holder, first, err
}

// How the events taken are kept: each is held for holdFor at a time while
// its gateway works on it, renewed every holdFor/4; Run looks every
// resumeEvery for one whose hold ran out, and gives up on one tried
// maxEventTries times, which the sender is told. A gateway that stops gives
// up its holds at once, taking at most drainFor.
const (
	holdFor       = 30 * time.Second
	resumeEvery   = 5 * time.Second
	drainFor      = 8 * time.Second
	maxEventTries = 3
)

// What the sender of an event that was not finished is told.
const (
	triedTooOften = "I could not finish answering this message. Send it again."
	askedBefore   = "I stopped while answering this message, so it may have been answered only in part. Look in the chat, or send it again."
)

// tooMany is said of a message whose sender has maxWaiting waiting.
var tooMany = fmt.Sprintf("You have %d messages waiting already. Send this one again when some are answered.", maxWaiting)

// start puts m, from the Slack user user, in the line, calls taken, and
// works on it as its turn comes, holding its event until it is done. A hold that is lost
// (another gateway took the event up) ends the work, and so does this
// gateway's stop, which hands the event on.
func (h *Handler) start(m Message, user string, taken func()) {
	if m.at == nil {
		m.at = &progress{}
	}
	place, mayWait := h.line.join(user)
	taken()
	h.wg.Go("answer a message", func() {
		defer h.line.leave(place)
		ctx, stop := h.hold(m)
		defer stop()
		if h.handle(ctx, m, user, place, mayWait) {
			h.done(m, user)
			return
		}
		if err := h.c.DB.SlackEvents().Release(context.Background(), m.event, m.holder); err != nil {
			slog.Error("slack.event_record", "err", err)
		}
	}, func() {
		// Not begun again: it would panic again.
		h.done(m, user)
		ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
		defer cancel()
		h.giveUp(ctx, m, user, askedBefore)
	})
}

// hold keeps m's event this gateway's while the context it returns lasts:
// until the func is called, or the hold is lost.
func (h *Handler) hold(m Message) (context.Context, func()) {
	ctx, cancel := context.WithCancel(h.working)
	go guarded("hold a message", func() {
		t := time.NewTicker(holdFor / 4)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				held, err := h.c.DB.SlackEvents().Hold(ctx, m.event, m.holder, h.c.Now().Add(holdFor))
				if err != nil {
					slog.Warn("slack.event_hold", "err", err)
				} else if !held {
					slog.Warn("slack.event_hold_lost")
					cancel()
				}
			}
		}
	}, cancel)
	return ctx, cancel
}

// asked records that m's question goes to the chat now, so a gateway that
// takes the event up later does not ask it again.
func (h *Handler) asked(ctx context.Context, m Message) {
	if m.event == "" {
		return
	}
	if err := h.c.DB.SlackEvents().Asked(ctx, m.event, m.holder, h.c.Now()); err != nil {
		slog.Error("slack.event_record", "err", err)
	}
}

// done records the event of m, which the Slack user user sent, as done, and
// ends what only it needed (forgetOpen): not when another gateway took the
// event up, which needs that still.
func (h *Handler) done(m Message, user string) {
	held, err := h.c.DB.SlackEvents().Done(context.Background(), m.event, m.holder, h.c.Now())
	if err != nil {
		slog.Error("slack.event_record", "err", err)
	}
	if held {
		h.forgetOpen(m, user)
	}
}

// Run takes up, at once and every resumeEvery until ctx ends, the events a
// gateway took and did not finish: one stopped while it worked on them.
// Then it hands on the events this gateway works on, and returns. Beside
// that it keeps the cards of workflows' questions up to date (ShowQuestions).
func (h *Handler) Run(ctx context.Context) {
	if !h.c.Enabled || h.c.DB == nil {
		return
	}
	h.wg.Go("show questions", func() { h.showQuestions(ctx) }, nil)
	resume := func() { guarded("take up messages", func() { h.Resume(ctx) }, nil) }
	resume()
	t := time.NewTicker(resumeEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			h.drain()
			return
		case <-t.C:
			resume()
		}
	}
}

// drain ends the work under way, but for answers being posted, and waits
// until each event is done or handed on.
func (h *Handler) drain() {
	h.stop()
	ended := make(chan struct{})
	go guarded("wait for the work", func() {
		defer close(ended)
		h.wg.Wait()
	}, nil)
	select {
	case <-ended:
	case <-time.After(drainFor):
		slog.Warn("slack.drain_cut_short")
	}
}

// Resume takes up the events whose hold ran out before they were done,
// where the work on them was left. The answer to a question that went to
// the chat already is read there. One tried too often is not run again:
// its sender is told. So with what a person pressed Post for (post.go).
func (h *Handler) Resume(ctx context.Context) {
	// Each time, as a gateway of an earlier version may still be there.
	if err := h.c.DB.SlackFiles().ForgetChannels(ctx); err != nil {
		slog.Error("slack.file_record", "err", err)
	}
	h.resumePosts(ctx)
	evs, err := h.c.DB.SlackEvents().Claim(ctx, h.c.Now(), holdFor, maxTurns)
	if err != nil {
		slog.Error("slack.event_record", "err", err)
	}
	for _, ev := range evs {
		var env envelope
		m, ok := Message{}, json.Unmarshal(ev.Payload, &env) == nil && env.EventID == ev.ID
		if ok {
			m, ok = h.message(env)
		}
		m.event, m.holder, m.asked, m.at = ev.ID, ev.Holder, ev.Asked, progressOf(ev.Progress)
		tell := ""
		switch {
		case !ok:
			h.done(m, env.Event.User)
			continue
		case ev.Tries > maxEventTries:
			tell = triedTooOften
		case ev.Asked && m.from.channel != "" && m.at.Thread == "" && !m.at.Public:
			// Asked by a version that kept no thread: where is not known.
			tell = askedBefore
		default:
			h.start(m, env.Event.User, func() {})
			continue
		}
		slog.Warn("slack.event_not_run_again", "tries", ev.Tries, "asked", ev.Asked)
		h.wg.Go("give up a message", func() {
			h.giveUp(context.Background(), m, env.Event.User, tell)
			h.done(m, env.Event.User)
		}, nil)
	}
}

// giveUp tells the Slack user user why m is not answered, where it was to be.
func (h *Handler) giveUp(ctx context.Context, m Message, user, why string) {
	if m.from.channel != "" && m.at.Thread == "" {
		h.endThere(ctx, m, user, halfDone, nil)
		return
	}
	m, _ = h.direct(ctx, m, user)
	h.reply(ctx, m, why)
	h.unpost(ctx, m, m.at.Note)
}

// direct is m in the person's direct messages, where it is answered: a
// mention is moved there once (toDirect).
func (h *Handler) direct(ctx context.Context, m Message, user string) (Message, bool) {
	if m.from.channel == "" {
		return m, true
	}
	if m.at.Thread != "" {
		m.Channel, m.ThreadTS = m.at.Channel, m.at.Thread
		return m, true
	}
	m, ok := h.toDirect(ctx, m, user)
	if ok {
		m.at.Channel, m.at.Thread = m.Channel, m.ThreadTS
		h.keep(ctx, m)
	}
	return m, ok
}

// verified is the body of a request Slack signed; else it is answered, and
// false. The signature is checked before anything else is read. Without the
// app's secrets the answer is 503.
func (h *Handler) verified(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if !h.c.Enabled || h.c.SigningSecretFile == "" || h.c.BotTokenFile == "" || h.c.Persons == nil || h.c.Chat == nil {
		problem.Write(w, http.StatusNotFound, reasons.Msg(reasons.MsgNoSuchAddress))
		return nil, false
	}
	// The headers are checked before the body is read, so a request that
	// cannot be Slack's costs no read and no HMAC.
	ts, sig, ok := h.fresh(r.Header)
	if !ok {
		problem.Write(w, http.StatusUnauthorized, reasons.Msg(reasons.MsgWebhookSignature))
		return nil, false
	}
	// Read once for this request: a reload meanwhile does not change the
	// secret it is checked against.
	keys, err := h.keys.load()
	if err != nil {
		// Slack retries a 5xx, by when the Secret may be there.
		problem.Write(w, http.StatusServiceUnavailable, reasons.Msg(reasons.MsgServerError))
		return nil, false
	}
	if r.ContentLength > maxBody {
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgWebhookTooLarge))
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgWebhookTooLarge))
		return nil, false
	case err != nil:
		problem.Write(w, http.StatusBadRequest, reasons.Msg(reasons.MsgWebhookSignature))
		return nil, false
	}
	if !signed(keys.signing, ts, sig, body) {
		problem.Write(w, http.StatusUnauthorized, reasons.Msg(reasons.MsgWebhookSignature))
		return nil, false
	}
	return body, true
}

// fresh is the request's timestamp and v0 signature, when it has both and
// the timestamp is within MaxAge of now.
func (h *Handler) fresh(hdr http.Header) (string, []byte, bool) {
	ts := hdr.Get("X-Slack-Request-Timestamp")
	hexSig, ok := strings.CutPrefix(hdr.Get("X-Slack-Signature"), "v0=")
	if !ok {
		return "", nil, false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return "", nil, false
	}
	if d := h.c.Now().Sub(time.Unix(sec, 0)); d > MaxAge || d < -MaxAge {
		return "", nil, false
	}
	sig, err := hex.DecodeString(hexSig)
	if err != nil || len(sig) != sha256.Size {
		return "", nil, false
	}
	return ts, sig, true
}

// signed reports whether sig is the v0 signature of body at ts with the
// signing secret key; never without a key.
func signed(key []byte, ts string, sig, body []byte) bool {
	if len(key) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

// message is the message env carries, when it is one to take: a new one a
// person (not an app, for them or not) of the app's workspace sent to the app in a direct
// message, one in a channel that mentions it, or one in a channel's thread
// that mentions no one (unnamed).
func (h *Handler) message(env envelope) (Message, bool) {
	e := env.Event
	direct := e.Type == "message" && e.ChannelType == "im" && channelPattern.MatchString(e.Channel)
	unnamed := e.Type == "message" && (e.ChannelType == "channel" || e.ChannelType == "group") && repliesUnnamed(e)
	inChannel := (e.Type == "app_mention" || unnamed) && roomPattern.MatchString(e.Channel)
	switch {
	case env.Type != "event_callback", env.TeamID != h.c.TeamID, !eventIDPattern.MatchString(env.EventID):
		return Message{}, false
	case !direct && !inChannel, !slices.Contains(written, e.Subtype), e.byApp():
		return Message{}, false
	case e.Team != "" && e.Team != h.c.TeamID, e.UserTeam != "" && e.UserTeam != h.c.TeamID:
		return Message{}, false
	case !userPattern.MatchString(e.User), !tsPattern.MatchString(e.TS), e.ThreadTS != "" && !tsPattern.MatchString(e.ThreadTS):
		return Message{}, false
	}
	// Every message a person writes is taken, even one with nothing to
	// read: they are told so (turn).
	if inChannel {
		text := strings.TrimSpace(unescape(leadingMention.ReplaceAllString(e.Text, "")))
		if text == "" && len(e.Files) == 0 {
			if text = bareMention; e.ThreadTS != "" {
				text = emptyMention
			}
		}
		return Message{Text: text, from: mention{e.Channel, e.TS, e.ThreadTS}, files: e.Files, unnamed: unnamed}, true
	}
	thread := e.TS
	if e.ThreadTS != "" {
		thread = e.ThreadTS
	}
	text := unescape(e.Text)
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	return Message{Channel: e.Channel, ThreadTS: thread, Text: text, files: e.Files, goesOn: e.ThreadTS != ""}, true
}

// unescape undoes the three escapes Slack puts in a message's text.
func unescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
}

// conversation is what m is part of, for the order messages run in: a
// thread of a direct message. A mention starts its own.
func (m Message) conversation() string {
	if m.from.channel != "" {
		return m.from.channel + "/" + m.from.ts
	}
	return m.thread()
}

// thread is the thread m is answered in.
func (m Message) thread() string { return m.Channel + "/" + m.ThreadTS }

// turnOf is what m's turn goes by when the Slack user user sent it. Slack
// may deliver a message in a channel as two events, a mention and a message.
func (m Message) turnOf(user string) store.SlackTurn {
	turn := store.SlackTurn{Conversation: m.conversation(), Sender: user}
	if m.from.channel != "" {
		turn.Message = m.conversation()
	}
	return turn
}

// handle finds who sent m, as the Slack user user, and runs what they
// asked as them once its turn comes (place; not mayWait when too many of
// theirs wait); anyone it does not find is told how to connect. Who sent it is
// looked up again after a wait: they may have disconnected meanwhile.
// WorkTimeout bounds the work, not the wait. False when ctx ended before m
// was dealt with: its event is then to be handed on.
func (h *Handler) handle(ctx context.Context, m Message, user string, place *place, mayWait bool) bool {
	// Work on it that a gateway of an earlier release began is finished.
	if appsFile(m.files) && !m.asked && m.at.Note == "" {
		h.tellNotSure(ctx, m, user)
		return ctx.Err() == nil
	}
	if m.from.channel != "" && m.at.Thread == "" {
		turn := mayWait || h.begin(ctx, m, place)
		// One that does not mention the app may not be for it: nothing is said.
		if turn && !m.unnamed && m.at.Note == "" && !h.begin(ctx, m, place) {
			m.at.Public, m.at.Note = true, h.reply(ctx, m.open(), upNext)
			h.keep(ctx, m)
		}
		if turn && !h.await(ctx, m, place) {
			return false
		}
		// Its answer may have been written before its gateway stopped.
		m.asked = m.asked && m.at.Question != ""
		if h.letBe(m) && !m.asked {
			h.closeOpen(ctx, m)
			return true
		}
		if !turn {
			if ctx.Err() != nil {
				return false
			}
			h.endThere(ctx, m, user, notNow, nil)
			if !m.unnamed {
				// How many wait, private ones too, is theirs to know.
				h.whisper(ctx, m, user, tooMany)
			}
			return true
		}
		if done, ok := h.openly(ctx, m, user); done || !ok {
			return ok
		}
		if h.letBe(m) {
			h.closeOpen(ctx, m)
			return true
		}
	}
	// Only what was asked in the open went to the chat so far.
	m.asked = m.asked && (!m.at.Public || m.at.Question != "")
	m, ok := h.direct(ctx, m, user)
	if !ok {
		return ctx.Err() == nil
	}
	// A mention goes on in the thread it was moved to, before what the
	// person writes there.
	if err := h.c.DB.SlackEvents().Move(ctx, m.event, m.holder, m.thread()); err != nil {
		slog.Error("slack.event_record", "err", err)
	}
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return ctx.Err() == nil
	}
	begun := h.begin(ctx, m, place)
	if !begun && !mayWait {
		if ctx.Err() != nil {
			return false
		}
		h.reply(ctx, m, tooMany)
		return ctx.Err() == nil
	}
	if !begun {
		if m.at.Note == "" {
			m.at.Note = h.reply(ctx, m, upNext)
			h.keep(ctx, m)
		}
		if !h.await(ctx, m, place) {
			return false
		}
		if c, person, ok = h.known(ctx, m, user); !ok {
			if ctx.Err() != nil {
				return false
			}
			h.unpost(ctx, m, m.at.Note)
			return true
		}
	}
	ctx, cancel := context.WithTimeout(ctx, h.c.WorkTimeout)
	defer cancel()
	m.Person, m.user = person, user
	if !h.turn(ctx, c, m) {
		return false
	}
	h.unpost(ctx, m, m.at.Note)
	return true
}

// known is the Slack connector and the person who sent m as the Slack user
// user; false when there is none, who is told why.
func (h *Handler) known(ctx context.Context, m Message, user string) (store.Connector, string, bool) {
	c, person, err := h.sender(ctx, user)
	switch {
	case errors.Is(err, errUnmapped):
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
	case errors.Is(err, errAmbiguous):
		h.reply(ctx, m, connectedTwice(h.c.Product, h.c.PublicURL))
	case err != nil:
		slog.Error("slack.sender", "err", err)
		h.reply(ctx, m, wentWrong)
	}
	return c, person, err == nil
}

var (
	errUnmapped  = errors.New("slackbot: no person connected this Slack account")
	errAmbiguous = errors.New("slackbot: more than one person connected this Slack account")
)

// sender is the Slack connector and the person whose active connection to
// it was made with the Slack account (TeamID, user).
func (h *Handler) sender(ctx context.Context, user string) (store.Connector, string, error) {
	c, err := h.c.DB.Connectors().BySlug(ctx, h.c.Connector)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return c, "", errUnmapped
	case err != nil:
		return c, "", err
	case !c.Enabled, !slackSignIn(c):
		return c, "", errUnmapped
	}
	rows, err := h.c.DB.ConnectorConnections().ForAccount(ctx, c.ID, h.c.TeamID, user)
	// A token is only ever good for the address it was issued for.
	rows = slices.DeleteFunc(rows, func(r store.ConnectorConnection) bool { return r.Resource != c.URL })
	switch {
	case err != nil:
		return c, "", err
	case len(rows) == 0:
		return c, "", errUnmapped
	case len(rows) > 1:
		return c, "", errAmbiguous
	}
	return c, rows[0].Subject, nil
}

// slackSignIn reports whether people sign in to c at Slack's own token
// endpoint, so the account ids stored with their connections are the ones
// Slack named. A connector pointed elsewhere could name any Slack user.
func slackSignIn(c store.Connector) bool {
	tok := c.OAuthTokenURL
	if tok == "" {
		tok = c.OAuthServer.TokenURL
	}
	u, err := url.Parse(tok)
	return err == nil && u.Scheme == "https" && u.Host == "slack.com" && u.User == nil
}

// reply posts text in m's thread with the bot token as now read, and
// returns the post's id; a failure is logged, and has none.
func (h *Handler) reply(ctx context.Context, m Message, text string) string {
	return h.post(ctx, m, message{text: text})
}

func (h *Handler) post(ctx context.Context, m Message, what message) string {
	ts, _ := h.show(ctx, m, what)
	return ts
}

// show is post that also says whether Slack took all of what, with its
// blocks.
func (h *Handler) show(ctx context.Context, m Message, what message) (ts string, whole bool) {
	keys, err := h.keys.load()
	if err != nil {
		slog.Warn("slack.reply_skipped", "channel", m.Channel, "reason", "no bot token")
		return "", false
	}
	ts, whole, err = h.api.post(ctx, keys.token, m.Channel, m.ThreadTS, what)
	if err != nil {
		slog.Warn("slack.reply_failed", "channel", m.Channel, "err", err)
	}
	return ts, whole
}

// update has the reply ts in m's channel show what instead, blocks and all.
func (h *Handler) update(ctx context.Context, m Message, ts string, what message) {
	keys, err := h.keys.load()
	if ts == "" || err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	if err := h.api.update(ctx, keys.token, m.Channel, ts, what); err != nil {
		slog.Warn("slack.update_failed", "channel", m.Channel, "err", err)
	}
}

// unpost takes back the reply ts in m's channel, if there is one: a note
// such as "Working on it." that the answer replaces. It runs also when the
// work ran out of time.
func (h *Handler) unpost(ctx context.Context, m Message, ts string) {
	keys, err := h.keys.load()
	if ts == "" || err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	if err := h.api.delete(ctx, keys.token, m.Channel, ts); err != nil {
		slog.Warn("slack.unpost_failed", "channel", m.Channel, "err", err)
	}
}
