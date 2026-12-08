package agentrun_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/modelerr"
	"github.com/nebari-dev/javo/internal/jobs/agentrun"
)

// fakeNode records its argv and the variables pi-setup reads.
const fakeNode = `#!/bin/sh
out="$FAKE_DIR/node"
printf '%s\n' "$@" > "$out.argv"
env | grep -E '^(JAVO_|PI_CODING_AGENT_DIR=)' | sort > "$out.env"
`

// fakePi records its argv, folder and environment, then prints the events
// in $FAKE_DIR/events.jsonl, writes $FAKE_DIR/stderr to stderr and exits
// with $FAKE_DIR/exit (0 when missing).
const fakePi = `#!/bin/sh
out="$FAKE_DIR/pi"
printf '%s\n' "$@" > "$out.argv"
pwd -P > "$out.cwd"
env | grep -E '^(JAVO_|PI_CODING_AGENT_DIR=)' | sort > "$out.env"
[ -f "$FAKE_DIR/events.jsonl" ] && cat "$FAKE_DIR/events.jsonl"
[ -f "$FAKE_DIR/stderr" ] && cat "$FAKE_DIR/stderr" >&2
exit "$(cat "$FAKE_DIR/exit" 2>/dev/null || echo 0)"
`

type fixture struct {
	fake, home, runDir, files string
	log                       bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{fake: t.TempDir(), home: t.TempDir(), files: t.TempDir()}
	f.runDir = filepath.Join(f.home, "jobs", "weekly", "r-1")
	must(t, os.MkdirAll(f.runDir, 0o755))
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "node"), []byte(fakeNode), 0o755))
	must(t, os.WriteFile(filepath.Join(bin, "pi"), []byte(fakePi), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func (f *fixture) config(env ...string) agentrun.Config {
	return agentrun.Config{
		Home: f.home, RunDir: f.runDir, Prompt: "Summarise my week.", Log: &f.log,
		Env: append([]string{
			"FAKE_DIR=" + f.fake, "PATH=" + os.Getenv("PATH"), "JAVO_FILES_DIR=" + f.files,
			agentrun.EnvModel + "=model-a", agentrun.EnvModelURL + "=http://127.0.0.1:7690/model",
		}, env...),
	}
}

func (f *fixture) events(t *testing.T, lines ...string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(f.fake, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}

func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const (
	header    = `{"type":"session","version":3,"id":"s-1","cwd":"/x"}`
	finalText = `{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Focus on "},{"type":"text","text":"reviews."}],"stopReason":"stop"}}`
)

func assistantError(text string) string {
	return `{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":` + quote(text) + `}}`
}

func quote(s string) string {
	var b bytes.Buffer
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func TestARunSetsPiUpThenRunsItOnceWithThePromptAsOneArgument(t *testing.T) {
	f := newFixture(t)
	must(t, os.MkdirAll(filepath.Join(f.home, "work", "skills", "triage"), 0o755))
	f.events(t, header, finalText)
	c := f.config(agentrun.EnvMCPURL + "=http://127.0.0.1:7690/mcp")
	c.Folder = "work"
	c.Prompt = "-x; rm -rf ~ && echo $HOME"
	c.Skills = []string{"work/skills/triage"}

	if code := agentrun.Run(context.Background(), c); code != agentrun.ExitOK {
		t.Fatalf("Run = %d, log:\n%s", code, f.log.String())
	}

	if got, want := f.read(t, filepath.Join(f.fake, "node.argv")), filepath.Join(f.files, "agents", "pi-setup.mjs")+"\n"; got != want {
		t.Errorf("node argv = %q, want %q", got, want)
	}
	agentDir := filepath.Join(f.runDir, "pi-agent")
	wantEnv := strings.Join([]string{
		"JAVO_AGENT_BASE_URL=http://127.0.0.1:7690/model",
		"JAVO_AGENT_MODE=platform",
		"JAVO_AGENT_MODEL=model-a",
		"JAVO_FILES_DIR=" + f.files,
		"JAVO_MCP_URL=http://127.0.0.1:7690/mcp",
		"PI_CODING_AGENT_DIR=" + agentDir,
	}, "\n") + "\n"
	for _, p := range []string{"node", "pi"} {
		if got := f.read(t, filepath.Join(f.fake, p+".env")); got != wantEnv {
			t.Errorf("%s env =\n%s\nwant\n%s", p, got, wantEnv)
		}
	}
	argv := strings.Split(strings.TrimSuffix(f.read(t, filepath.Join(f.fake, "pi.argv")), "\n"), "\n")
	realHome, _ := filepath.EvalSymlinks(f.home)
	wantArgv := []string{
		"--mode", "json", "--no-session", "--no-approve", "--offline", "--no-skills",
		"--skill", filepath.Join(realHome, "work", "skills", "triage"),
		"--", "-x; rm -rf ~ && echo $HOME",
	}
	if !slices.Equal(argv, wantArgv) {
		t.Errorf("pi argv = %q, want %q", argv, wantArgv)
	}
	if got, want := strings.TrimSpace(f.read(t, filepath.Join(f.fake, "pi.cwd"))), filepath.Join(realHome, "work"); got != want {
		t.Errorf("pi ran in %q, want %q", got, want)
	}
}

func TestTheTranscriptIsPisEventsAndTheSummaryItsFinalText(t *testing.T) {
	f := newFixture(t)
	f.events(t, header, `{"type":"tool_execution_start","toolCallId":"c1","toolName":"mcp__tapas__github__list_issues","args":{}}`, finalText)

	if code := agentrun.Run(context.Background(), f.config()); code != agentrun.ExitOK {
		t.Fatalf("Run = %d, log:\n%s", code, f.log.String())
	}
	if got, want := f.read(t, filepath.Join(f.runDir, agentrun.TranscriptFile)), f.read(t, filepath.Join(f.fake, "events.jsonl")); got != want {
		t.Errorf("transcript =\n%s\nwant\n%s", got, want)
	}
	if got, want := f.read(t, filepath.Join(f.runDir, agentrun.SummaryFile)), "Focus on reviews.\n"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if !strings.Contains(f.log.String(), "mcp__tapas__github__list_issues") {
		t.Errorf("the log does not show the tool call:\n%s", f.log.String())
	}
}

func TestAPromptStartingWithAnAtIsNotReadAsAFile(t *testing.T) {
	f := newFixture(t)
	f.events(t, header, finalText)
	c := f.config()
	c.Prompt = "@notes.md says what?"
	if code := agentrun.Run(context.Background(), c); code != agentrun.ExitOK {
		t.Fatalf("Run = %d, log:\n%s", code, f.log.String())
	}
	argv := strings.Split(strings.TrimSuffix(f.read(t, filepath.Join(f.fake, "pi.argv")), "\n"), "\n")
	if last := argv[len(argv)-1]; last != " @notes.md says what?" {
		t.Errorf("prompt argument = %q", last)
	}
}

func TestOutcomes(t *testing.T) {
	cases := []struct {
		name     string
		events   []string
		stderr   string
		exit     string
		env      []string
		want     int
		wantLine string
	}{
		{
			name:   "the gateway refused for the token cap",
			events: []string{header, assistantError("429: " + string(modelerr.TokenCapBody("This run used its 1000 tokens.")))},
			want:   agentrun.ExitTokenCap, wantLine: "This run used its 1000 tokens.",
		},
		{
			name:   "the gateway has no model",
			events: []string{header, assistantError("503: " + string(modelerr.UnavailableBody("No model.")))},
			want:   agentrun.ExitModelUnavailable,
		},
		{
			name:   "pi found no model",
			stderr: "No models available. Check your installation or add models to models.json.\n", exit: "1",
			want: agentrun.ExitModelUnavailable,
		},
		{
			name: "no model is set for the run",
			env:  []string{agentrun.EnvModel + "="},
			want: agentrun.ExitModelUnavailable,
		},
		{
			name:   "another model error",
			events: []string{header, assistantError(`400: {"message":"bad request"}`)},
			want:   agentrun.ExitFailed, wantLine: "bad request",
		},
		{
			name:   "pi exits non-zero after a good answer",
			events: []string{header, finalText}, stderr: "crashed\n", exit: "3",
			want: agentrun.ExitFailed, wantLine: "crashed",
		},
		{
			name:   "pi gave no answer",
			events: []string{header},
			want:   agentrun.ExitFailed,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.events != nil {
				f.events(t, c.events...)
			}
			if c.stderr != "" {
				must(t, os.WriteFile(filepath.Join(f.fake, "stderr"), []byte(c.stderr), 0o644))
			}
			if c.exit != "" {
				must(t, os.WriteFile(filepath.Join(f.fake, "exit"), []byte(c.exit), 0o644))
			}
			cfg := f.config()
			cfg.Env = append(cfg.Env, c.env...)
			if got := agentrun.Run(context.Background(), cfg); got != c.want {
				t.Fatalf("Run = %d, want %d; log:\n%s", got, c.want, f.log.String())
			}
			last := lastLine(f.log.String())
			if last == "" || (c.wantLine != "" && !strings.Contains(last, c.wantLine)) {
				t.Errorf("last log line = %q, want it to say %q", last, c.wantLine)
			}
			if _, err := os.Stat(filepath.Join(f.runDir, agentrun.SummaryFile)); err == nil {
				t.Error("a failed run wrote summary.md")
			}
		})
	}
}

func TestFoldersAndSkillsOutsideTheHomeAreRefusedBeforePiRuns(t *testing.T) {
	outside := t.TempDir()
	cases := []struct {
		name   string
		folder string
		skills []string
		link   bool
	}{
		{name: "folder with ..", folder: "../x"},
		{name: "absolute folder", folder: outside},
		{name: "skill with ..", skills: []string{"../../skill"}},
		{name: "folder that is a link out", folder: "out", link: true},
		{name: "missing folder", folder: "nope"},
		{name: "missing skill", skills: []string{"nope/SKILL.md"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.link {
				must(t, os.Symlink(outside, filepath.Join(f.home, "out")))
			}
			cfg := f.config()
			cfg.Folder, cfg.Skills = c.folder, c.skills
			if got := agentrun.Run(context.Background(), cfg); got != agentrun.ExitPathInvalid {
				t.Fatalf("Run = %d, want ExitPathInvalid; log:\n%s", got, f.log.String())
			}
			if _, err := os.Stat(filepath.Join(f.fake, "pi.argv")); err == nil {
				t.Error("pi ran")
			}
		})
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
