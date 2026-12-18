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
	if _, err := workflow.Read(os.DirFS(dir)); err != nil {
		t.Fatalf("the folder without the link: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "templates", "key")); err != nil {
		t.Fatal(err)
	}
	_, err := workflow.Read(os.DirFS(dir))
	if err == nil || !strings.Contains(err.Error(), "templates/key") {
		t.Fatalf("err = %v, want the link refused", err)
	}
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

func TestCompareSaysWhichFilesChangedAndWhatNewAccessNeedsApproval(t *testing.T) {
	old, err := workflow.Read(folder())
	if err != nil {
		t.Fatal(err)
	}
	f := folder()
	f["report.py"] = &fstest.MapFile{Data: []byte("print('hello, team')\n")}
	delete(f, "templates/issue.md.j2")
	f["templates/summary.md.j2"] = &fstest.MapFile{Data: []byte("{{ summary }}\n")}
	f["workflow.yaml"] = &fstest.MapFile{Data: []byte(`task: report
triggers: [{kind: schedule}]
access:
  calls: [github__list_issues, slack__post_message]
  rules:
    - template: allow-channel
      params: {tool: slack__post_message, channel: reports}
`)}
	next, err := workflow.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	ch := workflow.Compare(old, next)
	if strings.Join(ch.Added, ",") != "templates/summary.md.j2" ||
		strings.Join(ch.Removed, ",") != "templates/issue.md.j2" ||
		strings.Join(ch.Changed, ",") != "report.py,workflow.yaml" {
		t.Errorf("files: added %v, removed %v, changed %v", ch.Added, ch.Removed, ch.Changed)
	}
	if strings.Join(ch.NewCalls, ",") != "slack__post_message" {
		t.Errorf("new calls = %v", ch.NewCalls)
	}
	if len(ch.NewRules) != 1 || ch.NewRules[0].Template != "allow-channel" {
		t.Errorf("new rules = %+v", ch.NewRules)
	}
	if !ch.NewAccess() {
		t.Error("NewAccess = false, want true")
	}
}

func TestCompareFindsNoNewAccessWhenAccessOnlyShrinks(t *testing.T) {
	old, err := workflow.Read(folder())
	if err != nil {
		t.Fatal(err)
	}
	f := folder()
	f["workflow.yaml"] = &fstest.MapFile{Data: []byte("task: report\ntriggers: [{kind: schedule}]\n")}
	next, err := workflow.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	if ch := workflow.Compare(old, next); ch.NewAccess() {
		t.Errorf("Compare = %+v, want no new access", ch)
	}
}
