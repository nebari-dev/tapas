//go:build e2e

package e2e

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/controller/workspace/guidetest"
	"github.com/nebari-dev/javo/internal/podspec"
)

// editingGuide is the API guide's section on changing an app in a draft.
const editingGuide = "Change an app the person can edit"

// Streamlit pages for the drafts: each a valid app.py that differs on the
// same line, so the two changes clash.
const (
	bobsPage   = "import streamlit as st\n\nst.title(\"Report, by priority\")\n"
	alicesPage = "import streamlit as st\n\nst.title(\"Report, in colour\")\n"
)

// chatPod runs the API guide's commands in a person's chat app, as its
// coding agent does: in the app container, through pod-user.sh (the
// environment's git and node, javo-api and javo-draft on PATH), with only
// the variables the pod has (JAVO_API_SOCKET and JAVO_CODE_URL to the
// helper, which holds the chat app's own token). kubectl exec does not
// enter the agent's Landlock lock; the folders used are the home's.
type chatPod struct {
	t        *testing.T
	pod      string
	commands []string
	subst    *strings.Replacer
}

// exec runs script in the chat app's container, answering what it printed
// and its exit code.
func (c *chatPod) exec(dir, script string) (string, int) {
	c.t.Helper()
	cmd := exec.Command("kubectl", "-n", appsNS, "exec", c.pod, "-c", podspec.ContainerName, "--",
		"/opt/javo/pod-user.sh", "bash", "-c", `cd "$1" && eval "$2"`, "guide", dir, script)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	c.t.Logf("$ %s\n%s", script, out)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	c.t.Fatalf("kubectl exec: %v\n%s", err, out)
	return "", 0
}

// guide runs the guide's command that starts with prefix (guidetest.Find)
// in dir, with its placeholders filled in.
func (c *chatPod) guide(dir, prefix string) (string, int) {
	c.t.Helper()
	line, ok := guidetest.Find(c.commands, prefix)
	if !ok {
		c.t.Fatalf("the guide runs no %q; its commands: %q", prefix, c.commands)
	}
	return c.exec(dir, c.subst.Replace(line))
}

func (c *chatPod) mustGuide(dir, prefix string) string {
	c.t.Helper()
	out, code := c.guide(dir, prefix)
	if code != 0 {
		c.t.Fatalf("%s exited %d:\n%s", prefix, code, out)
	}
	return out
}

type e2eDraft struct {
	Name, Title, Head string
	Author            struct{ ID string }
	Conflicts         []string
	Preview           *struct{ URL string }
}

func (s *session) drafts(owner, name string) []e2eDraft {
	s.t.Helper()
	var out struct{ Items []e2eDraft }
	s.json(http.MethodGet, "/api/workspaces/"+name+"/drafts?owner="+owner, nil, http.StatusOK, &out)
	return out.Items
}

// gitProxy is a local address that forwards to the gateway as its UI host,
// so git on this machine reaches /api/code without resolving *.localhost.
func gitProxy(t *testing.T) string {
	t.Helper()
	target := mustURL(t, uiBase())
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.Transport = newClient(t).Transport
	inner := rp.Director
	rp.Director = func(r *http.Request) {
		inner(r)
		r.Host = target.Host
	}
	srv := httptest.NewServer(rp)
	t.Cleanup(srv.Close)
	return srv.URL
}

// hostGit runs git on this machine in dir and fails the test on an error.
func hostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Alice", "-c", "user.email=alice@example.com"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Bob asks his chat to change alice's app, which she keeps in Tapas and lets
// him edit. His chat app's coding agent follows the API guide's "Change an
// app the person can edit" as written, from the guide mounted in its pod,
// with the credentials its pod really has: it finds the app, opens a draft,
// changes app.py and saves. The draft is bob's, under the title given, its
// preview opens for bob, and the live app is unchanged. Alice then publishes
// a change to the same line of app.py; the guide's steps, from a new folder
// as a new conversation starts, bring bob's draft up to date, keep the live
// app's version as bob chose, and the draft no longer clashes.
//
// It reconfigures the release (deploy/dev/editing.yaml: editing on, apps on
// subdomains of the dev apps host) and back, so it runs only alone, with
// JAVO_E2E_EDITING=1 (make e2e runs it after the other tests; make
// e2e-editing runs it by itself).
func TestChatAgentEditsAnAppByTheGuide(t *testing.T) {
	if os.Getenv("JAVO_E2E_EDITING") != "1" {
		t.Skip("set JAVO_E2E_EDITING=1; it reconfigures the deployment")
	}
	if !devValues() {
		t.Skip("needs kubectl exec on a dev cluster")
	}
	editingOn(t)
	alice, bob := newUser(t), newUser(t)
	aliceID, bobID := alice.me().ID, bob.me().ID

	// Alice's app, from the Streamlit sample, kept in Tapas, bob its editor.
	report := alice.createApp(map[string]any{"displayName": "e2e report", "template": "streamlit", "sample": true})
	alice.waitFor(report.Name, 8*time.Minute, running(t))
	alice.json(http.MethodPost, "/api/workspaces/"+report.Name+"/editing", nil, http.StatusOK, nil)
	alice.json(http.MethodPut, "/api/workspaces/"+report.Name+"/editors", map[string]any{"users": []string{bobID}, "editorsCanPublish": false}, http.StatusOK, nil)
	alice.waitFor(report.Name, 8*time.Minute, running(t))

	// Bob's chat app, as Home creates it.
	chat := bob.createApp(map[string]any{"displayName": "e2e chat", "template": "chat", "sample": true})
	bob.waitFor(chat.Name, 10*time.Minute, running(t))
	pod := appPod(t, kube(t), bobID, chat.Name)
	c := &chatPod{t: t, pod: pod.Name}
	guide, ok := guidetest.Section(c.mustExec("/", "cat "+workspace.APIGuidePath), editingGuide)
	if !ok {
		t.Fatalf("the guide in the chat app has no section %q", editingGuide)
	}
	c.commands = guidetest.Commands(guide)
	c.subst = strings.NewReplacer("OWNER", aliceID, "NAME", report.Name, "<draft>", "priority",
		"<what it does>", "Sort the report by priority", "<file>", "app.py")
	project := strings.TrimSpace(c.mustExec("/", `mktemp -d "${HOME:-/home/user}/e2e-drafts.XXXXXX"`))
	t.Cleanup(func() { c.exec("/", "rm -rf "+project) })

	if out := c.mustGuide(project, "javo-draft list"); !strings.Contains(out, aliceID+"/"+report.Name) {
		t.Fatalf("javo-draft list does not name alice's app:\n%s", out)
	}
	c.mustGuide(project, "javo-draft open")
	work := project + "/" + report.Name
	// The agent's own change: its file tool writes app.py.
	c.mustExec(work, `node -e 'require("fs").writeFileSync("app.py", Buffer.from(process.argv[1], "base64"))' `+base64.StdEncoding.EncodeToString([]byte(bobsPage)))
	c.mustGuide(work, `javo-draft save "`)

	var mine e2eDraft
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(3 * time.Second) {
		d := bob.drafts(aliceID, report.Name)
		if len(d) != 1 || d[0].Name != "priority" || d[0].Author.ID != bobID || d[0].Title != "Sort the report by priority" {
			t.Fatalf("drafts after bob's save: %+v", d)
		}
		if mine = d[0]; mine.Preview != nil && mine.Preview.URL != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bob's draft got no preview")
		}
	}
	bob.eventually(mine.Preview.URL, http.StatusOK, 8*time.Minute)
	var versions struct{ Items []struct{ Kind string } }
	alice.json(http.MethodGet, "/api/workspaces/"+report.Name+"/versions", nil, http.StatusOK, &versions)
	if len(versions.Items) != 1 {
		t.Fatalf("the live app changed with bob's draft: versions %+v", versions.Items)
	}
	c.mustGuide(work, "javo-draft status")

	// Alice changes the same line, with Git and her own token, and publishes.
	tok := alice.newAPIToken("e2e git", "read-write")
	dir := t.TempDir()
	remote := strings.Replace(gitProxy(t), "http://", "http://alice:"+tok.Token+"@", 1) + "/api/code/" + aliceID + "/" + report.Name + ".git"
	hostGit(t, dir, "clone", "--branch", "live", remote, "w")
	w := filepath.Join(dir, "w")
	hostGit(t, w, "switch", "-c", "drafts/"+aliceID+"/colour")
	if err := os.WriteFile(filepath.Join(w, "app.py"), []byte(alicesPage), 0o644); err != nil {
		t.Fatal(err)
	}
	hostGit(t, w, "commit", "-am", "Colour the report")
	hostGit(t, w, "push", "origin", "HEAD")
	head := hostGit(t, w, "rev-parse", "HEAD")
	alice.json(http.MethodPost, "/api/workspaces/"+report.Name+"/drafts/"+aliceID+"/colour/publish", map[string]any{"head": head}, http.StatusOK, nil)
	if d := bob.drafts(aliceID, report.Name); len(d) != 1 || strings.Join(d[0].Conflicts, ",") != "app.py" {
		t.Fatalf("bob's draft does not clash on app.py: %+v", d)
	}

	// A new conversation: a folder of its own.
	again := strings.TrimSpace(c.mustExec("/", `mktemp -d "${HOME:-/home/user}/e2e-drafts.XXXXXX"`))
	t.Cleanup(func() { c.exec("/", "rm -rf "+again) })
	c.mustGuide(again, "javo-draft open")
	work = again + "/" + report.Name
	if out, code := c.guide(work, "javo-draft update"); code != 3 || !strings.Contains(out, "app.py") {
		t.Fatalf("javo-draft update: exit %d, want 3 naming app.py:\n%s", code, out)
	}
	c.mustGuide(work, "javo-draft keep live")
	c.mustGuide(work, "javo-draft save$")
	d := bob.drafts(aliceID, report.Name)
	if len(d) != 1 || len(d[0].Conflicts) != 0 || d[0].Title != "Sort the report by priority" {
		t.Fatalf("bob's draft after bringing it up to date: %+v", d)
	}
	alice.json(http.MethodGet, "/api/workspaces/"+report.Name+"/versions", nil, http.StatusOK, &versions)
	if len(versions.Items) != 2 {
		t.Fatalf("the live app changed with bob's update: versions %+v", versions.Items)
	}
}

func (c *chatPod) mustExec(dir, script string) string {
	c.t.Helper()
	out, code := c.exec(dir, script)
	if code != 0 {
		c.t.Fatalf("%s exited %d:\n%s", script, code, out)
	}
	return out
}

// editingOn turns editing together on with apps on subdomains of the dev
// apps host (deploy/dev/editing.yaml). It records the release's revision
// first and, when the test ends, failed or not, rolls back to exactly that
// revision and waits for the javo pods to be ready again: undoing single
// values by hand can leave a config Tapas refuses (appsDomain set in path
// mode), and then the release never becomes ready.
func editingOn(t *testing.T) {
	t.Helper()
	var appsHost string
	if err := json.Unmarshal([]byte(userValue(t, "config.urls.appsHost")), &appsHost); err != nil || appsHost == "" {
		t.Fatalf("the release has no config.urls.appsHost to serve apps under: %v", err)
	}
	c := kube(t)
	before := releaseRevision(t)
	t.Cleanup(func() {
		helm(t, "rollback", "javo", strconv.Itoa(before), "--wait", "--timeout", "3m")
		waitRelease(t, c)
	})
	helm(t, "upgrade", "javo", "deploy/helm/javo", "--reuse-values", "-f", "deploy/dev/editing.yaml",
		"--set", "config.urls.appsDomain="+appsHost, "--wait", "--timeout", "3m")
	waitRelease(t, c)
}

// releaseRevision is the javo release's current revision (helm history).
func releaseRevision(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("helm", "history", "javo", "--namespace", gatewayNS, "--max", "1", "-o", "json")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm history: %v", err)
	}
	var revs []struct{ Revision int }
	if err := json.Unmarshal(out, &revs); err != nil || len(revs) != 1 || revs[0].Revision < 1 {
		t.Fatalf("helm history: %v %s", err, out)
	}
	return revs[0].Revision
}
