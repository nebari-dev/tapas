package workflow_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workflow"
)

// withoutSpec is a folder of the Agent Skills format with a pixi
// environment and no workflow.yaml; tasks is pixi.toml's [tasks] body.
func withoutSpec(frontMatter, tasks string) fstest.MapFS {
	f := folder()
	delete(f, "workflow.yaml")
	f["SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: weekly-report\ndescription: Posts last week's issues.\n" + frontMatter + "---\n# Weekly report\n")}
	f["pixi.toml"] = &fstest.MapFile{Data: []byte("[workspace]\nname = \"weekly-report\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n\n[tasks]\n" + tasks)}
	return f
}

// A folder with its own workflow.yaml imports as Read reads it, and the
// spec the bundle carries is that file.
func TestReadImportKeepsTheFoldersSpec(t *testing.T) {
	got, err := workflow.ReadImport(folder(), "")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := workflow.Read(folder())
	if !reflect.DeepEqual(got.Contents, want) || got.Written || string(got.SpecFile) != spec {
		t.Errorf("got %+v, written %v, spec %q", got.Contents, got.Written, got.SpecFile)
	}
}

// Without workflow.yaml, the task is SKILL.md's metadata.task, else the
// only task of pixi.toml, else the one the person picked; the spec written
// for the bundle runs it on demand, on a schedule the installer picks.
func TestReadImportWritesASpecWithoutOne(t *testing.T) {
	for _, tc := range []struct {
		name, frontMatter, tasks, picked, want string
	}{
		{"the only task", "", "report = \"python report.py\"\n", "", "report"},
		{"metadata.task", "metadata:\n  task: weekly\n", "report = \"python report.py\"\nweekly = \"python weekly.py\"\n", "", "weekly"},
		{"picked", "", "report = \"python report.py\"\nweekly = \"python weekly.py\"\n", "weekly", "weekly"},
		{"picked over metadata", "metadata:\n  task: weekly\n", "report = \"python report.py\"\nweekly = \"python weekly.py\"\n", "report", "report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := workflow.ReadImport(withoutSpec(tc.frontMatter, tc.tasks), tc.picked)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Written || got.Spec.Task != tc.want {
				t.Fatalf("written %v, task %q, want %q", got.Written, got.Spec.Task, tc.want)
			}
			back, err := model.ParseWorkflowSpec(got.SpecFile)
			if err != nil {
				t.Fatalf("the written spec does not parse: %v\n%s", err, got.SpecFile)
			}
			if !reflect.DeepEqual(back, got.Spec) || len(back.Triggers) != 1 || !reflect.DeepEqual(back.Triggers[0], model.WorkflowTrigger{Kind: model.WorkflowTriggerSchedule}) {
				t.Errorf("spec %+v", back)
			}
			if !strings.Contains(strings.Join(got.Tasks, ","), tc.want) {
				t.Errorf("tasks %v", got.Tasks)
			}
		})
	}
}

// With several tasks and nothing naming one, the import asks which: the
// error lists every task, sorted. A pick or a metadata.task that pixi.toml
// lacks is refused.
func TestReadImportAsksForTheTask(t *testing.T) {
	tasks := "weekly = \"python weekly.py\"\nreport = \"python report.py\"\n"
	_, err := workflow.ReadImport(withoutSpec("", tasks), "")
	var need *workflow.TaskNeededError
	if !errors.As(err, &need) || strings.Join(need.Tasks, ",") != "report,weekly" {
		t.Fatalf("err %v", err)
	}
	if _, err := workflow.ReadImport(withoutSpec("", tasks), "nope"); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("an unknown pick: %v", err)
	}
	if _, err := workflow.ReadImport(withoutSpec("metadata:\n  task: nope\n", tasks), ""); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("an unknown metadata.task: %v", err)
	}
	if _, err := workflow.ReadImport(withoutSpec("", ""), ""); err == nil || !strings.Contains(err.Error(), "no task") {
		t.Errorf("no tasks: %v", err)
	}
}

// What the folder needs apart from workflow.yaml stays required.
func TestReadImportStillNeedsTheRest(t *testing.T) {
	for _, p := range []string{"SKILL.md", "pixi.toml", "pixi.lock"} {
		f := withoutSpec("", "report = \"python report.py\"\n")
		delete(f, p)
		if _, err := workflow.ReadImport(f, ""); err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("without %s: %v", p, err)
		}
	}
}
