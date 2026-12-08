// Package agentrun runs one headless pi run, the step of a job of engine
// agent (internal/jobs/engines/agent): it sets pi up on the platform model
// with pod/files/agents/pi-setup.mjs, runs pi once in JSON mode with the
// job's prompt in the job's folder, and keeps pi's events and final answer
// in the run folder (docs/architecture/contracts.md, "Agent runs").
package agentrun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nebari-dev/javo/internal/ai/modelerr"
	"github.com/nebari-dev/javo/internal/jobs/runner"
)

// The variables the run reads, set on the job's container by the
// controller.
const (
	// EnvModel is the name of the platform model the run asks.
	EnvModel = "TAPAS_AGENT_MODEL"
	// EnvModelURL is the OpenAI-compatible base URL the run asks it at:
	// the job's helper sidecar's /model, which adds the job's credential.
	EnvModelURL = "TAPAS_MODEL_URL"
	// EnvMCPURL is the helper's /mcp (#132), set only when the job holds a
	// connector grant.
	EnvMCPURL = "TAPAS_MCP_URL"
)

// The files the run writes in the run folder.
const (
	// TranscriptFile is pi's JSON event stream, one event per line.
	TranscriptFile = "transcript.jsonl"
	// SummaryFile is the text of pi's final answer, written when it
	// succeeded.
	SummaryFile = "summary.md"
	// agentDir is pi's config folder for the run (PI_CODING_AGENT_DIR), so
	// the person's own pi settings, skills and sign-in in the home folder
	// are neither read nor changed.
	agentDir = "pi-agent"
)

// Exit codes of the agent-run step; the engine maps them to reasons.
const (
	ExitOK               = 0
	ExitFailed           = 1
	ExitTokenCap         = 20
	ExitModelUnavailable = 21
	ExitPathInvalid      = 22
	ExitPiMissing        = 23
)

// Config is one run.
type Config struct {
	Home, RunDir string
	// Folder is where pi works, relative to Home; empty is Home.
	Folder string
	// Skills are skill files or folders relative to Home, the only skills
	// pi loads.
	Skills []string
	Prompt string
	// Env is the run's environment (os.Environ()): the variables above and
	// JAVO_FILES_DIR, and everything pi's tools should see.
	Env []string
	// Log gets pi's stderr, a line per tool call and, last, the line that
	// says why the run failed.
	Log io.Writer
}

// Run runs pi once and returns the step's exit code. A failure's last log
// line says why.
func Run(ctx context.Context, c Config) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(c.Log, format+"\n", a...)
		return code
	}
	dir, err := inHome(c.Home, c.Folder, true)
	if err != nil {
		return fail(ExitPathInvalid, "The agent's folder %s", err)
	}
	pathArgs := []string{"--mode", "json", "--no-session", "--no-approve", "--offline", "--no-skills"}
	for _, s := range c.Skills {
		p, err := inHome(c.Home, s, false)
		if err != nil {
			return fail(ExitPathInvalid, "The agent's skill %s", err)
		}
		pathArgs = append(pathArgs, "--skill", p)
	}
	get := lookup(c.Env)
	model, url := get(EnvModel), get(EnvModelURL)
	if model == "" || url == "" {
		return fail(ExitModelUnavailable, "No platform model is set for this run")
	}
	env := piEnv(c.Env, filepath.Join(c.RunDir, agentDir), model, url, get(EnvMCPURL))

	files := get("JAVO_FILES_DIR")
	if files == "" {
		files = filepath.Dir(runner.PodUserScript)
	}
	setup := exec.CommandContext(ctx, "node", filepath.Join(files, "agents", "pi-setup.mjs"))
	setup.Env, setup.Stdout, setup.Stderr = env, c.Log, c.Log
	if err := setup.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fail(ExitPiMissing, "node is not installed in this image")
		}
		return fail(ExitFailed, "Setting pi up failed: %v", err)
	}

	// pi reads an argument that starts with @ as a file to attach, even
	// after --, so such a prompt gets a leading space.
	prompt := c.Prompt
	if strings.HasPrefix(prompt, "@") {
		prompt = " " + prompt
	}
	transcript, err := os.Create(filepath.Join(c.RunDir, TranscriptFile))
	if err != nil {
		return fail(ExitFailed, "Cannot create %s: %v", TranscriptFile, err)
	}
	defer transcript.Close()
	var stderr tail
	pi := exec.CommandContext(ctx, "pi", append(pathArgs, "--", prompt)...)
	pi.Dir, pi.Env, pi.Stderr = dir, env, io.MultiWriter(c.Log, &stderr)
	out, err := pi.StdoutPipe()
	if err != nil {
		return fail(ExitFailed, "Cannot start pi: %v", err)
	}
	if err := pi.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fail(ExitPiMissing, "pi is not installed in this image")
		}
		return fail(ExitFailed, "Cannot start pi: %v", err)
	}
	last, readErr := follow(io.TeeReader(out, transcript), c.Log)
	waitErr := pi.Wait()
	if readErr != nil {
		return fail(ExitFailed, "Cannot save pi's events: %v", readErr)
	}

	if last != nil && last.StopReason == "error" {
		return classify(fail, last.ErrorMessage)
	}
	if waitErr != nil {
		for _, l := range strings.Split(string(stderr.b), "\n") {
			if modelerr.Classify(strings.TrimSpace(l)) == modelerr.Unavailable {
				return fail(ExitModelUnavailable, "The platform model is not available: %s", strings.TrimSpace(l))
			}
		}
		msg := lastLine(stderr.b)
		if msg == "" {
			msg = waitErr.Error()
		}
		return fail(ExitFailed, "pi failed: %s", msg)
	}
	if last == nil {
		return fail(ExitFailed, "pi ended without an answer")
	}
	if last.StopReason != "stop" {
		return fail(ExitFailed, "pi's answer ended with %q", last.StopReason)
	}
	if err := os.WriteFile(filepath.Join(c.RunDir, SummaryFile), []byte(last.text()+"\n"), 0o644); err != nil {
		return fail(ExitFailed, "Cannot write %s: %v", SummaryFile, err)
	}
	return ExitOK
}

func classify(fail func(int, string, ...any) int, text string) int {
	switch modelerr.Classify(text) {
	case modelerr.TokenCap:
		return fail(ExitTokenCap, "The agent reached its token cap: %s", oneLine(text))
	case modelerr.Unavailable:
		return fail(ExitModelUnavailable, "The platform model is not available: %s", oneLine(text))
	}
	return fail(ExitFailed, "The model answered with an error: %s", oneLine(text))
}

// inHome resolves rel inside home: it must be local and, links followed,
// stay inside home and exist (a folder when dir is set).
func inHome(home, rel string, dir bool) (string, error) {
	if rel != "" && !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%q is outside your home folder", rel)
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", fmt.Errorf("%q: the home folder cannot be read: %v", rel, err)
	}
	p, err := filepath.EvalSymlinks(filepath.Join(realHome, rel))
	if err != nil {
		return "", fmt.Errorf("%q was not found in your home folder", rel)
	}
	if r, err := filepath.Rel(realHome, p); err != nil || !filepath.IsLocal(r) {
		return "", fmt.Errorf("%q is outside your home folder", rel)
	}
	if dir {
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return "", fmt.Errorf("%q is not a folder in your home folder", rel)
		}
	}
	return p, nil
}

// piEnv is env with pi's model set up for the platform: the variables
// pi-setup reads replace any the run inherited.
func piEnv(env []string, agentDir, model, url, mcp string) []string {
	out := make([]string, 0, len(env)+6)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "JAVO_AGENT_") || strings.HasPrefix(k, "JAVO_MCP_") || k == "PI_CODING_AGENT_DIR" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "PI_CODING_AGENT_DIR="+agentDir, "JAVO_AGENT_MODE=platform",
		"JAVO_AGENT_MODEL="+model, "JAVO_AGENT_BASE_URL="+url)
	if mcp != "" {
		out = append(out, "JAVO_MCP_URL="+mcp)
	}
	return out
}

func lookup(env []string) func(string) string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

// event is the part of pi's JSON events (pi 1.4.0 docs/json.md) the run reads.
type event struct {
	Type     string   `json:"type"`
	Message  *message `json:"message"`
	ToolName string   `json:"toolName"`
	// auto_retry_start
	ErrorMessage string `json:"errorMessage"`
}

type message struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
}

func (m *message) text() string {
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(m.Content, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range blocks {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// follow reads pi's events to the end, logs a line per tool call and retry,
// and returns the last assistant message.
func follow(r io.Reader, log io.Writer) (*message, error) {
	br := bufio.NewReader(r)
	var last *message
	for {
		line, err := br.ReadBytes('\n')
		var e event
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &e) == nil {
			switch {
			case e.Type == "message_end" && e.Message != nil && e.Message.Role == "assistant":
				last = e.Message
			case e.Type == "tool_execution_start":
				fmt.Fprintf(log, "pi: calling %s\n", e.ToolName)
			case e.Type == "auto_retry_start":
				fmt.Fprintf(log, "pi: retrying the model after: %s\n", oneLine(e.ErrorMessage))
			}
		}
		if errors.Is(err, io.EOF) {
			return last, nil
		}
		if err != nil {
			return last, err
		}
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// tail keeps the last 8 KiB written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 8<<10 {
		t.b = t.b[len(t.b)-8<<10:]
	}
	return len(p), nil
}
