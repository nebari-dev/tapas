package slackbot

import "sync"

// work counts what runs in the background. Unlike a sync.WaitGroup, which
// then ends the process, more may start while it is waited for: Slack goes
// on sending while a gateway stops.
type work struct {
	mu sync.Mutex
	n  int
	// idle is closed when nothing runs any more; nil while nobody waits.
	idle chan struct{}
}

// Go runs do in the background.
func (w *work) Go(do func()) {
	w.mu.Lock()
	w.n++
	w.mu.Unlock()
	go func() {
		defer w.done()
		do()
	}()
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
