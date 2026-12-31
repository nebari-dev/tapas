package appfiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

// place is a channel's volume with its agent's saved conversations, and the
// empty home of an app's pod.
type place struct {
	t            *testing.T
	volume, home string
	scratch      string
	// kept is where the app's kept folder is mounted in its home, and from
	// the folder of the volume it is; empty for a start from a fixed copy.
	kept, from string
}

func newPlace(t *testing.T) place {
	p := place{t: t, volume: t.TempDir(), home: t.TempDir(), scratch: t.TempDir()}
	p.write(".pi/agent/sessions/private.jsonl", "private words")
	p.write("chat-uploads/plan.pdf", "private file")
	p.write("projects/agent/votes/server.py", "one")
	p.write("projects/agent/votes/static/page.html", "<p>")
	p.write("projects/agent/notes.txt", "private notes")
	return p
}

func (p place) write(name, text string) {
	p.t.Helper()
	at := filepath.Join(p.volume, name)
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p place) link(target, name string) {
	p.t.Helper()
	at := filepath.Join(p.volume, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.Symlink(target, at)); err != nil {
		p.t.Fatal(err)
	}
}

func (p place) spec() Spec {
	return Spec{Volume: p.volume, Home: p.home, Scratch: p.scratch, App: "app-1", File: "projects/agent/votes/server.py", Never: []string{"projects/agent"}}
}

// start is the step as a new pod runs it, with an empty home.
func (p *place) start(s Spec) (model.AppFiles, error) {
	p.home = p.t.TempDir()
	s.Volume, s.Home = p.volume, p.home
	p.kept, p.from = "", ""
	if s.Copy == "" {
		p.kept, p.from = Kept(s.File), filepath.Join(p.volume, KeptAt(s.App, s.File))
	}
	return Give(s)
}

// at is where the app finds name of its home.
func (p place) at(name string) string {
	if rel, err := filepath.Rel(p.kept, name); p.kept != "" && err == nil && filepath.IsLocal(rel) {
		return filepath.Join(p.from, rel)
	}
	return filepath.Join(p.home, name)
}

// app writes a file as the app does.
func (p place) app(name, text string) {
	p.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(p.at(name)), 0o755), os.WriteFile(p.at(name), []byte(text), 0o644)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) mustStart(s Spec) model.AppFiles {
	p.t.Helper()
	f, err := p.start(s)
	if err != nil {
		p.t.Fatal(err)
	}
	return f
}

// has is every file and link the app sees in its home, with what it holds.
func (p place) has() map[string]string {
	p.t.Helper()
	out := map[string]string{}
	add := func(root, under string) {
		err := filepath.WalkDir(root, func(at string, d os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			} else if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, at)
			rel = filepath.Join(under, rel)
			if d.Type()&os.ModeSymlink != 0 {
				to, err := os.Readlink(at)
				out[rel] = "-> " + to
				return err
			}
			b, err := os.ReadFile(at)
			out[rel] = string(b)
			return err
		})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	add(p.home, "")
	if p.kept != "" {
		add(p.from, p.kept)
	}
	return out
}

func (p place) wantOnly(want map[string]string) {
	p.t.Helper()
	got := p.has()
	for name, text := range want {
		if got[name] != text {
			p.t.Errorf("%s is %q, want %q", name, got[name], text)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			p.t.Errorf("the app has %s", name)
		}
	}
}

func TestAnAppGetsItsFolderAndNothingElse(t *testing.T) {
	p := newPlace(t)
	if err := os.Chmod(filepath.Join(p.volume, "projects/agent/votes/server.py"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(p.volume, "projects/agent/votes/server.py"), at, at); err != nil {
		t.Fatal(err)
	}
	f := p.mustStart(p.spec())
	p.wantOnly(map[string]string{"projects/agent/votes/server.py": "one", "projects/agent/votes/static/page.html": "<p>"})
	if f.Folder != "projects/agent/votes" || len(f.Copy) != 64 {
		t.Errorf("it says %+v", f)
	}
	// Python runs a compiled file only beside a source of the same time.
	fi, err := os.Stat(p.at("projects/agent/votes/server.py"))
	if err != nil || fi.Mode().Perm() != 0o755 || !fi.ModTime().Equal(at) {
		t.Errorf("%v, %v", fi, err)
	}
	// What the app opens may be the folder itself.
	s := p.spec()
	s.File = "projects/agent/votes"
	if f := p.mustStart(s); f.Folder != "projects/agent/votes" {
		t.Errorf("a folder: %+v", f)
	}
}

// A link keeps its words, which lead nowhere in the app's own home: what it
// points to is never read.
func TestALinkOutOfTheFolderBringsNothing(t *testing.T) {
	p := newPlace(t)
	p.link("../../../.pi", "projects/agent/votes/talks")
	p.link("../../../.pi/agent/sessions/private.jsonl", "projects/agent/votes/index.html")
	p.link("server.py", "projects/agent/votes/main.py")
	p.mustStart(p.spec())
	p.wantOnly(map[string]string{
		"projects/agent/votes/server.py": "one", "projects/agent/votes/static/page.html": "<p>",
		"projects/agent/votes/talks": "-> ../../../.pi", "projects/agent/votes/index.html": "-> ../../../.pi/agent/sessions/private.jsonl",
		"projects/agent/votes/main.py": "-> server.py",
	})
	if _, err := os.Stat(p.at("projects/agent/votes/talks")); err == nil {
		t.Error("the link leads somewhere")
	}
}

func TestAFolderThatIsNotTheAppsOwnIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		make func(place)
		says string
	}{
		"a file at the top":             {"app.py", func(p place) { p.write("app.py", "x") }, "folder of its own"},
		"the top itself":                {".", nil, "folder of its own"},
		"the agent's folder":            {"projects/agent/app.py", func(p place) { p.write("projects/agent/app.py", "x") }, "folder of its own"},
		"a folder around the agent's":   {"projects/app.py", func(p place) { p.write("projects/app.py", "x") }, "folder of its own"},
		"in the uploads":                {"chat-uploads/a/app.py", func(p place) { p.write("chat-uploads/a/app.py", "x") }, "folder of its own"},
		"in a hidden folder":            {".pi/agent/app.py", func(p place) { p.write(".pi/agent/app.py", "x") }, "folder of its own"},
		"in the saved copies":           {Store + "/app-2/app.py", func(p place) { p.write(Store+"/app-2/app.py", "x") }, "folder of its own"},
		"a folder that is now a link":   {"web/app.py", func(p place) { p.link(".pi/agent", "web"); p.write(".pi/agent/app.py", "x") }, "a link"},
		"a file that is now a link":     {"projects/agent/votes/a", func(p place) { p.link("../../../.pi", "projects/agent/votes/a") }, "a link"},
		"behind a link on the way":      {"a/b/app.py", func(p place) { p.link("../.pi", "a/b"); p.write(".pi/app.py", "x") }, "a link"},
		"a folder that was moved away":  {"gone/app.py", nil, "is not there"},
		"a file that is gone":           {"projects/agent/votes/gone.py", nil, "is not there"},
		"a path out of the volume":      {"../x/app.py", nil, "folder of its own"},
		"a path from the machine's top": {"/etc/passwd", nil, "folder of its own"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t)
			if tc.make != nil {
				tc.make(p)
			}
			s := p.spec()
			s.File = tc.file
			_, err := p.start(s)
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("error %v, want %q", err, tc.says)
			}
			p.wantOnly(nil)
		})
	}
}

// The folder of another app of the channel is left out, also when it is
// inside this one's.
func TestAnotherAppsFolderIsLeftOut(t *testing.T) {
	p := newPlace(t)
	p.write("projects/agent/votes/admin/server.py", "other")
	p.write("projects/agent/votes/site/index.html", "other")
	s := p.spec()
	s.Others = []string{"projects/agent/votes/admin/server.py", "projects/agent/votes/site", "projects/agent/votes/server.py", "projects/agent/x/a.py"}
	p.mustStart(s)
	p.wantOnly(map[string]string{"projects/agent/votes/server.py": "one", "projects/agent/votes/static/page.html": "<p>"})
}

// Once it is fixed an app starts from the same files, whatever became of its
// folder.
func TestAFixedCopyStaysAsItIs(t *testing.T) {
	p := newPlace(t)
	first := p.mustStart(p.spec())
	fixed := p.spec()
	fixed.Copy = first.Copy
	folder := filepath.Join(p.volume, "projects/agent/votes")
	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"edited", func() { p.write("projects/agent/votes/server.py", "two") }},
		{"renamed", func() { _ = os.Rename(folder, folder+"-old") }},
		{"now a link", func() { p.link("../../.pi", "projects/agent/votes") }},
	} {
		tc.change()
		if got := p.mustStart(fixed); got != first {
			t.Errorf("%s: it says %+v, want %+v", tc.name, got, first)
		}
		p.wantOnly(map[string]string{"projects/agent/votes/server.py": "one", "projects/agent/votes/static/page.html": "<p>"})
	}
}

// The folder of the copies is made as a real one: an agent that put a link
// there would have its own folder covered in place of the copies.
func TestMakeStoreMakesARealFolder(t *testing.T) {
	p := newPlace(t)
	p.link("projects", Store)
	for range 2 {
		if err := MakeStore(p.volume, nil); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(filepath.Join(p.volume, Store)); err != nil || !fi.IsDir() {
			t.Fatalf("%v, %v", fi, err)
		}
	}
	if _, err := os.Stat(filepath.Join(p.volume, "projects/agent/votes/server.py")); err != nil {
		t.Error("what the link led to is gone:", err)
	}
}

func TestSaidIsReadBack(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for _, f := range []model.AppFiles{{Copy: sum, Folder: "projects/a folder"}, {NoCopy: "too much", Folder: "votes"}} {
		if got, ok := Read(Say(f) + "\n"); !ok || got != f {
			t.Errorf("read %+v, %t", got, ok)
		}
	}
	for _, s := range []string{"", "exit 1", `{"copy":"xyz","folder":"a"}`, `{"copy":"` + sum + `"}`, `{"folder":"a"}`} {
		if got, ok := Read(s); ok || got != (model.AppFiles{}) {
			t.Errorf("%q read as %+v, %t", s, got, ok)
		}
	}
}
