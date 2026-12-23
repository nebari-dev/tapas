// Package slackbot receives the Slack app's events (POST /slack/events): a
// person's direct message to the app becomes a request of theirs, answered
// in the message's thread.
//
// Who sent a message is only ever decided from data Tapas verified itself:
// every request must carry Slack's v0 signature over its raw body, made
// with the app's signing secret within the last five minutes, and the
// sender is the one person whose Slack connection was made with that
// Slack account (the team and user ids Slack's token endpoint named when
// they connected; package oauth). Never an email, a display name or
// anything a message says. Anyone else gets only a link to connect their
// account. Events of another workspace, of a bot (this app's own replies
// included), edits and deletions, and anything that is not a direct
// message to the app are ignored, as is an event id seen before (a retry
// or a replay).
//
// The message then runs as that person, exactly as one they type in the
// browser's chat: in their own chat app, with the groups of their last
// sign-in and never an admin's roles. A change the agent proposes becomes
// a plan they approve in the browser; nothing in Slack approves.
//
// The endpoint sits outside /api, so no session, origin or token check
// applies: the signature is the credential. It answers Slack at once and
// does the work afterwards.
package slackbot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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

// maxBody is the largest request read. Slack's events are a few KiB.
const maxBody = 1 << 20

// workTimeout bounds the work for one message after Slack was answered,
// by default.
const workTimeout = 15 * time.Minute

// maxTurns is how many messages are answered at once, for everyone.
const maxTurns = 32

// Message is a direct message to the app.
type Message struct {
	// Person is the name of the Tapas person who sent it, once known.
	Person string
	// Channel is the direct message channel and ThreadTS the thread the
	// answer goes in: the message's own, or the thread it was sent in.
	Channel, ThreadTS string
	// Text is the message as the person wrote it, Slack's escapes undone.
	Text string
}

// Config wires a Handler.
type Config struct {
	// Enabled is slack.enabled; off, every request answers 404.
	Enabled bool
	// SigningSecret checks every request; BotToken posts the replies.
	SigningSecret []byte
	BotToken      string
	// TeamID is the only workspace whose events are taken.
	TeamID string
	// Connector is the slug of the Slack connector whose connections say
	// who a sender is.
	Connector string
	// PublicURL is where people open Tapas (mcp.publicURL).
	PublicURL string
	// Product is the name people know Tapas by (branding.name).
	Product string
	DB      *store.Store
	// Roles binds groups to roles, for whether the sender may use the
	// Slack connector.
	Roles config.Roles
	// Persons makes the context a sender's message runs in, and Chat runs
	// it in their own chat. Both are required when Enabled.
	Persons Persons
	Chat    Asker
	// SlackAPI is Slack's Web API; "" is https://slack.com/api.
	SlackAPI string
	// HTTP reaches Slack; nil is a client of its own.
	HTTP *http.Client
	// Now is the clock; nil is the real one.
	Now func() time.Time
	// WorkTimeout bounds the work for one message; zero is 15 minutes.
	WorkTimeout time.Duration
}

// Handler serves Route.
type Handler struct {
	c   Config
	api *client
	wg  sync.WaitGroup

	mu sync.Mutex
	// busy are the people a message is being answered for now.
	busy map[string]bool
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
	return &Handler{c: c, api: &client{base: c.SlackAPI, token: c.BotToken, http: c.HTTP}, busy: map[string]bool{}}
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
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	ChannelType string `json:"channel_type"`
	Channel     string `json:"channel"`
	User        string `json:"user"`
	BotID       string `json:"bot_id"`
	AppID       string `json:"app_id"`
	Team        string `json:"team"`
	UserTeam    string `json:"user_team"`
	Text        string `json:"text"`
	TS          string `json:"ts"`
	ThreadTS    string `json:"thread_ts"`
}

var (
	userPattern    = regexp.MustCompile(`^[UW][A-Z0-9]{2,30}$`)
	channelPattern = regexp.MustCompile(`^D[A-Z0-9]{2,30}$`)
	tsPattern      = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,8}$`)
	eventIDPattern = regexp.MustCompile(`^Ev[A-Za-z0-9]{2,40}$`)
)

// ServeHTTP checks the request's signature before it reads anything else,
// then answers url_verification, or takes a direct message and answers
// 200 before doing its work.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.c.Enabled || len(h.c.SigningSecret) == 0 || h.c.Persons == nil || h.c.Chat == nil {
		problem.Write(w, http.StatusNotFound, reasons.Msg(reasons.MsgNoSuchAddress))
		return
	}
	// The headers are checked before the body is read, so a request that
	// cannot be Slack's costs no read and no HMAC.
	ts, sig, ok := h.fresh(r.Header)
	if !ok {
		problem.Write(w, http.StatusUnauthorized, reasons.Msg(reasons.MsgWebhookSignature))
		return
	}
	if r.ContentLength > maxBody {
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgWebhookTooLarge))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgWebhookTooLarge))
		return
	case err != nil:
		problem.Write(w, http.StatusBadRequest, reasons.Msg(reasons.MsgWebhookSignature))
		return
	}
	if !h.signed(ts, sig, body) {
		problem.Write(w, http.StatusUnauthorized, reasons.Msg(reasons.MsgWebhookSignature))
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
	m, ok := h.message(env)
	if !ok {
		w.WriteHeader(http.StatusOK)
		return
	}
	first, err := h.c.DB.SlackEvents().First(r.Context(), env.EventID, h.c.Now())
	if err != nil {
		slog.Error("slack.event_record", "err", err)
		// Slack retries a 5xx: the event is taken then.
		problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
		return
	}
	w.WriteHeader(http.StatusOK)
	if !first {
		return
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), h.c.WorkTimeout)
		defer cancel()
		h.handle(ctx, m, env.Event.User)
	}()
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

// signed reports whether sig is the app's v0 signature of body at ts.
func (h *Handler) signed(ts string, sig, body []byte) bool {
	mac := hmac.New(sha256.New, h.c.SigningSecret)
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

// message is the direct message env carries, when it is one to take: a
// new message a person (not a bot) of the app's workspace sent to the app
// in a direct message.
func (h *Handler) message(env envelope) (Message, bool) {
	e := env.Event
	switch {
	case env.Type != "event_callback", env.TeamID != h.c.TeamID, !eventIDPattern.MatchString(env.EventID):
		return Message{}, false
	case e.Type != "message", e.ChannelType != "im", e.Subtype != "", e.BotID != "", e.AppID != "":
		return Message{}, false
	case e.Team != "" && e.Team != h.c.TeamID, e.UserTeam != "" && e.UserTeam != h.c.TeamID:
		return Message{}, false
	case !userPattern.MatchString(e.User), !channelPattern.MatchString(e.Channel), !tsPattern.MatchString(e.TS):
		return Message{}, false
	case e.ThreadTS != "" && !tsPattern.MatchString(e.ThreadTS), strings.TrimSpace(e.Text) == "":
		return Message{}, false
	}
	thread := e.TS
	if e.ThreadTS != "" {
		thread = e.ThreadTS
	}
	return Message{Channel: e.Channel, ThreadTS: thread, Text: unescape(e.Text)}, true
}

// unescape undoes the three escapes Slack puts in a message's text.
func unescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
}

// handle finds who sent m, as the Slack user user, and runs what they
// asked as them; anyone it does not find is told how to connect.
func (h *Handler) handle(ctx context.Context, m Message, user string) {
	c, person, err := h.sender(ctx, user)
	switch {
	case errors.Is(err, errUnmapped):
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return
	case errors.Is(err, errAmbiguous):
		h.reply(ctx, m, connectedTwice(h.c.Product, h.c.PublicURL))
		return
	case err != nil:
		slog.Error("slack.sender", "err", err)
		return
	}
	m.Person = person
	h.turn(ctx, c, m)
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

// reply posts text in m's thread; a failure is logged.
func (h *Handler) reply(ctx context.Context, m Message, text string) {
	if err := h.api.post(ctx, m.Channel, m.ThreadTS, text); err != nil {
		slog.Warn("slack.reply_failed", "channel", m.Channel, "err", err)
	}
}
