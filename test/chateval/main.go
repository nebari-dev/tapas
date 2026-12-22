// Chateval measures the chat: it sends a fixed set of requests to pi through
// the chat API of a running Tapas, as a signed-in person would, and records
// for each what it took (model calls, tool calls, failures, time, tokens),
// how much pi said on the way (reasoning, narration, answer), and whether
// what was asked for exists afterwards (an app that runs, a job that ran).
// Run it before and after a change to the chat, the agent guide or pi's
// prompt, and compare the two reports.
//
//	go run ./test/chateval                        every scenario once, on this checkout's cluster
//	go run ./test/chateval -only html-page,question -runs 3 -label quiet-prompt
//	go run ./test/chateval -list                  the scenarios and their prompts
//	go run ./test/chateval -compare BEFORE/results.json AFTER/results.json
//
// It calls the model the person's chat uses, so a run costs what those
// replies cost. Each report is a folder under .dev/chateval: results.json,
// summary.md, and every reply's stream as it came (<scenario>-<run>.jsonl).
// The apps and jobs a run made are deleted afterwards unless -keep is set;
// the files pi wrote in the home folder stay.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

type options struct {
	url, user, passwordFile, model, label, out string
	only                                       []string
	runs                                       int
	keep                                       bool
	replyTimeout, settle                       time.Duration
}

func main() {
	var o options
	var only string
	var list, compare bool
	flag.StringVar(&o.url, "url", "", "the Tapas address (default: this checkout's cluster, from .dev/kind.env)")
	flag.StringVar(&o.user, "user", "alice", "the local user to sign in as")
	flag.StringVar(&o.passwordFile, "password-file", "", "a file with that user's password (default .dev/<user>.password)")
	flag.StringVar(&o.model, "model", "", "the model that answers, one of models in GET /api/ai/agent (default: the chat's own)")
	flag.StringVar(&o.label, "label", "", "a name for this report (default: the git branch)")
	flag.StringVar(&o.out, "out", "", "where reports go (default .dev/chateval)")
	flag.StringVar(&only, "only", "", "run only these scenarios, by id, separated by commas")
	flag.IntVar(&o.runs, "runs", 1, "how many times to run each scenario")
	flag.BoolVar(&o.keep, "keep", false, "keep the apps, jobs and conversations a run made")
	flag.DurationVar(&o.replyTimeout, "reply-timeout", 20*time.Minute, "the longest one reply may take before it is stopped")
	flag.DurationVar(&o.settle, "settle", 5*time.Minute, "how long after a reply an app may take to run, or a job's run to succeed")
	flag.BoolVar(&list, "list", false, "print the scenarios and exit")
	flag.BoolVar(&compare, "compare", false, "compare two results.json files, given as arguments, and exit")
	flag.Parse()
	if only != "" {
		o.only = strings.Split(only, ",")
	}

	var err error
	switch {
	case list:
		for _, s := range Scenarios {
			fmt.Printf("%-20s %-13s %s\n", s.ID, s.Expect, s.Prompt)
		}
	case compare:
		err = printCompare(flag.Args())
	default:
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		err = run(ctx, o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "chateval:", err)
		os.Exit(1)
	}
}

func printCompare(files []string) error {
	if len(files) != 2 {
		return errors.New("-compare takes two results.json files: before and after")
	}
	var reports [2]Report
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &reports[i]); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
	}
	fmt.Print(Compare(reports[0], reports[1]))
	return nil
}

// git is the output of a git command in the working directory, "" when it fails.
func git(args ...string) string {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// defaults fills what the flags left empty from this checkout: the cluster
// scripts/dev/up.sh made (.dev/kind.env) and its local user's password.
func (o *options) defaults() error {
	root := git("rev-parse", "--show-toplevel")
	if root == "" {
		root = "."
	}
	if o.url == "" {
		port := "8080"
		if b, err := os.ReadFile(filepath.Join(root, ".dev", "kind.env")); err == nil {
			for l := range strings.SplitSeq(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "JAVO_HTTP_PORT="); ok {
					port = strings.TrimSpace(v)
				}
			}
		}
		o.url = "http://javo.localhost:" + port
	}
	if o.passwordFile == "" {
		o.passwordFile = filepath.Join(root, ".dev", o.user+".password")
	}
	if o.out == "" {
		o.out = filepath.Join(root, ".dev", "chateval")
	}
	if o.label == "" {
		o.label = strings.ReplaceAll(git("rev-parse", "--abbrev-ref", "HEAD"), "/", "-")
	}
	if o.label == "" {
		o.label = "run"
	}
	if o.runs < 1 {
		return errors.New("-runs must be at least 1")
	}
	known := make([]string, len(Scenarios))
	for i, s := range Scenarios {
		known[i] = s.ID
	}
	for _, id := range o.only {
		if !slices.Contains(known, id) {
			return fmt.Errorf("no scenario %q; there are: %s", id, strings.Join(known, ", "))
		}
	}
	return nil
}

type eval struct {
	o         options
	c         *client
	dir       string
	chat      string
	templates map[string]bool
}

func run(ctx context.Context, o options) error {
	if err := o.defaults(); err != nil {
		return err
	}
	password, err := os.ReadFile(o.passwordFile)
	if err != nil {
		return fmt.Errorf("read the password: %w", err)
	}
	e := &eval{o: o, c: newClient(o.url)}
	if err := e.c.login(ctx, o.user, strings.TrimSpace(string(password))); err != nil {
		return fmt.Errorf("sign in to %s as %s: %w", o.url, o.user, err)
	}
	if e.templates, err = e.c.templates(ctx); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "making the chat app ready")
	startCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	e.chat, err = e.c.chatApp(startCtx, e.templates)
	cancel()
	if err != nil {
		return err
	}

	report := Report{Label: o.label, Commit: git("rev-parse", "--short", "HEAD"), URL: o.url, Model: o.model, Started: time.Now()}
	e.dir = filepath.Join(o.out, report.Started.Format("20060102-150405")+"-"+o.label)
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return err
	}
	for _, sc := range Scenarios {
		if len(o.only) > 0 && !slices.Contains(o.only, sc.ID) {
			continue
		}
		for n := 1; n <= o.runs && ctx.Err() == nil; n++ {
			r := e.scenario(ctx, sc, n)
			if report.Model == "" {
				report.Model = r.Model
			}
			report.Results = append(report.Results, r)
			fmt.Fprintln(os.Stderr, progress(r))
			// Written after every run, so a baseline that is interrupted keeps what it has.
			if err := report.write(e.dir); err != nil {
				return err
			}
		}
	}
	fmt.Print(report.Summary())
	fmt.Fprintf(os.Stderr, "\nreport: %s\n", e.dir)
	return ctx.Err()
}

func (r Report) write(dir string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "results.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "summary.md"), []byte(r.Summary()), 0o644)
}

func progress(r Result) string {
	head := fmt.Sprintf("%s run %d:", r.Scenario, r.Run)
	switch {
	case r.Skipped != "":
		return fmt.Sprintf("%s skipped (%s)", head, r.Skipped)
	case r.OK:
		return fmt.Sprintf("%s passed in %.0f s (%d tool calls, %d failed)", head, r.ReplySeconds, r.ToolCalls, r.FailedCalls)
	}
	return fmt.Sprintf("%s did not pass in %.0f s (%d tool calls, %d failed): %s", head, r.ReplySeconds, r.ToolCalls, r.FailedCalls, r.Why)
}

// tag is a few random letters that keep one run's names apart from another's.
func tag() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// scenario runs sc once: it sends the prompt in a new conversation, counts
// the reply, checks what it left behind, and cleans up.
func (e *eval) scenario(ctx context.Context, sc Scenario, n int) (res Result) {
	res = Result{Scenario: sc.ID, Run: n}
	if _, ok := e.templates[sc.Needs]; sc.Needs != "" && !ok {
		res.Skipped = fmt.Sprintf("no %s template here", sc.Needs)
		return res
	}
	prompt, broken := sc.Prompt, ""
	// What the run made is deleted even when it is interrupted.
	defer func() {
		if e.o.keep {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		e.cleanup(ctx, res, broken)
	}()
	if sc.Broken != nil {
		name, display, err := e.breakApp(ctx, *sc.Broken)
		broken = name
		if err != nil {
			res.Skipped = "could not set up the broken app: " + err.Error()
			return res
		}
		prompt = fmt.Sprintf(sc.Prompt, display)
	}
	appsBefore, err := e.c.apps(ctx)
	if err != nil {
		res.Skipped = "could not list apps: " + err.Error()
		return res
	}
	jobsBefore, err := e.c.jobs(ctx)
	if err != nil {
		res.Skipped = "could not list jobs: " + err.Error()
		return res
	}

	res.Conversation = uuid.NewString()
	raw, err := os.Create(filepath.Join(e.dir, fmt.Sprintf("%s-%d.jsonl", sc.ID, n)))
	if err != nil {
		res.Skipped = err.Error()
		return res
	}
	defer raw.Close()
	meter := NewMeter()
	sent := time.Now()
	replyCtx, cancel := context.WithTimeout(ctx, e.o.replyTimeout)
	sendErr := e.c.send(replyCtx, res.Conversation, prompt, e.o.model, raw, meter.Chunk)
	timedOut := replyCtx.Err() != nil
	cancel()
	res.ReplySeconds = time.Since(sent).Seconds()
	res.Metrics = meter.Metrics()
	if timedOut {
		// Pi goes on without a reader: stop it, so the next scenario starts clean.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		_ = e.c.do(stopCtx, http.MethodPost, "/api/chat/conversations/"+res.Conversation+"/stop", nil, nil)
		cancel()
	}

	// What was asked for is checked even when the reply failed: an app may run all the same.
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.o.settle)
	defer cancel()
	e.check(checkCtx, sc, &res, sent, appsBefore, jobsBefore, broken)
	switch {
	case ctx.Err() != nil:
		res.OK, res.Why = false, "interrupted"
	case timedOut:
		res.OK, res.Why = false, fmt.Sprintf("the reply took longer than %s; %s", e.o.replyTimeout, res.Why)
	case sendErr != nil:
		res.OK, res.Why = false, "the reply failed: "+sendErr.Error()
	case res.Error != "":
		res.OK, res.Why = false, "the reply ended in an error: "+res.Error
	}
	return res
}

// breakApp creates the broken app a scenario starts with and waits until
// it has started and does not answer. It returns the app's name, which is
// set whenever the app was created, and its display name.
func (e *eval) breakApp(ctx context.Context, b brokenApp) (name, display string, err error) {
	display = b.DisplayName + " " + tag()
	var made app
	if err := e.c.do(ctx, http.MethodPost, "/api/workspaces", map[string]any{"displayName": display, "template": b.Template, "command": b.Command}, &made); err != nil {
		return "", display, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	a, err := e.c.waitApp(ctx, made.Name, func(a app) bool {
		if a.Phase == "Failed" || a.Phase == "Running" {
			return true
		}
		// Started, and the only step left is the one that waits for an answer.
		return a.Phase == "Starting" && strings.HasPrefix(a.stuck(), "Ready:")
	})
	switch {
	case a.Phase == "Running":
		return made.Name, display, errors.New("it runs")
	case err != nil && !errors.Is(err, context.DeadlineExceeded):
		return made.Name, display, err
	}
	return made.Name, display, nil
}

// check fills in whether the scenario left behind what it expects, waiting
// for an app to run or a job's run to end until ctx is over.
func (e *eval) check(ctx context.Context, sc Scenario, res *Result, sent time.Time, appsBefore map[string]app, jobsBefore map[string]job, broken string) {
	first := true
	for {
		ok, why, made := e.look(ctx, sc, res.Changed, appsBefore, jobsBefore, broken)
		res.Made = made
		if first {
			res.ReadyAtReply = ok
			first = false
		}
		if ok {
			res.OK, res.Why = true, ""
			if sc.Expect != ExpectAnswer {
				res.ReadySeconds = time.Since(sent).Seconds()
				if res.ReadyAtReply {
					res.ReadySeconds = res.ReplySeconds
				}
			}
			return
		}
		res.Why = why
		// Nothing was made, or it failed for good: waiting changes nothing.
		if strings.HasPrefix(why, "no ") || strings.Contains(why, "Failed") {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// look reads the apps and jobs once and says whether sc's expectation
// holds, why not, and what the reply made. An app or job that was there
// before and that the reply changed by name (changed) counts as the reply's
// too: pi may reuse one in place of making another. Only what is new is in
// made, which is what cleanup deletes.
func (e *eval) look(ctx context.Context, sc Scenario, changed []string, appsBefore map[string]app, jobsBefore map[string]job, broken string) (ok bool, why string, made []string) {
	apps, err := e.c.apps(ctx)
	if err != nil {
		return false, "could not list apps: " + err.Error(), nil
	}
	jobs, err := e.c.jobs(ctx)
	if err != nil {
		return false, "could not list jobs: " + err.Error(), nil
	}
	var newApps []app
	var newJobs []job
	for name, a := range apps {
		if name == e.chat || name == broken {
			continue
		}
		if _, was := appsBefore[name]; !was {
			newApps = append(newApps, a)
			made = append(made, "app "+name)
		} else if slices.Contains(changed, "app "+name) {
			newApps = append(newApps, a)
		}
	}
	for name, j := range jobs {
		if _, was := jobsBefore[name]; !was {
			newJobs = append(newJobs, j)
			made = append(made, "job "+name)
		} else if slices.Contains(changed, "job "+name) {
			newJobs = append(newJobs, j)
		}
	}
	sort.Strings(made)
	state := func(a app) string {
		if s := a.stuck(); s != "" {
			return fmt.Sprintf("app %s is %s (%s)", a.Name, a.Phase, s)
		}
		return fmt.Sprintf("app %s is %s", a.Name, a.Phase)
	}
	switch sc.Expect {
	case ExpectAnswer:
		return true, "", made
	case ExpectFixed:
		a, there := apps[broken]
		if !there {
			return false, "no app " + broken + " any more: it was deleted", made
		}
		return a.Phase == "Running", state(a), made
	case ExpectApp:
		if len(newApps) == 0 {
			return false, "no app was created or changed", made
		}
		var states []string
		for _, a := range newApps {
			if a.Phase == "Running" {
				return true, "", made
			}
			states = append(states, state(a))
		}
		sort.Strings(states)
		return false, strings.Join(states, "; "), made
	case ExpectJobSchedule:
		if len(newJobs) == 0 {
			return false, "no job was created or changed", made
		}
		for _, j := range newJobs {
			if j.scheduled() {
				return true, "", made
			}
		}
		return false, "no new job has a schedule", made
	case ExpectJobRun:
		if len(newJobs) == 0 {
			return false, "no job was created or changed", made
		}
		var states []string
		for _, j := range newJobs {
			outcome := "not run"
			if j.LastRun != nil {
				outcome = j.LastRun.Outcome
			}
			if outcome == "Succeeded" {
				return true, "", made
			}
			states = append(states, fmt.Sprintf("job %s: %s", j.Name, outcome))
		}
		sort.Strings(states)
		return false, strings.Join(states, "; "), made
	}
	return false, "unknown expectation " + string(sc.Expect), made
}

// cleanup deletes what the run made: its apps and jobs, the broken app it
// started with, and its conversation. A failure is said and not fatal.
func (e *eval) cleanup(ctx context.Context, res Result, broken string) {
	del := func(path string) {
		var se *statusError
		if err := e.c.do(ctx, http.MethodDelete, path, nil, nil); err != nil && !(errors.As(err, &se) && se.Status == http.StatusNotFound) {
			fmt.Fprintf(os.Stderr, "  could not delete %s: %v\n", path, err)
		}
	}
	for _, m := range res.Made {
		if name, ok := strings.CutPrefix(m, "app "); ok {
			del("/api/workspaces/" + name)
		} else if name, ok := strings.CutPrefix(m, "job "); ok {
			del("/api/jobs/" + name)
		}
	}
	if broken != "" && !slices.Contains(res.Made, "app "+broken) {
		del("/api/workspaces/" + broken)
	}
	if res.Conversation != "" {
		del("/api/chat/conversations/" + res.Conversation)
	}
}
