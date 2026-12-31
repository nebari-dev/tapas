package chatbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// Process is a running pi in RPC mode: commands go to its stdin, and its
// stdout carries responses and events, one JSON object per line.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	// Wait waits for the process to exit; Kill ends it at once.
	Wait() error
	Kill()
}

// Starter starts pi for the conversation id: a new session with that id,
// or the one saved under it.
type Starter func(ctx context.Context, id string) (Process, error)

// Command is how the bridge starts pi: Path (pi, found on PATH) in Dir with
// sessions kept in Sessions, loading the extension files Extensions and the
// prompt templates PromptTemplates (files or folders of them), and the
// skills in the folders Skills, after the person's own: of two skills with
// one name pi keeps the first, so the person's. Pi's stderr is dropped: it can quote prompts and replies, which the bridge never logs.
type Command struct {
	Path, Dir, Sessions string
	Extensions          []string
	PromptTemplates     []string
	Skills              []string
	// PublicExtension is the one extension of a public conversation's pi
	// (Public), and PublicAgentDir its agent folder.
	PublicExtension, PublicAgentDir string
}

// args are pi's arguments for the conversation id.
func (c Command) args(id string) []string {
	args := []string{"--mode", "rpc", "--session-dir", c.Sessions, "--session-id", id}
	for _, e := range c.Extensions {
		args = append(args, "--extension", e)
	}
	for _, p := range c.PromptTemplates {
		args = append(args, "--prompt-template", p)
	}
	for _, s := range c.Skills {
		args = append(args, "--skill", s)
	}
	return args
}

// Start starts pi --mode rpc for the conversation id. --session-id opens
// the session saved under id, or creates it.
func (c Command) Start(_ context.Context, id string) (Process, error) {
	return c.run(c.args(id), nil)
}

// UnnamedEnv is "1" for the pi of a public message that did not mention the
// agent (chat-public.mjs).
const UnnamedEnv = "TAPAS_UNNAMED"

// publicPrompt replaces pi's own system prompt, and publicAppend any file
// that would be added to it; the extension says the rest.
const (
	publicPrompt = "You are an assistant that answers questions."
	publicAppend = "Answer in the language of the question."
)

// publicArgs are pi's arguments for the public conversation id: every
// source of tools, instructions and settings is off but PublicExtension.
func (c Command) publicArgs(id string) []string {
	return []string{"--mode", "rpc", "--session-dir", PublicSessions(c.Sessions), "--session-id", id,
		"--no-builtin-tools", "--no-mcp", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve",
		"--system-prompt", publicPrompt, "--append-system-prompt", publicAppend, "--extension", c.PublicExtension}
}

// Public starts pi for a public conversation: one whose answer others
// read. It has PublicExtension's tools alone, and nothing of the person's.
func (c Command) Public(_ context.Context, id string) (Process, error) {
	return c.run(c.publicArgs(id), []string{"PI_CODING_AGENT_DIR=" + c.PublicAgentDir, UnnamedEnv + "="})
}

// Unnamed is Public for a message that did not mention the agent, which may
// say that it is not for it.
func (c Command) Unnamed(_ context.Context, id string) (Process, error) {
	return c.run(c.publicArgs(id), []string{"PI_CODING_AGENT_DIR=" + c.PublicAgentDir, UnnamedEnv + "=1"})
}

// run starts pi with args, and env added to its environment.
func (c Command) run(args, env []string) (Process, error) {
	// Not the request's context: pi outlives the request that started it.
	cmd := exec.Command(c.Path, args...)
	cmd.Dir = c.Dir
	cmd.Env = append(cmd.Environ(), env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cmdProcess{cmd: cmd, in: in, out: out}, nil
}

type cmdProcess struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out io.Reader
}

func (p *cmdProcess) Stdin() io.WriteCloser { return p.in }
func (p *cmdProcess) Stdout() io.Reader     { return p.out }
func (p *cmdProcess) Wait() error           { return p.cmd.Wait() }
func (p *cmdProcess) Kill()                 { _ = p.cmd.Process.Kill() }

// maxLine is the longest line of pi's output the bridge reads. agent_end
// repeats the whole conversation, so a line can be large.
const maxLine = 64 << 20

// response is pi's answer to a command.
type response struct {
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

// errPiGone is a command's error when pi exited before answering.
var errPiGone = errors.New("pi is not running")

// pi is one pi process and the conversation it holds.
type pi struct {
	proc Process

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan response
	sink    *subscription // the reply in progress gets pi's events
	nextID  int
	exited  chan struct{}
	exitErr error
}

// startPi starts pi with start and reads its output until it exits.
func startPi(ctx context.Context, start Starter, id string) (*pi, error) {
	proc, err := start(ctx, id)
	if err != nil {
		return nil, err
	}
	p := &pi{proc: proc, pending: map[string]chan response{}, exited: make(chan struct{})}
	go p.read()
	return p, nil
}

// read reads pi's output, split on line feeds only (pi's framing: U+2028
// and U+2029 are valid inside a JSON string), until pi exits.
func (p *pi) read() {
	r := bufio.NewReaderSize(p.proc.Stdout(), 64<<10)
	var err error
	for {
		var line []byte
		line, err = readLine(r)
		if err != nil {
			break
		}
		p.dispatch(line)
	}
	// Reap the process so it does not linger as a zombie.
	waitErr := p.proc.Wait()
	p.mu.Lock()
	if errors.Is(err, io.EOF) {
		err = waitErr
	}
	p.exitErr = err
	for id, ch := range p.pending {
		close(ch)
		delete(p.pending, id)
	}
	if p.sink != nil {
		close(p.sink.events)
		p.sink = nil
	}
	p.mu.Unlock()
	close(p.exited)
}

// readLine reads one line, without its line feed and an optional carriage
// return before it.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > maxLine {
			return nil, fmt.Errorf("pi wrote a line over %d bytes", maxLine)
		}
		line = append(line, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(line) > 0 && errors.Is(err, io.EOF) {
			break
		}
		return nil, err
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	return bytes.TrimSuffix(line, []byte("\r")), nil
}

// dialogs are the extension UI requests pi waits on for an answer.
var dialogs = map[string]bool{"select": true, "confirm": true, "input": true, "editor": true}

func (p *pi) dispatch(line []byte) {
	var head struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Method string `json:"method"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}
	switch head.Type {
	case "response":
		var r response
		if json.Unmarshal(line, &r) != nil {
			return
		}
		p.mu.Lock()
		ch, ok := p.pending[r.ID]
		delete(p.pending, r.ID)
		p.mu.Unlock()
		if ok {
			ch <- r
		}
		return
	case "extension_ui_request":
		// No dialog reaches the person yet: answer each as canceled, so
		// the extension goes on without waiting for its timeout. A notice,
		// and that a dialog was asked, go on to the reply: a command with
		// no reply says them (commandNote). Other requests (status, widget,
		// title) are the terminal's.
		switch {
		case dialogs[head.Method]:
			_ = p.send(map[string]any{"type": "extension_ui_response", "id": head.ID, "cancelled": true})
		case head.Method != "notify":
			return
		}
	}
	p.mu.Lock()
	sink := p.sink
	p.mu.Unlock()
	if sink != nil {
		select {
		case sink.events <- line:
		case <-sink.stop:
		}
	}
}

// send writes one command.
func (p *pi) send(cmd map[string]any) error {
	b, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = p.proc.Stdin().Write(append(b, '\n'))
	return err
}

// request sends cmd with an id of its own and returns pi's answer.
func (p *pi) request(ctx context.Context, cmd map[string]any) (response, error) {
	p.mu.Lock()
	if p.exitedLocked() {
		p.mu.Unlock()
		return response{}, errPiGone
	}
	p.nextID++
	id := "bridge-" + strconv.Itoa(p.nextID)
	ch := make(chan response, 1)
	p.pending[id] = ch
	p.mu.Unlock()
	cmd["id"] = id
	if err := p.send(cmd); err != nil {
		p.forget(id)
		return response{}, errPiGone
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return response{}, errPiGone
		}
		return r, nil
	case <-ctx.Done():
		p.forget(id)
		return response{}, ctx.Err()
	}
}

func (p *pi) forget(id string) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

func (p *pi) exitedLocked() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// subscription gets pi's events (not responses) for one reply. events is
// closed when pi exits.
type subscription struct {
	events chan []byte
	stop   chan struct{}
}

// subscribe sends pi's events to a new subscription until unsubscribe, or
// until pi exits. Nil when pi has exited or another reply has them.
func (p *pi) subscribe() *subscription {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exitedLocked() || p.sink != nil {
		return nil
	}
	p.sink = &subscription{events: make(chan []byte, 64), stop: make(chan struct{})}
	return p.sink
}

func (p *pi) unsubscribe(s *subscription) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sink == s {
		p.sink = nil
		close(s.stop)
	}
}

// running reports whether pi has not exited.
func (p *pi) running() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// close asks pi to exit by closing its stdin, as its docs say, and kills it
// when it has not after wait.
func (p *pi) close(wait time.Duration) {
	_ = p.proc.Stdin().Close()
	select {
	case <-p.exited:
	case <-time.After(wait):
		p.proc.Kill()
		<-p.exited
	}
}
