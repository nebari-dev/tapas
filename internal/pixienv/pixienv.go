// Package pixienv runs an app or a job in a pixi environment. An init
// container installs exactly a pixi.lock (pixi install --frozen) into the
// owner's home, under ~/.javo/envs/<sha256 of the environment's files>, with
// pixi's package cache beside it, so the first start installs and every
// later start, of any app or job with the same files, reuses it. A folder
// counts as installed only once its marker is written, last; one left by a
// crash is cleared and installed again. The step then points the app
// container at the environment's activation (ActivateFile in Dir), which
// pod-user.sh (pod/files) sources.
//
// Which environment: a picked one (Nebi: model.Environment, its files in the
// pod spec), else the pixi.toml and pixi.lock at the root of the app's
// repository, else the template's own (model.TemplateSpec.Environment, a
// folder of the pod files). One step, one script, for all three.
package pixienv

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

const (
	// InstallContainer is the init container that installs the environment.
	InstallContainer = "env-install"
	// ToolsContainer copies the platform's binary into Dir for the install
	// step, which runs it to clear executable-stack requests.
	ToolsContainer = "env-tools"
	// Dir is the folder, in both containers, holding ActivateFile.
	Dir = "/opt/javo-env"
	// ActivateFile, in Dir, sources the installed environment's activation.
	ActivateFile = "activate.sh"
	// HomeFolder is the folder of the home that holds the environments
	// (envs/<sha256>) and pixi's package cache (pixi-cache).
	HomeFolder = ".javo"
	// Volume is the volume shown at Dir.
	Volume = "javo-env"
	// EnvsVolume is the node's folder holding the environments and pixi's
	// cache when Options.EnvsLimit is set.
	EnvsVolume = "envs"
	// NodeEnvsRoot is where EnvsVolume is mounted in the install step. The
	// app sees its envs folder at NodeEnvsRoot/envs, the path the install
	// step bakes into the activation files.
	NodeEnvsRoot = "/opt/envs"
	// NodeEnvsSubPath is the folder of EnvsVolume the app mounts read-only at
	// NodeEnvsRoot/NodeEnvsSubPath.
	NodeEnvsSubPath = "envs"
	// PixiConfDir is pixi's system config folder, where the install step
	// and the app see the config.toml naming Options.Mirror: the lowest
	// layer, so a person's own ~/.pixi/config.toml still wins.
	PixiConfDir = "/etc/pixi"
	// TrustVolume is the ConfigMap volume of the mirror's trust bundle,
	// shown at TrustDir.
	TrustVolume = "trust-bundle"
	// TrustDir is where the trust bundle's key is a file.
	TrustDir = "/etc/nebari/trust"
	// PixiConfigEnv carries PixiConfig, in standard base64, to the tools
	// step, which writes it with "runner install --pixi-config".
	PixiConfigEnv = "TAPAS_PIXI_CONFIG"
	// MirrorAuthVolume is the Secret volume of the mirror's credentials,
	// shown at MirrorAuthDir in the install step only.
	MirrorAuthVolume = "mirror-auth"
	// MirrorAuthDir is where MirrorAuthKey is a file.
	MirrorAuthDir = "/etc/tapas/mirror-auth"
	// MirrorAuthKey is the key of the mirror's Secret: pixi's auth file
	// (JSON keyed by host, as RATTLER_AUTH_FILE takes it).
	MirrorAuthKey = "auth.json"
	// MirrorAuthEnv is the auth file's path in the install step, which the
	// script hands to pixi install as RATTLER_AUTH_FILE.
	MirrorAuthEnv = "TAPAS_PIXI_AUTH_FILE"

	// MaxEncoded is the most the compressed files may take in the pod spec.
	// They travel in the init container's environment, so the pod (and a
	// job's CronJob) stays far below the API server's object size limit.
	MaxEncoded = 512 << 10
)

// Source is where the environment comes from, first match wins: Files (a
// picked environment), else RepoDir's pixi.toml and pixi.lock when it has
// both, else Default, the name of an environment of the pod files. With
// neither Files nor Default there is nothing to install: a repository's
// lockfile only replaces a template's environment.
type Source struct {
	Files   *model.EnvironmentFiles
	RepoDir string
	Default string
	// Folder is a workflow folder of the home (relative to it) whose own
	// pixi.toml and pixi.lock are installed in place, in its .pixi, so a
	// run's pixi run --frozen there fetches nothing. The step then gives
	// the app pixi itself, in Dir/bin, instead of an activation: pixi run
	// activates the environment. Set, it wins over every other source.
	Folder string
	// Name and From name the picked environment and the manager it came
	// from ("Nebi") in what the step tells the person.
	Name, From string
	// Beside installs Files next to the environment the app runs in (the
	// repository's or Default) instead of in its place, and offers its
	// Jupyter kernels to the app (KernelsDir) and its activation to the
	// app's terminals (EnvsDir/<name>): for templates whose program serves
	// kernels, such as JupyterLab.
	Beside bool
	// Program is the program the app starts. An environment that replaces
	// the template's (a picked one, or a repository's) must have it on its
	// PATH, or the step fails with ExitProgramMissing and says so in its
	// termination message.
	Program string
	// Spare says Default is removed again when the home is nearly full:
	// after a failed install by the step itself, after a run by SpareCommand.
	Spare bool
}

// spareScript is the file of the platform's files that removes a spare
// environment (Source.Spare).
const spareScript = "spare-env.sh"

// SpareCommand is command run in a spare environment, which is removed
// afterwards when the home is nearly full; files is the platform's files.
func SpareCommand(files string, command []string) []string {
	return append([]string{"sh", path.Join(files, spareScript), "run"}, command...)
}

const (
	// KernelsDir, in Dir, is the Jupyter data folder holding the kernels of
	// an environment installed beside (Source.Beside); the activation adds
	// it to JUPYTER_PATH.
	KernelsDir = "jupyter"
	// EnvsDir, in Dir, holds one file per environment installed beside,
	// named after it, that sources its activation (pod/files/bin/javo-env).
	EnvsDir = "envs"
	// ExitProgramMissing is the install step's exit code when the
	// environment lacks Source.Program.
	ExitProgramMissing = 78
)

// installLog is pixi's log filter for the install: without a terminal pixi
// shows no progress, so this asks for a line per conda package downloaded
// (rattler_cache) and per PyPI wheel fetched and installed (uv), which the
// app's start-up log shows live. The lines name package URLs and cache
// paths, never credentials.
const installLog = "info,rattler_cache=debug,uv_installer=debug,uv_distribution=debug"

// maxStepMessage is the most of pixi's error a failed install leaves as
// its termination message: half of what Kubernetes keeps of one.
const maxStepMessage = 2048

// keepError defines the shell function keep, which both install scripts
// run the install under. keep CMD... runs CMD, its output (stdout and
// stderr, as one) shown in the log as it comes, and returns CMD's exit
// code. When CMD fails, the end of its error is the termination message,
// so the step says why instead of the cluster keeping the first of the
// log's debug lines: from pixi's first "Error:" line to the end (else the
// last 20 lines), at most maxStepMessage bytes from the start of a line,
// with the login, the /t/ token and a token= value of any URL hidden.
var keepError = `keep() {
  out=$(mktemp)
  { rc=0; "$@" 2>&1 || rc=$?; echo "$rc" > "$out.code"; } | tee "$out"
  rc=$(cat "$out.code")
  if [ "$rc" != 0 ]; then
    { sed -n '/^Error:/,$p' "$out" | grep . || tail -n 20 "$out"; } |
      sed -e 's#://[^/@[:space:]]*@#://***@#g' -e 's#/t/[^/[:space:]]*#/t/***#g' -e 's#\([?&]token=\)[^&[:space:])]*#\1***#g' > "$out.msg"
    if [ "$(wc -c < "$out.msg")" -gt ` + strconv.Itoa(maxStepMessage) + ` ]; then
      tail -c ` + strconv.Itoa(maxStepMessage) + ` "$out.msg" | sed 1d > "$out.cut"
      [ -s "$out.cut" ] || tail -c ` + strconv.Itoa(maxStepMessage) + ` "$out.msg" > "$out.cut"
      mv "$out.cut" "$out.msg"
    fi
    cat "$out.msg" > "$log" 2>/dev/null || true
  fi
  rm -f "$out" "$out.code" "$out.msg"
  return "$rc"
}
`

// script gathers the environment's files in a folder of /tmp, then installs
// them, unless installed already, under JAVO_ENV_ROOT/<hash of the files>:
// one install at a time per folder (flock), the marker .ready last. A
// bundled environment may carry javo-post-install.sh, run in the activated
// environment before the marker (packages from outside conda-forge, from
// lockfiles of their own). Shared libraries that ask for an executable stack
// lose that request first (JAVO_TOOL clear-execstack: internal/execstack),
// since glibc 2.41 and later refuse to load them. The activation is pixi's
// own shell hook with the environment put in front of the pod's PATH, not
// the install step's. A picked environment installed beside (JAVO_ENV_BESIDE)
// goes through the same install; JAVO_TOOL env-kernels then writes its
// kernels, and a missing kernel is a note in the termination message, not a
// failure. What the person must read goes to the termination message.
//
// With a trust bundle (TAPAS_TRUST_FILE), SSL_CERT_FILE points at it, for
// pixi install and in the per-pod activation, only when the file exists and
// SSL_CERT_FILE was not set: a missing file would break TLS for every
// program. The activation decides after sourcing the environment, whose own
// activation (conda-forge's openssl) may set SSL_CERT_FILE, from what was
// set before it.
//
// With the mirror's credentials (TAPAS_PIXI_AUTH_FILE), pixi install alone
// runs with RATTLER_AUTH_FILE pointing at them; nothing written for the app
// names them.
var script = `set -eu
log=${JAVO_TERMINATION_LOG:-/dev/termination-log}
` + keepError + `if [ -n "${TAPAS_TRUST_FILE:-}" ] && [ -f "$TAPAS_TRUST_FILE" ] && [ -z "${SSL_CERT_FILE:-}" ]; then
  export SSL_CERT_FILE="$TAPAS_TRUST_FILE"
fi
# install SRC WHAT: install the files in folder SRC unless they are already;
# sets dir to their folder.
install() {
  key=$(cd "$1" && find . -type f -exec sha256sum {} + | LC_ALL=C sort -k 2 | sha256sum | cut -c1-64)
  dir=$JAVO_ENV_ROOT/$key
  mkdir -p "$JAVO_ENV_ROOT"
  if [ -e "$dir/.ready" ]; then
    echo "Using $2, installed before in $dir"
    return
  fi
  echo "Installing $2 into $dir (once for these files)"
  keep flock "$dir.lock" sh -c '
    set -eu
    dir=$1
    [ ! -e "$dir/.ready" ] || exit 0
    rm -rf "$dir"
    mkdir -p "$dir"
    cp -R "$2/." "$dir/"
    cd "$dir"
    (
      if [ -n "${` + MirrorAuthEnv + `:-}" ]; then export RATTLER_AUTH_FILE="$` + MirrorAuthEnv + `"; fi
      RUST_LOG=` + installLog + ` exec pixi install --frozen
    )
    prefix=$dir/.pixi/envs/default
    "$JAVO_TOOL" clear-execstack "$prefix"
    pixi shell-hook --as-is --shell bash --change-ps1 false --no-completions |
      sed "s|^export PATH=\"$prefix/bin:.*\"\$|export PATH=\"$prefix/bin:\$PATH\"|" > activate.sh
    if [ -f javo-post-install.sh ]; then
      bash -c ". ./activate.sh && exec bash ./javo-post-install.sh"
    fi
    touch .ready' sh "$dir" "$1"
}
picked=
if [ -n "${JAVO_PIXI_LOCK:-}" ]; then
  picked=$(mktemp -d)
  printf '%s' "$JAVO_PIXI_TOML" | base64 -d | gunzip > "$picked/pixi.toml"
  printf '%s' "$JAVO_PIXI_LOCK" | base64 -d | gunzip > "$picked/pixi.lock"
fi
src=$(mktemp -d)
missing=
if [ -n "$picked" ] && [ -z "${JAVO_ENV_BESIDE:-}" ]; then
  src=$picked
  what="the picked environment"
  missing="The environment ${JAVO_ENV_NAME:-} has no ${JAVO_ENV_PROGRAM:-}. Add ${JAVO_ENV_PROGRAM:-} to it in ${JAVO_ENV_FROM:-its environment manager}, or pick another environment."
elif [ -n "${JAVO_ENV_REPO:-}" ] && [ -f "$JAVO_ENV_REPO/pixi.toml" ] && [ -f "$JAVO_ENV_REPO/pixi.lock" ]; then
  cp "$JAVO_ENV_REPO/pixi.toml" "$JAVO_ENV_REPO/pixi.lock" "$src/"
  what="the repository's pixi.lock"
  missing="The repository's pixi.lock has no ${JAVO_ENV_PROGRAM:-}. Add ${JAVO_ENV_PROGRAM:-} to it, or remove pixi.toml and pixi.lock from the repository."
else
  cp -R "$JAVO_ENV_DEFAULT/." "$src/"
  what="the template's environment"
fi
install "$src" "$what"
if [ -n "${JAVO_ENV_PROGRAM:-}" ] && [ -n "$missing" ] &&
  ! (. "$dir/activate.sh" && command -v "$JAVO_ENV_PROGRAM" >/dev/null); then
  printf '%s' "$missing" > "$log"
  echo "$missing" >&2
  exit ` + strconv.Itoa(ExitProgramMissing) + `
fi
if [ -n "${TAPAS_TRUST_FILE:-}" ]; then
  printf 'tapas_ssl_preset=${SSL_CERT_FILE:-}\n. %s/activate.sh\nif [ -z "$tapas_ssl_preset" ] && [ -f "%s" ]; then export SSL_CERT_FILE="%s"; fi\nunset tapas_ssl_preset\n' "$dir" "$TAPAS_TRUST_FILE" "$TAPAS_TRUST_FILE" > "$JAVO_ENV_DIR/` + ActivateFile + `"
else
  printf '. %s/activate.sh\n' "$dir" > "$JAVO_ENV_DIR/` + ActivateFile + `"
fi
if [ -n "$picked" ] && [ -n "${JAVO_ENV_BESIDE:-}" ]; then
  install "$picked" "the environment $JAVO_ENV_NAME"
  mkdir -p "$JAVO_ENV_DIR/` + EnvsDir + `"
  printf '. %s/activate.sh\n' "$dir" > "$JAVO_ENV_DIR/` + EnvsDir + `/$JAVO_ENV_SLUG"
  "$JAVO_TOOL" env-kernels --prefix "$dir/.pixi/envs/default" --activate "$dir/activate.sh" --name "$JAVO_ENV_NAME" --to "$JAVO_ENV_DIR/` + KernelsDir + `" --notice "$log"
  printf 'export JUPYTER_PATH="%s${JUPYTER_PATH:+:$JUPYTER_PATH}"\n' "$JAVO_ENV_DIR/` + KernelsDir + `" >> "$JAVO_ENV_DIR/` + ActivateFile + `"
fi`

// folderScript installs a workflow folder's own pixi.lock in place
// (Source.Folder) and gives the app pixi itself, first on its PATH: pixi
// run --frozen in the folder then activates the environment and fetches
// nothing. It is its own script so every other pod keeps its spec.
var folderScript = `set -eu
log=${JAVO_TERMINATION_LOG:-/dev/termination-log}
` + keepError + `if [ -n "${TAPAS_TRUST_FILE:-}" ] && [ -f "$TAPAS_TRUST_FILE" ] && [ -z "${SSL_CERT_FILE:-}" ]; then
  export SSL_CERT_FILE="$TAPAS_TRUST_FILE"
fi
if [ ! -f "$JAVO_ENV_FOLDER/pixi.toml" ] || [ ! -f "$JAVO_ENV_FOLDER/pixi.lock" ]; then
  msg="The workflow folder $JAVO_ENV_FOLDER_NAME has no pixi.toml and pixi.lock. Install the workflow again, or move it to another version."
  printf '%s' "$msg" > "$log"
  echo "$msg" >&2
  exit 1
fi
echo "Installing the pixi.lock of $JAVO_ENV_FOLDER_NAME in place"
mkdir -p "$JAVO_ENV_ROOT"
keep flock "$JAVO_ENV_ROOT/workflows.lock" sh -c '
  set -eu
  cd "$1"
  (
    if [ -n "${` + MirrorAuthEnv + `:-}" ]; then export RATTLER_AUTH_FILE="$` + MirrorAuthEnv + `"; fi
    RUST_LOG=` + installLog + ` exec pixi install --frozen
  )
  "$JAVO_TOOL" clear-execstack "$1/.pixi/envs/default"' sh "$JAVO_ENV_FOLDER"
mkdir -p "$JAVO_ENV_DIR/bin"
cp "$(command -v pixi)" "$JAVO_ENV_DIR/bin/pixi"
chmod 0755 "$JAVO_ENV_DIR/bin/pixi"
printf 'export PATH="%s/bin:$PATH"\n' "$JAVO_ENV_DIR" > "$JAVO_ENV_DIR/` + ActivateFile + `"
if [ -n "${TAPAS_TRUST_FILE:-}" ]; then
  printf 'if [ -z "${SSL_CERT_FILE:-}" ] && [ -f "%s" ]; then export SSL_CERT_FILE="%s"; fi\n' "$TAPAS_TRUST_FILE" "$TAPAS_TRUST_FILE" >> "$JAVO_ENV_DIR/` + ActivateFile + `"
fi`

// Add makes s's main unit run in the environment src names, installed by a
// step running image (one with pixi, sh, flock, sha256sum, base64 and
// gunzip), after one running toolsImage (the platform's, with its binary at
// /<product>) copies that binary into Dir. The step sees the home exactly as
// the main unit does (a preview's scratch home stays scratch), the pod files
// when it installs one of theirs, and the repository when it may hold the
// lockfile. Files too large to carry, or no image, are an error.
func Add(s *workload.Spec, image string, toolsImage podspec.Image, src Source) error {
	return AddWith(s, image, toolsImage, src, Options{})
}

// Options are the platform's choices of where environments live and how
// pixi gets packages. The zero value is the home and pixi's defaults.
type Options struct {
	// EnvsLimit, when set, puts the environments and pixi's cache on an
	// empty folder of the node (EnvsVolume) of that size, not in the home.
	EnvsLimit *resource.Quantity
	// Mirror is the package mirror pixi uses. With a URL, the tools step
	// writes PixiConfig into Dir for the install step and the app to see,
	// read-only, at PixiConfDir, the install step alone carries the URL
	// (without a trailing slash) in TAPAS_PIXI_MIRROR, with a
	// ConfigMap its Key is mounted at TrustDir in both, and with an
	// AuthSecret it is mounted at MirrorAuthDir in the install step alone.
	Mirror Mirror
}

// Mirror names a package mirror: its URL, the ConfigMap and Key of its
// trust bundle, and AuthSecret, the Secret in the pod's namespace holding
// its credentials under MirrorAuthKey ("" for none).
type Mirror struct{ URL, ConfigMap, Key, AuthSecret string }

// condaForge is the channel the mirror stands in for, and pixi's fallback.
const condaForge = "https://conda.anaconda.org/conda-forge"

// pixiConfFolder, in Dir, holds the config.toml the tools step writes and
// the install step and the app see at PixiConfDir.
const pixiConfFolder = "pixi"

// PixiConfig is pixi's config.toml for the mirror m: conda-forge is fetched
// from m.URL first (without a trailing slash) and from conda-forge itself
// second, which pixi falls back to when the mirror fails. It is "" when m
// has no URL.
func PixiConfig(m Mirror) string {
	if m.URL == "" {
		return ""
	}
	return fmt.Sprintf("[mirrors]\n%s = [\n  %s,\n  %s,\n]\n",
		tomlString(condaForge), tomlString(m.url()), tomlString(condaForge))
}

// url is the mirror's URL without a trailing slash, as pixi's config and
// TAPAS_PIXI_MIRROR both name it.
func (m Mirror) url() string { return strings.TrimRight(m.URL, "/") }

// tomlString is s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// AddWith is Add with the options o.
func AddWith(s *workload.Spec, image string, toolsImage podspec.Image, src Source, o Options) error {
	if (src.Files != nil || src.Default != "") && image == "" {
		return errors.New("environment: the platform has no image to install environments with (environments.pixiImage)")
	}
	return addAt(s, image, toolsImage, src, InContainer, o)
}

// Places is where an install finds things: Home is the home folder, Dir
// the folder holding ActivateFile, Files the platform's files and Tmp the
// temporary folder.
type Places struct{ Home, Dir, Files, Tmp string }

// InContainer are the fixed paths of a container.
var InContainer = Places{Home: podspec.HomeDir, Dir: Dir, Files: podfiles.Dir, Tmp: "/tmp"}

// AddAt is Add at the places at. With no image the install step runs on
// the machine itself, which then needs what the pixi image brings.
func AddAt(s *workload.Spec, image string, toolsImage podspec.Image, src Source, at Places) error {
	return addAt(s, image, toolsImage, src, at, Options{})
}

func addAt(s *workload.Spec, image string, toolsImage podspec.Image, src Source, at Places, o Options) error {
	if src.Files == nil && src.Default == "" && src.Folder == "" {
		return nil
	}
	if src.Folder != "" {
		src = Source{Folder: src.Folder}
	}
	if toolsImage.Ref == "" {
		return errors.New("environment: the platform's own image is not set (the controller's --runner-image)")
	}
	app := &s.Main
	home, ok := app.MountAt(at.Home)
	if !ok {
		return errors.New("environment: the pod has no home folder to install into")
	}
	home.ReadOnly = false
	root := path.Join(at.Home, HomeFolder)
	if o.EnvsLimit != nil {
		root = NodeEnvsRoot
	}
	tool := path.Join(at.Dir, model.ProductName)
	mount := workload.Mount{Volume: Volume, Path: at.Dir}
	env := []workload.Env{
		{Name: "HOME", Value: at.Home},
		{Name: "PIXI_CACHE_DIR", Value: root + "/pixi-cache"},
		{Name: "JAVO_ENV_ROOT", Value: root + "/envs"},
		{Name: "JAVO_ENV_DIR", Value: at.Dir},
		{Name: "JAVO_TOOL", Value: tool},
	}
	mounts := []workload.Mount{mount, home}
	if o.EnvsLimit != nil {
		mounts = append(mounts, workload.Mount{Volume: EnvsVolume, Path: NodeEnvsRoot})
	}
	for _, v := range []struct{ name, value string }{
		{"JAVO_ENV_NAME", src.Name}, {"JAVO_ENV_FROM", src.From}, {"JAVO_ENV_PROGRAM", src.Program},
	} {
		if v.value != "" {
			env = append(env, workload.Env{Name: v.name, Value: v.value})
		}
	}
	beside := src.Beside && src.Files != nil && src.Default != ""
	if beside {
		env = append(env, workload.Env{Name: "JAVO_ENV_BESIDE", Value: "1"}, workload.Env{Name: "JAVO_ENV_SLUG", Value: Slug(src.Name)})
	}
	if src.Files != nil {
		toml, lock, err := check(src.Files)
		if err != nil {
			return err
		}
		env = append(env, workload.Env{Name: "JAVO_PIXI_TOML", Value: toml}, workload.Env{Name: "JAVO_PIXI_LOCK", Value: lock})
	}
	if src.Folder != "" {
		// The step already sees the home the folder is in.
		env = append(env, workload.Env{Name: "JAVO_ENV_FOLDER", Value: path.Join(at.Home, src.Folder)},
			workload.Env{Name: "JAVO_ENV_FOLDER_NAME", Value: src.Folder})
	} else if src.Files == nil || beside {
		env = append(env, workload.Env{Name: "JAVO_ENV_DEFAULT", Value: path.Join(at.Files, "envs", src.Default)})
		if at.Files == podfiles.Dir {
			// A container sees them through a volume.
			mounts = append(mounts, podfiles.ReadOnly())
		}
		if src.RepoDir != "" {
			if m, ok := app.MountAt(src.RepoDir); ok {
				m.ReadOnly = true
				mounts = append(mounts, m)
				env = append(env, workload.Env{Name: "JAVO_ENV_REPO", Value: src.RepoDir})
			}
		}
	}
	for _, v := range s.Volumes {
		if v.Name == podspec.TmpVolume {
			mounts = append(mounts, workload.Mount{Volume: podspec.TmpVolume, Path: at.Tmp})
		}
	}
	s.Volumes = append(s.Volumes, workload.Volume{Name: Volume})
	if o.EnvsLimit != nil {
		limit := o.EnvsLimit.DeepCopy()
		s.Volumes = append(s.Volumes, workload.Volume{Name: EnvsVolume, Limit: &limit})
	}
	tools := workload.Unit{
		Name: ToolsContainer, Image: toolsImage.Ref, ReadOnlyRoot: true,
		Command: []string{"/" + model.ProductName},
		Args:    []string{"runner", "install", "--to", tool},
		Mounts:  []workload.Mount{mount},
	}
	var appMounts []workload.Mount
	if conf := PixiConfig(o.Mirror); conf != "" {
		tools.Args = append(tools.Args, "--pixi-config", path.Join(at.Dir, pixiConfFolder))
		tools.Env = []workload.Env{{Name: PixiConfigEnv, Value: base64.StdEncoding.EncodeToString([]byte(conf))}}
		// The install step only: the person's own code runs in the app.
		env = append(env, workload.Env{Name: "TAPAS_PIXI_MIRROR", Value: o.Mirror.url()})
		// Only the tools step writes the config.
		pixiConf := workload.Mount{Volume: Volume, Path: PixiConfDir, SubPath: pixiConfFolder, ReadOnly: true}
		mounts = append(mounts, pixiConf)
		appMounts = append(appMounts, pixiConf)
		if o.Mirror.ConfigMap != "" {
			// Optional: a namespace without the bundle still starts its
			// pods, and the script then leaves SSL_CERT_FILE alone.
			s.Volumes = append(s.Volumes, workload.Volume{Name: TrustVolume, ConfigMap: &workload.ConfigMapFiles{
				Name: o.Mirror.ConfigMap, Keys: []string{o.Mirror.Key}, Optional: true,
			}})
			trust := workload.Mount{Volume: TrustVolume, Path: TrustDir, ReadOnly: true}
			mounts = append(mounts, trust)
			appMounts = append(appMounts, trust)
			env = append(env, workload.Env{Name: "TAPAS_TRUST_FILE", Value: path.Join(TrustDir, o.Mirror.Key)})
		}
		// A workflow folder's lockfile is a colleague's, and a source
		// package in it runs its build code during the install: it never
		// gets the mirror's credentials, which are the platform's.
		if o.Mirror.AuthSecret != "" && src.Folder == "" {
			// The install step only: the person's own code runs in the
			// app. Required, so a pod waits for the Secret instead of
			// installing without it. World-readable because pods run as
			// a non-root uid with no fsGroup (see workload.SecretFiles).
			s.Volumes = append(s.Volumes, workload.Volume{Name: MirrorAuthVolume, Secret: &workload.SecretFiles{
				Bundle: o.Mirror.AuthSecret, Keys: []string{MirrorAuthKey}, WorldReadable: true,
			}})
			mounts = append(mounts, workload.Mount{Volume: MirrorAuthVolume, Path: MirrorAuthDir, ReadOnly: true})
			env = append(env, workload.Env{Name: MirrorAuthEnv, Value: path.Join(MirrorAuthDir, MirrorAuthKey)})
		}
	}
	run := script
	if src.Folder != "" {
		run = folderScript
	}
	if src.Spare && src.Files == nil && src.Folder == "" {
		// Every other pod keeps its spec.
		run = `trap '[ $? = 0 ] || sh "${JAVO_ENV_DEFAULT%/envs/*}/` + spareScript + `" tidy "${dir:-}"' EXIT
` + run
	}
	s.Steps = append(s.Steps, tools, workload.Unit{
		Name: InstallContainer, Image: image,
		Command: []string{"sh", "-c", run}, Env: env, Mounts: mounts,
	})
	s.Pull(toolsImage.PullSecrets)
	mount.ReadOnly = true
	app.Mounts = append(app.Mounts, mount)
	if o.EnvsLimit != nil {
		app.Mounts = append(app.Mounts, workload.Mount{Volume: EnvsVolume, Path: path.Join(NodeEnvsRoot, NodeEnvsSubPath), SubPath: NodeEnvsSubPath, ReadOnly: true})
	}
	app.Mounts = append(app.Mounts, appMounts...)
	return nil
}

// Slug is name as a file name of EnvsDir: letters, digits, dot, dash and
// underscore, anything else a dash; "environment" when nothing is left.
func Slug(name string) string {
	out := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_') {
			return r
		}
		return '-'
	}, name)
	if strings.Trim(out, ".-") == "" {
		return "environment"
	}
	return out
}

// Fits is nil when files are small enough to hand to a pod.
func Fits(files model.EnvironmentFiles) error {
	_, _, err := check(&files)
	return err
}

func check(files *model.EnvironmentFiles) (toml, lock string, err error) {
	toml, lock = encode(files.Manifest), encode(files.Lock)
	if n := len(toml) + len(lock); n > MaxEncoded {
		return "", "", fmt.Errorf("its files take %d KiB compressed and at most %d KiB fit in a pod", n>>10, MaxEncoded>>10)
	}
	return toml, lock, nil
}

// encode is s gzipped, in standard base64.
func encode(s string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
