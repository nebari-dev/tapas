// Package chatbridge serves chat with pi over HTTP inside a person's chat
// pod. It starts and owns pi in RPC mode, one process per active
// conversation, and translates pi's events into the AI SDK's UI message
// stream, which the browser's useChat reads.
//
// Pi owns each conversation: it saves it as a session file, and history is
// read back from pi. The browser sends only the new message.
//
// The gateway reaches the bridge for the signed-in person's /api/chat
// routes (internal/gateway/chat); nothing else should. The app proxy sets
// ViaAppProxyHeader on every request it forwards to the chat app, and the
// bridge refuses those, so the app's own URL does not open it. The bridge
// logs a request's method, route and conversation id, never a prompt or a
// reply.
package chatbridge

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/leftover"
)

// ViaAppProxyHeader is set by the app proxy on what it forwards to a chat
// app (the chat template's proxyHeaders). The bridge refuses such requests.
const ViaAppProxyHeader = "X-Javo-App-Proxy"

// The bridge's routes. The gateway calls them; see internal/gateway/chat.
const (
	RouteList = "GET /v1/conversations"
	RouteGet  = "GET /v1/conversations/{id}"
	RouteSend = "POST /v1/conversations/{id}/messages"
	// RouteSendOpen is RouteSend for an answer others read: pi is held back
	// from what is the person's alone until the gateway knows (OpenCommand).
	// A route of its own: an older bridge refuses it, and never answers with
	// all their access. It needs KeyHeader, which every request but
	// RouteHealth must have until the answer ended.
	RouteSendOpen = "POST /v1/open/{id}/messages"
	// RouteOpenFile gives a file that such an answer sends (OpenFileBody).
	RouteOpenFile = "POST /v1/open/{id}/file"
	RouteStream   = "GET /v1/conversations/{id}/stream"
	RouteStop     = "POST /v1/conversations/{id}/stop"
	RouteDelete   = "DELETE /v1/conversations/{id}"
	RouteReplying = "GET /v1/replying"
	RouteHealth   = "GET /healthz"
	// RouteExtract reads the text of an upload and saves it beside it.
	RouteExtract  = "POST /v1/extract"
	StreamHeader  = "X-Vercel-Ai-Ui-Message-Stream"
	StreamVersion = "v1"
)

// KeyHeader holds what tells the gateway from a command pi runs, which
// reaches the bridge as well, and the other conversations in it.
const KeyHeader = "X-Tapas-Bridge-Key"

// MaxMessage is the longest message, in characters, the bridge sends pi.
const MaxMessage = 100_000

// Error codes of the bridge's error answers ({"code": ..., "error": ...}).
const (
	CodeNotFound   = "not-found"
	CodeBusy       = "busy"
	CodeTooMany    = "too-many"
	CodeBadRequest = "bad-request"
	CodePiFailed   = "pi-failed"
	CodeRefused    = "refused"
	// CodeNoModel: pi does not have the model a message asked for.
	CodeNoModel = "no-model"
	// CodeNoConnectors: pi cannot turn connectors off: it runs without the
	// extension that does (ConnectorsCommand).
	CodeNoConnectors = "no-connectors"
	// CodeNotOpen: pi cannot answer where others read it: it runs without the
	// extension that holds it back (OpenCommand).
	CodeNotOpen = "not-open"
	// CodeNoImages: a message sent images, and the conversation's model
	// takes text only.
	CodeNoImages = "no-images"
	// CodeImageInvalid: an image is not an image file of the home.
	CodeImageInvalid = "image-invalid"
	// CodeImageTooLarge: an image is larger than MaxImageBytes.
	CodeImageTooLarge = "image-too-large"
	// CodeImagesNoRoom: the conversation and the message's images would not
	// fit in one request to the model (SendBody.RequestCap).
	CodeImagesNoRoom = "images-no-room"
	// CodeUnreadable: the text of a document could not be read
	// (RouteExtract); the error says why.
	CodeUnreadable = "unreadable"
)

// ConnectorsCommand is the pi command that names the connectors turned off
// for a conversation, by slug, separated by spaces; none turns every one on.
// pod/files/agents/chat-connectors.mjs registers it.
const ConnectorsCommand = "javo-connectors-off"

// OpenCommand is the pi command that says whether others read the answer
// pi writes next: "on <conversation> <mark>" or "off", as a pi just started
// has it. What its shell starts has the mark (internal/leftover).
// pod/files/agents/chat-open.mjs registers it.
const OpenCommand = "javo-open"

// MaxConnectorsOff is the most connectors a message may turn off.
const MaxConnectorsOff = 100

// PiProvider is the provider, in pi's models.json, of the models the admin
// allows (pod/files/agents/pi-setup.mjs writes it). A message's model is
// one of its models.
const PiProvider = "javo"

// Error is the body of an error answer.
type Error struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

// SendBody is the body of a message: its text, and the model that answers
// it, one of PiProvider's by name. The conversation stays on that model
// until a message names another. Empty leaves the model as it is.
// ConnectorsOff are the connectors, by slug, pi does not use while it
// answers this message: every message says its own, and one with none has
// them all on.
//
// Images are image files of the home, by their path in it, that pi gives
// the model with the text: at most MaxImages of MaxImageBytes each, on a
// model that takes images. RequestCap, when not zero, is the most one
// request to the model may be (ai.agent.maxRequestBytes): images that would
// not fit with the conversation are refused. A bridge older than images
// ignores both.
type SendBody struct {
	Text          string   `json:"text"`
	Model         string   `json:"model,omitempty"`
	ConnectorsOff []string `json:"connectorsOff,omitempty"`
	Images        []string `json:"images,omitempty"`
	RequestCap    int64    `json:"requestCap,omitempty"`
	// First says, of an open answer, that the gateway has no record of the
	// conversation. When pi has it already, what is in it may be private and
	// the record lost: it is refused (CodeNotOpen).
	First bool `json:"first,omitempty"`
}

// ConversationList is the answer of RouteList.
type ConversationList struct {
	Items []Conversation `json:"items"`
}

// History is the answer of RouteGet.
type History struct {
	ID       string    `json:"id"`
	Messages []Message `json:"messages"`
	// Replying is a reply streaming now. Messages then end with the
	// message it answers, and RouteStream replays the reply from its start.
	Replying bool `json:"replying,omitempty"`
}

// Replying is the answer of RouteReplying: how many replies are running
// now. The gateway asks it to count a reply nobody follows as use of the
// app, for "Stop when idle".
type Replying struct {
	Replying int `json:"replying"`
}

// Config configures New.
type Config struct {
	// Start starts pi for a conversation (Command.Start).
	Start Starter
	// Sessions is the folder pi keeps the bridge's conversations in.
	Sessions string
	// Home is the home folder a message's images are read from. Empty
	// refuses every image.
	Home string
	// PDFToText is the pdftotext command that reads a PDF's text. Empty
	// means pdftotext on PATH.
	PDFToText string
	// ExtractTimeout is the longest reading one document's text may take.
	// Zero means a minute.
	ExtractTimeout time.Duration
	// Idle is how long pi runs for a conversation nobody uses. Zero means
	// 10 minutes.
	Idle time.Duration
	// Max is how many pi processes run at once. Zero means 4.
	Max int
	// Wait bounds a command pi has to answer (get_messages, abort). Zero
	// means 30 seconds.
	Wait time.Duration
	// EndLeft ends what the shells of open answers left running, but for
	// those of the marks live. Nil means leftover.Kill.
	EndLeft func(ctx context.Context, live []int) error
	Log     *slog.Logger
	Now     func() time.Time
}

// Bridge is the chat server of a chat pod.
type Bridge struct {
	cfg Config
	// extracting holds a place for each document being read (extractAtOnce).
	extracting chan struct{}

	mu    sync.Mutex
	convs map[string]*conv
	// closing holds each conversation whose pi is being stopped, until it
	// has exited, so no second pi is started on the same session file.
	closing map[string]chan struct{}
	// gatewayKey is KeyHeader as the open message had it that came when no
	// other was being answered.
	gatewayKey string
	// marks are those of open answers: true while one is written, false from
	// its end until nothing its shell started runs any more. lastMark is the
	// last one given.
	marks    map[int]bool
	lastMark int
	// listed is pi's commands as last listed (RouteCommands), at listedAt.
	listed   []SlashCommand
	listedAt time.Time
}

type conv struct {
	pi *pi
	// refs counts the requests using pi, from acquire to release. A pi in
	// use is never stopped for being idle or to make room.
	refs int
	// run is the reply streaming now, nil when there is none: one at a
	// time.
	run  *run
	used time.Time
	// model is the PiProvider model pi answers with, "" until pi said or
	// when it is on another provider's. Only the request that holds run
	// reads and writes it.
	model string
	// off is the connectors turned off in pi now, as ConnectorsCommand was
	// last given them; "" for none, as a pi just started has it. Only the
	// request that holds run reads and writes it.
	off string
	// open is whether pi is held back now (OpenCommand). Only the request
	// that holds run reads and writes it.
	open bool
	// mark is what pi's shell starts has while pi is held back, 0 before it
	// first was. It stays the pi's.
	mark int
}

// run is one reply: the stream's chunks, kept until it ends so that a
// request that comes later (a reload) can follow it from its start. It
// belongs to the conversation, not to the request that sent the message,
// and goes on when that request ends.
type run struct {
	// prompt is the message it answers.
	prompt string
	// base is how many messages the conversation had before prompt, as
	// Messages reads them; -1 when pi did not say.
	base int

	mu     sync.Mutex
	events [][]byte
	done   bool
	// more is closed, and replaced, when events grow or the run ends.
	more chan struct{}
}

func newRun(prompt string) *run { return &run{prompt: prompt, base: -1, more: make(chan struct{})} }

// add appends the server-sent events of chunks.
func (r *run) add(chunks ...Chunk) {
	var b []byte
	for _, c := range chunks {
		j, err := json.Marshal(c)
		if err != nil {
			continue
		}
		b = append(append(append(b, "data: "...), j...), "\n\n"...)
	}
	if len(b) == 0 {
		return
	}
	r.mu.Lock()
	r.events = append(r.events, b)
	close(r.more)
	r.more = make(chan struct{})
	r.mu.Unlock()
}

// end marks the run finished.
func (r *run) end() {
	r.mu.Lock()
	r.done = true
	close(r.more)
	r.more = make(chan struct{})
	r.mu.Unlock()
}

// follow writes the run to w from its start, as it grows, until it ends or
// ctx does. A write that fails (the browser left) ends following, never
// the run.
func (r *run) follow(ctx context.Context, w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	for next := 0; ; {
		r.mu.Lock()
		events, done, more := r.events[next:], r.done, r.more
		r.mu.Unlock()
		for _, e := range events {
			if _, err := w.Write(e); err != nil {
				return
			}
		}
		next += len(events)
		if len(events) > 0 {
			_ = rc.Flush()
		}
		if done {
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			_ = rc.Flush()
			return
		}
		select {
		case <-more:
		case <-ctx.Done():
			return
		}
	}
}

// New returns a Bridge. Run it with Run, or use Handler and Reap directly.
func New(cfg Config) *Bridge {
	if cfg.Idle == 0 {
		cfg.Idle = 10 * time.Minute
	}
	if cfg.Max == 0 {
		cfg.Max = 4
	}
	if cfg.Wait == 0 {
		cfg.Wait = 30 * time.Second
	}
	if cfg.EndLeft == nil {
		cfg.EndLeft = leftover.Kill
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PDFToText == "" {
		cfg.PDFToText = "pdftotext"
	}
	if cfg.ExtractTimeout == 0 {
		cfg.ExtractTimeout = time.Minute
	}
	return &Bridge{cfg: cfg, convs: map[string]*conv{}, closing: map[string]chan struct{}{}, marks: map[int]bool{}, extracting: make(chan struct{}, extractAtOnce)}
}

var (
	errNotFound = errors.New("no such conversation")
	errTooMany  = errors.New("too many conversations at once")
)

// acquire returns the running pi of conversation id, starting it when it
// is not running, and holds it for the caller until release. create false
// refuses a conversation pi has not saved. A pi of id that is still being
// stopped is waited for first.
func (b *Bridge) acquire(ctx context.Context, id string, create bool) (*conv, error) {
	b.mu.Lock()
	for {
		gone, ok := b.closing[id]
		if !ok {
			break
		}
		b.mu.Unlock()
		select {
		case <-gone:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		b.mu.Lock()
	}
	defer b.mu.Unlock()
	_, saved := sessionFile(b.cfg.Sessions, id)
	if c, ok := b.convs[id]; ok {
		if c.pi.running() {
			c.refs++
			c.used = b.cfg.Now()
			return c, nil
		}
		delete(b.convs, id)
	}
	if !saved && !create {
		return nil, errNotFound
	}
	if len(b.convs) >= b.cfg.Max && !b.evictLocked() {
		return nil, errTooMany
	}
	p, err := startPi(ctx, b.cfg.Start, id)
	if err != nil {
		return nil, err
	}
	c := &conv{pi: p, refs: 1, used: b.cfg.Now()}
	b.convs[id] = c
	return c, nil
}

// release ends a hold acquire gave.
func (b *Bridge) release(c *conv) {
	b.mu.Lock()
	c.refs--
	c.used = b.cfg.Now()
	b.mu.Unlock()
}

// evictLocked stops the least recently used pi that no request holds.
func (b *Bridge) evictLocked() bool {
	var oldest string
	for id, c := range b.convs {
		if c.refs == 0 && (oldest == "" || c.used.Before(b.convs[oldest].used)) {
			oldest = id
		}
	}
	if oldest == "" {
		return false
	}
	b.stopLocked(oldest)
	return true
}

// stopLocked stops the pi of conversation id in the background. Until it
// has exited, acquire waits before starting another for id.
func (b *Bridge) stopLocked(id string) {
	p := b.convs[id].pi
	delete(b.convs, id)
	gone := make(chan struct{})
	b.closing[id] = gone
	go func() {
		p.close(5 * time.Second)
		b.mu.Lock()
		delete(b.closing, id)
		b.mu.Unlock()
		close(gone)
	}()
}

// Reap stops pi for every conversation no request holds and unused for
// longer than Idle.
func (b *Bridge) Reap() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, c := range b.convs {
		if c.refs == 0 && b.cfg.Now().Sub(c.used) > b.cfg.Idle {
			b.stopLocked(id)
		}
	}
}

// Close stops every pi, and waits for those already being stopped.
func (b *Bridge) Close() {
	b.mu.Lock()
	all := b.convs
	b.convs = map[string]*conv{}
	var stopping []chan struct{}
	for _, gone := range b.closing {
		stopping = append(stopping, gone)
	}
	b.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range all {
		wg.Go(func() { c.pi.close(5 * time.Second) })
	}
	wg.Wait()
	for _, gone := range stopping {
		<-gone
	}
}

// Handler serves the bridge's routes.
func (b *Bridge) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(RouteHealth, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc(RouteList, b.list)
	mux.HandleFunc(RouteGet, b.get)
	mux.HandleFunc(RouteSend, func(w http.ResponseWriter, r *http.Request) { b.send(w, r, false) })
	mux.HandleFunc(RouteSendOpen, func(w http.ResponseWriter, r *http.Request) { b.send(w, r, true) })
	mux.HandleFunc(RouteOpenFile, b.openFile)
	mux.HandleFunc(RouteStream, b.stream)
	mux.HandleFunc(RouteStop, b.stop)
	mux.HandleFunc(RouteDelete, b.remove)
	mux.HandleFunc(RouteReplying, b.replying)
	mux.HandleFunc(RouteExtract, b.extract)
	mux.HandleFunc(RouteCommands, b.commands)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := b.cfg.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		switch {
		case r.Header.Get(ViaAppProxyHeader) != "":
			writeError(sw, http.StatusForbidden, CodeRefused, "Chat is reached through the Tapas API, not the app's own address.")
		case fromBrowser(r), foreignHost(r):
			writeError(sw, http.StatusForbidden, CodeRefused, "Chat is reached through the Tapas API, not from a web page.")
		case r.URL.Path != "/healthz" && !b.known(r):
			writeError(sw, http.StatusForbidden, CodeRefused, "Chat is reached through the Tapas API, not from the chat app itself.")
		default:
			mux.ServeHTTP(sw, r)
		}
		if r.URL.Path != "/healthz" {
			b.cfg.Log.Info("request", "method", r.Method, "route", r.Pattern, "conversation", r.PathValue("id"),
				"status", sw.status, "duration", b.cfg.Now().Sub(start).Round(time.Millisecond))
		}
	})
}

// known reports whether r is the gateway's. While an answer others read is
// written (RouteSendOpen), and until what its shell started was ended, that
// is one with the key its message had. At any other time nothing in the pod
// has less access than the person, and any request is taken: a gateway of
// before the key, too, which then never asks for an open answer.
func (b *Bridge) known(r *http.Request) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.marks) == 0 || subtle.ConstantTimeCompare([]byte(b.gatewayKey), []byte(r.Header.Get(KeyHeader))) == 1
}

// fromBrowser reports whether a web page sent r: the gateway sends neither
// an Origin nor a Sec-Fetch-Site header. Where apps run as the person's own
// processes (javo local), the bridge listens on loopback, which any page the
// person visits can reach.
func fromBrowser(r *http.Request) bool {
	return r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != ""
}

// foreignHost reports whether r came in on loopback under a name that is
// not loopback's. The gateway calls a bridge on loopback by its address
// (127.0.0.1:<port>). A page whose own name was rebound to 127.0.0.1 (DNS
// rebinding) sends its requests as same-origin, so with no Origin header,
// but under its own name.
func foreignHost(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || !local.IP.IsLoopback() {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.EqualFold(host, "localhost") {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip == nil || !ip.IsLoopback()
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, Error{Code: code, Error: msg})
}

func (b *Bridge) list(w http.ResponseWriter, _ *http.Request) {
	items, err := List(b.cfg.Sessions)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodePiFailed, "The saved conversations could not be read.")
		return
	}
	writeJSON(w, http.StatusOK, ConversationList{Items: items})
}

// acquireOrFail holds the conversation of the request, or answers why it
// cannot. The caller releases what it returns.
func (b *Bridge) acquireOrFail(w http.ResponseWriter, r *http.Request, create bool) (string, *conv, bool) {
	id := r.PathValue("id")
	if !ValidID(id) {
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such conversation.")
		return "", nil, false
	}
	c, err := b.acquire(r.Context(), id, create)
	switch {
	case errors.Is(err, errNotFound):
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such conversation.")
	case errors.Is(err, errTooMany):
		writeError(w, http.StatusTooManyRequests, CodeTooMany, "Too many conversations are replying at once. Wait for one to finish, then try again.")
	case err != nil:
		b.cfg.Log.Warn("pi did not start", "conversation", id, "error", err)
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not start.")
	default:
		return id, c, true
	}
	return "", nil, false
}

func (b *Bridge) get(w http.ResponseWriter, r *http.Request) {
	id, c, ok := b.acquireOrFail(w, r, false)
	if !ok {
		return
	}
	defer b.release(c)
	ctx, cancel := context.WithTimeout(r.Context(), b.cfg.Wait)
	defer cancel()
	resp, err := c.pi.request(ctx, map[string]any{"type": "get_messages"})
	if err != nil || !resp.Success {
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not return the conversation.")
		return
	}
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(resp.Data, &data) != nil {
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not return the conversation.")
		return
	}
	h := History{ID: id, Messages: Messages(data.Messages)}
	b.mu.Lock()
	replying := c.run
	b.mu.Unlock()
	if replying != nil {
		h.Messages, h.Replying = upTo(h.Messages, replying.prompt, replying.base), true
	}
	if path, ok := sessionFile(b.cfg.Sessions, id); ok {
		h.Messages = withRecords(h.Messages, records(path))
	}
	writeJSON(w, http.StatusOK, h)
}

// upTo is a conversation's messages up to the one a running reply answers,
// which RouteStream replays: the reply's own messages so far are left out.
// When pi has not saved that message yet, it is added. base is how many
// messages came before it, so an earlier message with the same text is
// never taken for it; -1 (unknown) looks for the last one.
func upTo(msgs []Message, prompt string, base int) []Message {
	asked := func(i int) bool { return msgs[i].Role == "user" && textOf(msgs[i]) == prompt }
	if base >= 0 {
		if base < len(msgs) && asked(base) {
			return msgs[:base+1]
		}
		return append(slices.Clip(msgs[:min(base, len(msgs))]), promptMessage(prompt))
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if asked(i) {
			return msgs[:i+1]
		}
	}
	return append(slices.Clip(msgs), promptMessage(prompt))
}

// promptMessage is the message a running reply answers, when pi has not
// saved it yet: it is the conversation's last.
func promptMessage(text string) Message {
	return Message{ID: "prompt", Role: "user", Parts: []Part{{"type": "text", "text": text}}, At: math.MaxInt64}
}

var errNoModel = errors.New("pi does not have the model")

// useModel makes pi answer conversation c with the PiProvider model named
// model, when it does not already. Pi saves the switch in the session, so a
// conversation opened again is still on it, and leaves its settings alone
// (pi 1.4.0, docs/rpc-commands.md, set_model). errNoModel when pi has no
// such model: its models.json was written before the admin allowed it.
func (b *Bridge) useModel(ctx context.Context, c *conv, model string) error {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
	defer cancel()
	if c.model == "" {
		var st struct {
			Model *struct {
				Provider string `json:"provider"`
				ID       string `json:"id"`
			} `json:"model"`
		}
		resp, err := c.pi.request(ctx, map[string]any{"type": "get_state"})
		if err != nil {
			return err
		}
		if resp.Success && json.Unmarshal(resp.Data, &st) == nil && st.Model != nil && st.Model.Provider == PiProvider {
			c.model = st.Model.ID
		}
	}
	if c.model == model {
		return nil
	}
	resp, err := c.pi.request(ctx, map[string]any{"type": "set_model", "provider": PiProvider, "modelId": model})
	if err != nil {
		return err
	}
	if !resp.Success {
		return errNoModel
	}
	c.model = model
	return nil
}

var errNoCommand = errors.New("pi has no such command")

// slugPattern is a connector's slug (connectors.ValidSlug).
var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

// offList is the slugs of off as ConnectorsCommand takes them: sorted, each
// once. False when one is not a slug or there are too many.
func offList(off []string) (string, bool) {
	if len(off) > MaxConnectorsOff {
		return "", false
	}
	for _, s := range off {
		if !slugPattern.MatchString(s) {
			return "", false
		}
	}
	list := slices.Clone(off)
	slices.Sort(list)
	return strings.Join(slices.Compact(list), " "), true
}

// useOpen has the pi of c, the conversation id, held back or not
// (OpenCommand), when it is not so already. key is the gateway's, by which
// alone it is known from an open one on. endOpen ends that.
func (b *Bridge) useOpen(ctx context.Context, c *conv, id string, open bool, key string) error {
	if open {
		b.mu.Lock()
		if len(b.marks) == 0 {
			b.gatewayKey = key
		} else if subtle.ConstantTimeCompare([]byte(b.gatewayKey), []byte(key)) != 1 {
			b.mu.Unlock()
			return errNotKnown
		}
		if c.mark == 0 {
			b.lastMark = b.lastMark%leftover.Max + 1
			c.mark = b.lastMark
		}
		b.marks[c.mark] = true
		b.mu.Unlock()
	}
	if c.open == open {
		return nil
	}
	args := "off"
	if open {
		args = fmt.Sprintf("on %s %d", id, c.mark)
	}
	if err := b.command(ctx, c, OpenCommand, args); err != nil {
		return err
	}
	c.open = open
	return nil
}

var errNotKnown = errors.New("another gateway's open answer is being written")

// endLeftFor bounds the ending of what a shell left running.
const endLeftFor = 20 * time.Second

// endOpen ends what the shell of the open answer c's pi wrote left running,
// if it wrote one. An error says that some of it may still be: then the
// bridge goes on taking only the gateway's requests.
func (b *Bridge) endOpen(c *conv) error {
	b.mu.Lock()
	if !b.marks[c.mark] {
		b.mu.Unlock()
		return nil
	}
	b.marks[c.mark] = false
	var live, ended []int
	for m, writing := range b.marks {
		if writing {
			live = append(live, m)
		} else {
			ended = append(ended, m)
		}
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), endLeftFor)
	defer cancel()
	if err := b.cfg.EndLeft(ctx, live); err != nil {
		b.cfg.Log.Error("what an open answer's shell started may still run", "error", err)
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range ended {
		if !b.marks[m] {
			delete(b.marks, m)
		}
	}
	return nil
}

// useConnectors turns off, in conversation c's pi, the connectors of list
// (offList) and no other, when they are not already. The list is the pi
// process's, not the session's: a pi started again has none off. The
// command is an extension's, sent as a prompt (pi 1.4.0,
// docs/rpc-commands.md, prompt), so it is sent only to a pi that lists it:
// any other would take it as a message. errNoCommand when pi does not.
func (b *Bridge) useConnectors(ctx context.Context, c *conv, list string) error {
	if c.off == list {
		return nil
	}
	if err := b.command(ctx, c, ConnectorsCommand, list); err != nil {
		return err
	}
	c.off = list
	return nil
}

// command has c's pi run name, a command of one of the chat's extensions,
// with args; errNoCommand when it has none.
func (b *Bridge) command(ctx context.Context, c *conv, name, args string) error {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
	defer cancel()
	resp, err := c.pi.request(ctx, map[string]any{"type": "get_commands"})
	if err != nil {
		return err
	}
	type command struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	}
	var cmds struct {
		Commands []command `json:"commands"`
	}
	has := func(c command) bool { return c.Name == name && c.Source == "extension" }
	if !resp.Success || json.Unmarshal(resp.Data, &cmds) != nil || !slices.ContainsFunc(cmds.Commands, has) {
		return errNoCommand
	}
	resp, err = c.pi.request(ctx, map[string]any{"type": "prompt", "message": strings.TrimSpace("/" + name + " " + args)})
	if err != nil {
		return err
	}
	var data struct {
		Disposition string `json:"disposition"`
	}
	if !resp.Success || json.Unmarshal(resp.Data, &data) != nil || data.Disposition != "handled" {
		return errNoCommand
	}
	return nil
}

// count is how many messages conversation c has now, as Messages reads
// them; -1 when pi does not say.
//
// size is how many bytes pi's messages are, about what they take in a
// request to the model; -1 with count when pi did not say.
func (b *Bridge) count(ctx context.Context, c *conv) (count, size int) {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
	defer cancel()
	resp, err := c.pi.request(ctx, map[string]any{"type": "get_messages"})
	if err != nil || !resp.Success {
		return -1, -1
	}
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(resp.Data, &data) != nil {
		return -1, -1
	}
	return len(Messages(data.Messages)), len(resp.Data)
}

// replying answers how many replies are running now.
func (b *Bridge) replying(w http.ResponseWriter, _ *http.Request) {
	n := 0
	b.mu.Lock()
	for _, c := range b.convs {
		if c.run != nil {
			n++
		}
	}
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, Replying{Replying: n})
}

func textOf(m Message) string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p["type"] == "text" {
			t, _ := p["text"].(string)
			b.WriteString(t)
		}
	}
	return b.String()
}

// stream follows the reply streaming now from its start: after a reload,
// or a dropped connection. With none, it answers 204.
func (b *Bridge) stream(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	var replying *run
	if c, ok := b.convs[r.PathValue("id")]; ok {
		replying = c.run
	}
	b.mu.Unlock()
	if replying == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	streamHeaders(w)
	replying.follow(r.Context(), w)
}

func streamHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	h.Set(StreamHeader, StreamVersion)
	w.WriteHeader(http.StatusOK)
}

// remove deletes a conversation: pi stops for it, then its session file
// goes. A conversation with a reply streaming, or a request using it, is
// refused (busy): stop the reply first. While the file goes the id is held
// as closing, so no pi starts on it meanwhile.
func (b *Bridge) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ValidID(id) {
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such conversation.")
		return
	}
	b.mu.Lock()
	for {
		if gone, ok := b.closing[id]; ok {
			b.mu.Unlock()
			select {
			case <-gone:
			case <-r.Context().Done():
				return
			}
			b.mu.Lock()
			continue
		}
		c, ok := b.convs[id]
		if !ok {
			break
		}
		if c.refs > 0 || c.run != nil {
			b.mu.Unlock()
			writeError(w, http.StatusConflict, CodeBusy, "The chat is replying in this conversation. Stop the reply, then delete it.")
			return
		}
		// The loop then waits for pi to exit.
		b.stopLocked(id)
	}
	held := make(chan struct{})
	b.closing[id] = held
	b.mu.Unlock()
	path, saved := sessionFile(b.cfg.Sessions, id)
	var err error
	if saved {
		err = os.Remove(path)
	}
	b.mu.Lock()
	delete(b.closing, id)
	b.mu.Unlock()
	close(held)
	switch {
	case !saved:
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such conversation.")
	case err != nil:
		b.cfg.Log.Warn("deleting a conversation failed", "conversation", id, "error", err)
		writeError(w, http.StatusInternalServerError, CodePiFailed, "The conversation could not be deleted.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (b *Bridge) stop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b.mu.Lock()
	c, ok := b.convs[id]
	busy := ok && c.run != nil
	b.mu.Unlock()
	if !busy {
		// Nothing is replying: there is nothing to stop.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.cfg.Wait)
	defer cancel()
	// Pi answers abort once the run has settled; the reply's stream ends
	// with its finish.
	if resp, err := c.pi.request(ctx, map[string]any{"type": "abort"}); err != nil || !resp.Success {
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not stop the reply.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// maxBody bounds a message's request body: MaxMessage characters of up to
// four bytes each, JSON escaping aside.
const maxBody = 6 * MaxMessage

func (b *Bridge) send(w http.ResponseWriter, r *http.Request, open bool) {
	// A page can post text/plain without asking first; only JSON is taken.
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, CodeBadRequest, "The body must be JSON with the message's text.")
		return
	}
	var body SendBody
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "The body must be JSON with the message's text.")
		return
	}
	if strings.TrimSpace(body.Text) == "" || utf8.RuneCountInString(body.Text) > MaxMessage {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "The message must have text, and at most 100,000 characters.")
		return
	}
	if Reserved(body.Text) {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "Commands that start with /"+ReservedPrefix+" are the platform's own.")
		return
	}
	if _, isName, ok := Title(body.Text); isName && !ok {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "Give the conversation a title after /name, of at most 200 characters.")
		return
	}
	off, ok := offList(body.ConnectorsOff)
	if !ok {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "connectorsOff must be connectors' slugs, at most 100.")
		return
	}
	// A command of pi's may show what no tool call does (/session, /mcp).
	if open && (r.Header.Get(KeyHeader) == "" || strings.HasPrefix(strings.TrimSpace(body.Text), "/")) {
		writeError(w, http.StatusConflict, CodeNotOpen, "An answer others read takes words, and the gateway's key.")
		return
	}
	if _, had := sessionFile(b.cfg.Sessions, r.PathValue("id")); open && body.First && had {
		writeError(w, http.StatusConflict, CodeNotOpen, "What this conversation holds may be private.")
		return
	}
	images, err := readImages(b.cfg.Home, body.Images)
	if ie := (*imageError)(nil); errors.As(err, &ie) {
		writeError(w, ie.status, ie.code, ie.msg)
		return
	}
	id, c, ok := b.acquireOrFail(w, r, true)
	if !ok {
		return
	}
	// Where the prompt will sit, so history read during the reply finds it
	// and not an earlier message with the same text.
	base, size := b.count(r.Context(), c)
	b.mu.Lock()
	if c.run != nil {
		b.mu.Unlock()
		b.release(c)
		writeError(w, http.StatusConflict, CodeBusy, "A reply is still streaming. Wait for it to finish, or stop it.")
		return
	}
	run := newRun(body.Text)
	run.base = base
	c.run = run
	b.mu.Unlock()
	// The run, once it starts, ends the hold and clears itself; until then
	// a refusal does.
	started := false
	defer func() {
		if !started {
			b.finish(c, run)
		}
	}()

	if body.Model != "" {
		switch err := b.useModel(r.Context(), c, body.Model); {
		case errors.Is(err, errNoModel):
			writeError(w, http.StatusConflict, CodeNoModel, "The chat app does not have this model. Restart the chat app, then try again.")
			return
		case err != nil:
			writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not switch models.")
			return
		}
	}

	if len(images) > 0 {
		switch vision, err := b.takesImages(r.Context(), c); {
		case err != nil:
			writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not say what its model takes.")
			return
		case !vision:
			writeError(w, http.StatusConflict, CodeNoImages, "This model takes text only. Pick a model that takes images, or send the files by path.")
			return
		}
		// The whole conversation goes with each request, its images too.
		if body.RequestCap > 0 && (size < 0 || int64(size)+encodedSize(images)+requestHeadroom > body.RequestCap) {
			writeError(w, http.StatusRequestEntityTooLarge, CodeImagesNoRoom, "This conversation has no room for these images. Start a new chat to send them, or send them by path.")
			return
		}
	}

	if err := b.useOpen(r.Context(), c, id, open, r.Header.Get(KeyHeader)); err != nil {
		writeError(w, http.StatusConflict, CodeNotOpen, "This chat app cannot answer where others read it.")
		return
	}

	switch err := b.useConnectors(r.Context(), c, off); {
	case errors.Is(err, errNoCommand):
		writeError(w, http.StatusConflict, CodeNoConnectors, "This chat app cannot turn connectors off. Restart the chat app, then try again.")
		return
	case err != nil:
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not turn the connectors off.")
		return
	}

	// The bridge's own commands: pi has them only in its terminal.
	name, args, isCmd := slashCommand(body.Text)
	if isCmd && (name == CompactCommand || name == NameCommand) {
		do := b.compact(c, args)
		if name == NameCommand {
			title, _, _ := Title(body.Text)
			do = b.rename(c, title)
		}
		started = true
		go b.builtin(c, run, body.Text, do)
		streamHeaders(w)
		run.follow(r.Context(), w)
		return
	}
	// Pi's own commands are kept as typed (record).
	source := ""
	if isCmd {
		ctx, cancel := context.WithTimeout(r.Context(), b.cfg.Wait)
		source = has(ctx, c.pi, name)
		cancel()
	}
	if note := terminalOnlyNote(name); isCmd && source == "" && note != "" {
		// Pi would send it to the model as words.
		started = true
		go b.builtin(c, run, body.Text, func(context.Context) (string, error) { return note, nil })
		streamHeaders(w)
		run.follow(r.Context(), w)
		return
	}
	sentAt := b.cfg.Now().UnixMilli()

	sub := c.pi.subscribe()
	if sub == nil {
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat is not running.")
		return
	}

	// Events can come before pi's answer to the prompt: keep them until it
	// says whether the prompt started a run, so the status can still be set.
	type answer struct {
		r   response
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), b.cfg.Wait)
		defer cancel()
		prompt := map[string]any{"type": "prompt", "message": body.Text}
		if len(images) > 0 {
			prompt["images"] = images
		}
		resp, err := c.pi.request(ctx, prompt)
		answered <- answer{resp, err}
	}()
	var early [][]byte
	var a answer
wait:
	for {
		select {
		case a = <-answered:
			break wait
		case ev, ok := <-sub.events:
			if !ok {
				a = answer{err: errPiGone}
				break wait
			}
			early = append(early, ev)
		}
	}
	refuse := func(status int, code, msg string) {
		c.pi.unsubscribe(sub)
		writeError(w, status, code, msg)
	}
	switch {
	case a.err != nil:
		refuse(http.StatusBadGateway, CodePiFailed, "The chat did not take the message.")
		return
	case !a.r.Success && strings.Contains(a.r.Error, "already processing"):
		refuse(http.StatusConflict, CodeBusy, "A reply is still streaming. Wait for it to finish, or stop it.")
		return
	case !a.r.Success:
		refuse(http.StatusBadGateway, CodePiFailed, "The chat did not take the message: "+a.r.Error)
		return
	}
	var disp struct {
		Disposition string `json:"disposition"`
	}
	_ = json.Unmarshal(a.r.Data, &disp)
	// pi wrote what came before its answer before the answer itself: take
	// what is still buffered, so a command's notices are all here.
drain:
	for {
		select {
		case ev, ok := <-sub.events:
			if !ok {
				break drain
			}
			early = append(early, ev)
		default:
			break drain
		}
	}

	handled := disp.Disposition == "handled"
	var rec *Record
	switch {
	case handled && source == "extension":
		rec = &Record{Text: body.Text, Note: commandNote(body.Text, name, early), At: sentAt}
	case !handled && (source == "prompt" || source == "skill"):
		rec = &Record{Text: body.Text, Typed: true, At: sentAt}
	}
	started = true
	go b.drive(id, c, run, sub, early, handled, rec)
	streamHeaders(w)
	run.follow(r.Context(), w)
}

// drive reads pi's events of one reply into run until the reply settles or
// pi exits, then ends the run and the hold on c. It goes on whoever is
// following, so a browser that leaves does not end pi's run. rec, when not
// nil, is the command the message was, kept in the saved conversation.
func (b *Bridge) drive(id string, c *conv, run *run, sub *subscription, early [][]byte, handled bool, rec *Record) {
	defer b.finish(c, run)
	defer c.pi.unsubscribe(sub)
	tr := NewTranslator(newID())
	if handled {
		// An extension command took the message: no run starts. Its note
		// says what ran.
		run.add(Chunk{"type": "start", "messageId": tr.msgID})
		if rec != nil {
			b.record(context.Background(), c, *rec)
			run.add(noteChunk(rec.Note))
		}
		run.add(Chunk{"type": "finish", "finishReason": "stop"})
		return
	}
	if rec != nil {
		// Not waited for here: pi's events of the reply must be read while
		// it answers.
		go b.record(context.Background(), c, *rec)
	}
	event := func(ev []byte) {
		chunks := tr.Event(ev)
		if tr.Done() && b.endOpen(c) != nil {
			// Whoever reads the reply takes it as one that did not finish.
			run.add(Chunk{"type": "error", "errorText": "Something the reply started could not be ended."})
		}
		run.add(chunks...)
	}
	for _, ev := range early {
		event(ev)
	}
	for !tr.Done() {
		ev, ok := <-sub.events
		if !ok {
			b.cfg.Log.Warn("pi exited during a reply", "conversation", id)
			_ = b.endOpen(c)
			run.add(tr.Fail("The chat stopped before the reply was finished.")...)
			return
		}
		event(ev)
	}
}

// finish clears run from c, ends the hold on c, then ends run: whoever sees
// the run end finds the conversation free.
func (b *Bridge) finish(c *conv, run *run) {
	// One that was refused had no shell; any other is ended by now.
	_ = b.endOpen(c)
	b.mu.Lock()
	if c.run == run {
		c.run = nil
	}
	b.mu.Unlock()
	b.release(c)
	run.end()
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Run serves the bridge on addr until ctx ends, stopping pi for idle
// conversations every minute, and every pi at the end.
func (b *Bridge) Run(ctx context.Context, addr string) error {
	srv := &http.Server{Addr: addr, Handler: b.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	b.cfg.Log.Info("serving", "address", addr, "sessions", b.cfg.Sessions)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	defer b.Close()
	for {
		select {
		case err := <-errs:
			return err
		case <-tick.C:
			b.Reap()
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return srv.Shutdown(sctx)
		}
	}
}
