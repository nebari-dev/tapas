package slackbot

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// How often an answer that waits for a decision looks whether the person
// wrote instead, and how long its agent has to hear of it.
const (
	giveWayEvery = 200 * time.Millisecond
	giveWayFor   = 3 * time.Second
)

// giving is what ends an answer that waits for the person to decide a
// change once they write in its thread instead: the change is withdrawn,
// the answer stopped, and their message goes on from there.
type giving struct {
	// waiting is whether the agent waits for a decision now.
	waiting atomic.Bool
	mu      sync.Mutex
	plans   []string
	gave    bool
	stop    context.CancelFunc
	ended   chan struct{}
}

// add notes a change the answer waits on.
func (g *giving) add(plan string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.plans = append(g.plans, plan)
}

// end is called once the answer ended; true when it gave way.
func (g *giving) end() bool {
	g.stop()
	<-g.ended
	return g.gave
}

// giveWay watches over the answer to m, written in the chat conversation id
// of the person whose context is pctx, until end.
func (h *Handler) giveWay(pctx context.Context, m Message, id string) *giving {
	ctx, cancel := context.WithCancel(pctx)
	g := &giving{stop: cancel, ended: make(chan struct{})}
	go guarded("watch over an answer", func() {
		defer close(g.ended)
		if h.c.Plans == nil {
			return
		}
		t := time.NewTicker(giveWayEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if !g.waiting.Load() || !h.written(ctx, m) || !h.withdraw(ctx, g) {
				continue
			}
			// The agent hears first that the change was not made, so that it
			// knows when it reads their message.
			for since := time.Now(); g.waiting.Load() && time.Since(since) < giveWayFor && ctx.Err() == nil; {
				time.Sleep(giveWayEvery / 4)
			}
			// One that ended by itself meanwhile has nothing to stop.
			if err := h.c.Chat.Stop(context.WithoutCancel(ctx), id); err != nil {
				slog.Warn("slack.answer_not_stopped", "person", m.Person, "err", err)
				return
			}
			g.gave = true
			return
		}
	}, nil)
	return g
}

// written reports whether the person wrote in m's thread since: their
// message waits, on this gateway or another.
func (h *Handler) written(ctx context.Context, m Message) bool {
	ok, err := h.c.DB.SlackEvents().Waits(ctx, m.thread())
	if err != nil && ctx.Err() == nil {
		slog.Warn("slack.event_record", "err", err)
	}
	return ok
}

// withdraw withdraws the changes g's answer waits on; false when none
// waited any more.
func (h *Handler) withdraw(ctx context.Context, g *giving) bool {
	g.mu.Lock()
	ids := g.plans
	g.mu.Unlock()
	any := false
	for _, id := range ids {
		ok, err := h.c.Plans.WithdrawPlan(ctx, id)
		if err != nil {
			slog.Warn("slack.plan_not_withdrawn", "err", err)
		}
		any = any || ok
	}
	return any
}
