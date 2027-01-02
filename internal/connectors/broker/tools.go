package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/consent"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// proposeNote ends a write tool's description, as on Tapas's own propose
// tools.
const proposeNote = " Proposes the change only: it waits for you to approve it in the browser at the approveUrl returned."

// atOnceNote follows proposeNote for a tool that may affect nobody but the
// person (consent.MayStayWithin).
const atOnceNote = " A call of your own coding agent's that affects nobody else is made at once instead, and answers what the connector said."

// wordsField is the argument Tapas adds to a tool an agent proposes with:
// what the call does, in the agent's own words, for the person who approves
// it. It is taken out again before the call is checked (takeWords), so the
// policy and the connector never see it.
const wordsField = "approval_text"

const wordsNote = "What this call does, for the person who approves it: they read this text, in Slack for example, marked as yours and above every value the call sends. " +
	"Write it for someone who does not code, in short lines: no JSON, no field names, no ids. Say everything that matters and is sent or changed: " +
	"who it goes to, where, and the whole text of a message, mail or comment. Give times in the person's own time zone, by name. " +
	"For example: Invite Bob (bob@example.com) to \"Weekly sync\", Thursday 7 January, 12:00 to 12:30 PM GMT, with a Google Meet link."

// withWords is schema with wordsField, which must be given; schema itself
// when it is not an object's, or has a field of that name.
func withWords(schema any) any {
	raw, err := json.Marshal(schema)
	var s map[string]any
	if err != nil || json.Unmarshal(raw, &s) != nil || s == nil {
		return schema
	}
	fields, ok := s["properties"].(map[string]any)
	if _, taken := fields[wordsField]; taken || !ok && s["properties"] != nil {
		return schema
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields[wordsField] = map[string]any{"type": "string", "description": wordsNote}
	required, _ := s["required"].([]any)
	s["properties"], s["required"] = fields, append(required, wordsField)
	return s
}

// takeWords takes wordsField out of args, a JSON object that names no field
// twice; the rest is kept byte for byte, in its order. Not when the
// connector's own tool has that field.
func takeWords(t *sdk.Tool, args json.RawMessage) (rest json.RawMessage, words string) {
	if t.InputSchema != nil {
		raw, _ := json.Marshal(t.InputSchema)
		var own struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(raw, &own)
		if _, ok := own.Properties[wordsField]; ok {
			return args, ""
		}
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	_, _ = dec.Token() // the opening brace: checked by resolve
	out, found := []byte("{"), false
	for dec.More() {
		k, _ := dec.Token()
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return args, ""
		}
		if k == wordsField {
			found = true
			_ = json.Unmarshal(v, &words)
			continue
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		name, _ := json.Marshal(k)
		out = append(append(append(out, name...), ':'), v...)
	}
	if !found {
		return args, ""
	}
	return append(out, '}'), words
}

// toolNotes end the descriptions of tools whose server leaves out what an
// agent must know to use them, by catalog entry and then tool name. Slack
// keeps one draft per channel and has no tool to change or delete one, so
// an agent asked to change a draft would call the draft tool again, get
// attached_draft_exists, and could still say the draft was changed
// (openteams-ai/powershift#15).
var toolNotes = map[string]map[string]string{
	"slack": {
		"slack_send_message_draft": " Slack keeps one draft per channel, and no tool can change or delete a draft. " +
			"If the channel already has one, this call fails with attached_draft_exists. " +
			"To change a draft, ask the person to send or delete the old one in Slack (Drafts & sent) first, then draft again. " +
			"Never say a draft was changed unless this call succeeded.",
	},
}

// Tools are the connector tools caller may use: for each enabled connector
// authz allows and the caller has a connection to, its tools that are not
// off, named slug__tool, in the connectors' order. The connectors are
// listed at the same time, so the slowest one bounds the wait (each list
// has the client's timeouts). A connector that fails to list is left out
// and logged. A job's caller is offered only the tools on its list, while
// its grant holds (listedOnly); a connector none of them was approved on is
// not listed at all.
func (b *Broker) Tools(ctx context.Context, caller connectors.Caller) []*sdk.Tool {
	if !caller.MayUseConnectors() {
		return nil
	}
	var keep keepFunc
	var g connectors.JobGrant
	if caller.Job != nil {
		var no noGrant
		if g, no = b.jobGrant(ctx, caller); no != "" || g.Void != "" {
			return nil
		}
		keep = listedOnly(g)
	}
	conns, err := b.c.Connectors.ListEnabled(ctx)
	if err != nil {
		slog.Error("list connectors", "err", err)
		return nil
	}
	each := make([][]*sdk.Tool, len(conns))
	var wg sync.WaitGroup
	for i, conn := range conns {
		if !allowed(caller, conn) {
			continue
		}
		var pick connectors.Pick
		if keep != nil {
			i := slices.IndexFunc(g.Connectors.Calls, func(l model.JobConnectorCall) bool { return pinned(l, conn) })
			if i < 0 {
				continue
			}
			// One plan approves a connector's calls through one connection.
			pick = pickOf(g.Connectors.Calls[i])
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer caught("list a connector's tools", nil)
			each[i] = b.toolsOf(ctx, caller, conn, pick, keep)
		}()
	}
	wg.Wait()
	var out []*sdk.Tool
	for _, tools := range each {
		out = append(out, tools...)
	}
	return out
}

// keepFunc reports whether a job may be offered conn's tool name (slug__tool)
// in mode; nil offers every tool.
type keepFunc func(conn connectors.Connector, name string, mode connectors.ToolMode) bool

// listedOnly keeps the tools on g's list whose connector and mode are the
// approved ones, the checks grantRun and grantPin make of a call.
func listedOnly(g connectors.JobGrant) keepFunc {
	return func(conn connectors.Connector, name string, mode connectors.ToolMode) bool {
		listed, ok := listedCall(g, name)
		return ok && pinned(listed, conn) && string(mode) == listed.Mode
	}
}

// toolsOf are conn's tools as Tapas offers them to caller, those keep keeps
// when it is set; none when caller is not connected or the list fails.
func (b *Broker) toolsOf(ctx context.Context, caller connectors.Caller, conn connectors.Connector, pick connectors.Pick, keep keepFunc) []*sdk.Tool {
	bearer, used, err := b.bearer(ctx, caller, conn, pick)
	if err != nil || caller.OwnOnly && used.Shared() {
		return nil
	}
	tools, _, err := b.upstream(ctx, caller, conn, bearer, used)
	if err != nil {
		slog.Warn("a connector's tools could not be listed", "connector", conn.Slug, "err", err)
		return nil
	}
	var out []*sdk.Tool
	for _, t := range tools {
		if tl := offered(conn, used, t, keep); tl != nil {
			out = append(out, tl)
		}
	}
	return out
}

// offered is t as Tapas offers it, or nil when it is off, its joined name
// is too long, or keep is set and does not keep it. An agent (keep nil) is
// offered t in the mode its call resolves to (connectors.AgentModeOf). A job's write (keep
// set) runs under the job's approved plan, so it is not said to propose. A
// tool of a shared connection (used) says first whose account it acts on.
func offered(conn connectors.Connector, used connectors.Connection, t *sdk.Tool, keep keepFunc) *sdk.Tool {
	mode := connectors.ModeOf(conn.ToolModes, t.Name)
	if keep == nil {
		mode = connectors.AgentModeOf(conn.ToolModes, t.Name, readOnly(t))
	}
	if mode == connectors.ToolOff {
		return nil
	}
	name, ok := connectors.JoinTool(conn.Slug, t.Name)
	if !ok {
		slog.Warn("a connector's tool name is too long to offer", "connector", conn.Slug)
		return nil
	}
	if keep != nil && !keep(conn, name, mode) {
		return nil
	}
	from := conn.Name
	if used.Shared() {
		from = reasons.Msg(reasons.MsgConnectorToolShared, conn.Name, used.Label())
	}
	desc := from + ": " + t.Description + toolNotes[conn.CatalogID][t.Name]
	if mode == connectors.ToolWrite && keep == nil {
		desc += proposeNote
		if consent.MayStayWithin(conn.CatalogID, t.Name) {
			desc += atOnceNote
		}
	}
	schema := t.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	if mode == connectors.ToolWrite && keep == nil {
		schema = withWords(schema)
	}
	return &sdk.Tool{
		Name: name, Title: t.Title, Description: desc, InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: mode == connectors.ToolRead},
	}
}

// upstream is conn's own tool list as the connection used lists it,
// from the cache when fresh, and the bearer to use from now on: a refused
// one is replaced once (withToken). The cache is kept per person and per
// connection, so a list is never given to anyone but the person whose call
// listed it.
// A list that failed is answered with its error for failedTTL, so a
// connector that does not answer is not waited for on every request. A
// refused token is not remembered (a 401 comes fast, and the person may
// connect again at once), nor is a list the caller gave up on.
func (b *Broker) upstream(ctx context.Context, caller connectors.Caller, conn connectors.Connector, bearer string, used connectors.Connection) ([]*sdk.Tool, string, error) {
	key := cacheKey{id: conn.ID, rev: conn.Rev, subject: caller.Principal.ID, shared: used.ID}
	if e, ok := b.cache.get(key); ok {
		return e.tools, bearer, e.err
	}
	var tools []*sdk.Tool
	bearer, err := b.withToken(ctx, caller, conn, bearer, used, func(bearer string) error {
		var err error
		tools, err = b.c.Forwarder.ListTools(ctx, client.Target{URL: conn.URL, Header: used.Header}, bearer)
		return err
	})
	if err != nil {
		if !errors.Is(err, client.ErrUnauthorized) && ctx.Err() == nil {
			b.cache.fail(key, err)
		}
		return nil, bearer, err
	}
	b.cache.put(key, tools)
	return tools, bearer, nil
}

// Bounds of the upstream list cache (D11): an age, a count, and a total
// size, since a connector may send lists of up to client.MaxToolList bytes
// for every person who uses it.
const (
	cacheTTL     = 5 * time.Minute
	failedTTL    = 30 * time.Second
	cacheEntries = 1024
	cacheBytes   = 32 << 20
)

// cacheKey is a list's connector and revision, the person it was listed
// for, and the shared connection it was listed with ("" for their own).
type cacheKey struct {
	id, rev, subject, shared string
}

type cacheEntry struct {
	tools []*sdk.Tool
	err   error // the list failed with it; tools is nil
	at    time.Time
	size  int // the list's size as JSON
}

// fresh reports whether e is still to be used at now.
func (e cacheEntry) fresh(now time.Time) bool {
	ttl := cacheTTL
	if e.err != nil {
		ttl = failedTTL
	}
	return now.Sub(e.at) < ttl
}

// cache keeps upstream tool lists per connector revision, subject and
// connection for cacheTTL, and failed lists for failedTTL, at most
// cacheEntries of them and maxBytes in all (the oldest dropped first).
type cache struct {
	now      func() time.Time
	mu       sync.Mutex
	entries  map[cacheKey]cacheEntry
	bytes    int // the sizes of entries, summed
	maxBytes int
}

func newCache(now func() time.Time) *cache {
	return &cache{now: now, entries: map[cacheKey]cacheEntry{}, maxBytes: cacheBytes}
}

// get is k's entry, a list or the error its list failed with, while fresh.
func (c *cache) get(k cacheKey) (cacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || !e.fresh(c.now()) {
		return cacheEntry{}, false
	}
	return e, true
}

func (c *cache) put(k cacheKey, tools []*sdk.Tool) {
	raw, err := json.Marshal(tools)
	if err != nil || len(raw) > c.maxBytes {
		return // not kept: the next call lists again
	}
	c.store(k, cacheEntry{tools: tools, size: len(raw)})
}

// fail remembers that k's list failed with err.
func (c *cache) fail(k cacheKey, err error) { c.store(k, cacheEntry{err: err}) }

// store keeps e as k's entry, making room for it first.
func (c *cache) store(k cacheKey, e cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.drop(k)
	for key, old := range c.entries {
		if !old.fresh(now) {
			c.drop(key)
		}
	}
	for len(c.entries) >= cacheEntries || c.bytes+e.size > c.maxBytes {
		var oldest cacheKey
		first := true
		for key, e := range c.entries {
			if first || e.at.Before(c.entries[oldest].at) {
				oldest, first = key, false
			}
		}
		c.drop(oldest)
	}
	e.at = now
	c.entries[k] = e
	c.bytes += e.size
}

// drop removes k's entry, if there is one. c.mu is held.
func (c *cache) drop(k cacheKey) {
	if e, ok := c.entries[k]; ok {
		c.bytes -= e.size
		delete(c.entries, k)
	}
}
