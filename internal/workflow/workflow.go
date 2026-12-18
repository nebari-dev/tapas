// Package workflow is a shared workflow's folder: the files of one version,
// as a nebi bundle carries them.
//
// A workflow folder holds SKILL.md (the open skill format: front matter with
// a name and a description, then the instructions), workflow.yaml
// (model.WorkflowSpec: the pixi task that runs, its triggers, inputs and
// access list), pixi.toml with that task, pixi.lock, and any scripts,
// templates and assets the task uses. Read checks a folder and says what it
// holds; Compare says what changed between two versions. Moving files to and
// from a registry is not this package's: it reads a folder already on disk
// or in memory.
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
	"regexp"
	"sort"

	"github.com/pelletier/go-toml/v2"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/model"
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

// Read checks that fsys is a workflow folder and says what it holds. Every
// file must be a regular file: a link or any other kind of file is refused,
// wherever it points.
func Read(fsys fs.FS) (Contents, error) {
	var c Contents
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: a workflow folder holds only regular files, not links or special files", p)
		}
		f, err := hashFile(fsys, p)
		if err != nil {
			return err
		}
		c.Files = append(c.Files, f)
		return nil
	})
	if err != nil {
		return Contents{}, err
	}
	sort.Slice(c.Files, func(i, j int) bool { return c.Files[i].Path < c.Files[j].Path })

	files := map[string]bool{}
	for _, f := range c.Files {
		files[f.Path] = true
	}
	for _, p := range []string{SkillFile, SpecFile, PixiToml, PixiLock} {
		if !files[p] {
			return Contents{}, fmt.Errorf("a workflow folder has %s at its root", p)
		}
	}
	skill, err := readParsed(fsys, SkillFile)
	if err != nil {
		return Contents{}, err
	}
	if c.Name, c.Description, err = frontMatter(skill); err != nil {
		return Contents{}, fmt.Errorf("%s: %w", SkillFile, err)
	}
	spec, err := readParsed(fsys, SpecFile)
	if err != nil {
		return Contents{}, err
	}
	if c.Spec, err = model.ParseWorkflowSpec(spec); err != nil {
		return Contents{}, err
	}
	pixi, err := readParsed(fsys, PixiToml)
	if err != nil {
		return Contents{}, err
	}
	if err := hasTask(pixi, c.Spec.Task); err != nil {
		return Contents{}, fmt.Errorf("%s: %w", PixiToml, err)
	}
	return c, nil
}

func hashFile(fsys fs.FS, p string) (File, error) {
	r, err := fsys.Open(p)
	if err != nil {
		return File{}, err
	}
	defer r.Close()
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", p, err)
	}
	return File{Path: p, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func readParsed(fsys fs.FS, p string) ([]byte, error) {
	r, err := fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxParsed+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if len(b) > maxParsed {
		return nil, fmt.Errorf("%s: larger than %d bytes", p, maxParsed)
	}
	return b, nil
}

// skillName is the open skill format's rule for a name: 1 to 64 lowercase
// letters, digits and hyphens, no hyphen at either end or two in a row.
var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// frontMatter is SKILL.md's name and description. Other front matter
// fields of the format (license, compatibility, metadata, allowed-tools)
// are allowed and not read.
func frontMatter(b []byte) (name, description string, err error) {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(b, []byte("---\n"))
	if !ok {
		return "", "", errors.New("starts with front matter between --- lines")
	}
	head, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		head, ok = bytes.CutSuffix(rest, []byte("\n---"))
	}
	if !ok {
		return "", "", errors.New("front matter has no closing --- line")
	}
	var fm struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := yaml.Unmarshal(head, &fm); err != nil {
		return "", "", fmt.Errorf("front matter: %w", err)
	}
	if len(fm.Name) > 64 || !skillName.MatchString(fm.Name) {
		return "", "", fmt.Errorf("name %q must be 1 to 64 lowercase letters, digits and single hyphens, not starting or ending with one", fm.Name)
	}
	if fm.Description == "" || len([]rune(fm.Description)) > 1024 {
		return "", "", errors.New("description must be 1 to 1024 characters")
	}
	return fm.Name, fm.Description, nil
}

// hasTask checks that pixi.toml's [tasks] has task: the default
// environment's tasks, which `pixi run <task>` starts with no -e.
func hasTask(b []byte, task string) error {
	var doc struct {
		Tasks map[string]any `toml:"tasks"`
	}
	if err := toml.Unmarshal(b, &doc); err != nil {
		return err
	}
	if _, ok := doc.Tasks[task]; !ok {
		return fmt.Errorf("[tasks] has no task %q, the task workflow.yaml runs", task)
	}
	return nil
}

// Changes is what differs from one version of a workflow to another: files
// added, removed and changed (paths, sorted), and the access the newer
// version asks for that the older did not: calls, and rules by template
// and parameters. A person moving their copy approves the new access
// again; access that only shrinks needs no new approval.
type Changes struct {
	Added    []string             `json:"added,omitempty"`
	Removed  []string             `json:"removed,omitempty"`
	Changed  []string             `json:"changed,omitempty"`
	NewCalls []string             `json:"newCalls,omitempty"`
	NewRules []model.WorkflowRule `json:"newRules,omitempty"`
}

// NewAccess reports whether the newer version asks for any call or rule
// the older did not.
func (c Changes) NewAccess() bool { return len(c.NewCalls) > 0 || len(c.NewRules) > 0 }

// Compare says what changed from old to next.
func Compare(old, next Contents) Changes {
	var ch Changes
	before := map[string]string{}
	for _, f := range old.Files {
		before[f.Path] = f.SHA256
	}
	for _, f := range next.Files {
		sum, ok := before[f.Path]
		switch {
		case !ok:
			ch.Added = append(ch.Added, f.Path)
		case sum != f.SHA256:
			ch.Changed = append(ch.Changed, f.Path)
		}
		delete(before, f.Path)
	}
	for p := range before {
		ch.Removed = append(ch.Removed, p)
	}
	sort.Strings(ch.Removed)

	calls := map[string]bool{}
	for _, c := range old.Spec.Access.Calls {
		calls[c] = true
	}
	for _, c := range next.Spec.Access.Calls {
		if !calls[c] {
			ch.NewCalls = append(ch.NewCalls, c)
		}
	}
	rules := map[string]bool{}
	for _, r := range old.Spec.Access.Rules {
		rules[ruleKey(r)] = true
	}
	for _, r := range next.Spec.Access.Rules {
		if !rules[ruleKey(r)] {
			ch.NewRules = append(ch.NewRules, r)
		}
	}
	return ch
}

// ruleKey is a rule's template and its parameters in a canonical form, so
// the same parameters written in another order or spacing are the same
// rule.
func ruleKey(r model.WorkflowRule) string {
	var v any
	params := string(r.Params)
	if json.Unmarshal(r.Params, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			params = string(b)
		}
	}
	return r.Template + "\x00" + params
}
