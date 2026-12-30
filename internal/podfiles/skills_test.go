package podfiles

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

// The operator's skills travel in the copy step's environment and land
// beside the shipped ones: a new one is added, one of a shipped name takes
// its SKILL.md's place and keeps its other files, and an empty one takes the
// shipped skill away.
func TestTheOperatorsSkillsLandInThePodFiles(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "files")
	for name, text := range map[string]string{"skills/film/SKILL.md": "shipped", "skills/film/kit/a.js": "a", "skills/gone/SKILL.md": "shipped"} {
		p := filepath.Join(from, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var s workload.Spec
	Add(&s, podspec.Image{Ref: "example.com/platform:1"})
	AddSkills(&s, map[string]string{"film": "ours", "gone": "", "house-style": "new"})
	encoded := ""
	for _, u := range s.Steps {
		if v := u.EnvValue(SkillsEnv); u.Name == CopyContainer {
			encoded = v
		} else if v != "" {
			t.Errorf("step %s has the skills too", u.Name)
		}
	}
	if err := Copy(from, to); err != nil {
		t.Fatal(err)
	}
	if err := WriteSkills(encoded, to); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"film/SKILL.md": "ours", "film/kit/a.js": "a", "house-style/SKILL.md": "new"} {
		got, err := os.ReadFile(filepath.Join(to, "skills", name))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q %v, want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(to, "skills", "gone")); !os.IsNotExist(err) {
		t.Errorf("the skill turned off is still there: %v", err)
	}
}

func TestNoSkillsOfTheOperatorChangeNothing(t *testing.T) {
	var s workload.Spec
	Add(&s, podspec.Image{Ref: "example.com/platform:1"})
	AddSkills(&s, nil)
	for _, u := range s.Steps {
		if u.EnvValue(SkillsEnv) != "" {
			t.Errorf("step %s has %s", u.Name, SkillsEnv)
		}
	}
	if err := WriteSkills("", t.TempDir()); err != nil {
		t.Error(err)
	}
	if err := WriteSkills("%", t.TempDir()); err == nil || !strings.Contains(err.Error(), SkillsEnv) {
		t.Errorf("a broken value: %v, want an error that names %s", err, SkillsEnv)
	}
}

// A name that is the skills folder itself, or outside it, removes nothing.
func TestAnOperatorsSkillNeedsAName(t *testing.T) {
	to := t.TempDir()
	shipped := filepath.Join(to, "skills", "film", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(shipped), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shipped, []byte("shipped"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "./", "film/..", "..", "../film"} {
		text, err := json.Marshal(map[string]string{name: ""})
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteSkills(base64.StdEncoding.EncodeToString(text), to); err == nil {
			t.Errorf("%q was taken as a skill's name", name)
		}
		if _, err := os.Stat(shipped); err != nil {
			t.Fatalf("%q removed the shipped skills: %v", name, err)
		}
	}
}
