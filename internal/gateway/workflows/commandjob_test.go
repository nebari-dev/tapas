package workflows_test

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/gateway/workflows/workflowstest"
	"github.com/nebari-dev/javo/internal/jobs/engines/quarto"
	"github.com/nebari-dev/javo/internal/model"
)

// envManifest is the bundled environment of the jobs template.
const envManifest = "[workspace]\nname = \"jobs-python\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n[dependencies]\npython = \"==3.13.18\"\n"

type commandPreviewJSON struct {
	Folder string `json:"folder"`
	Script string `json:"script"`
	Plan   string `json:"plan"`
	Files  []struct {
		Path      string `json:"path"`
		Generated bool   `json:"generated"`
		Text      string `json:"text"`
	} `json:"files"`
}

func (p commandPreviewJSON) file(path string) (generated bool, text string, ok bool) {
	for _, f := range p.Files {
		if f.Path == path {
			return f.Generated, f.Text, true
		}
	}
	return false, "", false
}

// commandJob is alice's command job "Morning PR summary", made as the
// owner made it on PowerShift: `python samples/chat/pr-summary/run.py` on
// weekdays at 08:00, in a template whose runs get the bundled environment
// jobs-python. Her home holds only the script and a README beside it.
func commandJob(t *testing.T, command string, tweak ...func(*apitest.Options)) (*apitest.Fixture, *workflowstest.Registry, *apitest.MemHomes) {
	t.Helper()
	job := fmt.Sprintf(`{"displayName":"Morning PR summary","template":"jobs","engine":"command","command":%q,"schedule":{"cron":"0 8 * * 1-5","timeZone":"Europe/London"}}`, command)
	return jobsFixture(t, job, tweak...)
}

// jobsFixture is alice's home (the script's folder, a folder of reports
// in notebook, marimo and Quarto form, and notes) on a gateway with
// sharing on and the jobs template, with the job made from body.
func jobsFixture(t *testing.T, body string, tweak ...func(*apitest.Options)) (*apitest.Fixture, *workflowstest.Registry, *apitest.MemHomes) {
	t.Helper()
	homes := apitest.NewMemHomes(map[string]string{
		apitest.AliceID + "/samples/chat/pr-summary/run.py":    "print('pull requests opened yesterday')\n",
		apitest.AliceID + "/samples/chat/pr-summary/README.md": "Sums up yesterday's pull requests.\n",
		apitest.AliceID + "/notes/todo.md":                     "nothing\n",
		apitest.AliceID + "/flows/report/report.ipynb":         `{"cells":[],"metadata":{},"nbformat":4,"nbformat_minor":5}`,
		apitest.AliceID + "/flows/report/report.py":            "import marimo\napp = marimo.App()\n",
		apitest.AliceID + "/flows/report/report.qmd":           "---\ntitle: Report\n---\n",
	})
	reg := workflowstest.NewRegistry()
	envs := fstest.MapFS{
		"jobs-python/pixi.toml": {Data: []byte(envManifest)},
		"jobs-python/pixi.lock": {Data: []byte("version: 6\n")},
	}
	o := apitest.Options{Homes: homes, Workflows: workflows.Options{Enabled: true, Bundles: reg, Environments: envs}}
	o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{})}
	for _, fn := range tweak {
		fn(&o)
	}
	tpl := gatewaytest.Template("jobs", "jupyterlab")
	tpl.Spec.Environment = "jobs-python"
	tpl.Spec.Jobs = &model.TemplateJobs{Engines: []string{"command", "papermill", "marimo", "quarto"}, Kernels: []string{"python3"}}
	// The test engines, and Quarto.
	reg2 := apitest.TestEngines()
	reg2.Register(quarto.New())
	o.Engines = reg2
	f := apitest.New(t, o, apitest.JobTemplateObj(), tpl)
	if w := f.Do("POST", "/api/jobs", body, f.Session(apitest.AliceID)); w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body)
	}
	return f, reg, homes
}

// A command job runs no file of its own, but its command names the script:
// the script's folder is what it publishes. The folder has no workflow
// files, so Tapas writes them from the job into the version (never into the
// home): workflow.yaml (the job's command as the task, its schedule as the
// suggestion), pixi.toml and pixi.lock (the job's environment, with a task
// running the script from the folder) and SKILL.md. The preview shows each
// with its text before anything goes out, and the publish sends exactly
// that.
func TestPublishingACommandJob(t *testing.T) {
	t.Parallel()
	f, reg, homes := commandJob(t, "python samples/chat/pr-summary/run.py")
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[commandPreviewJSON](t, w)
	if p.Folder != "samples/chat/pr-summary" || p.Script != "samples/chat/pr-summary/run.py" {
		t.Fatalf("folder %q, script %q", p.Folder, p.Script)
	}
	if gen, _, ok := p.file("run.py"); !ok || gen {
		t.Fatalf("run.py listed %v, generated %v", ok, gen)
	}
	gen, spec, _ := p.file("workflow.yaml")
	if !gen || !strings.Contains(spec, "task: run") || !strings.Contains(spec, `cron: 0 8 * * 1-5`) || !strings.Contains(spec, "timeZone: Europe/London") {
		t.Fatalf("workflow.yaml generated %v:\n%s", gen, spec)
	}
	gen, manifest, _ := p.file("pixi.toml")
	if !gen || !strings.HasPrefix(manifest, envManifest) || !strings.Contains(manifest, "[tasks]\nrun = \"python run.py\"\n") {
		t.Fatalf("pixi.toml generated %v:\n%s", gen, manifest)
	}
	if gen, _, ok := p.file("pixi.lock"); !ok || !gen {
		t.Fatal("pixi.lock is not generated from the job's environment")
	}
	if gen, skill, _ := p.file("SKILL.md"); !gen || !strings.Contains(skill, "name: morning-pr-summary") || !strings.Contains(skill, "description: Sums up yesterday's pull requests.") {
		t.Fatalf("SKILL.md generated %v:\n%s", gen, skill)
	}

	w = f.Do("POST", "/api/jobs/morning-pr-summary/publish", fmt.Sprintf(`{"plan":%q,"folder":"samples/chat/pr-summary"}`, p.Plan), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[publishedJSON](t, w)
	pushed := reg.Pushed(v.Version.Repository, v.Version.Digest)
	if pushed["run.py"] != "print('pull requests opened yesterday')\n" || pushed["workflow.yaml"] != spec || pushed["pixi.toml"] != manifest {
		t.Fatalf("pushed %v", pushed)
	}
	if v.Workflow.Name != "morning-pr-summary" {
		t.Fatalf("workflow %+v", v.Workflow)
	}
	// Nothing was written to the home.
	if _, err := homes.List(t.Context(), apitest.AliceID, "samples/chat/pr-summary"); err != nil {
		t.Fatal(err)
	}
	l, _ := homes.List(t.Context(), apitest.AliceID, "samples/chat/pr-summary")
	if len(l.Entries) != 2 {
		t.Fatalf("the folder now holds %v", l.Entries)
	}
}

// The script is found after the usual launchers and their flags, and as
// the command's first word.
func TestTheScriptOfACommand(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ command, task string }{
		{"python3 -u samples/chat/pr-summary/run.py --days 1", "python3 -u run.py --days 1"},
		{"uv run samples/chat/pr-summary/run.py", "uv run run.py"},
		{"pixi run python samples/chat/pr-summary/run.py", "pixi run python run.py"},
		{"samples/chat/pr-summary/run.py", "./run.py"},
		{"python {{.Home}}/samples/chat/pr-summary/run.py", "python run.py"},
	} {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			f, _, _ := commandJob(t, tt.command)
			w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", f.Session(apitest.AliceID))
			p := apitest.Decode[commandPreviewJSON](t, w)
			_, manifest, _ := p.file("pixi.toml")
			if w.Code != http.StatusOK || p.Folder != "samples/chat/pr-summary" || !strings.Contains(manifest, fmt.Sprintf("run = %q\n", tt.task)) {
				t.Fatalf("%d folder %q: %s\n%s", w.Code, p.Folder, w.Body, manifest)
			}
		})
	}
}

// With no script to find, the preview says to choose a folder; a folder
// chosen is read instead, and one that does not hold the job's script is
// refused, saying which script it runs.
func TestChoosingTheFolderOfACommandJob(t *testing.T) {
	t.Parallel()
	f, _, _ := commandJob(t, "python -m http.server")
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Choose the folder") {
		t.Fatalf("preview with no script: %d %s", w.Code, w.Body)
	}

	f, _, _ = commandJob(t, "python samples/chat/pr-summary/run.py")
	alice = f.Session(apitest.AliceID)
	w = f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview?folder="+url.QueryEscape("notes"), "", alice)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "samples/chat/pr-summary/run.py") {
		t.Fatalf("preview of a folder without the script: %d %s", w.Code, w.Body)
	}
	w = f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview?folder="+url.QueryEscape("samples/chat"), "", alice)
	p := apitest.Decode[commandPreviewJSON](t, w)
	_, manifest, _ := p.file("pixi.toml")
	if w.Code != http.StatusOK || p.Folder != "samples/chat" || !strings.Contains(manifest, `run = "python pr-summary/run.py"`) {
		t.Fatalf("preview of the parent folder: %d %q\n%s", w.Code, p.Folder, manifest)
	}
	if w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview?folder="+url.QueryEscape("../bob"), "", alice); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a folder outside the home: %d %s", w.Code, w.Body)
	}
}

// The owner's case on PowerShift: the script's folder has its own
// pixi.toml and pixi.lock, with tasks but none that runs the job's
// command, and no workflow.yaml. The published copy gets the task merged
// into its pixi.toml (a name the folder does not use) and a workflow.yaml
// that runs it; the person's own pixi.toml is left as it is, and nothing
// asks them to edit a file.
func TestPublishingACommandJobWhosePixiTomlLacksTheTask(t *testing.T) {
	t.Parallel()
	own := "[workspace]\nname = \"pr-summary\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n[tasks]\nrun = \"python other.py\"\nlint = \"ruff check\"\n\n[dependencies]\npython = \"==3.13.18\"\n"
	f, reg, homes := commandJob(t, "python samples/chat/pr-summary/run.py")
	homes.Save(t.Context(), apitest.AliceID, "samples/chat/pr-summary/pixi.toml", []byte(own), "")
	homes.Save(t.Context(), apitest.AliceID, "samples/chat/pr-summary/pixi.lock", []byte("version: 6\n"), "")
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[commandPreviewJSON](t, w)
	gen, manifest, _ := p.file("pixi.toml")
	if !gen || !strings.HasPrefix(manifest, own) || !strings.Contains(manifest, "[tasks.run-job]\ncmd = \"python run.py\"\n") {
		t.Fatalf("published pixi.toml generated %v:\n%s", gen, manifest)
	}
	if gen, _, _ := p.file("pixi.lock"); gen {
		t.Fatal("the folder's own pixi.lock was replaced")
	}
	if _, spec, _ := p.file("workflow.yaml"); !strings.Contains(spec, "task: run-job") {
		t.Fatalf("workflow.yaml:\n%s", spec)
	}
	n := 0
	for _, f := range p.Files {
		if f.Path == "pixi.toml" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("pixi.toml listed %d times", n)
	}
	w = f.Do("POST", "/api/jobs/morning-pr-summary/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[publishedJSON](t, w)
	if reg.Pushed(v.Version.Repository, v.Version.Digest)["pixi.toml"] != manifest {
		t.Fatal("the pushed pixi.toml is not the one shown")
	}
	rc, _, err := homes.Open(t.Context(), apitest.AliceID, "samples/chat/pr-summary/pixi.toml")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); string(b) != own {
		t.Fatalf("the person's pixi.toml changed:\n%s", b)
	}
}

// A folder with a pixi.toml and no pixi.lock publishes with the job's
// environment and the task, so the copy installs.
func TestPublishingACommandJobWhosePixiTomlHasNoLock(t *testing.T) {
	t.Parallel()
	f, _, homes := commandJob(t, "python samples/chat/pr-summary/run.py")
	homes.Save(t.Context(), apitest.AliceID, "samples/chat/pr-summary/pixi.toml", []byte("[workspace]\nname = \"x\"\n"), "")
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", f.Session(apitest.AliceID))
	p := apitest.Decode[commandPreviewJSON](t, w)
	_, manifest, _ := p.file("pixi.toml")
	gen, _, _ := p.file("pixi.lock")
	if w.Code != http.StatusOK || !gen || !strings.HasPrefix(manifest, envManifest) {
		t.Fatalf("%d %s\n%s", w.Code, w.Body, manifest)
	}
}

// What a command job's generated SKILL.md says it does comes from the
// folder, never from the job's name: the first sentence of its README,
// else of the script's docstring or opening comment, else what it runs.
// That is what the dialog shows and what colleagues read.
func TestACommandJobsDescriptionIsWhatItDoes(t *testing.T) {
	t.Parallel()
	const dir = "samples/chat/pr-summary/"
	for _, c := range []struct {
		name   string
		readme string // "" removes the README
		script string
		want   string
	}{
		{"its README's first sentence", "# PR summary\n\n[![ci](badge.svg)](x)\n\nSums up yesterday's\npull requests. Then mails them.\n", "print(1)\n", "Sums up yesterday's pull requests."},
		{"the script's docstring", "", "#!/usr/bin/env python\n\"\"\"Lists the pull requests waiting for review.\n\nMore.\"\"\"\nprint(1)\n", "Lists the pull requests waiting for review."},
		{"the script's opening comment", "", "#!/usr/bin/env python\n# -*- coding: utf-8 -*-\n# Counts open issues per label\n# and prints them.\nprint(1)\n", "Counts open issues per label and prints them."},
		{"what it runs", "", "print(1)\n", "Runs run.py."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f, _, homes := commandJob(t, "python samples/chat/pr-summary/run.py")
			ctx := t.Context()
			if c.readme == "" {
				homes.RemoveFile(apitest.AliceID, dir+"README.md")
			} else if _, err := homes.Save(ctx, apitest.AliceID, dir+"README.md", []byte(c.readme), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := homes.Save(ctx, apitest.AliceID, dir+"run.py", []byte(c.script), ""); err != nil {
				t.Fatal(err)
			}
			w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", f.Session(apitest.AliceID))
			if w.Code != http.StatusOK {
				t.Fatalf("preview: %d %s", w.Code, w.Body)
			}
			p := apitest.Decode[struct {
				commandPreviewJSON
				Description string `json:"description"`
			}](t, w)
			if p.Description != c.want {
				t.Fatalf("description %q, want %q", p.Description, c.want)
			}
			if _, skill, _ := p.file("SKILL.md"); !strings.Contains(skill, "description: "+c.want) {
				t.Fatalf("SKILL.md:\n%s", skill)
			}
		})
	}
}
