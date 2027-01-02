package slackbot

import (
	"log/slog"
	"runtime/debug"
	"sync"
)

// work counts what runs in the background. Unlike a sync.WaitGroup, which
// then ends the process, more may start while it is waited for: Slack goes
// on sending while a gateway stops.
type work struct {
	mu sync.Mutex
	n  int
	// idle is closed when nothing runs any more; nil while nobody waits.
	idle chan struct{}
}

// Go runs do in the background, guarded.
func (w *work) Go(what string, do, failed func()) {
	w.mu.Lock()
	w.n++
	w.mu.Unlock()
	go guarded(what, func() {
		defer w.done()
		guarded(what, do, failed)
	}, nil)
}

// guarded runs do, which nothing above it would stop from ending the whole
// gateway with a panic: one is logged, and failed, when there is one, tells
// whoever waits on do.
func guarded(what string, do, failed func()) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		slog.Error("panic in the Slack app", "doing", what, "panic", p, "stack", string(debug.Stack()))
		if failed != nil {
			guarded(what+": say that it failed", failed, nil)
		}
	}()
	do()
}

func (w *work) done() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n--; w.n == 0 && w.idle != nil {
		close(w.idle)
		w.idle = nil
	}
}

// Wait waits until nothing runs.
func (w *work) Wait() {
	w.mu.Lock()
	if w.n == 0 {
		w.mu.Unlock()
		return
	}
	if w.idle == nil {
		w.idle = make(chan struct{})
	}
	idle := w.idle
	w.mu.Unlock()
	<-idle
}
