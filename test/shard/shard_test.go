// Package shard tests scripts/test/shard.sh, which splits the Go test
// packages into CI shards of about equal time. Each test copies the script
// into a fresh module with a few packages and a timings file.
package shard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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

// newModule is a module example.com/m with a test package for each name in
// tested, a package without tests (notests) and the timings file, whose
// lines are "<import path> <seconds>".
func newModule(t *testing.T, tested []string, timings string) string {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "test", "shard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/m\n\ngo 1.24\n")
	write(t, dir, "scripts/test/shard.sh", string(script))
	write(t, dir, "test/timings/sqlite.txt", "# seconds per package\n"+timings)
	write(t, dir, "notests/n.go", "package notests\n")
	for _, name := range tested {
		write(t, dir, name+"/p.go", "package "+name+"\n")
		write(t, dir, name+"/p_test.go", "package "+name+"\n\nimport \"testing\"\n\nfunc TestIn"+name+"(t *testing.T) {}\n")
	}
	return dir
}

func shardCmd(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("sh", append([]string{filepath.Join(dir, "scripts", "test", "shard.sh")}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "JAVO_TEST_DB=sqlite", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")
	return cmd
}

// plan returns the packages of each shard (1..count), from shard.sh plan.
func plan(t *testing.T, dir string, count string) map[string][]string {
	t.Helper()
	out, err := shardCmd(dir, "plan", count, "./...").Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("shard.sh plan: %v\n%s", err, stderr)
	}
	got := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 && !(len(f) == 4 && f[2] == "-run") {
			t.Fatalf("line %q, want \"<shard> <package> [-run <regexp>]\" (all:\n%s)", line, out)
		}
		got[f[0]] = append(got[f[0]], strings.TrimPrefix(f[1], "example.com/m/"))
	}
	for _, pkgs := range got {
		sort.Strings(pkgs)
	}
	return got
}

func TestEveryTestedPackageIsInExactlyOneShard(t *testing.T) {
	tested := []string{"a", "b", "c", "d", "e", "f", "g"}
	dir := newModule(t, tested, "")
	seen := map[string]int{}
	for _, pkgs := range plan(t, dir, "3") {
		for _, p := range pkgs {
			seen[p]++
		}
	}
	for _, name := range tested {
		if seen[name] != 1 {
			t.Errorf("package %s is in %d shards, want 1", name, seen[name])
		}
	}
	if seen["notests"] != 0 {
		t.Errorf("package notests (no test files) is in %d shards, want 0", seen["notests"])
	}
}

func TestShardsAreCutByPackageTime(t *testing.T) {
	dir := newModule(t, []string{"a", "b", "c"}, "example.com/m/a 30\nexample.com/m/b 15\nexample.com/m/c 15\n")
	got := plan(t, dir, "2")
	want := map[string][]string{"1": {"a"}, "2": {"b", "c"}}
	if strings.Join(got["1"], ",") != strings.Join(want["1"], ",") || strings.Join(got["2"], ",") != strings.Join(want["2"], ",") {
		t.Fatalf("plan %v, want %v", got, want)
	}
}

func TestAPackageMissingFromTheTimingsStillRuns(t *testing.T) {
	dir := newModule(t, []string{"a", "b", "c"}, "example.com/m/a 30\n")
	got := plan(t, dir, "2")
	// a alone outweighs the two new packages together.
	if strings.Join(got["1"], ",") != "a" || strings.Join(got["2"], ",") != "b,c" {
		t.Fatalf("plan %v, want shard 1 [a], shard 2 [b c]", got)
	}
}

func TestAShardRunsOnlyItsPackagesAndReportsTheirTimes(t *testing.T) {
	dir := newModule(t, []string{"a", "b"}, "example.com/m/a 30\nexample.com/m/b 1\n")
	out, err := shardCmd(dir, "2", "2", "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("shard.sh 2 2: %v\n%s", err, out)
	}
	s := string(out)
	if !strings.Contains(s, "ok  \texample.com/m/b") || strings.Contains(s, "example.com/m/a\t") {
		t.Fatalf("shard 2 should run b only:\n%s", s)
	}
	times := s[strings.Index(s, "::group::test times"):]
	if !strings.Contains(times, "example.com/m/b ") {
		t.Fatalf("no time for example.com/m/b in the test times group:\n%s", s)
	}
}

// go test stops a test's clock while its parallel subtests run, so the
// heaviest test of a package could be listed as taking no time.
func TestATestWeighsItsParallelSubtestsToo(t *testing.T) {
	dir := newModule(t, []string{"a"}, "")
	write(t, dir, "a/sub_test.go", `package a

import (
	"testing"
	"time"
)

func TestParallelParts(t *testing.T) {
	for _, n := range []string{"x", "y"} {
		t.Run(n, func(t *testing.T) { t.Parallel(); time.Sleep(300 * time.Millisecond) })
	}
}

func TestPartsInTurn(t *testing.T) {
	for _, n := range []string{"x", "y"} {
		t.Run(n, func(t *testing.T) { time.Sleep(300 * time.Millisecond) })
	}
}
`)
	out, err := shardCmd(dir, "1", "1", "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"TestParallelParts", "TestPartsInTurn"} {
		found := regexp.MustCompile(`(?m)^example\.com/m/a `+name+` ([0-9.]+)$`).FindAllStringSubmatch(string(out), -1)
		if len(found) != 1 {
			t.Fatalf("%d times for %s, want one:\n%s", len(found), name, out)
		}
		if s, _ := strconv.ParseFloat(found[0][1], 64); s < 0.55 || s > 5 {
			t.Errorf("%s weighs %v s, want about 0.6, the time of its two subtests", name, s)
		}
	}
}

func TestAFailingTestFailsTheShard(t *testing.T) {
	dir := newModule(t, []string{"a"}, "")
	write(t, dir, "a/fail_test.go", "package a\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fatal(\"boom\") }\n")
	out, err := shardCmd(dir, "1", "1", "./...").CombinedOutput()
	if err == nil {
		t.Fatalf("shard.sh passed with a failing test:\n%s", out)
	}
	if !strings.Contains(string(out), "boom") {
		t.Fatalf("the failure is not shown:\n%s", out)
	}
}

// A go test that is killed with the shell around it (out of memory, say)
// leaves no status: the shard must not pass for want of a failure.
func TestAPartKilledBeforeItEndsFailsTheShard(t *testing.T) {
	dir := newModule(t, []string{"a", "big"}, "example.com/m/a 1\nexample.com/m/big 60\nexample.com/m/big TestAlpha 30\nexample.com/m/big TestInbig 30\n")
	write(t, dir, "big/alpha_test.go", "package big\n\nimport \"testing\"\n\nfunc TestAlpha(t *testing.T) {}\n")
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	for name, killed := range map[string]string{"the whole packages": "example.com/m/a", "one part": "^Test[A]"} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			fake := "#!/bin/sh\ncase \"$*\" in \"test \"*'" + killed + "'*) kill -9 $PPID; exit 0 ;; esac\nexec '" + realGo + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := shardCmd(dir, "1", "1", "./...")
			cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("the shard passed with a part killed:\n%s", out)
			}
			if !strings.Contains(string(out), "::error::2 of 3 go test runs ended") {
				t.Errorf("it does not say a run is missing:\n%s", out)
			}
		})
	}
}

// runShards runs every shard of count and returns each one's output and whether it passed.
func runShards(t *testing.T, dir string, count int) (outs []string, passed []bool) {
	t.Helper()
	for i := 1; i <= count; i++ {
		out, err := shardCmd(dir, strconv.Itoa(i), strconv.Itoa(count), "./...").CombinedOutput()
		outs = append(outs, string(out))
		passed = append(passed, err == nil)
	}
	return outs, passed
}

// A package that takes longer than half a shard is cut into parts, each
// running some of its top-level tests (-run): every test, example and fuzz
// target still runs exactly once, whatever its name.
func TestAHeavyPackageIsSplitAndEveryTestRunsOnce(t *testing.T) {
	names := []string{"TestAlpha", "TestBeta", "TestGamma", "TestMu", "TestZeta", "Test_under", "Test9", "TestÉté", "Test"}
	timings := "example.com/m/big 60\nexample.com/m/a 1\nexample.com/m/b 1\n" +
		"example.com/m/big TestAlpha 20\nexample.com/m/big TestBeta 10\nexample.com/m/big TestGamma 10\nexample.com/m/big TestMu 10\nexample.com/m/big TestZeta 10\n"
	dir := newModule(t, []string{"a", "b"}, timings)
	marks := t.TempDir()
	src := "package big\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"path/filepath\"\n\t\"testing\"\n)\n\n" +
		"func mark(name string) {\n\tf, _ := os.OpenFile(filepath.Join(os.Getenv(\"MARKS\"), name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)\n\tf.WriteString(\"x\")\n\tf.Close()\n}\n\n"
	for _, n := range names {
		src += "func " + n + "(t *testing.T) { mark(\"" + n + "\") }\n\n"
	}
	src += "func Example() {\n\tmark(\"Example\")\n\tfmt.Println(\"hi\")\n\t// Output: hi\n}\n\n"
	src += "func FuzzThing(f *testing.F) {\n\tf.Add(1)\n\tf.Fuzz(func(t *testing.T, n int) { mark(\"FuzzThing\") })\n}\n"
	write(t, dir, "big/big.go", "package big\n")
	write(t, dir, "big/big_test.go", src)
	t.Setenv("MARKS", marks)

	parts := 0
	for _, pkgs := range plan(t, dir, "3") {
		for _, p := range pkgs {
			if p == "big" {
				parts++
			}
		}
	}
	if parts < 2 {
		t.Fatalf("big is in %d shards, want it cut into parts", parts)
	}
	outs, passed := runShards(t, dir, 3)
	for i, ok := range passed {
		if !ok {
			t.Fatalf("shard %d failed:\n%s", i+1, outs[i])
		}
	}
	for _, n := range append(names, "Example", "FuzzThing") {
		b, err := os.ReadFile(filepath.Join(marks, n))
		if err != nil || len(b) != 1 {
			t.Errorf("%s ran %d times, want 1", n, len(b))
		}
	}
}
