package broker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
)

// proposeNote ends a write tool's description, as on Tapas's own propose
// tools.
const proposeNote = " Proposes the change only: it waits for you to approve it in the browser at the approveUrl returned."

// Tools are the connector tools caller may use: for each enabled connector
// authz allows and the caller has a connection to, its tools that are not
// off, named slug__tool, in the connectors' order. The connectors are
// listed at the same time, so the slowest one bounds the wait (each list
// has the client's timeouts). A connector that fails to list is left out
// and logged.
func (b *Broker) Tools(ctx context.Context, caller connectors.Caller) []*sdk.Tool {
	if caller.JobCaller() {
		return b.jobTools(ctx, caller)
	}
	if !caller.MayUseConnectors() {
		return nil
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
		wg.Add(1)
		go func() {
			defer wg.Done()
			each[i] = b.toolsOf(ctx, caller, conn)
		}()
	}
	wg.Wait()
	var out []*sdk.Tool
	for _, tools := range each {
		out = append(out, tools...)
	}
	return out
}

// toolsOf are conn's tools as Tapas offers them to caller; none when caller
// is not connected or the list fails.
func (b *Broker) toolsOf(ctx context.Context, caller connectors.Caller, conn connectors.Connector) []*sdk.Tool {
	bearer, err := b.bearer(ctx, caller, conn)
	if err != nil {
		return nil
	}
	tools, _, err := b.upstream(ctx, caller, conn, bearer)
	if err != nil {
		slog.Warn("a connector's tools could not be listed", "connector", conn.Slug, "err", err)
		return nil
	}
	var out []*sdk.Tool
	for _, t := range tools {
		if tl := offered(conn, t); tl != nil {
			out = append(out, tl)
		}
	}
	return out
}

// offered is t as Tapas offers it, or nil when it is off or its joined name
// is too long.
func offered(conn connectors.Connector, t *sdk.Tool) *sdk.Tool {
	mode := connectors.ModeOf(conn.ToolModes, t.Name)
	if mode == connectors.ToolOff {
		return nil
	}
	name, ok := connectors.JoinTool(conn.Slug, t.Name)
	if !ok {
		slog.Warn("a connector's tool name is too long to offer", "connector", conn.Slug)
		return nil
	}
	desc := conn.Name + ": " + t.Description
	if mode == connectors.ToolWrite {
		desc += proposeNote
	}
	schema := t.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	return &sdk.Tool{
		Name: name, Title: t.Title, Description: desc, InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: mode == connectors.ToolRead},
	}
}

// upstream is conn's own tool list, from the cache when fresh, and the
// bearer to use from now on: a refused one is replaced once (withToken).
// A list that failed is answered with its error for failedTTL, so a
// connector that does not answer is not waited for on every request. A
// refused token is not remembered (a 401 comes fast, and the person may
// connect again at once), nor is a list the caller gave up on.
func (b *Broker) upstream(ctx context.Context, caller connectors.Caller, conn connectors.Connector, bearer string) ([]*sdk.Tool, string, error) {
	key := cacheKey{id: conn.ID, rev: conn.Rev, subject: caller.Principal.ID}
	if e, ok := b.cache.get(key); ok {
		return e.tools, bearer, e.err
	}
	var tools []*sdk.Tool
	bearer, err := b.withToken(ctx, caller, conn, bearer, func(bearer string) error {
		var err error
		tools, err = b.c.Forwarder.ListTools(ctx, client.Target{URL: conn.URL}, bearer)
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

type cacheKey struct{ id, rev, subject string }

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

// cache keeps upstream tool lists per connector revision and subject for
// cacheTTL, and failed lists for failedTTL, at most cacheEntries of them
// and maxBytes in all (the oldest dropped first).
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
