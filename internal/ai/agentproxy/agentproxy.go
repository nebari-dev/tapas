// Package agentproxy is the model endpoint coding-agent apps call: an
// OpenAI-compatible chat completions route that forwards each request to the
// admin's provider with the admin's key, on the admin's model. Spend is
// capped by the admin at the provider (such as an OpenRouter key limit), not
// here. The key stays in the gateway; the agent
// authenticates with its app's own API token. Prompts and answers pass
// through and are never logged.
//
// In person mode (Proxy.Credentials set) each call goes out with the
// person's own token and usage tags instead of the admin's key, only on a
// model from the person's list, and the spend-limit checker's refusal is
// passed back as it came.
package agentproxy

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/memory"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// Route is where the endpoint is served; an agent's base URL is
// $JAVO_URL + Route.
const Route = "/api/ai/openai/v1"

// DefaultMaxOutput is the most output a request may ask for.
const DefaultMaxOutput = 32000

// maxAnswerBytes bounds an answer that is not streamed.
const maxAnswerBytes = 32 << 20

// Upstream is the admin's provider the requests go to.
type Upstream struct {
	// BaseURL is the provider's OpenAI-compatible base, such as
	// https://openrouter.ai/api/v1; empty is OpenAI's.
	BaseURL string
	APIKey  string
	// Model replaces any model a request names that is neither it nor one
	// of More. GET /models lists Model, then More.
	Model string
	More  []string
	// Client sends the requests; nil is the proxy's Client.
	Client *http.Client
}

func (u Upstream) allows(model string) bool {
	return model != "" && (model == u.Model || slices.Contains(u.More, model))
}

// Base is the provider's base address, OpenAI's when BaseURL is empty.
func (u Upstream) Base() string { return u.base() }

func (u Upstream) base() string {
	if u.BaseURL == "" {
		return "https://api.openai.com/v1"
	}
	return strings.TrimRight(u.BaseURL, "/")
}

// Proxy forwards agents' requests to the admin's provider.
type Proxy struct {
	// Upstream is read for every request, so an admin's change applies to
	// the next one; false while there is no agent model.
	Upstream func(ctx context.Context) (Upstream, bool)
	// MaxRequestBytes caps a request body.
	MaxRequestBytes int64
	// Caller is who the request comes from, and whether they may use the
	// endpoint at all.
	Caller func(ctx context.Context) (person string, ok bool)
	// App is the app whose token a request came with, for the audit line;
	// "" for any other. Nil is none.
	App func(ctx context.Context) string
	// Limit is asked before each chat call; false refuses it, with how long
	// to wait. Nil is no limit.
	Limit func(ctx context.Context) (wait time.Duration, ok bool)
	// Client sends the requests; nil is http.DefaultClient.
	Client *http.Client
	// Memory is the person's memory store; nil turns memory off, and requests
	// are forwarded exactly as without it.
	Memory Memory
	// Recall caches recall results so the steps of one agent tool loop do not
	// each search; nil searches every time.
	Recall *RecallCache
	// RecallTimeout is the longest a call waits for memories before going on
	// without them; zero or less is 2 seconds.
	RecallTimeout time.Duration
	// NoMemory, when set and true for a request, keeps Memory out of that
	// call: nothing is recalled into it and nothing learned from it. It is
	// true for a regular app's model access, whose prompts may come from
	// the people the app is shared with.
	NoMemory func(ctx context.Context) bool
	// Limits is the token limits of the models the provider lists, by id,
	// which GET /models passes on; nil, or a model it does not name, says
	// none.
	Limits func(ctx context.Context) map[string]Limits

	learnSlotsOnce sync.Once
	learnSlots     chan struct{}
	// learning counts running learn goroutines, so tests can wait for them.
	learning sync.WaitGroup

	// Credentials is the calling person's credential for one model call
	// (person mode, spec T8): their token, the usage tag headers from the
	// verified caller, and their allowed models. Nil is shared mode, and
	// everything below it is unused.
	Credentials func(ctx context.Context) (provider.Credential, error)
	// Models is the person's model list for GET /models in person mode.
	Models func(ctx context.Context, person string) ([]string, error)
	// LimitSeen is called once a 429 with x-llm-limit: exceeded has been
	// relayed to the agent, in person mode; it must not block. Nil does
	// nothing.
	LimitSeen func(person string)
	// Calls records a span and a count per model call in person mode; nil
	// records nothing.
	Calls *telemetry.ModelCalls
}

// Limits is a model's context window and longest answer in tokens, as its
// provider lists them; 0 is unknown.
type Limits struct{ Context, MaxOutput int }

// defaultRecallTimeout is used when Proxy.RecallTimeout is not set.
const defaultRecallTimeout = 2 * time.Second

// Memory is what the proxy needs from the memory store.
type Memory interface {
	Search(ctx context.Context, owner, agent, query string, limit int) ([]memory.Memory, error)
	Add(ctx context.Context, owner, agent string, msgs []memory.Message) ([]memory.Memory, error)
	Remember(ctx context.Context, owner, text string) ([]memory.Memory, error)
}

// Register adds the routes to mux.
func (p *Proxy) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Route+"/chat/completions", p.chat)
	mux.HandleFunc("GET "+Route+"/models", p.models)
}

// NoMemoryHeader, set to anything on a request, keeps Memory out of that
// call, as NoMemory does: pi sends it when others read its answer (a Slack
// channel; pi-setup.mjs, PUBLIC_DIR).
const NoMemoryHeader = "Tapas-No-Memory"

// memoryFor reports whether the call r uses Memory.
func (p *Proxy) memoryFor(r *http.Request) bool {
	return p.Memory != nil && r.Header.Get(NoMemoryHeader) == "" && (p.NoMemory == nil || !p.NoMemory(r.Context()))
}

// fail answers in the OpenAI error shape, which agents show as it is.
func fail(w http.ResponseWriter, status int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": kind}})
}

const notAllowed = "Only a coding-agent app's own token, or an app's whose owner turned its model access on, may use this model endpoint."

const noModel = "The platform has no model for coding agents now; ask your admin."

// limitHeader is the header with which the spend-limit checker marks its
// 429 (spec P11, Q12); exceeded is its one value.
const (
	limitHeader   = "x-llm-limit"
	limitExceeded = "exceeded"
)

// usageHeaders are the usage tag headers a person-mode call carries (spec
// P1, T7), and the only ones taken from the credential's Headers.
var usageHeaders = []string{"x-llm-usage-surface", "x-llm-usage-agent", "x-llm-usage-instance"}

func (p *Proxy) models(w http.ResponseWriter, r *http.Request) {
	person, ok := p.Caller(r.Context())
	if !ok {
		fail(w, http.StatusForbidden, "permission_denied", notAllowed)
		return
	}
	up, ok := p.Upstream(r.Context())
	if !ok {
		fail(w, http.StatusServiceUnavailable, "server_error", noModel)
		return
	}
	list := append([]string{up.Model}, up.More...)
	if p.Credentials != nil {
		// Person mode: the person's own list, never the admin's; an empty
		// one lists nothing.
		var err error
		if p.Models == nil {
			err = errors.New("no model list source")
		} else {
			list, err = p.Models(r.Context(), person)
		}
		switch {
		case errors.Is(err, provider.ErrAccessOff), errors.Is(err, provider.ErrAccessBlocked), errors.Is(err, provider.ErrUnavailable):
			// The broker's answer, before the list is read: as chat
			// answers it, and not logged (it comes from the person's
			// sign-in; the credential source logs what an operator needs).
			status, kind, msg, _ := credentialRefusal(err, provider.Credential{})
			fail(w, status, kind, msg)
			return
		case err != nil:
			slog.Warn("agent model list failed", "user", person, "err", err)
			fail(w, http.StatusServiceUnavailable, "server_error", reasons.Msg(reasons.MsgModelListUnavailable))
			return
		}
	}
	var limits map[string]Limits
	if p.Limits != nil {
		limits = p.Limits(r.Context())
	}
	data := []map[string]any{}
	for _, m := range list {
		d := map[string]any{"id": m, "object": "model", "owned_by": "javo"}
		// Named as OpenRouter names them, so a client reads the same fields
		// here as from OpenRouter itself.
		if l := limits[m]; l.Context > 0 {
			d["context_length"] = l.Context
		}
		if l := limits[m]; l.MaxOutput > 0 {
			d["top_provider"] = map[string]int{"max_completion_tokens": l.MaxOutput}
		}
		data = append(data, d)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func (p *Proxy) chat(w http.ResponseWriter, r *http.Request) {
	person, ok := p.Caller(r.Context())
	if !ok {
		fail(w, http.StatusForbidden, "permission_denied", notAllowed)
		return
	}
	app := p.appOf(r.Context())
	if p.Limit != nil {
		if wait, ok := p.Limit(r.Context()); !ok {
			audit(person, app, "", 0, 0, "rate_limit")
			secs := int(wait.Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			fail(w, http.StatusTooManyRequests, "rate_limit_error", reasons.Msg(reasons.MsgAppModelTooMany, secs))
			return
		}
	}
	up, ok := p.Upstream(r.Context())
	if !ok {
		fail(w, http.StatusServiceUnavailable, "server_error", noModel)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, p.MaxRequestBytes))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		fail(w, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("The request is larger than the %d bytes allowed.", p.MaxRequestBytes))
		return
	case err != nil:
		fail(w, http.StatusBadRequest, "invalid_request_error", "The request could not be read.")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		fail(w, http.StatusBadRequest, "invalid_request_error", "The request is not a JSON object.")
		return
	}
	// Person mode: the person's credential and one of their own models, or
	// a refusal before anything is sent.
	var cred provider.Credential
	if p.Credentials != nil {
		var err error
		cred, err = p.Credentials(r.Context())
		if status, kind, msg, outcome := credentialRefusal(err, cred); status != 0 {
			// The error is not logged: it comes from the person's sign-in.
			audit(person, app, "", 0, 0, outcome)
			fail(w, status, kind, msg)
			return
		}
		m, ok := personModel(body, cred)
		if !ok {
			audit(person, app, "", 0, 0, "model_not_allowed")
			fail(w, http.StatusForbidden, "permission_denied", reasons.Msg(reasons.MsgModelNotAllowed))
			return
		}
		// rewrite keeps m, which is the only model this upstream allows;
		// the admin's key is not in it.
		up = Upstream{BaseURL: up.BaseURL, Model: m, Client: up.Client}
	}
	body, model, stream := rewrite(body, up)
	// text, typed and skipLearning are for learning from the exchange; the
	// block below changes body only when it adds a note.
	text, typed, skipLearning := "", false, false
	if p.memoryFor(r) {
		var msgs []json.RawMessage
		if json.Unmarshal(body["messages"], &msgs) == nil && msgs != nil {
			text, typed = lastUserText(msgs)
			skipLearning = housekeeping(msgs, text)
			if skipLearning && typed && !summarization(msgs) {
				slog.Info("memory.learn_skipped", "user", person, "reason", "too_long")
			}
			if text != "" && !skipLearning {
				if mems := p.recall(r.Context(), person, text); len(mems) > 0 {
					if with := withNote(msgs, mems); len(with) != len(msgs) || !sameFirst(with, msgs) {
						msgs = with
						body["messages"], _ = json.Marshal(msgs)
					}
				}
			}
			// Also for a text too long to learn from: the agent is told it is not saved.
			if !summarization(msgs) {
				if note := rememberNote(text); note != "" {
					body["messages"], _ = json.Marshal(addNote(msgs, note))
				}
			}
		}
	}
	// ans collects the answer text only when the exchange may be learned.
	var ans *answer
	if p.memoryFor(r) && typed && !skipLearning && text != "" {
		ans = &answer{}
	}
	out, _ := json.Marshal(body)

	// end finishes the call's span in person mode; model passed the
	// person's list there, so it is never the request's own text.
	ctx, end := r.Context(), func(string) {}
	if p.Credentials != nil {
		ctx, end = p.Calls.Start(ctx, telemetry.ModelCallAttrs{
			Surface: cred.Headers[usageHeaders[0]], Agent: cred.Headers[usageHeaders[1]], Model: model,
		})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.base()+"/chat/completions", bytes.NewReader(out))
	if err != nil {
		end("server_error")
		fail(w, http.StatusInternalServerError, "server_error", "The request could not be made.")
		return
	}
	// Only these headers go out: never the caller's token, cookies or own
	// tags. In person mode the bearer is the person's token and the tags
	// are the credential's, from the verified caller; the admin's key is
	// not sent.
	req.Header.Set("Content-Type", "application/json")
	if p.Credentials != nil {
		req.Header.Set("Authorization", "Bearer "+cred.Bearer)
		for _, name := range usageHeaders {
			if v := cred.Headers[name]; v != "" {
				req.Header.Set(name, v)
			}
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := p.client(up).Do(req)
	if err != nil {
		// The error names the URL, never the key or the body.
		slog.Warn("agent model call failed", "user", person, "app", app, "err", err)
		audit(person, app, model, 0, 0, "unavailable")
		end("unavailable")
		fail(w, http.StatusBadGateway, "server_error", "The AI provider could not be reached.")
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	// limited is the spend-limit checker's refusal, which reaches the agent
	// as it came: status, body and header, never read as events.
	limited := false
	if p.Credentials != nil {
		if v := resp.Header.Values(limitHeader); len(v) > 0 {
			w.Header()[http.CanonicalHeaderKey(limitHeader)] = v
		}
		limited = resp.StatusCode == http.StatusTooManyRequests && resp.Header.Get(limitHeader) == limitExceeded
	}
	var in, outTok int
	var werr error
	switch {
	case limited:
		// The refusal is read whole, sent with its length and flushed, so
		// the agent has all of it before LimitSeen runs: LimitSeen never
		// holds the agent's answer.
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(resp.StatusCode)
		_, werr = w.Write(b)
		werr = cmp.Or(rerr, werr)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		in, outTok, _ = usageOf(b)
		ans.addMessage(b)
	case strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream"):
		w.WriteHeader(resp.StatusCode)
		in, outTok, _, werr = copyEvents(w, resp.Body, ans)
	default:
		w.WriteHeader(resp.StatusCode)
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
		_, werr = w.Write(b)
		werr = cmp.Or(rerr, werr)
		in, outTok, _ = usageOf(b)
		ans.addMessage(b)
	}
	result := "ok"
	switch {
	case limited:
		result = "spend_limit"
	case resp.StatusCode >= 400:
		result = fmt.Sprintf("status %d", resp.StatusCode)
	}
	audit(person, app, model, in, outTok, result)
	end(result)
	if limited && p.LimitSeen != nil {
		p.LimitSeen(person)
	}
	// werr covers a failed read or write; the context covers an agent that went
	// away while every write still succeeded. Either way the agent did not get
	// the whole answer, so the exchange is not learned.
	if ans != nil && resp.StatusCode/100 == 2 && werr == nil && r.Context().Err() == nil {
		p.startLearning(r.Context(), person, text, ans.String())
	}
}

// credentialRefusal is the answer to a person-mode credential source's
// refusal, and the audit outcome; status is 0 when the call may go. A
// person who must sign in again is 401, one an admin blocked 403 (spec T10,
// Q57, Q66); a credential with no bearer is never sent.
func credentialRefusal(err error, cred provider.Credential) (status int, kind, msg, outcome string) {
	switch {
	case err == nil && cred.Bearer != "":
		return 0, "", "", ""
	case errors.Is(err, provider.ErrAccessBlocked):
		return http.StatusForbidden, "permission_denied", reasons.Msg(reasons.MsgAIAccessBlocked), "access_blocked"
	case errors.Is(err, provider.ErrAccessOff):
		return http.StatusUnauthorized, "authentication_error", reasons.Msg(reasons.MsgAIAccessOff), "access_off"
	}
	return http.StatusServiceUnavailable, "server_error", reasons.Msg(reasons.MsgAIAccessUnavailable), "unavailable"
}

// personModel is the model a person-mode request goes out on: the one it
// names when that is exactly one of cred.Models, or cred.Model when it names
// none (no field, null or ""). ok is false for any other model, a model that
// is not a string, and a person with no model: an empty or nil list allows
// nothing (spec Q21: refused, never swapped).
func personModel(body map[string]json.RawMessage, cred provider.Credential) (model string, ok bool) {
	// null leaves model empty; a number or an object is an error.
	if raw, named := body["model"]; named && json.Unmarshal(raw, &model) != nil {
		return "", false
	}
	if model == "" {
		model = cred.Model
	}
	return model, model != "" && slices.Contains(cred.Models, model)
}

// forwarded are the OpenAI chat completions fields that go to the provider;
// any other field (n, a provider's routing or plugin fields) is dropped, so
// a request cannot ask for several answers or another model. n is left out,
// which is one answer.
var forwarded = []string{
	"messages", "model", "stream", "stream_options", "temperature", "top_p",
	"max_tokens", "max_completion_tokens", "stop", "tools", "tool_choice",
	"response_format", "presence_penalty", "frequency_penalty", "seed", "user",
	"parallel_tool_calls",
}

// tokenFields are the fields an output limit is asked for in.
var tokenFields = []string{"max_tokens", "max_completion_tokens"}

// rewrite builds the provider's request from in: only the forwarded
// fields, the admin's model unless in names one up allows, an output limit of
// at most DefaultMaxOutput (DefaultMaxOutput when in asks for none), and a
// streamed answer asked to report its usage (for the audit line).
func rewrite(in map[string]json.RawMessage, up Upstream) (out map[string]json.RawMessage, model string, stream bool) {
	out = map[string]json.RawMessage{}
	for _, f := range forwarded {
		if v, ok := in[f]; ok {
			out[f] = v
		}
	}
	_ = json.Unmarshal(out["model"], &model)
	if !up.allows(model) {
		model = up.Model
		out["model"], _ = json.Marshal(model)
	}
	limit := DefaultMaxOutput
	named := []string{}
	for _, f := range tokenFields {
		if _, ok := out[f]; !ok {
			continue
		}
		named = append(named, f)
		if n, ok := tokenLimit(out[f]); ok && n < limit {
			limit = n
		}
	}
	if len(named) == 0 {
		named = tokenFields[:1]
	}
	for _, f := range named {
		out[f], _ = json.Marshal(limit)
	}
	delete(out, "stream_options")
	if json.Unmarshal(out["stream"], &stream) == nil && stream {
		out["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	}
	return out, model, stream
}

// tokenLimit reads an output limit written as a JSON number in any form
// (500, 5e2, 500.0) or as a string holding one, rounded down; ok is false
// for anything else, or for a limit below one.
func tokenLimit(raw json.RawMessage) (n int, ok bool) {
	text := strings.TrimSpace(string(raw))
	var s string
	if json.Unmarshal(raw, &s) == nil {
		text = strings.TrimSpace(s)
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || f < 1 {
		return 0, false
	}
	if f >= DefaultMaxOutput {
		return DefaultMaxOutput, true
	}
	return int(f), true
}

func (p *Proxy) client(up Upstream) *http.Client {
	if up.Client != nil {
		return up.Client
	}
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

// copyEvents passes a server-sent event stream through line by line,
// flushing each event, and reads the usage the last events report. When ans
// is not nil it collects the answer text the events carry. err is the first
// error writing to w, after which copying stops, or else the error that ended
// reading r early.
func copyEvents(w http.ResponseWriter, r io.Reader, ans *answer) (in, out int, found bool, err error) {
	f, _ := w.(http.Flusher)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			if i, o, ok := usageOf(data); ok {
				in, out, found = i, o, true
			}
			ans.addDelta(data)
		}
		if _, err := w.Write(append(line, '\n')); err != nil {
			return in, out, found, err
		}
		if len(line) == 0 && f != nil {
			f.Flush()
		}
	}
	if f != nil {
		f.Flush()
	}
	return in, out, found, sc.Err()
}

// usageOf reads the usage of an answer or an event.
func usageOf(b []byte) (in, out int, found bool) {
	var v struct {
		Usage *struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &v) != nil || v.Usage == nil {
		return 0, 0, false
	}
	return v.Usage.Prompt, v.Usage.Completion, true
}

// appOf is the app the request in ctx came from; "" for none.
func (p *Proxy) appOf(ctx context.Context) string {
	if p.App == nil {
		return ""
	}
	return p.App(ctx)
}

// audit writes one line per call: who pays, the app that called ("" for a
// job), the model, the tokens and the outcome. Never the prompt or the
// answer.
func audit(person, app, model string, in, out int, result string) {
	slog.Info("ai.call", "user", person, "app", app, "feature", "agent", "model", model, "tokens_in", in, "tokens_out", out, "outcome", result)
}

// sameFirst reports whether both slices start with the same message, which
// withNote does only when it added nothing.
func sameFirst(a, b []json.RawMessage) bool {
	return len(a) > 0 && len(b) > 0 && bytes.Equal(a[0], b[0])
}

// recall returns the memories to show for the query: the cached result, else
// a search that waits at most the recall timeout. A failure is logged without
// the query and is not cached, so the call goes on without memories.
func (p *Proxy) recall(ctx context.Context, person, query string) []memory.Memory {
	if p.Recall != nil {
		if mems, ok := p.Recall.get(person, query); ok {
			return mems
		}
	}
	timeout := p.RecallTimeout
	if timeout <= 0 {
		timeout = defaultRecallTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	mems, err := p.Memory.Search(ctx, person, "", query, maxNoteMemories)
	if err != nil {
		slog.Warn("memory.recall_failed", "user", person, "err", err)
		return nil
	}
	if p.Recall != nil {
		p.Recall.put(person, query, mems)
	}
	return mems
}
