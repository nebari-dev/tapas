// Package goshard tests scripts/build/go-shard.sh, which plans how to split
// the compilation of the packages a binary needs across runners: each
// runner compiles the packages of its share into Go's build cache, and
// runner 1 then builds the binary on the caches of all of them. Each test copies the
// script into a fresh module (example.com/m, with a command cmd/app) whose
// dependencies come from a second module, example.com/dep, in the same
// folder; a package's source size stands for its compile time.
package goshard

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func write(t *testing.T, dir, path, content string) {
	t.Helper()
	p := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dep is a package of module example.com/dep: its imports (other dep
// packages) and its size in bytes of source.
type dep struct {
	imports []string
	size    int
}

// newModule is module example.com/m with cmd/app, which imports
// example.com/m/internal/core, which imports every dep package; the dep
// packages import each other as deps says.
func newModule(t *testing.T, deps map[string]dep) string {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build", "go-shard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "scripts/build/go-shard.sh", string(script))
	write(t, dir, "go.mod", "module example.com/m\n\ngo 1.24\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n")
	write(t, dir, "dep/go.mod", "module example.com/dep\n\ngo 1.24\n")
	var all []string
	for name, d := range deps {
		all = append(all, name)
		src := "package " + name + "\n"
		for _, imp := range d.imports {
			src += "import _ \"example.com/dep/" + imp + "\"\n"
		}
		// Comments make the source as large as size says.
		if pad := d.size - len(src); pad > 0 {
			src += strings.Repeat("// "+strings.Repeat("x", 76)+"\n", pad/80+1)
		}
		write(t, dir, "dep/"+name+"/p.go", src)
	}
	sort.Strings(all)
	core := "package core\n"
	for _, name := range all {
		core += "import _ \"example.com/dep/" + name + "\"\n"
	}
	write(t, dir, "internal/core/core.go", core)
	write(t, dir, "cmd/app/main.go", "package main\n\nimport _ \"example.com/m/internal/core\"\n\nfunc main() {}\n")
	return dir
}

// shardCmd runs go-shard.sh in dir with a one-core runner and no hand-off
// time between runners, unless env says otherwise.
func shardCmd(dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command("sh", append([]string{filepath.Join(dir, "scripts", "build", "go-shard.sh")}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GO_SHARD_CORES=1", "GO_SHARD_HANDOFF_MS=0")
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

// plan returns the packages go-shard.sh plan names for each shard to build
// what internal/core needs (no standard library package), without the
// example.com/ prefix and dep/.
func plan(t *testing.T, dir string, count string, env ...string) map[string][]string {
	t.Helper()
	return planFor(t, dir, "./internal/core", count, env...)
}

// planFor is plan for the packages pkg needs, standard library left out.
func planFor(t *testing.T, dir, pkg, count string, env ...string) map[string][]string {
	t.Helper()
	out, err := shardCmd(dir, env, "plan", count, pkg).Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go-shard.sh plan: %v\n%s", err, stderr)
	}
	got := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			t.Fatalf("line %q, want \"<shard> <package>\" (all:\n%s)", line, out)
		}
		if !strings.Contains(f[1], ".") {
			continue // the standard library
		}
		got[f[0]] = append(got[f[0]], strings.TrimPrefix(strings.TrimPrefix(f[1], "example.com/"), "dep/"))
	}
	for _, pkgs := range got {
		sort.Strings(pkgs)
	}
	return got
}

func shardOf(t *testing.T, got map[string][]string, pkg string) string {
	t.Helper()
	var in []string
	for s, pkgs := range got {
		for _, p := range pkgs {
			if p == pkg {
				in = append(in, s)
			}
		}
	}
	if len(in) != 1 {
		t.Fatalf("package %s is planned in shards %v, want exactly one (plan %v)", pkg, in, got)
	}
	return in[0]
}

func TestHeavyPackagesGoToDifferentShards(t *testing.T) {
	dir := newModule(t, map[string]dep{
		"big1":   {size: 400_000},
		"big2":   {size: 400_000},
		"small1": {size: 100},
		"small2": {size: 100},
	})
	got := plan(t, dir, "2")
	if shardOf(t, got, "big1") == shardOf(t, got, "big2") {
		t.Fatalf("big1 and big2 are in one shard: %v", got)
	}
}

func TestAPackageAndItsImportsAreOneShardsWork(t *testing.T) {
	// top imports mid, which imports big: building top builds all three, so
	// the plan names top only, and puts the other big package elsewhere.
	dir := newModule(t, map[string]dep{
		"big":   {size: 400_000},
		"mid":   {imports: []string{"big"}, size: 100},
		"top":   {imports: []string{"mid"}, size: 100},
		"other": {size: 400_000},
	})
	got := plan(t, dir, "2")
	for _, inner := range []string{"big", "mid"} {
		for s, pkgs := range got {
			for _, p := range pkgs {
				if p == inner {
					t.Errorf("%s is named in shard %s, but top (which imports it) already builds it: %v", inner, s, got)
				}
			}
		}
	}
	if shardOf(t, got, "top") == shardOf(t, got, "other") {
		t.Fatalf("top and other are in one shard: %v", got)
	}
}

func TestTheCommandIsLeftToTheFinalBuild(t *testing.T) {
	// go build of a command writes the binary: runner 1 builds it, with
	// its version, once the caches are merged.
	dir := newModule(t, map[string]dep{"a": {size: 100}, "b": {size: 100}})
	got := planFor(t, dir, "./cmd/app", "1")
	for s, pkgs := range got {
		for _, p := range pkgs {
			if p == "m/cmd/app" {
				t.Errorf("shard %s builds the command cmd/app", s)
			}
		}
	}
	// The main module's other packages are shared out like any other.
	if shardOf(t, got, "m/internal/core") != "1" {
		t.Errorf("internal/core is not planned on the only shard: %v", got)
	}
}

func TestOneShardBuildsEverything(t *testing.T) {
	dir := newModule(t, map[string]dep{"a": {size: 400_000}, "b": {size: 400_000}})
	got := plan(t, dir, "1")
	if len(got) != 1 || len(got["1"]) == 0 {
		t.Fatalf("plan %v, want everything on shard 1", got)
	}
}

func TestHandOffTimeKeepsSmallWorkOnTheFinalShard(t *testing.T) {
	// Splitting saves a second or so; handing a cache to shard 1 costs
	// ten, so the planner keeps all of it on shard 1.
	dir := newModule(t, map[string]dep{"a": {size: 400_000}, "b": {size: 400_000}})
	got := plan(t, dir, "2", "GO_SHARD_HANDOFF_MS=10000")
	if len(got) != 1 || len(got["1"]) == 0 {
		t.Fatalf("plan %v, want everything on shard 1", got)
	}
}

func TestEveryRunPlansTheSame(t *testing.T) {
	deps := map[string]dep{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		deps[n] = dep{size: 50_000}
	}
	dir := newModule(t, deps)
	first := plan(t, dir, "3")
	for i := 0; i < 3; i++ {
		again := plan(t, dir, "3")
		for s := range first {
			if strings.Join(first[s], ",") != strings.Join(again[s], ",") {
				t.Fatalf("plans differ between runs: %v and %v", first, again)
			}
		}
	}
}

// export is the file in cache that go list -export names for package pkg
// of the module in dir, relative to cache.
func export(t *testing.T, dir, cache, pkg string) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-export", "-f", "{{.Export}}", pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOCACHE="+cache)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -export %s: %v", pkg, err)
	}
	rel, err := filepath.Rel(cache, strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

func TestARunnerHandsOverOnlyWhatRunnerOneLacks(t *testing.T) {
	// big1 and big2 go to different runners; both import base, which
	// runner 1 then compiles too.
	dir := newModule(t, map[string]dep{
		"base": {size: 100},
		"big1": {imports: []string{"base"}, size: 400_000},
		"big2": {imports: []string{"base"}, size: 400_000},
	})
	out, err := shardCmd(dir, nil, "plan", "2", "./internal/core").Output()
	if err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(t.TempDir(), "plan")
	if err := os.WriteFile(planFile, out, 0o644); err != nil {
		t.Fatal(err)
	}
	var roots2 []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.Fields(line); f[0] == "2" {
			roots2 = append(roots2, f[1])
		}
	}
	cache := t.TempDir()
	build := exec.Command("go", append([]string{"build"}, roots2...)...)
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOCACHE="+cache)
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build %v: %v\n%s", roots2, err, b)
	}
	files, err := shardCmd(dir, []string{"GOCACHE=" + cache}, "handoff", "2", planFile).Output()
	if err != nil {
		t.Fatalf("go-shard.sh handoff: %v", err)
	}
	got := map[string]bool{}
	for _, f := range strings.Fields(string(files)) {
		got[f] = true
	}
	// The package only runner 2 compiles is handed over, with its action entry.
	big := shardOf(t, plan(t, dir, "2"), "big1")
	only2 := "example.com/dep/big2"
	if big == "2" {
		only2 = "example.com/dep/big1"
	}
	if f := export(t, dir, cache, only2); !got[f] {
		t.Errorf("%s's compiled package %s is not handed over: %v", only2, f, got)
	}
	if f := export(t, dir, cache, "example.com/dep/base"); got[f] {
		t.Errorf("base's compiled package %s is handed over, but runner 1 compiles base itself", f)
	}
	actions := 0
	for f := range got {
		if strings.HasSuffix(f, "-a") {
			actions++
		}
	}
	if actions == 0 {
		t.Errorf("no action entries (-a) handed over: %v", got)
	}
}
