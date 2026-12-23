// Package workflow is a shared workflow's folder: the files of one version,
// as a nebi bundle carries them.
//
// A workflow folder holds SKILL.md (the open skill format: front matter with
// a name and a description, then the instructions), workflow.yaml
// (model.WorkflowSpec: the pixi task that runs, its triggers, inputs and
// access list), pixi.toml with that task, pixi.lock, and any scripts,
// templates and assets the task uses. Read checks a folder and says what it
// holds; ReadImport does for a folder made outside Tapas, whose
// workflow.yaml is optional (Schema documents it); AccessChanges says how a newer version's access differs from an
// older's. Moving files to and from a registry, and which files changed
// between two versions, are the bundle package's: this one reads a folder
// already on disk or in memory.
package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// The files every workflow folder has at its root.
const (
	SkillFile = "SKILL.md"
	SpecFile  = model.WorkflowSpecFile
	PixiToml  = "pixi.toml"
	PixiLock  = "pixi.lock"
)

// maxParsed bounds the files Read parses (SKILL.md, workflow.yaml,
// pixi.toml); the bundle's other files are only hashed.
const maxParsed = 1 << 20

// Spec is a folder's workflow.yaml.
type Spec = model.WorkflowSpec

// File is one file of a folder: its path relative to the folder, with
// forward slashes, its size and the hex SHA-256 of its content.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Contents is what a workflow folder holds: its SKILL.md name and
// description, its spec and its files sorted by path.
type Contents struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Spec        Spec   `json:"spec"`
	Files       []File `json:"files"`
}

// Read checks that fsys is a workflow folder and says what it holds. It
// reads only what a bundle carries (oci.Pruner): folders the bundle leaves
// out are never entered. Every file it carries must be a regular file: a
// link or any other kind of file is refused, wherever it points. Each file is opened once, so the files Read parses
// are the bytes it hashed. On disk, pass an os.Root's FS: os.DirFS follows
// a link that someone puts in place of a file between the listing and the
// open, and os.Root refuses one that leaves the folder.
func Read(fsys fs.FS) (Contents, error) {
	f, err := readFolder(fsys)
	if err != nil {
		return Contents{}, err
	}
	if !f.has[SpecFile] {
		return Contents{}, fmt.Errorf("a workflow folder has %s at its root", SpecFile)
	}
	c := f.Contents
	if c.Spec, err = model.ParseWorkflowSpec(f.parsed[SpecFile]); err != nil {
		return Contents{}, err
	}
	if !slices.Contains(f.tasks, c.Spec.Task) {
		return Contents{}, fmt.Errorf("%s: [tasks] has no task %q, the task workflow.yaml runs", PixiToml, c.Spec.Task)
	}
	return c, nil
}

// folderRead is a folder's files, SKILL.md's front matter and pixi.toml's
// tasks, with the parsed files' content and which of the root files it has.
type folderRead struct {
	Contents
	metaTask string
	tasks    []string
	parsed   map[string][]byte
	has      map[string]bool
}

// readFolder is Read but for workflow.yaml, which it neither requires nor
// parses.
func readFolder(fsys fs.FS) (folderRead, error) {
	var c Contents
	parsed := map[string][]byte{SkillFile: nil, SpecFile: nil, PixiToml: nil}
	// Only what the bundle carries is read: the folders it leaves out
	// (.git, .pixi, ignored or excluded) are never entered, and the files
	// it leaves out never opened.
	pr, err := oci.NewPruner(fsys)
	if err != nil {
		return folderRead{}, err
	}
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == "." {
				return nil
			}
			if skip, err := pr.SkipDir(p); err != nil || skip {
				return skipFolder(err)
			}
			return nil
		}
		if !pr.Keeps(p) {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: a workflow folder holds only regular files, not links or special files", p)
		}
		_, parse := parsed[p]
		f, b, err := readFile(fsys, p, parse)
		if err != nil {
			return err
		}
		if parse {
			parsed[p] = b
		}
		c.Files = append(c.Files, f)
		return nil
	})
	if err != nil {
		return folderRead{}, err
	}
	sort.Slice(c.Files, func(i, j int) bool { return c.Files[i].Path < c.Files[j].Path })

	files := map[string]bool{}
	for _, f := range c.Files {
		files[f.Path] = true
	}
	for _, p := range []string{SkillFile, PixiToml, PixiLock} {
		if !files[p] {
			return folderRead{}, fmt.Errorf("a workflow folder has %s at its root", p)
		}
	}
	out := folderRead{parsed: parsed, has: files}
	if c.Name, c.Description, out.metaTask, err = frontMatter(parsed[SkillFile]); err != nil {
		return folderRead{}, fmt.Errorf("%s: %w", SkillFile, err)
	}
	if out.tasks, err = tasksOf(parsed[PixiToml]); err != nil {
		return folderRead{}, fmt.Errorf("%s: %w", PixiToml, err)
	}
	out.Contents = c
	return out, nil
}

// Imported is a folder read for an import: what Read says of it, pixi.toml's
// tasks, and the workflow.yaml its bundle carries: the folder's own, or one
// written from the task when it has none (Written).
type Imported struct {
	Contents
	// Tasks are the tasks of pixi.toml's default environment, sorted.
	Tasks []string
	// SpecFile is workflow.yaml as the bundle carries it.
	SpecFile []byte
	// Written is true when the folder has no workflow.yaml and SpecFile was
	// written for it.
	Written bool
}

// TaskNeededError is a folder without workflow.yaml whose task nothing
// names: pixi.toml has several and SKILL.md's metadata.task names none.
type TaskNeededError struct{ Tasks []string }

func (e *TaskNeededError) Error() string {
	return fmt.Sprintf("the folder has no %s and pixi.toml has several tasks: pick the one a run starts (%s)", SpecFile, strings.Join(e.Tasks, ", "))
}

// ReadImport is Read for a folder made outside Tapas: one in the Agent
// Skills format with a pixi environment imports as it is, workflow.yaml
// optional. Without it the task a run starts is picked (a task of
// pixi.toml), else SKILL.md's metadata.task, else pixi.toml's only task,
// else a *TaskNeededError; the workflow.yaml written for it runs that task
// on demand or on a schedule the installer picks, asks for no inputs and no
// connector calls. With it, picked is not used.
func ReadImport(fsys fs.FS, picked string) (Imported, error) {
	f, err := readFolder(fsys)
	if err != nil {
		return Imported{}, err
	}
	out := Imported{Contents: f.Contents, Tasks: f.tasks}
	if f.has[SpecFile] {
		if out.Spec, err = model.ParseWorkflowSpec(f.parsed[SpecFile]); err != nil {
			return Imported{}, err
		}
		if !slices.Contains(f.tasks, out.Spec.Task) {
			return Imported{}, fmt.Errorf("%s: [tasks] has no task %q, the task workflow.yaml runs", PixiToml, out.Spec.Task)
		}
		out.SpecFile = f.parsed[SpecFile]
		return out, nil
	}
	task := ""
	switch {
	case picked != "":
		task = picked
	case f.metaTask != "":
		task = f.metaTask
	case len(f.tasks) == 1:
		task = f.tasks[0]
	case len(f.tasks) == 0:
		return Imported{}, fmt.Errorf("%s: [tasks] has no task: add the one a run starts", PixiToml)
	default:
		return Imported{}, &TaskNeededError{Tasks: f.tasks}
	}
	if !slices.Contains(f.tasks, task) {
		return Imported{}, fmt.Errorf("%s: [tasks] has no task %q", PixiToml, task)
	}
	out.Spec = Spec{Task: task, Triggers: []model.WorkflowTrigger{{Kind: model.WorkflowTriggerSchedule}}}
	if err := out.Spec.Validate(); err != nil {
		return Imported{}, err
	}
	if out.SpecFile, err = yaml.Marshal(out.Spec); err != nil {
		return Imported{}, err
	}
	out.Written = true
	return out, nil
}

// skipFolder is the walk's answer for a folder the pruner skips (err nil),
// or the error reading its .gitignore.
func skipFolder(err error) error {
	if err != nil {
		return err
	}
	return fs.SkipDir
}

// readFile hashes the file at p, and with keep also answers its content,
// refusing one over maxParsed. It checks the opened file is a regular one,
// so a special file put in place after the listing is refused too.
func readFile(fsys fs.FS, p string, keep bool) (File, []byte, error) {
	r, err := fsys.Open(p)
	if err != nil {
		return File{}, nil, err
	}
	defer r.Close()
	if info, err := r.Stat(); err != nil || !info.Mode().IsRegular() {
		return File{}, nil, fmt.Errorf("%s: a workflow folder holds only regular files, not links or special files", p)
	}
	h := sha256.New()
	var content bytes.Buffer
	w := io.Writer(h)
	src := io.Reader(r)
	if keep {
		w = io.MultiWriter(h, &content)
		src = io.LimitReader(r, maxParsed+1)
	}
	n, err := io.Copy(w, src)
	if err != nil {
		return File{}, nil, fmt.Errorf("%s: %w", p, err)
	}
	if keep && n > maxParsed {
		return File{}, nil, fmt.Errorf("%s: larger than %d bytes", p, maxParsed)
	}
	return File{Path: p, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, content.Bytes(), nil
}

// frontMatter is SKILL.md's name and description. Other front matter
// fields of the format (license, compatibility, metadata, allowed-tools)
// are allowed and not read.
func frontMatter(b []byte) (name, description, task string, err error) {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(b, []byte("---\n"))
	if !ok {
		return "", "", "", errors.New("starts with front matter between --- lines")
	}
	head, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		head, ok = bytes.CutSuffix(rest, []byte("\n---"))
	}
	if !ok {
		return "", "", "", errors.New("front matter has no closing --- line")
	}
	// A key given twice is refused, and keys match exactly: another reader
	// of SKILL.md must not see another name than Tapas does.
	j, err := yaml.YAMLToJSONStrict(head)
	if err != nil {
		return "", "", "", fmt.Errorf("front matter: %w", err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(j, &keys); err != nil {
		return "", "", "", fmt.Errorf("front matter: %w", err)
	}
	var fm struct{ Name, Description string }
	for k, dst := range map[string]*string{"name": &fm.Name, "description": &fm.Description} {
		if raw, ok := keys[k]; ok && json.Unmarshal(raw, dst) != nil {
			return "", "", "", fmt.Errorf("front matter: %s must be text", k)
		}
	}
	if !model.ValidWorkflowName(fm.Name) {
		return "", "", "", fmt.Errorf("name %q must be 1 to 64 lowercase letters, digits and single hyphens, not starting or ending with one", fm.Name)
	}
	if fm.Description == "" || len([]rune(fm.Description)) > 1024 {
		return "", "", "", errors.New("description must be 1 to 1024 characters")
	}
	if !model.VisibleText(fm.Description) {
		return "", "", "", errors.New("description must be visible text: no control, format, bidirectional or private-use characters")
	}
	// The format's metadata is a map of text; its task, when given, names
	// the pixi task a run starts for a folder without workflow.yaml.
	if raw, ok := keys["metadata"]; ok {
		var meta map[string]json.RawMessage
		if json.Unmarshal(raw, &meta) != nil {
			return "", "", "", errors.New("front matter: metadata must be a map")
		}
		if t, ok := meta["task"]; ok && json.Unmarshal(t, &task) != nil {
			return "", "", "", errors.New("front matter: metadata.task must be text")
		}
	}
	return fm.Name, fm.Description, task, nil
}

// tasksOf is pixi.toml's [tasks], sorted: the default environment's tasks,
// which `pixi run <task>` starts with no -e.
func tasksOf(b []byte) ([]string, error) {
	var doc struct {
		Tasks map[string]any `toml:"tasks"`
	}
	if err := toml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(doc.Tasks))
	for t := range doc.Tasks {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// AccessChange is how the access next asks for differs from old's: calls
// and rules (by template and parameters, whatever their key order) added
// and removed.
type AccessChange struct {
	AddedCalls   []string             `json:"addedCalls,omitempty"`
	RemovedCalls []string             `json:"removedCalls,omitempty"`
	AddedRules   []model.WorkflowRule `json:"addedRules,omitempty"`
	RemovedRules []model.WorkflowRule `json:"removedRules,omitempty"`
	// AskPeopleAdded is whether next asks people other than its owner and
	// old did not.
	AskPeopleAdded bool `json:"askPeopleAdded,omitempty"`
	// ModelAdded is whether next uses a model and old did not.
	ModelAdded bool `json:"modelAdded,omitempty"`
}

// NeedsApproval reports whether the access differs at all. A person moving
// their copy approves it again before the new version runs: an added call
// is new reach, and since every job rule restricts calls, a removed rule
// is too. Any difference counts, so a grant always matches its spec. A
// version that starts asking people other than the owner, or using a
// model, needs it too.
func (c AccessChange) NeedsApproval() bool {
	return len(c.AddedCalls)+len(c.RemovedCalls)+len(c.AddedRules)+len(c.RemovedRules) > 0 || c.AskPeopleAdded || c.ModelAdded
}

// AccessChanges says how next's access differs from old's.
func AccessChanges(old, next Spec) AccessChange {
	ch := AccessChange{AskPeopleAdded: next.Access.AskPeople && !old.Access.AskPeople, ModelAdded: next.Model && !old.Model}
	ch.AddedCalls, ch.RemovedCalls = difference(old.Access.Calls, next.Access.Calls, func(c string) string { return c })
	ch.AddedRules, ch.RemovedRules = difference(old.Access.Rules, next.Access.Rules, ruleKey)
	return ch
}

// difference is what next has that old has not, and what old has that next
// has not, each in its list's order, items compared by key.
func difference[T any](old, next []T, key func(T) string) (added, removed []T) {
	in := func(list []T) map[string]bool {
		m := map[string]bool{}
		for _, x := range list {
			m[key(x)] = true
		}
		return m
	}
	before, after := in(old), in(next)
	for _, x := range next {
		if !before[key(x)] {
			added = append(added, x)
		}
	}
	for _, x := range old {
		if !after[key(x)] {
			removed = append(removed, x)
		}
	}
	return added, removed
}

// ruleKey is a rule's template and its parameters in a canonical form, so
// the same parameters written in another order or spacing are the same
// rule. Numbers keep their digits, so two that a float64 would round to
// one stay apart.
func ruleKey(r model.WorkflowRule) string {
	var v any
	params := string(r.Params)
	d := json.NewDecoder(bytes.NewReader(r.Params))
	d.UseNumber()
	if d.Decode(&v) == nil {
		if b, err := json.Marshal(v); err == nil {
			params = string(b)
		}
	}
	return r.Template + "\x00" + params
}
