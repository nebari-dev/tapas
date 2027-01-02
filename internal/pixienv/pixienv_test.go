package pixienv

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

var files = model.EnvironmentFiles{Manifest: "[workspace]\nname = \"sales\"\nplatforms = [\"linux-64\"]\n", Lock: "version: 6\nenvironments: {}\n"}

func appPod() *workload.Spec {
	s := workload.Spec{Main: workload.Unit{Name: workload.MainUnit, Image: "example.com/app:1", Env: []workload.Env{
		{Name: "HOME", Value: podspec.HomeDir}, {Name: "JAVO_USER", Value: "alice"},
	}}}
	s.Main.Mounts = []workload.Mount{
		{Volume: podspec.HomeVolume, Path: podspec.HomeDir, SubPath: "alice"},
		{Volume: "src", Path: "/srv/src"},
	}
	return &s
}

func installStep(t *testing.T, spec *workload.Spec) *workload.Unit {
	t.Helper()
	for i := range spec.Steps {
		if spec.Steps[i].Name == InstallContainer {
			return &spec.Steps[i]
		}
	}
	t.Fatalf("no install step: %+v", spec.Steps)
	return nil
}

// standIns is the folder of the stand-ins for pixi and flock, with the one
// for the platform's binary beside it. Every machine runs the same files,
// which find the machine they run on in MACHINE: macOS checks each new
// program file the first time it runs, one at a time for the whole
// computer, so a set per test waits there.
var standIns string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "javo-pixienv-test")
	if err != nil {
		panic(err)
	}
	standIns = filepath.Join(dir, "bin")
	for name, body := range map[string]string{
		"bin/pixi": `#!/bin/sh
case "$1" in
install) [ "$2" = --frozen ] || exit 9
  echo "$PWD" >> "$MACHINE/calls"
  echo "${RUST_LOG:-}" >> "$MACHINE/calls.log"
  echo "${SSL_CERT_FILE:-}" >> "$MACHINE/calls.ssl"
  echo "${RATTLER_AUTH_FILE:-}" >> "$MACHINE/calls.auth"
  # A folder with a file "fail" fails the install, printing that file.
  [ ! -e fail ] || { cat fail >&2; exit 3; }
  mkdir -p .pixi/envs/default/bin
  for b in $(sed -n 's/^# bin //p' pixi.toml); do printf '#!/bin/sh\n' > ".pixi/envs/default/bin/$b"; chmod +x ".pixi/envs/default/bin/$b"; done ;;
shell-hook) echo "${RATTLER_AUTH_FILE:-}" >> "$MACHINE/calls.hookauth"
  echo "export PATH=\"$PWD/.pixi/envs/default/bin:/usr/bin\""; echo "export CONDA_PREFIX=$PWD/.pixi/envs/default"
  # conda-forge's openssl activation points SSL_CERT_FILE at its own bundle.
  ! grep -q '^# openssl' pixi.toml || echo "export SSL_CERT_FILE=$PWD/.pixi/envs/default/ssl/cacert.pem" ;;
*) exit 8 ;;
esac
`,
		"bin/flock": "#!/bin/sh\nshift\nexec \"$@\"\n",
		// It records what it was asked to clear and whether pixi had
		// installed by then.
		model.ProductName: "#!/bin/sh\necho \"$* $(test -d \"$2/bin\" && echo installed)\" >> \"$MACHINE/tool-calls\"\n",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// machine is the install step run on this machine: the pod's paths are
// folders of a temporary directory, and pixi and flock are stand-ins. pixi
// records each install (its folder) in calls, makes the prefix and prints a
// shell hook; flock runs its command.
type machine struct {
	t                         *testing.T
	root, home, envDir, files string
	node                      string
	repo                      string
	calls                     string
	// trust is where the trust bundle's folder is, and sslPreset the
	// SSL_CERT_FILE the install step starts with ("" for none).
	trust, sslPreset string
}

func newMachine(t *testing.T) *machine {
	m := &machine{t: t, root: t.TempDir()}
	m.home, m.envDir, m.files, m.repo = filepath.Join(m.root, "home"), filepath.Join(m.root, "env"), filepath.Join(m.root, "files"), filepath.Join(m.root, "repo")
	m.calls = filepath.Join(m.root, "calls")
	m.node = filepath.Join(m.root, "node")
	m.trust = filepath.Join(m.root, "trust")
	for _, d := range []string{m.home, m.envDir, m.repo} {
		m.must(os.MkdirAll(d, 0o755))
	}
	// The platform's binary, which the tools step copies next to the
	// activation.
	m.must(os.Symlink(filepath.Join(filepath.Dir(standIns), model.ProductName), filepath.Join(m.envDir, model.ProductName)))
	m.bundle("streamlit", "streamlit-lock")
	return m
}

// env is what a step of the machine runs with, before the step's own: the
// stand-ins first on its PATH, and where they keep their records.
func (m *machine) env() []string {
	return []string{"PATH=" + standIns + ":/usr/bin:/bin:/sbin", "TMPDIR=" + m.root, "MACHINE=" + m.root}
}

func (m *machine) must(err error) {
	m.t.Helper()
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) write(p, body string, mode os.FileMode) {
	m.t.Helper()
	m.must(os.MkdirAll(filepath.Dir(p), 0o755))
	m.must(os.WriteFile(p, []byte(body), mode))
}

// bundle writes a bundled environment of the pod files.
func (m *machine) bundle(name, lock string) {
	m.write(filepath.Join(m.files, "envs", name, "pixi.toml"), "[workspace]\n", 0o644)
	m.write(filepath.Join(m.files, "envs", name, "pixi.lock"), lock, 0o644)
}

// run applies src to a pod, runs its install step here and returns the
// installed folder the activation file points to.
func (m *machine) run(src Source) string {
	m.t.Helper()
	out, err := m.step(src)
	if err != nil {
		m.t.Fatalf("install step: %v\n%s", err, out)
	}
	act, err := os.ReadFile(filepath.Join(m.envDir, "activate.sh"))
	if err != nil {
		m.t.Fatalf("no activation file: %v\n%s", err, out)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(act)), "\n")
	if !strings.HasPrefix(line, ". ") || !strings.HasSuffix(line, "/activate.sh") {
		m.t.Fatalf("activation file: %q", act)
	}
	return filepath.Dir(strings.TrimPrefix(line, ". "))
}

// step applies src to a pod and runs its install step here; the step's
// termination message goes to m.root/termination-log.
func (m *machine) step(src Source) ([]byte, error) {
	return m.stepWith(src, Options{})
}

// stepWith is step with the options o; the node's environments folder is
// m.node.
func (m *machine) stepWith(src Source, o Options) ([]byte, error) {
	m.t.Helper()
	spec := appPod()
	m.must(AddWith(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, src, o))
	step := installStep(m.t, spec)
	paths := strings.NewReplacer(podspec.HomeDir, m.home, Dir, m.envDir, NodeEnvsRoot, m.node, podfiles.Dir, m.files, "/srv/src/current", m.repo, TrustDir, m.trust)
	cmd := exec.Command(step.Command[0], step.Command[1:]...)
	cmd.Env = append(m.env(), "JAVO_TERMINATION_LOG="+filepath.Join(m.root, "termination-log"))
	if m.sslPreset != "" {
		cmd.Env = append(cmd.Env, "SSL_CERT_FILE="+m.sslPreset)
	}
	for _, e := range step.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+paths.Replace(e.Value))
	}
	return cmd.CombinedOutput()
}

func (m *machine) installs() []string {
	b, err := os.ReadFile(m.calls)
	if os.IsNotExist(err) {
		return nil
	}
	m.must(err)
	return strings.Fields(string(b))
}

func (m *machine) read(p string) string {
	b, err := os.ReadFile(p)
	m.must(err)
	return string(b)
}

// An environment installs into the home under the hash of its files, with
// its activation, and the marker written last; the next start (of this app or
// any other with the same files) reuses it without installing again.
func TestAnEnvironmentInstallsOnceIntoTheHomeAndIsReused(t *testing.T) {
	m := newMachine(t)
	dir := m.run(Source{Default: "streamlit"})
	if filepath.Dir(dir) != filepath.Join(m.home, ".javo", "envs") || len(filepath.Base(dir)) != 64 {
		t.Fatalf("installed at %s, want ~/.javo/envs/<sha256>", dir)
	}
	if got := m.installs(); len(got) != 1 || got[0] != dir {
		t.Fatalf("pixi install ran in %v, want once in %s", got, dir)
	}
	if m.read(filepath.Join(dir, "pixi.lock")) != "streamlit-lock" {
		t.Fatal("the bundled lockfile was not what was installed")
	}
	for _, f := range []string{".ready", "activate.sh"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if !strings.Contains(m.read(filepath.Join(dir, "activate.sh")), dir+"/.pixi/envs/default/bin:$PATH") {
		t.Fatalf("the activation does not put the environment first on the pod's own PATH:\n%s", m.read(filepath.Join(dir, "activate.sh")))
	}
	tool, err := os.ReadFile(filepath.Join(m.root, "tool-calls"))
	if err != nil || strings.TrimSpace(string(tool)) != "clear-execstack "+dir+"/.pixi/envs/default installed" {
		t.Fatalf("the installed libraries were not cleared of executable-stack requests: %q, %v", tool, err)
	}
	if again := m.run(Source{Default: "streamlit"}); again != dir || len(m.installs()) != 1 {
		t.Fatalf("second start: %s, installs %v; want the same folder, no new install", again, m.installs())
	}
	m.bundle("panel", "panel-lock")
	if other := m.run(Source{Default: "panel"}); other == dir || len(m.installs()) != 2 {
		t.Fatalf("another lockfile went to %s (installs %v)", other, m.installs())
	}
}

// A folder left by an install that crashed has no marker: it is installed
// again from scratch, never used.
func TestAHalfInstalledEnvironmentIsInstalledAgain(t *testing.T) {
	m := newMachine(t)
	dir := m.run(Source{Default: "streamlit"})
	m.must(os.Remove(filepath.Join(dir, ".ready")))
	m.write(filepath.Join(dir, "leftover"), "x", 0o644)
	if again := m.run(Source{Default: "streamlit"}); again != dir {
		t.Fatalf("reinstalled at %s, want %s", again, dir)
	}
	if len(m.installs()) != 2 {
		t.Fatalf("installs %v, want a second one", m.installs())
	}
	if _, err := os.Stat(filepath.Join(dir, "leftover")); !os.IsNotExist(err) {
		t.Fatal("the half-installed folder was reused, not cleared")
	}
}

// A failed install leaves no marker and fails the step.
func TestAFailedInstallIsNotMarkedReady(t *testing.T) {
	m := newMachine(t)
	m.write(filepath.Join(m.files, "envs", "streamlit", "fail"), "", 0o644)
	spec := appPod()
	m.must(Add(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Default: "streamlit"}))
	step := installStep(t, spec)
	paths := strings.NewReplacer(podspec.HomeDir, m.home, Dir, m.envDir, podfiles.Dir, m.files)
	cmd := exec.Command(step.Command[0], step.Command[1:]...)
	cmd.Env = m.env()
	for _, e := range step.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+paths.Replace(e.Value))
	}
	if err := cmd.Run(); err == nil {
		t.Fatal("a failed pixi install did not fail the step")
	}
	ready, _ := filepath.Glob(filepath.Join(m.home, ".javo", "envs", "*", ".ready"))
	if len(ready) != 0 {
		t.Fatalf("marked ready: %v", ready)
	}
}

// Precedence: a picked environment, else the repository's pixi.toml and
// pixi.lock, else the template's.
func TestAFailedInstallOfASpareEnvironmentTidiesUp(t *testing.T) {
	m := newMachine(t)
	m.bundle("render", "render-lock")
	m.write(filepath.Join(m.files, "spare-env.sh"), `echo "$@" >> "$MACHINE/tidied"`, 0o755)
	src := Source{Default: "render", Spare: true}
	m.write(filepath.Join(m.files, "envs", "render", "fail"), "Error: no space left on device\n", 0o644)
	if out, err := m.step(src); err == nil {
		t.Fatalf("the install did not fail:\n%s", out)
	}
	if got := m.read(filepath.Join(m.root, "tidied")); !strings.HasPrefix(got, "tidy "+filepath.Join(m.home, HomeFolder, "envs")+"/") {
		t.Fatalf("tidied %q", got)
	}
	m.must(os.Remove(filepath.Join(m.root, "tidied")))
	m.must(os.Remove(filepath.Join(m.files, "envs", "render", "fail")))
	m.run(src)
	if _, err := os.Stat(filepath.Join(m.root, "tidied")); err == nil {
		t.Fatal("tidied before the run")
	}
}

func TestAPickBeatsTheRepositoryWhichBeatsTheTemplate(t *testing.T) {
	m := newMachine(t)
	repo := Source{Default: "streamlit", RepoDir: "/srv/src/current"}
	if got := m.read(filepath.Join(m.run(repo), "pixi.lock")); got != "streamlit-lock" {
		t.Fatalf("a repository without a lockfile installed %q, want the template's", got)
	}
	m.write(filepath.Join(m.repo, "pixi.toml"), "[workspace]\n", 0o644)
	m.write(filepath.Join(m.repo, "pixi.lock"), "repo-lock", 0o644)
	if got := m.read(filepath.Join(m.run(repo), "pixi.lock")); got != "repo-lock" {
		t.Fatalf("installed %q, want the repository's lockfile", got)
	}
	picked := Source{Files: &files, Default: "streamlit", RepoDir: "/srv/src/current"}
	dir := m.run(picked)
	if m.read(filepath.Join(dir, "pixi.lock")) != files.Lock || m.read(filepath.Join(dir, "pixi.toml")) != files.Manifest {
		t.Fatal("the picked environment was not what was installed")
	}
}

// The step sees the home exactly as the app does (a preview's scratch home
// stays scratch), and the app sees the activation file.
func TestTheStepMountsTheAppsHome(t *testing.T) {
	spec := appPod()
	spec.Main.Mounts[0].Volume = podspec.HomeScratchVolume
	if err := Add(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Default: "streamlit"}); err != nil {
		t.Fatal(err)
	}
	home := false
	for _, mt := range installStep(t, spec).Mounts {
		home = home || (mt.Path == podspec.HomeDir && mt.Volume == podspec.HomeScratchVolume && mt.SubPath == "alice")
	}
	sees := false
	for _, mt := range spec.Main.Mounts {
		sees = sees || mt.Path == Dir
	}
	if !home || !sees {
		t.Fatalf("step mounts the app's home: %v, app sees %s: %v", home, Dir, sees)
	}
}

// The platform's binary reaches the install step through the activation
// folder, copied by a step that runs the platform's image first.
func TestTheToolsStepCopiesThePlatformsBinaryFirst(t *testing.T) {
	spec := appPod()
	if err := Add(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Default: "streamlit"}); err != nil {
		t.Fatal(err)
	}
	if n := len(spec.Steps); n != 2 || spec.Steps[0].Name != ToolsContainer || spec.Steps[1].Name != InstallContainer {
		t.Fatalf("init containers: %+v", spec.Steps)
	}
	tools := spec.Steps[0]
	if tools.Image != "example.com/javo:1" || !strings.HasSuffix(strings.Join(tools.Args, " "), "--to "+Dir+"/"+model.ProductName) {
		t.Fatalf("tools step: %s %v %v", tools.Image, tools.Command, tools.Args)
	}
}

// A private platform image brings its pull secrets to the pod.
func TestTheToolsStepPullsAPrivateImage(t *testing.T) {
	spec := appPod()
	if err := Add(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1", PullSecrets: []string{"ghcr"}}, Source{Default: "streamlit"}); err != nil {
		t.Fatal(err)
	}
	if len(spec.PullSecrets) != 1 || spec.PullSecrets[0] != "ghcr" {
		t.Fatalf("pull secrets: %v", spec.PullSecrets)
	}
}

func TestNothingToInstallAddsNothing(t *testing.T) {
	spec := appPod()
	if err := Add(spec, "", podspec.Image{Ref: "example.com/javo:1"}, Source{RepoDir: "/srv/src/current"}); err != nil || len(spec.Steps) != 0 {
		t.Fatalf("a repository alone, on a template with no environment: %v, %+v", err, spec.Steps)
	}
}

func TestAnEnvironmentTooLargeForThePodIsRefused(t *testing.T) {
	big := model.EnvironmentFiles{Manifest: "x", Lock: randomText(MaxEncoded * 2)}
	if err := Add(appPod(), "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Files: &big}); err == nil {
		t.Fatal("a lockfile larger than a pod may carry was accepted")
	}
	if err := Add(appPod(), "", podspec.Image{Ref: "example.com/javo:1"}, Source{Files: &files}); err == nil {
		t.Fatal("an environment was accepted with no image to install it")
	}
}

// randomText does not compress, so its encoded size is about its length.
func randomText(n int) string {
	b := make([]byte, n)
	x := uint32(2463534242)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = 'a' + byte(x%26)
	}
	return string(b)
}

// withBins is files whose environment provides the named programs (the
// stand-in pixi makes them).
func withBins(bins ...string) *model.EnvironmentFiles {
	f := files
	for _, b := range bins {
		f.Manifest += "# bin " + b + "\n"
	}
	return &f
}

// On a template that serves kernels, a picked environment is installed
// beside the template's, which still runs the server; the platform's binary
// then offers the picked one's kernels to Jupyter, and terminals can enter it
// by name.
func TestAPickedEnvironmentBesideTheTemplatesIsOfferedAsKernels(t *testing.T) {
	m := newMachine(t)
	m.bundle("jupyterlab", "lab-lock")
	src := Source{Files: withBins("python"), Default: "jupyterlab", Name: "smoke-pushed", From: "Nebi", Beside: true}
	server := m.run(src)
	if m.read(filepath.Join(server, "pixi.lock")) != "lab-lock" {
		t.Fatal("the server does not run in the template's environment")
	}
	if len(m.installs()) != 2 {
		t.Fatalf("installs %v, want the template's and the picked one", m.installs())
	}
	picked := m.installs()[1]
	if m.read(filepath.Join(picked, "pixi.lock")) != files.Lock {
		t.Fatal("the picked environment was not installed")
	}
	want := "env-kernels --prefix " + picked + "/.pixi/envs/default --activate " + picked + "/activate.sh --name smoke-pushed --to " + m.envDir + "/jupyter"
	if !strings.Contains(m.read(filepath.Join(m.root, "tool-calls")), want) {
		t.Fatalf("kernels not offered; tool calls:\n%s\nwant %q", m.read(filepath.Join(m.root, "tool-calls")), want)
	}
	if !strings.Contains(m.read(filepath.Join(m.envDir, ActivateFile)), `JUPYTER_PATH="`+m.envDir+"/jupyter") {
		t.Fatalf("the server does not look for the kernels:\n%s", m.read(filepath.Join(m.envDir, ActivateFile)))
	}
	if got := strings.TrimSpace(m.read(filepath.Join(m.envDir, "envs", "smoke-pushed"))); got != ". "+picked+"/activate.sh" {
		t.Fatalf("named environment: %q", got)
	}
}

// A picked environment that replaces the template's must bring the program
// the template starts: without it the step fails with a plain reason in its
// termination message, instead of the app crashing on a shell error.
func TestAPickedEnvironmentWithoutTheProgramFailsThePlainWay(t *testing.T) {
	m := newMachine(t)
	out, err := m.step(Source{Files: withBins("python"), Default: "streamlit", Name: "smoke-pushed", From: "Nebi", Program: "streamlit"})
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != ExitProgramMissing {
		t.Fatalf("step: %v, want exit %d\n%s", err, ExitProgramMissing, out)
	}
	want := "The environment smoke-pushed has no streamlit. Add streamlit to it in Nebi, or pick another environment."
	if got := m.read(filepath.Join(m.root, "termination-log")); got != want {
		t.Fatalf("termination message %q, want %q", got, want)
	}
	if dir := m.run(Source{Files: withBins("python", "streamlit"), Default: "streamlit", Name: "smoke-pushed", From: "Nebi", Program: "streamlit"}); m.read(filepath.Join(dir, "pixi.lock")) != files.Lock {
		t.Fatal("an environment with the program did not start")
	}
}

// A repository's lockfile is checked the same way, with words for it.
func TestARepositoryLockfileWithoutTheProgramFailsThePlainWay(t *testing.T) {
	m := newMachine(t)
	m.write(filepath.Join(m.repo, "pixi.toml"), "[workspace]\n", 0o644)
	m.write(filepath.Join(m.repo, "pixi.lock"), "repo-lock", 0o644)
	if _, err := m.step(Source{Default: "streamlit", RepoDir: "/srv/src/current", Program: "streamlit"}); err == nil {
		t.Fatal("a repository lockfile without the program started")
	}
	want := "The repository's pixi.lock has no streamlit. Add streamlit to it, or remove pixi.toml and pixi.lock from the repository."
	if got := m.read(filepath.Join(m.root, "termination-log")); got != want {
		t.Fatalf("termination message %q, want %q", got, want)
	}
}

// Without a terminal pixi prints two lines for a whole install; the step
// asks it for a line per package (conda downloads and PyPI wheels), so the
// app's start-up log shows the install moving.
func TestTheInstallLogsEachPackage(t *testing.T) {
	m := newMachine(t)
	m.run(Source{Default: "streamlit"})
	got := strings.TrimSpace(m.read(m.calls + ".log"))
	for _, want := range []string{"info", "rattler_cache=debug", "uv_installer=debug", "uv_distribution=debug"} {
		if !strings.Contains(","+got+",", ","+want+",") {
			t.Fatalf("pixi install ran with RUST_LOG %q, want it to include %s", got, want)
		}
	}
}

// The tools step only copies the javo binary into its volume, so its root is
// read-only; the install step runs pixi, which writes caches, and keeps a
// writable one.
func TestToolsStepHasAReadOnlyRoot(t *testing.T) {
	spec := appPod()
	if err := Add(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Default: "streamlit"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range spec.Steps {
		if c.ReadOnlyRoot != (c.Name == ToolsContainer) {
			t.Errorf("%s: read-only root %v", c.Name, c.ReadOnlyRoot)
		}
	}
}

func envOf(u *workload.Unit, name string) (string, bool) {
	for _, e := range u.Env {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

// With no options the pod is what it was before options existed: the
// environments and pixi's cache live in the home, and the node is not used.
func TestZeroOptionsChangeNothing(t *testing.T) {
	// The app's mounts before the install: its home and the source.
	appMounts := []workload.Mount{
		{Volume: podspec.HomeVolume, Path: podspec.HomeDir, SubPath: "alice"},
		{Volume: "src", Path: "/srv/src"},
		{Volume: Volume, Path: Dir, ReadOnly: true},
	}
	for _, tc := range []struct {
		name string
		src  Source
	}{
		{"the template's default", Source{Default: "streamlit"}},
		{"a picked environment", Source{Files: &files}},
		{"a picked environment beside the template's", Source{Files: &files, Default: "jupyterlab", Name: "x", Beside: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := appPod()
			if err := AddWith(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, tc.src, Options{}); err != nil {
				t.Fatal(err)
			}
			for _, v := range spec.Volumes {
				if v.Name == EnvsVolume {
					t.Fatalf("volume %q added with no options: %+v", EnvsVolume, spec.Volumes)
				}
			}
			step := installStep(t, spec)
			for name, want := range map[string]string{
				"JAVO_ENV_ROOT":  podspec.HomeDir + "/" + HomeFolder + "/envs",
				"PIXI_CACHE_DIR": podspec.HomeDir + "/" + HomeFolder + "/pixi-cache",
			} {
				if got, _ := envOf(step, name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			for _, u := range append([]workload.Unit{spec.Main}, spec.Steps...) {
				for _, mt := range u.Mounts {
					if mt.Path == NodeEnvsRoot || mt.Path == "/etc/pixi" || strings.HasPrefix(mt.Path, NodeEnvsRoot+"/") {
						t.Errorf("%s mounts %+v", u.Name, mt)
					}
				}
			}
			if !reflect.DeepEqual(spec.Main.Mounts, appMounts) {
				t.Errorf("app mounts %+v, want %+v", spec.Main.Mounts, appMounts)
			}
		})
	}
}

// With a limit the environments and pixi's cache are on a folder of the
// node: the step installs into the whole of it, the app sees only the
// environments, at the path the activation files name.
func TestNodeEnvironmentsAreOnTheirOwnVolume(t *testing.T) {
	limit := resource.MustParse("8Gi")
	spec := appPod()
	if err := AddWith(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, Source{Default: "streamlit"}, Options{EnvsLimit: &limit}); err != nil {
		t.Fatal(err)
	}
	var vol *workload.Volume
	for i := range spec.Volumes {
		if spec.Volumes[i].Name == EnvsVolume {
			vol = &spec.Volumes[i]
		}
	}
	if vol == nil || vol.Limit == nil || vol.Limit.Cmp(limit) != 0 || vol.Source != "" || vol.Secret != nil {
		t.Fatalf("volumes %+v, want an empty folder %s of 8Gi", spec.Volumes, EnvsVolume)
	}
	step := installStep(t, spec)
	if !containsMount(step.Mounts, workload.Mount{Volume: EnvsVolume, Path: NodeEnvsRoot}) {
		t.Errorf("step mounts %+v, want %s at %s", step.Mounts, EnvsVolume, NodeEnvsRoot)
	}
	for name, want := range map[string]string{
		"JAVO_ENV_ROOT":  NodeEnvsRoot + "/envs",
		"PIXI_CACHE_DIR": NodeEnvsRoot + "/pixi-cache",
	} {
		if got, _ := envOf(step, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	home := false
	for _, mt := range step.Mounts {
		home = home || (mt.Path == podspec.HomeDir && !mt.ReadOnly)
	}
	if !home {
		t.Errorf("step mounts %+v, want the home still writable", step.Mounts)
	}
	if want := (workload.Mount{Volume: EnvsVolume, Path: NodeEnvsRoot + "/envs", SubPath: "envs", ReadOnly: true}); !containsMount(spec.Main.Mounts, want) {
		t.Errorf("app mounts %+v, want %+v", spec.Main.Mounts, want)
	}
	for _, mt := range spec.Main.Mounts {
		if mt.Volume == EnvsVolume && mt.SubPath != "envs" || strings.Contains(mt.Path, "pixi-cache") || mt.SubPath == "pixi-cache" {
			t.Errorf("app sees the cache: %+v", mt)
		}
	}
}

func containsMount(ms []workload.Mount, want workload.Mount) bool {
	for _, m := range ms {
		if m == want {
			return true
		}
	}
	return false
}

// The script installs under the node's folder, and the home gets no .javo.
func TestNodeEnvironmentsInstallOnceIntoTheVolume(t *testing.T) {
	limit := resource.MustParse("8Gi")
	m := newMachine(t)
	m.must(os.MkdirAll(m.node, 0o755))
	if out, err := m.stepWith(Source{Default: "streamlit"}, Options{EnvsLimit: &limit}); err != nil {
		t.Fatalf("install step: %v\n%s", err, out)
	}
	dirs, _ := filepath.Glob(filepath.Join(m.node, "envs", "*", ".ready"))
	if len(dirs) != 1 || len(filepath.Base(filepath.Dir(dirs[0]))) != 64 {
		t.Fatalf("ready markers %v, want one environment under <node>/envs/<sha256>", dirs)
	}
	if got := m.installs(); len(got) != 1 || got[0] != filepath.Dir(dirs[0]) {
		t.Fatalf("pixi install ran in %v, want once in %s", got, filepath.Dir(dirs[0]))
	}
	if _, err := os.Stat(filepath.Join(m.home, HomeFolder)); !os.IsNotExist(err) {
		t.Fatalf("%s was made in the home: %v", HomeFolder, err)
	}
}

// Both environments of a beside install land on the node, and the named
// activation is written next to the template's as always.
func TestBesideEnvironmentsAreBothOnTheNode(t *testing.T) {
	limit := resource.MustParse("8Gi")
	m := newMachine(t)
	m.bundle("jupyterlab", "lab-lock")
	m.must(os.MkdirAll(m.node, 0o755))
	src := Source{Files: withBins("python"), Default: "jupyterlab", Name: "smoke-pushed", From: "Nebi", Beside: true}
	if out, err := m.stepWith(src, Options{EnvsLimit: &limit}); err != nil {
		t.Fatalf("install step: %v\n%s", err, out)
	}
	got := m.installs()
	if len(got) != 2 {
		t.Fatalf("installs %v, want the template's and the picked one", got)
	}
	for _, d := range got {
		if filepath.Dir(d) != filepath.Join(m.node, "envs") {
			t.Errorf("installed at %s, want under %s", d, filepath.Join(m.node, "envs"))
		}
	}
	if line := strings.TrimSpace(m.read(filepath.Join(m.envDir, EnvsDir, "smoke-pushed"))); line != ". "+got[1]+"/activate.sh" {
		t.Fatalf("named environment: %q", line)
	}
	if _, err := os.Stat(filepath.Join(m.home, HomeFolder)); !os.IsNotExist(err) {
		t.Fatalf("%s was made in the home: %v", HomeFolder, err)
	}
}

// pixi's config lists the mirror first and conda-forge second, as a TOML
// mirrors table, whatever the trailing slash; no mirror is no config.
func TestPixiConfig(t *testing.T) {
	want := `[mirrors]
"https://conda.anaconda.org/conda-forge" = [
  "oci://m.ns.svc/channel-mirrors/conda-forge",
  "https://conda.anaconda.org/conda-forge",
]
`
	for _, tc := range []struct {
		name string
		m    Mirror
		want string
	}{
		{"an oci mirror", Mirror{URL: "oci://m.ns.svc/channel-mirrors/conda-forge"}, want},
		{"a trailing slash is dropped", Mirror{URL: "oci://m.ns.svc/channel-mirrors/conda-forge/"}, want},
		{"an https mirror", Mirror{URL: "https://mirror.example.com/conda-forge"}, strings.Replace(want, "oci://m.ns.svc/channel-mirrors/conda-forge", "https://mirror.example.com/conda-forge", 1)},
		{"no mirror", Mirror{}, ""},
		{"no mirror with a trust bundle", Mirror{ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := PixiConfig(tc.m); got != tc.want {
				t.Fatalf("PixiConfig(%+v) =\n%s\nwant\n%s", tc.m, got, tc.want)
			}
		})
	}
}

const testMirror = "oci://m.ns.svc/channel-mirrors/conda-forge"

func mirrorPod(t *testing.T, src Source, o Options) *workload.Spec {
	t.Helper()
	spec := appPod()
	if err := AddWith(spec, "example.com/pixi:1", podspec.Image{Ref: "example.com/javo:1"}, src, o); err != nil {
		t.Fatal(err)
	}
	return spec
}

func stepNamed(t *testing.T, spec *workload.Spec, name string) *workload.Unit {
	t.Helper()
	for i := range spec.Steps {
		if spec.Steps[i].Name == name {
			return &spec.Steps[i]
		}
	}
	t.Fatalf("no step %s: %+v", name, spec.Steps)
	return nil
}

func volumeNamed(spec *workload.Spec, name string) *workload.Volume {
	for i := range spec.Volumes {
		if spec.Volumes[i].Name == name {
			return &spec.Volumes[i]
		}
	}
	return nil
}

// With a mirror, the tools step writes pixi's config into the pod's
// activation volume, the install step and the app see it as pixi's system
// config and the trust bundle is mounted read-only in both; only the
// install step says which mirror is configured; in the home and on the
// node alike.
func TestAMirrorReachesTheInstallAndTheApp(t *testing.T) {
	limit := resource.MustParse("8Gi")
	mirror := Mirror{URL: testMirror, ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}
	slashed := mirror
	slashed.URL += "/"
	for _, tc := range []struct {
		name string
		o    Options
	}{
		{"in the home", Options{Mirror: mirror}},
		{"on the node", Options{EnvsLimit: &limit, Mirror: mirror}},
		{"a trailing slash is dropped everywhere", Options{Mirror: slashed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := mirrorPod(t, Source{Default: "streamlit"}, tc.o)
			tools := stepNamed(t, spec, ToolsContainer)
			if args := strings.Join(tools.Args, " "); !strings.Contains(args, "--pixi-config "+Dir+"/pixi") {
				t.Errorf("tools step args %q, want --pixi-config %s/pixi", args, Dir)
			}
			if got, _ := envOf(tools, "TAPAS_PIXI_CONFIG"); got != base64.StdEncoding.EncodeToString([]byte(PixiConfig(mirror))) {
				t.Errorf("tools step TAPAS_PIXI_CONFIG = %q, want pixi's config in base64", got)
			}
			step := installStep(t, spec)
			if !containsMount(step.Mounts, workload.Mount{Volume: Volume, Path: PixiConfDir, SubPath: "pixi", ReadOnly: true}) {
				t.Errorf("install step mounts %+v, want %s subPath pixi at %s read-only", step.Mounts, Volume, PixiConfDir)
			}
			if !containsMount(spec.Main.Mounts, workload.Mount{Volume: Volume, Path: PixiConfDir, SubPath: "pixi", ReadOnly: true}) {
				t.Errorf("app mounts %+v, want %s subPath pixi at %s read-only", spec.Main.Mounts, Volume, PixiConfDir)
			}
			v := volumeNamed(spec, TrustVolume)
			if v == nil || v.ConfigMap == nil || v.ConfigMap.Name != "nebari-trust-bundle" || !v.ConfigMap.Optional ||
				!reflect.DeepEqual(v.ConfigMap.Keys, []string{"ca-certificates.crt"}) {
				t.Fatalf("volume %s: %+v, want the optional ConfigMap nebari-trust-bundle with key ca-certificates.crt", TrustVolume, v)
			}
			trust := workload.Mount{Volume: TrustVolume, Path: TrustDir, ReadOnly: true}
			for _, u := range []*workload.Unit{step, &spec.Main} {
				if !containsMount(u.Mounts, trust) {
					t.Errorf("%s mounts %+v, want %+v", u.Name, u.Mounts, trust)
				}
			}
			if got, _ := envOf(step, "TAPAS_PIXI_MIRROR"); got != testMirror {
				t.Errorf("install step TAPAS_PIXI_MIRROR = %q, want %q", got, testMirror)
			}
			// The person's own code runs in the app: it is not handed the
			// address in its environment.
			if got, set := envOf(&spec.Main, "TAPAS_PIXI_MIRROR"); set {
				t.Errorf("app TAPAS_PIXI_MIRROR = %q, want it unset", got)
			}
			if got, _ := envOf(step, "TAPAS_TRUST_FILE"); got != TrustDir+"/ca-certificates.crt" {
				t.Errorf("TAPAS_TRUST_FILE = %q, want %s/ca-certificates.crt", got, TrustDir)
			}
		})
	}
}

// A trust bundle under another ConfigMap and key is mounted by that key,
// and the install step is pointed at that file; with no ConfigMap there is
// no trust bundle at all, while the mirror still applies.
func TestATrustBundleUnderAnotherNameIsMountedByItsKey(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mirror    Mirror
		wantItems []string
		wantFile  string
	}{
		{"another name", Mirror{URL: testMirror, ConfigMap: "corp-ca", Key: "bundle.pem"}, []string{"bundle.pem"}, TrustDir + "/bundle.pem"},
		{"no ConfigMap", Mirror{URL: testMirror}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := mirrorPod(t, Source{Default: "streamlit"}, Options{Mirror: tc.mirror})
			step := installStep(t, spec)
			v := volumeNamed(spec, TrustVolume)
			got, set := envOf(step, "TAPAS_TRUST_FILE")
			if tc.wantItems == nil {
				if v != nil || set {
					t.Fatalf("volume %+v, TAPAS_TRUST_FILE %q: want no trust bundle", v, got)
				}
				for _, u := range []*workload.Unit{step, &spec.Main} {
					for _, mt := range u.Mounts {
						if mt.Volume == TrustVolume || mt.Path == TrustDir {
							t.Errorf("%s mounts %+v", u.Name, mt)
						}
					}
				}
				if mirror, _ := envOf(step, "TAPAS_PIXI_MIRROR"); mirror != testMirror {
					t.Errorf("TAPAS_PIXI_MIRROR = %q, want %q", mirror, testMirror)
				}
				return
			}
			if v == nil || v.ConfigMap == nil || v.ConfigMap.Name != tc.mirror.ConfigMap || !reflect.DeepEqual(v.ConfigMap.Keys, tc.wantItems) {
				t.Fatalf("volume %s: %+v, want ConfigMap %s with keys %v", TrustVolume, v, tc.mirror.ConfigMap, tc.wantItems)
			}
			if got != tc.wantFile {
				t.Errorf("TAPAS_TRUST_FILE = %q, want %q", got, tc.wantFile)
			}
		})
	}
}

// A pod with nothing to install has no pixi, so it gets no mirror either.
func TestNothingToInstallGetsNoMirror(t *testing.T) {
	spec := appPod()
	o := Options{Mirror: Mirror{URL: testMirror, ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}}
	if err := AddWith(spec, "", podspec.Image{Ref: "example.com/javo:1"}, Source{RepoDir: "/srv/src/current"}, o); err != nil {
		t.Fatal(err)
	}
	if len(spec.Steps) != 0 || len(spec.Volumes) != 0 {
		t.Fatalf("steps %+v, volumes %+v, want none", spec.Steps, spec.Volumes)
	}
	for _, mt := range spec.Main.Mounts {
		if mt.Path == PixiConfDir || mt.Path == TrustDir {
			t.Errorf("app mounts %+v", mt)
		}
	}
	for _, e := range spec.Main.Env {
		if strings.HasPrefix(e.Name, "TAPAS_") {
			t.Errorf("app env %s=%s", e.Name, e.Value)
		}
	}
}

// The mirror's credentials (a Secret holding pixi's auth file) are mounted
// in the install step alone: the tools step and the app, where the
// person's own code runs, neither mount the Secret nor learn its path.
func TestTheMirrorsCredentialsReachOnlyTheInstall(t *testing.T) {
	o := Options{Mirror: Mirror{URL: testMirror, ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt", AuthSecret: "mirror-auth"}}
	spec := mirrorPod(t, Source{Default: "streamlit"}, o)
	v := volumeNamed(spec, MirrorAuthVolume)
	if v == nil || v.Secret == nil || v.Secret.Bundle != "mirror-auth" || !reflect.DeepEqual(v.Secret.Keys, []string{MirrorAuthKey}) || v.Secret.Optional {
		t.Fatalf("volume %s: %+v, want the Secret mirror-auth with key %s, required", MirrorAuthVolume, v, MirrorAuthKey)
	}
	step := installStep(t, spec)
	if !containsMount(step.Mounts, workload.Mount{Volume: MirrorAuthVolume, Path: MirrorAuthDir, ReadOnly: true}) {
		t.Errorf("install step mounts %+v, want %s at %s read-only", step.Mounts, MirrorAuthVolume, MirrorAuthDir)
	}
	if got, _ := envOf(step, MirrorAuthEnv); got != MirrorAuthDir+"/"+MirrorAuthKey {
		t.Errorf("install step %s = %q, want %s/%s", MirrorAuthEnv, got, MirrorAuthDir, MirrorAuthKey)
	}
	for _, u := range []*workload.Unit{stepNamed(t, spec, ToolsContainer), &spec.Main} {
		for _, mt := range u.Mounts {
			if mt.Volume == MirrorAuthVolume || mt.Path == MirrorAuthDir {
				t.Errorf("%s mounts %+v", u.Name, mt)
			}
		}
		for _, e := range u.Env {
			if e.Name == MirrorAuthEnv || e.Name == "RATTLER_AUTH_FILE" || strings.Contains(e.Value, MirrorAuthDir) {
				t.Errorf("%s env %s=%s", u.Name, e.Name, e.Value)
			}
		}
	}
	none := mirrorPod(t, Source{Default: "streamlit"}, Options{Mirror: Mirror{URL: testMirror}})
	if v := volumeNamed(none, MirrorAuthVolume); v != nil {
		t.Errorf("no auth Secret, volume %+v", v)
	}
	if got, set := envOf(installStep(t, none), MirrorAuthEnv); set {
		t.Errorf("no auth Secret, %s = %q", MirrorAuthEnv, got)
	}
}

// pixi install is pointed at the mirror's auth file (RATTLER_AUTH_FILE,
// which pixi reads before its other credential stores) only when one is
// configured; pixi shell-hook, the post-install step and the activation the
// app sources never get it.
func TestPixiInstallReadsTheMirrorsAuthFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		secret string
	}{
		{"with an auth Secret", "mirror-auth"},
		{"without", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMachine(t)
			// A bundled environment's post-install step records whether
			// it was handed the auth file.
			m.write(filepath.Join(m.files, "envs", "streamlit", "javo-post-install.sh"), "echo \"${RATTLER_AUTH_FILE:-}\" > \"$MACHINE/post.auth\"\n", 0o755)
			o := Options{Mirror: Mirror{URL: testMirror, AuthSecret: tc.secret}}
			if out, err := m.stepWith(Source{Default: "streamlit"}, o); err != nil {
				t.Fatalf("install step: %v\n%s", err, out)
			}
			want := ""
			if tc.secret != "" {
				want = MirrorAuthDir + "/" + MirrorAuthKey
			}
			if got := strings.TrimSpace(m.read(m.calls + ".auth")); got != want {
				t.Errorf("pixi install ran with RATTLER_AUTH_FILE %q, want %q", got, want)
			}
			if got := strings.TrimSpace(m.read(m.calls + ".hookauth")); got != "" {
				t.Errorf("pixi shell-hook ran with RATTLER_AUTH_FILE %q, want none", got)
			}
			if got := strings.TrimSpace(m.read(filepath.Join(m.root, "post.auth"))); got != "" {
				t.Errorf("the post-install step ran with RATTLER_AUTH_FILE %q, want none", got)
			}
			if act := m.read(filepath.Join(m.envDir, ActivateFile)); strings.Contains(act, "RATTLER_AUTH_FILE") || strings.Contains(act, MirrorAuthDir) {
				t.Errorf("activation names the auth file:\n%s", act)
			}
		})
	}
}

// SSL_CERT_FILE points at the trust bundle, in the install step (for pixi
// install) and in the app (for every program, after the environment's own
// activation), only when the bundle exists and the person had not set
// SSL_CERT_FILE themselves. A missing bundle would break TLS for every
// program, so it is left alone then.
func TestTheTrustBundleIsUsedOnlyWhenItExistsAndNothingElseIsSet(t *testing.T) {
	const preset = "/etc/ssl/mine.pem"
	for _, tc := range []struct {
		name    string
		bundle  bool   // the ConfigMap's file is there
		preset  string // SSL_CERT_FILE before the install and the activation
		openssl bool   // the environment's activation sets SSL_CERT_FILE, as conda-forge's openssl does
		want    string // "trust" for the bundle, "openssl" for the environment's own
	}{
		{"the bundle and nothing set", true, "", false, "trust"},
		{"the bundle and the person's own", true, preset, false, preset},
		{"no bundle and nothing set", false, "", false, ""},
		{"no bundle and the person's own", false, preset, false, preset},
		{"the bundle over openssl's activation", true, "", true, "trust"},
		{"no bundle leaves openssl's activation", false, "", true, "openssl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMachine(t)
			m.sslPreset = tc.preset
			trustFile := filepath.Join(m.trust, "ca-certificates.crt")
			if tc.bundle {
				m.write(trustFile, "CERT\n", 0o644)
			}
			manifest := "[workspace]\n"
			if tc.openssl {
				manifest += "# openssl\n"
			}
			m.write(filepath.Join(m.files, "envs", "tls", "pixi.toml"), manifest, 0o644)
			m.write(filepath.Join(m.files, "envs", "tls", "pixi.lock"), "tls-lock", 0o644)
			o := Options{Mirror: Mirror{URL: testMirror, ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}}
			if out, err := m.stepWith(Source{Default: "tls"}, o); err != nil {
				t.Fatalf("install step: %v\n%s", err, out)
			}
			installed := strings.TrimSpace(m.read(m.calls + ".ssl"))
			// The install step sees the bundle or the preset; openssl's
			// activation is not run before pixi install.
			wantInstall := map[string]string{"trust": trustFile, "openssl": ""}[tc.want]
			if tc.want == preset {
				wantInstall = preset
			}
			if installed != wantInstall {
				t.Errorf("pixi install ran with SSL_CERT_FILE %q, want %q", installed, wantInstall)
			}
			cmd := exec.Command("sh", "-c", `set -eu; . "$1"; printf '%s' "${SSL_CERT_FILE:-}"`, "sh", filepath.Join(m.envDir, ActivateFile))
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			if tc.preset != "" {
				cmd.Env = append(cmd.Env, "SSL_CERT_FILE="+tc.preset)
			}
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("activation: %v", err)
			}
			want := tc.want
			switch want {
			case "trust":
				want = trustFile
			case "openssl":
				want = m.installs()[0] + "/.pixi/envs/default/ssl/cacert.pem"
			}
			if string(out) != want {
				t.Errorf("after the activation SSL_CERT_FILE = %q, want %q\nactivate.sh:\n%s", out, want, m.read(filepath.Join(m.envDir, ActivateFile)))
			}
		})
	}
}

// pixi falls back from the mirror to conda-forge by retrying, and logs each
// retry at WARN from its HTTP client's target: the install's log keeps WARN
// for every target, so that fallback shows in the app's start-up log.
func TestTheInstallKeepsPixisRetryWarnings(t *testing.T) {
	level, _, _ := strings.Cut(installLog, ",")
	switch level {
	case "trace", "debug", "info":
	default:
		t.Fatalf("installLog %q starts with %q, want a default level of info or lower, which keeps WARN for every target", installLog, level)
	}
	for _, d := range strings.Split(installLog, ",")[1:] {
		if _, lvl, _ := strings.Cut(d, "="); lvl == "error" || lvl == "off" {
			t.Errorf("installLog %q hides WARN for %s", installLog, d)
		}
	}
}

// A workflow folder installs its own pixi.lock in place, so its pixi task
// runs with pixi run --frozen in the folder and fetches nothing; the step
// gives the run pixi itself, first on its PATH.
func TestAWorkflowFolderInstallsInPlaceAndGivesTheRunPixi(t *testing.T) {
	m := newMachine(t)
	folder := filepath.Join(m.home, "Workflows", "sales", "v1")
	m.write(filepath.Join(folder, "pixi.toml"), "[workspace]\n[tasks]\nreport = \"python r.py\"\n", 0o644)
	m.write(filepath.Join(folder, "pixi.lock"), "sales-lock", 0o644)
	out, err := m.step(Source{Folder: "Workflows/sales/v1"})
	if err != nil {
		t.Fatalf("install step: %v\n%s", err, out)
	}
	if got := m.installs(); len(got) != 1 || got[0] != folder {
		t.Fatalf("pixi install ran in %v, want once in %s", got, folder)
	}
	if fi, err := os.Stat(filepath.Join(m.envDir, "bin", "pixi")); err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("the run gets no pixi: %v", err)
	}
	cmd := exec.Command("sh", "-c", `. "$1"; command -v pixi`, "sh", filepath.Join(m.envDir, ActivateFile))
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if got, err := cmd.Output(); err != nil || strings.TrimSpace(string(got)) != filepath.Join(m.envDir, "bin", "pixi") {
		t.Fatalf("pixi on the run's PATH: %q, %v", got, err)
	}
	tool, err := os.ReadFile(filepath.Join(m.root, "tool-calls"))
	if err != nil || !strings.Contains(string(tool), "clear-execstack "+folder+"/.pixi/envs/default installed") {
		t.Fatalf("the installed libraries were not cleared of executable-stack requests: %q, %v", tool, err)
	}
}

// A workflow folder without its lockfile fails the step, saying so.
func TestAWorkflowFolderWithoutItsLockfileFailsThePlainWay(t *testing.T) {
	m := newMachine(t)
	m.write(filepath.Join(m.home, "Workflows", "sales", "v1", "pixi.toml"), "[workspace]\n", 0o644)
	if out, err := m.step(Source{Folder: "Workflows/sales/v1"}); err == nil {
		t.Fatalf("the step passed:\n%s", out)
	}
	if msg := m.read(filepath.Join(m.root, "termination-log")); !strings.Contains(msg, "Workflows/sales/v1") || !strings.Contains(msg, "pixi.lock") {
		t.Errorf("termination message %q", msg)
	}
	if len(m.installs()) != 0 {
		t.Errorf("installed %v", m.installs())
	}
}

// A workflow folder is installed without the mirror's credentials: its
// lockfile is a colleague's, and a source package in it runs its build
// code during the install.
func TestAWorkflowFolderInstallsWithoutTheMirrorsCredentials(t *testing.T) {
	o := Options{Mirror: Mirror{URL: testMirror, AuthSecret: "mirror-auth"}}
	spec := mirrorPod(t, Source{Folder: "Workflows/sales/v1"}, o)
	if v := volumeNamed(spec, MirrorAuthVolume); v != nil {
		t.Errorf("volume %+v", v)
	}
	if got, set := envOf(installStep(t, spec), MirrorAuthEnv); set {
		t.Errorf("%s = %q", MirrorAuthEnv, got)
	}
}

// pixiFailure is what pixi prints, with the install's log filter, when a
// download fails: a debug line per package, then its error, whose last
// lines say why. One of them names a URL with a login and a token in it.
func pixiFailure(packages int) string {
	var b strings.Builder
	for i := range packages {
		fmt.Fprintf(&b, " DEBUG get_or_fetch_from_url_with_retry{url=https://conda.anaconda.org/conda-forge/linux-64/pkg%[1]d-1.0-h0_0.conda}: rattler_cache::package_cache: downloading https://conda.anaconda.org/conda-forge/linux-64/pkg%[1]d-1.0-h0_0.conda to /home/user/.javo/pixi-cache/pkgs/pkg%[1]d-1.0-h0_0\n", i)
	}
	b.WriteString("Error:   × failed to fetch libgcc-16.2.0-ha9f2e26_10.conda\n" +
		"  ├─▶ failed to interact with the package cache layer.\n" +
		"  ├─▶ Request failed after 3 retries\n" +
		"  ╰─▶ HTTP status client error (401 Unauthorized) for url (https://alice:s3cret@mirror.example.com/t/tk-0123/libgcc.conda?token=tk-4567)\n")
	return b.String()
}

// A failed install leaves pixi's own error as the step's termination
// message, not the first of its debug lines (all the cluster keeps of a
// log that long): the end of it, which says why, in at most
// maxStepMessage bytes, with no login or token. The log keeps every line.
func TestAFailedInstallSaysPixisError(t *testing.T) {
	for _, c := range []struct {
		name  string
		src   Source
		place func(m *machine) string
	}{
		{"template", Source{Default: "streamlit"}, func(m *machine) string { return filepath.Join(m.files, "envs", "streamlit") }},
		{"workflow folder", Source{Folder: "Workflows/sales/v1"}, func(m *machine) string {
			folder := filepath.Join(m.home, "Workflows", "sales", "v1")
			m.write(filepath.Join(folder, "pixi.toml"), "[workspace]\n", 0o644)
			m.write(filepath.Join(folder, "pixi.lock"), "sales-lock", 0o644)
			return folder
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newMachine(t)
			m.write(filepath.Join(c.place(m), "fail"), pixiFailure(200), 0o644)
			out, err := m.step(c.src)
			if err == nil {
				t.Fatalf("the step passed:\n%s", out)
			}
			if !strings.Contains(string(out), " DEBUG get_or_fetch_from_url_with_retry{url=https://conda.anaconda.org/conda-forge/linux-64/pkg199-1.0-h0_0.conda}") {
				t.Errorf("the log lost pixi's debug lines:\n%.2000s", out)
			}
			msg := m.read(filepath.Join(m.root, "termination-log"))
			if len(msg) > maxStepMessage {
				t.Errorf("termination message of %d bytes, want at most %d", len(msg), maxStepMessage)
			}
			for _, want := range []string{"failed to fetch libgcc-16.2.0-ha9f2e26_10.conda", "failed to interact with the package cache layer.", "401 Unauthorized", "mirror.example.com"} {
				if !strings.Contains(msg, want) {
					t.Errorf("termination message lacks %q:\n%s", want, msg)
				}
			}
			for _, never := range []string{"DEBUG", "s3cret", "tk-0123", "tk-4567"} {
				if strings.Contains(msg, never) {
					t.Errorf("termination message has %q:\n%s", never, msg)
				}
			}
		})
	}
}

// An error longer than the termination message keeps its end, which says
// why, from the start of a line.
func TestALongInstallErrorKeepsItsEnd(t *testing.T) {
	m := newMachine(t)
	var b strings.Builder
	b.WriteString("Error:   × failed to solve\n")
	for i := range 100 {
		fmt.Fprintf(&b, "  │ package pkg%d-1.0 needs something no channel has ✗\n", i)
	}
	b.WriteString("  ╰─▶ the last line says why\n")
	m.write(filepath.Join(m.files, "envs", "streamlit", "fail"), b.String(), 0o644)
	if out, err := m.step(Source{Default: "streamlit"}); err == nil {
		t.Fatalf("the step passed:\n%s", out)
	}
	msg := m.read(filepath.Join(m.root, "termination-log"))
	if len(msg) > maxStepMessage || !strings.HasSuffix(strings.TrimSpace(msg), "the last line says why") {
		t.Fatalf("termination message of %d bytes:\n%s", len(msg), msg)
	}
	if !strings.HasPrefix(msg, "  │ package pkg") || !utf8.ValidString(msg) {
		t.Errorf("termination message starts mid-line: %q", msg[:min(len(msg), 80)])
	}
}

// An install that fails without pixi's Error: line still leaves the end
// of what it said.
func TestAnInstallThatFailsWithoutAnErrorLineLeavesItsLastLines(t *testing.T) {
	m := newMachine(t)
	m.write(filepath.Join(m.files, "envs", "streamlit", "fail"), " DEBUG one\n DEBUG two\nKilled\n", 0o644)
	if out, err := m.step(Source{Default: "streamlit"}); err == nil {
		t.Fatalf("the step passed:\n%s", out)
	}
	if msg := m.read(filepath.Join(m.root, "termination-log")); !strings.Contains(msg, "Killed") {
		t.Errorf("termination message %q", msg)
	}
}
