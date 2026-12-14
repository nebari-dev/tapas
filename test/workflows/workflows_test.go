// Package workflows checks the rules every GitHub Actions workflow in
// .github/workflows must follow, so a new workflow or step cannot quietly
// widen what a workflow run can do:
//   - every action is pinned to a full commit SHA (a tag can be moved);
//   - the workflow-wide token is read-only: write scopes go on the job that
//     needs them;
//   - only main writes caches, so no branch, pull request or tag can plant
//     a cache that main then restores;
//   - a job in the release environment restores no cache (Actions cache or
//     image layer cache), and neither does any other job of its workflow
//     (they compile what it signs), nor takes another run's artifacts: what
//     it signs is built from the tagged commit alone;
//   - repository and organisation secrets (anything but GITHUB_TOKEN) and
//     OIDC tokens reach only jobs bound to an environment, whose deployment
//     rules say which refs may run them (release: tags v*; ui-preview and
//     branch-images: any branch of this repository), and a job reads only
//     the secrets its environment allows (branch-images: the Quay login);
//   - a job in the branch-images environment, like release, restores no cache;
//   - actions/checkout does not leave the token in .git/config.
package workflows

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type step struct {
	Name string         `json:"name"`
	Uses string         `json:"uses"`
	If   any            `json:"if"`
	With map[string]any `json:"with"`
}

type job struct {
	Permissions any    `json:"permissions"`
	Environment any    `json:"environment"`
	Uses        string `json:"uses"`
	Steps       []step `json:"steps"`
}

type workflow struct {
	Permissions any                        `json:"permissions"`
	Jobs        map[string]json.RawMessage `json:"jobs"`
}

var (
	pinned     = regexp.MustCompile(`^[^@\s]+@[0-9a-f]{40}$`)
	pinnedDock = regexp.MustCompile(`^docker://[^@\s]+@sha256:[0-9a-f]{64}$`)
	expr       = regexp.MustCompile(`\$\{\{(.*?)\}\}`)
	secretRef  = regexp.MustCompile(`\bsecrets\b(\s*\.\s*[A-Za-z0-9_]+)?`)
	mainOnly   = regexp.MustCompile(`github\.ref\s*==\s*'refs/heads/main'`)
)

// secretsIn names the secrets a job bound to each environment may read;
// nil allows any. ui-preview uploads the pull requests' UI previews.
var secretsIn = map[string][]string{
	"release":    nil,
	"ui-preview": {"CLOUDFLARE_ACCOUNT_ID", "CLOUDFLARE_API_TOKEN"},
	// branch-images copies each branch's image to quay.io (branch-image.yml).
	"branch-images": {"QUAY_USERNAME", "QUAY_TOKEN"},
}

// notAllowed lists the secrets of used that environment env does not allow.
func notAllowed(env string, used []string) []string {
	allowed, ok := secretsIn[env]
	if ok && allowed == nil {
		return nil
	}
	var out []string
	for _, s := range used {
		if !slices.Contains(allowed, s) {
			out = append(out, s)
		}
	}
	return out
}

// usesOK says whether a uses: value names exactly one immutable thing.
func usesOK(uses string) bool {
	return strings.HasPrefix(uses, "./") || pinned.MatchString(uses) || pinnedDock.MatchString(uses)
}

// readOnly says whether a permissions value grants no write scope.
func readOnly(p any) bool {
	switch v := p.(type) {
	case string:
		return v == "read-all" || v == "{}"
	case map[string]any:
		for _, level := range v {
			if level != "read" && level != "none" {
				return false
			}
		}
		return true
	}
	return false
}

// grants says whether a permissions value gives scope write.
func grants(p any, scope string) bool {
	switch v := p.(type) {
	case string:
		return v == "write-all"
	case map[string]any:
		return v[scope] == "write"
	}
	return false
}

func environmentName(e any) string {
	switch v := e.(type) {
	case string:
		return v
	case map[string]any:
		s, _ := v["name"].(string)
		return s
	}
	return ""
}

// secretsUsed lists the secrets a job's expressions read, other than the
// run's own GITHUB_TOKEN; "secrets" alone means the whole set (toJSON).
func secretsUsed(raw []byte) []string {
	seen := map[string]bool{}
	for _, m := range expr.FindAllSubmatch(raw, -1) {
		for _, s := range secretRef.FindAllSubmatch(m[1], -1) {
			name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(s[1])), "."))
			if name == "GITHUB_TOKEN" {
				continue
			}
			if name == "" {
				name = "secrets"
			}
			seen[name] = true
		}
	}
	var out []string
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// problems lists every rule a workflow file breaks.
func problems(file string, src []byte) []string {
	var out []string
	add := func(format string, args ...any) {
		out = append(out, file+": "+fmt.Sprintf(format, args...))
	}
	var w workflow
	if err := yaml.Unmarshal(src, &w); err != nil {
		return []string{file + ": " + err.Error()}
	}
	if w.Permissions == nil {
		add("no top-level permissions (the repository default applies)")
	} else if !readOnly(w.Permissions) {
		add("top-level permissions grant a write scope; give it to the job that needs it")
	}
	ids := make([]string, 0, len(w.Jobs))
	for id := range w.Jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	// A workflow with a job in the release environment publishes what its
	// other jobs build (the release compiles javo in jobs of their own).
	releases := false
	for _, id := range ids {
		var j job
		if json.Unmarshal(w.Jobs[id], &j) == nil && environmentName(j.Environment) == "release" {
			releases = true
		}
	}
	for _, id := range ids {
		raw := w.Jobs[id]
		var j job
		if err := json.Unmarshal(raw, &j); err != nil {
			add("job %s: %v", id, err)
			continue
		}
		env := environmentName(j.Environment)
		if j.Uses != "" && !usesOK(j.Uses) {
			add("job %s: %q is not pinned to a commit SHA", id, j.Uses)
		}
		if s := notAllowed(env, secretsUsed(raw)); len(s) > 0 {
			add("job %s: reads %s outside an environment that allows it", id, strings.Join(s, ", "))
		}
		if grants(j.Permissions, "id-token") && env == "" {
			add("job %s: gets an OIDC token (id-token: write) without an environment", id)
		}
		for i, s := range j.Steps {
			where := fmt.Sprintf("job %s step %d (%s)", id, i+1, s.Name+s.Uses)
			if s.Uses == "" {
				continue
			}
			if !usesOK(s.Uses) {
				add("%s: %q is not pinned to a commit SHA", where, s.Uses)
			}
			action, _, _ := strings.Cut(s.Uses, "@")
			cond, _ := s.If.(string)
			_, layerCache := s.With["cache-from"]
			restores := layerCache || action == "actions/cache" || action == "actions/cache/restore"
			switch {
			case (env == "release" || env == "branch-images") && restores:
				add("%s: restores a cache in the %s environment; what it publishes is built from the commit alone", where, env)
			case releases && restores:
				add("%s: restores a cache in a workflow that publishes a release; what it publishes is built from the commit alone", where)
			}
			if _, otherRun := s.With["run-id"]; releases && action == "actions/download-artifact" && otherRun {
				add("%s: takes artifacts of another run into a release; only this run's jobs build what it publishes", where)
			}
			switch action {
			case "actions/cache":
				add("%s: actions/cache saves from every ref; use actions/cache/restore and a main-only actions/cache/save", where)
			case "actions/cache/save":
				if !mainOnly.MatchString(cond) {
					add("%s: saves a cache outside main (needs if: github.ref == 'refs/heads/main')", where)
				}
			case "actions/checkout":
				if v, ok := s.With["persist-credentials"]; !ok || v != false {
					add("%s: actions/checkout without persist-credentials: false", where)
				}
			}
		}
	}
	return out
}

func TestEveryWorkflowFollowsTheRules(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.y*ml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range problems(filepath.Base(f), src) {
			t.Error(p)
		}
	}
}

// Each rule, on a workflow that breaks it, so the check above cannot pass by
// checking nothing.
func TestTheRulesCatchWhatTheyAreFor(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	cases := map[string]struct {
		src  string
		want string
	}{
		"tag instead of SHA": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/setup-go@v7\n",
			`"actions/setup-go@v7" is not pinned`,
		},
		"short SHA": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/setup-go@b7ad1da\n",
			"is not pinned",
		},
		"reusable workflow by branch": {
			"permissions: {contents: read}\njobs:\n  a:\n    uses: org/repo/.github/workflows/x.yml@main\n",
			"is not pinned",
		},
		"no top-level permissions": {
			"jobs:\n  a:\n    steps: []\n",
			"no top-level permissions",
		},
		"top-level write": {
			"permissions: {contents: read, packages: write}\njobs:\n  a:\n    steps: []\n",
			"top-level permissions grant a write scope",
		},
		"write-all": {
			"permissions: write-all\njobs:\n  a:\n    steps: []\n",
			"top-level permissions grant a write scope",
		},
		"combined cache": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/cache@" + sha + "\n",
			"actions/cache saves from every ref",
		},
		"cache saved from any ref": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/cache/save@" + sha + "\n",
			"saves a cache outside main",
		},
		"cache saved from pull requests too": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/cache/save@" + sha + "\n        if: github.ref != 'refs/heads/main'\n",
			"saves a cache outside main",
		},
		"release built on a restored cache": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: release\n    steps:\n      - uses: actions/cache/restore@" + sha + "\n",
			"restores a cache in the release environment",
		},
		"release image built on a layer cache": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: release\n    steps:\n      - uses: docker/build-push-action@" + sha + "\n        with:\n          cache-from: type=registry,ref=ghcr.io/o/r\n",
			"restores a cache in the release environment",
		},
		"secret outside an environment": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - run: echo\n        env:\n          T: ${{ secrets.QUAY_TOKEN }}\n",
			"reads QUAY_TOKEN outside an environment that allows it",
		},
		"secret in another environment": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: staging\n    steps:\n      - uses: docker/login-action@" + sha + "\n        with:\n          password: ${{ secrets.QUAY_TOKEN }}\n",
			"reads QUAY_TOKEN outside an environment that allows it",
		},
		"release secret in the preview environment": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: ui-preview\n    steps:\n      - run: echo\n        env:\n          T: ${{ secrets.QUAY_TOKEN }}\n",
			"reads QUAY_TOKEN outside an environment that allows it",
		},
		"another secret in the branch-images environment": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: branch-images\n    steps:\n      - run: echo\n        env:\n          T: ${{ secrets.HOMEBREW_TAP_TOKEN }}\n",
			"reads HOMEBREW_TAP_TOKEN outside an environment that allows it",
		},
		"release binaries compiled on a restored cache in another job": {
			"permissions: {contents: read}\njobs:\n  compile:\n    steps:\n      - uses: actions/cache/restore@" + sha + "\n" +
				"  publish:\n    environment: release\n    steps: []\n",
			"restores a cache in a workflow that publishes a release",
		},
		"release image built on a layer cache in another job": {
			"permissions: {contents: read}\njobs:\n  image:\n    steps:\n      - uses: docker/build-push-action@" + sha + "\n        with:\n          cache-from: type=gha\n" +
				"  publish:\n    environment: release\n    steps: []\n",
			"restores a cache in a workflow that publishes a release",
		},
		"release takes an artifact of another run": {
			"permissions: {contents: read}\njobs:\n  publish:\n    environment: release\n    steps:\n      - uses: actions/download-artifact@" + sha + "\n        with:\n          run-id: 123\n",
			"takes artifacts of another run",
		},
		"release compile job takes an artifact of another run": {
			"permissions: {contents: read}\njobs:\n  compile:\n    steps:\n      - uses: actions/download-artifact@" + sha + "\n        with:\n          run-id: 123\n" +
				"  publish:\n    environment: release\n    steps: []\n",
			"takes artifacts of another run",
		},
		"branch images built on a restored cache": {
			"permissions: {contents: read}\njobs:\n  a:\n    environment: branch-images\n    steps:\n      - uses: actions/cache/restore@" + sha + "\n",
			"restores a cache in the branch-images environment",
		},
		"every secret at once": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - run: echo\n        env:\n          ALL: ${{ toJSON(secrets) }}\n",
			"reads secrets outside an environment that allows it",
		},
		"OIDC token without an environment": {
			"permissions: {contents: read}\njobs:\n  a:\n    permissions: {id-token: write}\n    steps: []\n",
			"without an environment",
		},
		"checkout keeps the token": {
			"permissions: {contents: read}\njobs:\n  a:\n    steps:\n      - uses: actions/checkout@" + sha + "\n",
			"without persist-credentials: false",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(problems("x.yml", []byte(c.src)), "\n")
			if !strings.Contains(got, c.want) {
				t.Fatalf("want a problem containing %q, got:\n%s", c.want, got)
			}
		})
	}

	ok := "permissions: {contents: read}\njobs:\n" +
		"  build:\n    steps:\n" +
		"      - uses: actions/checkout@" + sha + "\n        with:\n          persist-credentials: false\n" +
		"      - uses: actions/cache/restore@" + sha + "\n" +
		"      - uses: actions/cache/save@" + sha + "\n        if: github.ref == 'refs/heads/main' && steps.c.outputs.cache-hit != 'true'\n" +
		"      - run: echo\n        env:\n          GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}\n" +
		"  preview:\n    environment: ui-preview\n    steps:\n" +
		"      - run: echo\n        env:\n          T: ${{ secrets.CLOUDFLARE_API_TOKEN }}\n          A: ${{ secrets.CLOUDFLARE_ACCOUNT_ID }}\n" +
		"  quay:\n    environment: branch-images\n    steps:\n" +
		"      - uses: docker/login-action@" + sha + "\n        with:\n          username: ${{ secrets.QUAY_USERNAME }}\n          password: ${{ secrets.QUAY_TOKEN }}\n"
	if p := problems("ok.yml", []byte(ok)); len(p) > 0 {
		t.Fatalf("a workflow that follows every rule is refused:\n%s", strings.Join(p, "\n"))
	}

	// A release compiled in a job of its own, which hands the binaries over
	// as an artifact of the same run.
	release := "permissions: {contents: read}\njobs:\n" +
		"  compile:\n    steps:\n" +
		"      - uses: actions/upload-artifact@" + sha + "\n        with:\n          name: bin\n" +
		"  release:\n    environment: {name: release}\n    permissions: {id-token: write, packages: write}\n    steps:\n" +
		"      - uses: docker://alpine@sha256:" + strings.Repeat("a", 64) + "\n" +
		"      - uses: actions/download-artifact@" + sha + "\n        with:\n          name: bin\n" +
		"      - run: echo\n        env:\n          T: ${{ secrets.QUAY_TOKEN }}\n"
	if p := problems("release.yml", []byte(release)); len(p) > 0 {
		t.Fatalf("a release that follows every rule is refused:\n%s", strings.Join(p, "\n"))
	}
}
