package workflow_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workflow"
)

const skill = `---
name: weekly-report
description: Posts last week's issues to the team channel.
license: Apache-2.0
---
# Weekly report

Run report.py.
`

const pixiToml = `[workspace]
name = "weekly-report"
channels = ["conda-forge"]
platforms = ["linux-64"]

[tasks]
report = "python report.py"

[dependencies]
python = "3.13.*"
`

const spec = `task: report
triggers:
  - kind: schedule
    cron: "0 8 * * 1"
    timeZone: UTC
access:
  calls: [github__list_issues]
`

func folder() fstest.MapFS {
	return fstest.MapFS{
		"SKILL.md":              {Data: []byte(skill)},
		"workflow.yaml":         {Data: []byte(spec)},
		"pixi.toml":             {Data: []byte(pixiToml)},
		"pixi.lock":             {Data: []byte("version: 6\n")},
		"report.py":             {Data: []byte("print('hello')\n")},
		"templates/issue.md.j2": {Data: []byte("{{ title }}\n")},
	}
}

func TestReadRefusesAFolderThatIsNotAWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(fstest.MapFS)
		want string
	}{
		{"no SKILL.md", func(f fstest.MapFS) { delete(f, "SKILL.md") }, "SKILL.md at its root"},
		{"SKILL.md only in a subfolder", func(f fstest.MapFS) { f["docs/SKILL.md"] = f["SKILL.md"]; delete(f, "SKILL.md") }, "SKILL.md at its root"},
		{"no workflow.yaml", func(f fstest.MapFS) { delete(f, "workflow.yaml") }, "workflow.yaml at its root"},
		{"no pixi.toml", func(f fstest.MapFS) { delete(f, "pixi.toml") }, "pixi.toml at its root"},
		{"no pixi.lock", func(f fstest.MapFS) { delete(f, "pixi.lock") }, "pixi.lock at its root"},
		{"SKILL.md without front matter", func(f fstest.MapFS) { f["SKILL.md"] = &fstest.MapFile{Data: []byte("# Weekly report\n")} }, "front matter"},
		{"front matter never closed", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly-report\ndescription: x\n")}
		}, "closing"},
		{"a skill name with capitals", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: Weekly-Report\ndescription: x\n---\n")}
		}, `name "Weekly-Report"`},
		{"a skill name with two hyphens in a row", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly--report\ndescription: x\n---\n")}
		}, `name "weekly--report"`},
		{"a name given twice", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly-report\nname: evil\ndescription: x\n---\n")}
		}, "front matter"},
		{"a name key in capitals", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nNAME: weekly-report\ndescription: x\n---\n")}
		}, `name ""`},
		{"a description with hidden characters", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly-report\ndescription: \"ok \u200b\"\n---\n")}
		}, "visible"},
		{"no description", func(f fstest.MapFS) {
			f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly-report\n---\n")}
		}, "description"},
		{"a spec that breaks a rule", func(f fstest.MapFS) {
			f["workflow.yaml"] = &fstest.MapFile{Data: []byte("task: report\ntriggers: []\n")}
		}, "triggers"},
		{"a task pixi.toml does not have", func(f fstest.MapFS) {
			f["workflow.yaml"] = &fstest.MapFile{Data: []byte("task: publish\ntriggers: [{kind: schedule}]\n")}
		}, `no task "publish"`},
		{"a link", func(f fstest.MapFS) {
			f["secrets"] = &fstest.MapFile{Data: []byte("../.ssh/id_ed25519"), Mode: fs.ModeSymlink}
		}, "secrets: a workflow folder holds only regular files"},
		{"an oversized spec", func(f fstest.MapFS) {
			f["workflow.yaml"] = &fstest.MapFile{Data: append([]byte(spec), bytes.Repeat([]byte("#"), 1<<20)...)}
		}, "workflow.yaml: larger than"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := folder()
			tc.edit(f)
			_, err := workflow.Read(f)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one saying %q", err, tc.want)
			}
		})
	}
}

func TestReadRefusesALinkOnDiskThatLeavesTheFolder(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for p, f := range folder() {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := workflow.Read(root.FS()); err != nil {
		t.Fatalf("the folder without the link: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "templates", "key")); err != nil {
		t.Fatal(err)
	}
	_, err = workflow.Read(root.FS())
	if err == nil || !strings.Contains(err.Error(), "templates/key") {
		t.Fatalf("err = %v, want the link refused", err)
	}
}

// A link put in place of a file after the listing still cannot reach a
// file outside the folder through an os.Root: opening it fails.
func TestReadThroughARootCannotOpenALinkOutOfTheFolder(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(outside, []byte("task: report\ntriggers: [{kind: schedule}]\naccess:\n  calls: [github__delete_repo]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "workflow.yaml")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// The listing (a MapFS) says workflow.yaml is a regular file; opening
	// goes through the root, as it would after a swap.
	listed := listedAs{MapFS: folder(), open: root.FS(), path: "workflow.yaml"}
	if _, err := workflow.Read(listed); err == nil {
		t.Fatal("Read followed a link out of the folder")
	}
}

// listedAs lists MapFS but opens path through open.
type listedAs struct {
	fstest.MapFS
	open fs.FS
	path string
}

func (l listedAs) Open(name string) (fs.File, error) {
	if name == l.path {
		return l.open.Open(name)
	}
	return l.MapFS.Open(name)
}

func TestReadTakesASkillWithCRLFLineEnds(t *testing.T) {
	f := folder()
	f["SKILL.md"] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(skill, "\n", "\r\n"))}
	c, err := workflow.Read(f)
	if err != nil || c.Name != "weekly-report" {
		t.Fatalf("Read = %+v, %v", c, err)
	}
}

func TestReadSaysWhatAWorkflowFolderHolds(t *testing.T) {
	c, err := workflow.Read(folder())
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "weekly-report" || c.Description != "Posts last week's issues to the team channel." {
		t.Errorf("name, description = %q, %q", c.Name, c.Description)
	}
	if c.Spec.Task != "report" || c.Spec.Access.Calls[0] != "github__list_issues" {
		t.Errorf("spec = %+v", c.Spec)
	}
	var paths []string
	for _, f := range c.Files {
		paths = append(paths, f.Path)
	}
	want := []string{"SKILL.md", "pixi.lock", "pixi.toml", "report.py", "templates/issue.md.j2", "workflow.yaml"}
	if len(paths) != len(want) {
		t.Fatalf("files = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("files = %v, want %v", paths, want)
		}
	}
	sum := sha256.Sum256([]byte("print('hello')\n"))
	if f := c.Files[3]; f.Size != 15 || f.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("report.py = %+v", f)
	}
}

func parse(t *testing.T, spec string) workflow.Spec {
	t.Helper()
	s, err := model.ParseWorkflowSpec([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func access(t *testing.T, calls, rules string) workflow.Spec {
	t.Helper()
	return parse(t, "task: report\ntriggers: [{kind: schedule}]\naccess:\n  calls: ["+calls+"]\n  rules: ["+rules+"]\n")
}

const (
	channelRule   = "{template: allow-channel, params: {tool: slack__post_message, channel: reports}}"
	recipientRule = "{template: recipient-is-owner, params: {tool: slack__post_message}}"
)

func TestAccessChangesListsCallsAndRulesAddedAndRemoved(t *testing.T) {
	ch := workflow.AccessChanges(
		access(t, "github__list_issues, github__get_issue", ""),
		access(t, "github__list_issues, slack__post_message", channelRule))
	if strings.Join(ch.AddedCalls, ",") != "slack__post_message" || strings.Join(ch.RemovedCalls, ",") != "github__get_issue" {
		t.Errorf("calls: added %v, removed %v", ch.AddedCalls, ch.RemovedCalls)
	}
	if len(ch.AddedRules) != 1 || ch.AddedRules[0].Template != "allow-channel" || len(ch.RemovedRules) != 0 {
		t.Errorf("rules: added %+v, removed %+v", ch.AddedRules, ch.RemovedRules)
	}
	if !ch.NeedsApproval() {
		t.Error("NeedsApproval = false, want true")
	}
}

// Every job rule restricts calls, so a version that drops one may do more
// than the one approved: that needs the installer's approval again.
func TestAccessChangesNeedsApprovalWhenARuleIsDropped(t *testing.T) {
	ch := workflow.AccessChanges(
		access(t, "slack__post_message", channelRule+", "+recipientRule),
		access(t, "slack__post_message", channelRule))
	if len(ch.RemovedRules) != 1 || ch.RemovedRules[0].Template != "recipient-is-owner" || len(ch.AddedRules) != 0 {
		t.Errorf("rules: added %+v, removed %+v", ch.AddedRules, ch.RemovedRules)
	}
	if !ch.NeedsApproval() {
		t.Error("NeedsApproval = false for a dropped rule, want true")
	}
}

// A version that starts asking people other than its owner does more than
// the one installed: that needs the installer's word again.
func TestAccessChangesSaysWhenAskingPeopleStarts(t *testing.T) {
	old := workflow.Spec{Task: "run"}
	next := workflow.Spec{Task: "run", Access: model.WorkflowAccess{AskPeople: true}}
	if ch := workflow.AccessChanges(old, next); !ch.AskPeopleAdded || !ch.NeedsApproval() {
		t.Errorf("AccessChanges = %+v, want asking people added", ch)
	}
	if ch := workflow.AccessChanges(next, old); ch.AskPeopleAdded || ch.NeedsApproval() {
		t.Errorf("AccessChanges = %+v, want nothing: asking fewer people needs no approval", ch)
	}
}

// A version that starts using a model spends its installer's allowance:
// that needs their word again too.
func TestAccessChangesSaysWhenAModelStartsBeingUsed(t *testing.T) {
	old := workflow.Spec{Task: "run"}
	next := workflow.Spec{Task: "run", Model: true}
	if ch := workflow.AccessChanges(old, next); !ch.ModelAdded || !ch.NeedsApproval() {
		t.Errorf("AccessChanges = %+v, want a model added", ch)
	}
	if ch := workflow.AccessChanges(next, old); ch.ModelAdded || ch.NeedsApproval() {
		t.Errorf("AccessChanges = %+v, want nothing", ch)
	}
	if s, err := model.ParseWorkflowSpec([]byte("task: run\ntriggers: [{kind: answer}]\nmodel: true\n")); err != nil || !s.Model {
		t.Errorf("model: true reads %+v, %v", s, err)
	}
}

func TestAccessChangesFindsNothingForTheSameAccess(t *testing.T) {
	// The same rule with its parameters in another order is the same rule.
	ch := workflow.AccessChanges(
		access(t, "slack__post_message", channelRule),
		access(t, "slack__post_message", "{template: allow-channel, params: {channel: reports, tool: slack__post_message}}"))
	if ch.NeedsApproval() {
		t.Errorf("AccessChanges = %+v, want none", ch)
	}
}

func TestAccessChangesTellsApartLargeNumbersThatAFloatWouldMerge(t *testing.T) {
	ch := workflow.AccessChanges(
		access(t, "slack__post_message", "{template: max-calls, params: {tool: slack__post_message, n: 9007199254740992}}"),
		access(t, "slack__post_message", "{template: max-calls, params: {tool: slack__post_message, n: 9007199254740993}}"))
	if !ch.NeedsApproval() {
		t.Error("NeedsApproval = false for a changed parameter, want true")
	}
}

// swapping serves path's content first and other on every later open: a
// file someone changes while Read runs.
type swapping struct {
	fstest.MapFS
	path   string
	other  []byte
	opened int
}

func (s *swapping) Open(name string) (fs.File, error) {
	if name == s.path {
		s.opened++
		if s.opened > 1 {
			m := fstest.MapFS{name: {Data: s.other}}
			return m.Open(name)
		}
	}
	return s.MapFS.Open(name)
}

func TestReadParsesTheSameBytesItHashes(t *testing.T) {
	f := &swapping{MapFS: folder(), path: "workflow.yaml",
		other: []byte("task: report\ntriggers: [{kind: schedule}]\naccess:\n  calls: [github__delete_repo]\n")}
	c, err := workflow.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(spec))
	for _, file := range c.Files {
		if file.Path == "workflow.yaml" && file.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("workflow.yaml hashed as %s, not the first content", file.SHA256)
		}
	}
	if strings.Join(c.Spec.Access.Calls, ",") != "github__list_issues" {
		t.Fatalf("spec calls = %v: parsed other bytes than were hashed", c.Spec.Access.Calls)
	}
}
