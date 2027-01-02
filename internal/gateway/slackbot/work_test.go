package slackbot_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

const mayBeDone = "Something went wrong on our side, but it may have been done all the same."

// A press whose work panics ends neither the gateway nor in silence: the
// change may have been made, so its person is told to look first.
func TestAPressThatPanicsSaysItMayBeDone(t *testing.T) {
	t.Parallel()
	f, fp := withPlan(t, restart())
	approve := f.card()[slackbot.ApproveAction]
	fp.panics = true
	f.press(click("T0001", "U0001", slackbot.ApproveAction, approve), nil)
	if len(fp.decided) != 1 || f.count(mayBeDone) != 1 || !f.said(publicURL+"/activity|") {
		t.Errorf("decided %v, posts %+v", fp.decided, f.posts)
	}
}

// A message whose answer panics is not answered again: its sender is told
// once, its note is taken back and no longer changes, and the next message
// is answered.
func TestAMessageThatPanicsIsSaidToBeInPart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
	f.panics = true
	f.deliver(dm("Ev0001", "T0001", "U0001", "stop sales", nil), nil)
	f.panics = false
	if f.count("I stopped while answering this message, so it may") != 1 || len(f.deleted) != 1 {
		t.Errorf("posts %+v, took back %q", f.posts, f.deleted)
	}
	f.mu.Lock()
	before := len(f.updates)
	f.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	if n := len(f.updates); n > before+1 {
		t.Errorf("the note still changed %d times", n-before)
	}
	f.mu.Unlock()
	f.now = f.now.Add(time.Hour)
	f.h.Resume(ctx)
	f.h.Wait()
	f.deliver(dm("Ev0002", "T0001", "U0001", "start sales", nil), nil)
	if _, ran := f.got(); len(ran) != 2 || f.count("I stopped while answering this message, so it may") != 1 {
		t.Errorf("asked %+v, posts %+v", ran, f.posts)
	}
}

// All that runs in the background here is guarded: a panic in it would end
// the whole gateway.
func TestAllBackgroundWorkIsGuarded(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			g, ok := n.(*ast.GoStmt)
			if !ok {
				return true
			}
			found++
			if name, ok := g.Call.Fun.(*ast.Ident); !ok || name.Name != "guarded" {
				t.Errorf("%s: a goroutine that is not guarded", set.Position(g.Pos()))
			}
			return true
		})
	}
	if found == 0 {
		t.Error("no goroutine found")
	}
}
