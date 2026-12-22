package workflows

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing/fstest"

	"github.com/pelletier/go-toml/v2"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow"
)

// jobSource is what a job publishes: the folder (relative to the home)
// and, for a command job, the script its command runs.
type jobSource struct {
	job    model.Job
	folder string
	script string
}

// launchers are words of a command that start the script named after
// them, with the flags between: python samples/x/run.py, uv run x.py,
// pixi run python x.py.
var launchers = map[string]bool{
	"python": true, "python3": true, "bash": true, "sh": true, "Rscript": true, "julia": true, "node": true,
	"uv": true, "uvx": true, "pixi": true, "run": true, "exec": true, "deno": true, "bun": true, "ruby": true, "perl": true,
}

// homePrefix is how a command names the home: its {{.Home}} is filled in
// when the job is saved.
const homePrefix = podspec.HomeDir + "/"

// scriptOf is the index in argv of the script a command job runs, and its
// path in the home: the first word after the launchers and their flags, or
// the first word, that is a file of the home. -1 when there is none.
func scriptOf(argv []string, isFile func(string) bool) (int, string) {
	for i, w := range argv {
		switch {
		case strings.HasPrefix(w, "-"):
			continue
		case launchers[w]:
			continue
		}
		p, err := files.CleanPath(strings.TrimPrefix(w, homePrefix))
		if err == nil && p != "" && isFile(p) {
			return i, p
		}
		return -1, ""
	}
	return -1, ""
}

// jobSource finds what the caller's job name publishes: chosen, a folder
// of the home, when the person picked one; else the folder of the job's
// file, the folder of a workflow job, or the folder of the script a
// command job runs. The backup job is refused, and so is a job with
// nothing found or a file at the top of the home, which is never
// published: the person then chooses a folder.
func (a *API) jobSource(ctx context.Context, name, chosen string) (jobSource, error) {
	job, err := a.ownJob(ctx, name)
	if err != nil {
		return jobSource{}, err
	}
	if job.Spec.Template == model.BackupTemplate {
		return jobSource{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowBackup))
	}
	src := jobSource{job: job}
	switch {
	case job.Spec.Engine == model.EngineWorkflow:
		src.folder = job.Spec.Source.Path
	case job.Spec.Engine == "command":
		home := files.HomeFS(ctx, a.Homes, authn.User(ctx).ID, ".")
		_, src.script = scriptOf(job.Spec.Command, func(p string) bool {
			info, err := fs.Stat(home, p)
			return err == nil && info.Mode().IsRegular()
		})
		if err := ctx.Err(); err != nil {
			// The home did not answer in time: say so, not that no script was found.
			return jobSource{}, folderProblem(err)
		}
		src.folder = path.Dir(src.script)
		if src.script == "" && job.Spec.Source.Path != "" {
			src.folder = path.Dir(job.Spec.Source.Path)
		}
	case job.Spec.Source.Path != "":
		src.folder = path.Dir(job.Spec.Source.Path)
	}
	if chosen != "" {
		if src.folder, err = homeFolder(chosen); err != nil {
			return jobSource{}, err
		}
	}
	if src.folder == "" || src.folder == "." {
		return jobSource{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotAFolder))
	}
	return src, nil
}

// fsys is the folder as it is published, with the workflow files it lacks
// written from the job (generated), so a command job's folder publishes as
// it is: generated holds their paths, for the preview to mark.
func (a *API) fsys(ctx context.Context, src jobSource) (fs.FS, map[string]bool, error) {
	base := publishFS{files.HomeFS(ctx, a.Homes, authn.User(ctx).ID, src.folder)}
	if !runsTask[src.job.Spec.Engine] {
		return base, nil, nil
	}
	has := map[string]bool{}
	for _, f := range []string{workflow.SkillFile, workflow.SpecFile, workflow.PixiToml, workflow.PixiLock} {
		_, err := fs.Stat(base, f)
		switch {
		case err == nil:
			has[f] = true
		case !errors.Is(err, fs.ErrNotExist):
			return nil, nil, folderError(err)
		}
	}
	if has[workflow.SpecFile] && has[workflow.SkillFile] {
		return base, nil, nil
	}
	gen, err := a.generate(ctx, src, base, has)
	if err != nil {
		return nil, nil, err
	}
	made := map[string]bool{}
	for p := range gen {
		made[p] = true
	}
	return overlayFS{base: base, gen: gen}, made, nil
}

// generate writes the workflow files a command job's folder lacks: SKILL.md
// (the job's name and what it does, see describe), workflow.yaml (a task running the
// job's command, its schedule as a suggestion, its parameters as inputs and
// its approved connector calls as the access asked for), and, when the
// folder has neither, pixi.toml and pixi.lock (the job's environment, with
// that task). A folder with its own pixi.toml must have the task.
func (a *API) generate(ctx context.Context, src jobSource, base fs.FS, has map[string]bool) (fstest.MapFS, error) {
	job := src.job
	gen := fstest.MapFS{}
	if !has[workflow.SkillFile] {
		gen[workflow.SkillFile] = &fstest.MapFile{Data: []byte(skillOf(job, describe(src, base))), Mode: 0o644}
	}
	if has[workflow.SpecFile] {
		return gen, nil
	}
	task, err := taskOf(src)
	if err != nil {
		return nil, err
	}
	name := "run"
	switch {
	case has[workflow.PixiToml] && has[workflow.PixiLock]:
		// The folder's own environment: the published copy's pixi.toml gets
		// a task for the command when none runs it. The person's file stays
		// as it is.
		b, err := fs.ReadFile(base, workflow.PixiToml)
		if err != nil {
			return nil, folderError(err)
		}
		if name = taskRunning(b, task); name == "" {
			var manifest string
			if name, manifest, err = addTask(string(b), task); err != nil {
				return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, err.Error()))
			}
			gen[workflow.PixiToml] = &fstest.MapFile{Data: []byte(manifest), Mode: 0o644}
		}
	default:
		// No environment of the folder's own (or half of one): the job's,
		// in the published copy, in place of what the folder has.
		env, err := a.environmentOf(ctx, job)
		if err != nil {
			return nil, err
		}
		manifest, err := withTask(env.Manifest, name, task)
		if err != nil {
			return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, err.Error()))
		}
		gen[workflow.PixiToml] = &fstest.MapFile{Data: []byte(manifest), Mode: 0o644}
		gen[workflow.PixiLock] = &fstest.MapFile{Data: []byte(env.Lock), Mode: 0o644}
	}
	spec, err := specOf(job, name)
	if err != nil {
		return nil, problem.Internal("write workflow.yaml", err)
	}
	gen[workflow.SpecFile] = &fstest.MapFile{Data: spec, Mode: 0o644}
	return gen, nil
}

// environmentOf is the pixi environment the job's runs get: the one picked
// for it, else its template's bundled one (Options.Environments).
func (a *API) environmentOf(ctx context.Context, job model.Job) (model.EnvironmentFiles, error) {
	if job.Spec.Environment != nil {
		env, err := a.DB.Environments().ForJob(ctx, job.ID)
		if err != nil {
			return model.EnvironmentFiles{}, problem.Internal("read job environment", err)
		}
		return env, nil
	}
	none := problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNoEnvironment))
	tpl, err := a.DB.Templates().Get(ctx, job.Spec.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.EnvironmentFiles{}, none
	case err != nil:
		return model.EnvironmentFiles{}, problem.Internal("read template", err)
	case tpl.Spec.Environment == "" || a.Environments == nil:
		return model.EnvironmentFiles{}, none
	}
	manifest, err := fs.ReadFile(a.Environments, tpl.Spec.Environment+"/"+workflow.PixiToml)
	if err != nil {
		return model.EnvironmentFiles{}, none
	}
	lock, err := fs.ReadFile(a.Environments, tpl.Spec.Environment+"/"+workflow.PixiLock)
	if err != nil {
		return model.EnvironmentFiles{}, none
	}
	return model.EnvironmentFiles{Manifest: string(manifest), Lock: string(lock)}, nil
}

// runsTask is the engines whose jobs Tapas can write a pixi task for.
var runsTask = map[string]bool{"command": true, "papermill": true, "marimo": true, "quarto": true}

// taskOf is the pixi task that runs src's job from its folder as the job's
// engine runs it (internal/jobs/engines), writing what it makes to the
// run's output folder ($JAVO_OUTPUT_DIR, the workflow engine's) and taking
// its parameters from $JAVO_PARAMS_FILE: a command job's command, or its
// file run by papermill (then rendered to HTML), marimo or Quarto.
func taskOf(src jobSource) (string, error) {
	spec := src.job.Spec
	if spec.Engine == "command" {
		return taskCommand(spec.Command, src.script, src.folder)
	}
	rel, ok := strings.CutPrefix(spec.Source.Path, src.folder+"/")
	if !ok {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowScriptElsewhere, spec.Source.Path, src.folder))
	}
	file := shellWord(rel)
	switch spec.Engine {
	case "papermill":
		kernel := spec.Kernel
		if kernel == "" {
			kernel = "python3"
		}
		out := `"$JAVO_OUTPUT_DIR/output.ipynb"`
		return "papermill " + file + " " + out + " -k " + shellWord(kernel) + ` -f "$JAVO_PARAMS_FILE" --log-output && jupyter nbconvert --to html ` + out, nil
	case "marimo":
		return "marimo export html " + file + ` -o "$JAVO_OUTPUT_DIR/output.html"`, nil
	default: // quarto
		return "quarto render " + file + ` --execute --output-dir "$JAVO_OUTPUT_DIR" --execute-params "$JAVO_PARAMS_FILE"`, nil
	}
}

// taskCommand is the job's command as a pixi task run in folder: the
// script named relative to it, every other word as it is, quoted for
// pixi's shell. A command with no script, a script outside folder, or a
// word that names the home cannot run from the folder.
func taskCommand(argv []string, script, folder string) (string, error) {
	if script == "" {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotAFolder))
	}
	rel, ok := strings.CutPrefix(script, folder+"/")
	if !ok {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowScriptElsewhere, script, folder))
	}
	words := make([]string, len(argv))
	at, _ := scriptOf(argv, func(p string) bool { return p == script })
	for i, w := range argv {
		switch {
		case i == at && i == 0:
			words[i] = shellWord("./" + rel)
		case i == at:
			words[i] = shellWord(rel)
		case strings.Contains(w, podspec.HomeDir):
			return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, "the job's command names your home ("+w+"), which an installed copy does not have"))
		default:
			words[i] = shellWord(w)
		}
	}
	return strings.Join(words, " "), nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./=:@%+,-]+$`)

// shellWord quotes w for pixi's task shell when it holds more than plain
// characters.
func shellWord(w string) string {
	if plainWord.MatchString(w) {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'"'"'`) + "'"
}

// taskRunning is the name of the task of a pixi.toml that runs command,
// "" when none does.
func taskRunning(manifest []byte, command string) string {
	var doc struct {
		Tasks map[string]any `toml:"tasks"`
	}
	if toml.Unmarshal(manifest, &doc) != nil {
		return ""
	}
	names := make([]string, 0, len(doc.Tasks))
	for n := range doc.Tasks {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		switch t := doc.Tasks[n].(type) {
		case string:
			if t == command {
				return n
			}
		case map[string]any:
			if t["cmd"] == command {
				return n
			}
		}
	}
	return ""
}

// addTask is a folder's pixi.toml with a task running command added at
// its end, under a name it does not use (run, else run-job, run-job-2...),
// and that name. A pixi.toml that cannot take it (its tasks an inline
// table, say) is an error.
func addTask(manifest, command string) (string, string, error) {
	var doc struct {
		Tasks map[string]any `toml:"tasks"`
	}
	if err := toml.Unmarshal([]byte(manifest), &doc); err != nil {
		return "", "", fmt.Errorf("its pixi.toml cannot be read: %w", err)
	}
	name := "run"
	for n := 1; doc.Tasks[name] != nil; n++ {
		name = "run-job"
		if n > 1 {
			name = fmt.Sprintf("run-job-%d", n)
		}
	}
	if !strings.HasSuffix(manifest, "\n") {
		manifest += "\n"
	}
	out := manifest + fmt.Sprintf("\n[tasks.%s]\ncmd = %q\n", name, command)
	if toml.Unmarshal([]byte(out), &doc) != nil {
		return "", "", errors.New("its pixi.toml declares its tasks in a way a task cannot be added to")
	}
	return name, out, nil
}

// withTask is an environment's pixi.toml with the task name running
// command: a [tasks] table added at the end, or the task added at the top
// of the one it has.
func withTask(manifest, name, command string) (string, error) {
	var doc struct {
		Tasks map[string]any `toml:"tasks"`
	}
	if err := toml.Unmarshal([]byte(manifest), &doc); err != nil {
		return "", fmt.Errorf("the job's environment has a pixi.toml that cannot be read: %w", err)
	}
	line := fmt.Sprintf("%s = %q\n", name, command)
	if doc.Tasks == nil {
		if !strings.HasSuffix(manifest, "\n") {
			manifest += "\n"
		}
		return manifest + "\n[tasks]\n" + line, nil
	}
	if _, taken := doc.Tasks[name]; taken {
		return "", fmt.Errorf("the job's environment already has a task %q", name)
	}
	if strings.HasPrefix(manifest, "[tasks]\n") {
		return "[tasks]\n" + line + manifest[len("[tasks]\n"):], nil
	}
	head, rest, ok := strings.Cut(manifest, "\n[tasks]\n")
	if !ok {
		return "", errors.New("the job's environment declares its tasks in a way a task cannot be added to")
	}
	return head + "\n[tasks]\n" + line + rest, nil
}

// skillOf is a SKILL.md for job: its name and what it does (describe) as
// the front matter, its display name as the heading, and what it runs.
func skillOf(job model.Job, does string) string {
	fm, _ := yaml.Marshal(map[string]string{"name": job.Name, "description": does})
	return "---\n" + string(fm) + "---\n\n# " + job.Spec.DisplayName + "\n\n" + does + "\n\nRuns the pixi task `run` of this folder, written from the job it was published from.\n"
}

// specOf is a workflow.yaml for job, running task: its schedule as the
// suggested one, its parameters as inputs and its approved connector calls
// and rules as the access asked for.
func specOf(job model.Job, task string) ([]byte, error) {
	s := model.WorkflowSpec{Task: task, Triggers: []model.WorkflowTrigger{{Kind: model.WorkflowTriggerSchedule}}}
	if sc := job.Spec.Schedule; sc != nil {
		s.Triggers[0].Cron, s.Triggers[0].TimeZone = sc.Cron, sc.TimeZone
	}
	for _, p := range job.Spec.Parameters {
		in := model.WorkflowInput{Name: p.Name, Type: p.Type}
		if p.Default != "" {
			// An empty one stays unset: the installer is asked for it, as
			// the job asked its owner.
			in.Default = &p.Default
		}
		s.Inputs = append(s.Inputs, in)
	}
	if c := job.Connectors; c != nil {
		for _, call := range c.Calls {
			s.Access.Calls = append(s.Access.Calls, call.Tool)
		}
		for _, r := range c.Rules {
			s.Access.Rules = append(s.Access.Rules, model.WorkflowRule{Template: r.Template, Params: r.Params})
		}
	}
	return yaml.Marshal(s)
}

// overlayFS is a folder with generated files at its top: a generated file
// takes the place of the folder's own of that name (a pixi.toml with the
// job's task added), in the published copy only.
type overlayFS struct {
	base fs.FS
	gen  fstest.MapFS
}

func (o overlayFS) Open(name string) (fs.File, error) {
	if _, ok := o.gen[name]; ok {
		return o.gen.Open(name)
	}
	return o.base.Open(name)
}

func (o overlayFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(o.base, name)
	if err != nil || name != "." {
		return entries, err
	}
	entries = slices.DeleteFunc(entries, func(e fs.DirEntry) bool { _, ok := o.gen[e.Name()]; return ok })
	extra, err := fs.ReadDir(o.gen, ".")
	if err != nil {
		return nil, err
	}
	entries = append(entries, extra...)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}
