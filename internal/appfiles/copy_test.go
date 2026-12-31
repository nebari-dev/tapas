package appfiles

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

// A saved copy that was changed or taken away starts nothing: other files
// never take its place.
func TestAFixedCopyThatIsNotWhatWasFixedStartsNothing(t *testing.T) {
	p := newPlace(t)
	fixed := p.spec()
	fixed.Copy = p.mustSave(p.spec()).Copy
	saved := filepath.Join(p.volume, Store, "app-1", fixed.Copy+".tar")
	b, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(saved, []byte(strings.Replace(string(b), "one", "two", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.start(fixed); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("a changed copy: %v", err)
	}
	if err := os.Remove(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := p.start(fixed); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("a copy that is gone: %v", err)
	}
	p.wantOnly(nil)
	fixed.Copy = "../../../x"
	if _, err := p.start(fixed); err == nil {
		t.Error("a copy by a path started")
	}
}

// An environment that pixi makes from a lock file is not copied: its place
// is a folder of the pod, empty at every start. One without a lock file, or
// for an app that has no pixi, is copied as any folder.
func TestAnEnvironmentWithALockFileIsNotCopied(t *testing.T) {
	const env = "projects/agent/votes/.pixi/envs/default/bin/python"
	setUp := func() place {
		p := newPlace(t)
		p.write(env, "python")
		p.write("projects/agent/votes/.pixi/config.toml", "conf")
		p.write("projects/agent/votes/pixi.lock", "lock")
		return p
	}
	check := func(p place) {
		t.Helper()
		got := p.has()
		if got[env] != "" || got["projects/agent/votes/.pixi/config.toml"] != "conf" {
			t.Errorf("the app has %v", got)
		}
		to, ok := strings.CutPrefix(got["projects/agent/votes/.pixi/envs"], "-> ")
		if !ok {
			t.Fatalf("envs is %q", got["projects/agent/votes/.pixi/envs"])
		}
		if fi, err := os.Stat(to); err != nil || !fi.IsDir() || !strings.HasPrefix(to, p.scratch) {
			t.Errorf("envs leads to %q: %v", to, err)
		}
	}
	p := setUp()
	s := p.spec()
	s.Pixi = true
	f := p.mustSave(s)
	check(p)
	s.Copy = f.Copy
	p.mustStart(s)
	check(p)

	for name, change := range map[string]func(place, *Spec){
		"no lock file": func(p place, _ *Spec) {
			if err := os.Remove(filepath.Join(p.volume, "projects/agent/votes/pixi.lock")); err != nil {
				t.Fatal(err)
			}
		},
		"no pixi": func(_ place, s *Spec) { s.Pixi = false },
	} {
		p := setUp()
		s := p.spec()
		s.Pixi = true
		change(p, &s)
		p.mustSave(s)
		if got := p.has()[env]; got != "python" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// limit sets how much a copy may hold for one test.
func limit(t *testing.T, bytes int64, files int) {
	wasBytes, wasFiles := maxBytes, maxFiles
	t.Cleanup(func() { maxBytes, maxFiles = wasBytes, wasFiles })
	maxBytes, maxFiles = bytes, files
}

// A copy never fills the volume. The app itself runs with as much as it has.
func TestTooMuchIsRefusedBeforeAnythingIsCopied(t *testing.T) {
	limit(t, 512<<10, 10)
	// sparse is a file that takes no room on the disk, and would in a copy.
	sparse := func(at string) {
		if err := errors.Join(os.WriteFile(at, nil, 0o644), os.Truncate(at, 1<<20)); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		make func(place)
		says []string
	}{
		"bytes": {func(p place) { sparse(filepath.Join(p.volume, "projects/agent/votes/data.bin")) }, []string{"512 KiB", "projects/agent/votes/data.bin"}},
		"files": {func(p place) {
			for i := range 10 {
				p.write("projects/agent/votes/many/"+strconv.Itoa(i), "")
			}
		}, []string{"10 files"}},
	} {
		p := newPlace(t)
		tc.make(p)
		_, err := p.saved(p.spec())
		for _, want := range tc.says {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", name, err, want)
			}
		}
		p.wantOnly(nil)
		p.mustStart(p.spec())
	}

}

func TestANearlyFullVolumeIsNotFilled(t *testing.T) {
	was := freeOn
	t.Cleanup(func() { freeOn = was })
	freeOn = func(string) (int64, bool) { return keepFree + 1, true }
	p := newPlace(t)
	if _, err := p.saved(p.spec()); err == nil || !strings.Contains(err.Error(), "nearly full") {
		t.Errorf("error %v", err)
	}
	p.mustStart(p.spec())
}

func TestAnUnreadableFileIsNamed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	p := newPlace(t)
	p.write("projects/agent/votes/static/key.txt", "x")
	if err := os.Chmod(filepath.Join(p.volume, "projects/agent/votes/static/key.txt"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.saved(p.spec()); err == nil || !strings.Contains(err.Error(), `"projects/agent/votes/static/key.txt" cannot be read`) {
		t.Errorf("error %v", err)
	}
}

func TestTwoStartsAtOnce(t *testing.T) {
	p := newPlace(t)
	var wg sync.WaitGroup
	for range 8 {
		s := p.spec()
		s.Save = true
		s.Home = t.TempDir()
		wg.Go(func() {
			if _, err := Give(s); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

// Of an app only the copy it runs from stays, and what is kept of an app that
// is gone goes once it is a day old. What cannot be tidied stops
// nothing. An app that runs in its folder has no copy.
func TestOldCopiesGo(t *testing.T) {
	old := time.Now().Add(-25 * time.Hour)
	setUp := func() place {
		p := newPlace(t)
		for _, name := range []string{"app-2", "app-3", "app-4"} {
			p.write(Store+"/"+name+"/x.tar", "x")
		}
		for _, name := range []string{"app-2", "app-3"} {
			if err := os.Chtimes(filepath.Join(p.volume, Store, name), old, old); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	check := func(p place) {
		t.Helper()
		for name, want := range map[string]bool{"app-2": true, "app-3": false, "app-4": true} {
			if _, err := os.Stat(filepath.Join(p.volume, Store, name)); (err == nil) != want {
				t.Errorf("%s is there: %t", name, err == nil)
			}
		}
	}
	p := setUp()
	s := p.spec()
	s.Live = []string{"app-1", "app-2"}
	first := p.mustSave(s)
	p.write("projects/agent/votes/server.py", "b")
	second := p.mustSave(s)
	for _, f := range []model.AppFiles{first, second} {
		if _, err := os.Stat(filepath.Join(p.volume, Store, "app-1", f.Copy+".tar")); (err == nil) != (f == second) {
			t.Errorf("%+v is there: %t", f, err == nil)
		}
	}
	check(p)

	p.mustStart(s)
	if _, err := os.Stat(filepath.Join(p.volume, Store, "app-1")); err == nil {
		t.Error("its copy is there, and nothing starts from it")
	}

	if os.Getuid() == 0 {
		return
	}
	p = setUp()
	stuck := filepath.Join(p.volume, Store, "app-3")
	if err := errors.Join(os.Chmod(stuck, 0o555), os.Chtimes(stuck, old, old)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o755) })
	p.mustStart(p.spec())
}
