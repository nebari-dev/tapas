package apps_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/controller/workspace/guidetest"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
)

// editingGuide is the guide's section on changing an app in a draft.
const editingGuide = "Change an app the person can edit"

// chatAgent runs the guide's commands as bob's chat app runs them: only
// JAVO_API_SOCKET and JAVO_CODE_URL, both the real agent helper holding
// the chat app's own token, javo-api and javo-draft on PATH, git with no
// identity of its own and no terminal.
type chatAgent struct {
	t        *testing.T
	token    string
	commands []string
	env      []string
	subst    *strings.Replacer
}

func newChatAgent(t *testing.T, f *codeFixture, tok string) *chatAgent {
	t.Helper()
	for _, tool := range []string{"node", "git", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	api, err := url.Parse(f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	h := agenthelper.Handler(agenthelper.Config{API: api, Token: tok, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	sockDir, err := os.MkdirTemp("", "helper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	onSocket := &http.Server{Handler: h}
	go func() { _ = onSocket.Serve(ln) }()
	t.Cleanup(func() { onSocket.Close() })
	onTCP := httptest.NewServer(h)
	t.Cleanup(onTCP.Close)

	bin := t.TempDir()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{"javo-api": "pod/javo-api/javo-api.mjs", "javo-draft": "pod/bin/javo-draft"} {
		wrapper := "#!/bin/sh\nexec node " + filepath.Join(root, script) + ` "$@"` + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	me := f.GetWorkspace(apitest.AliceID, "report")
	return &chatAgent{
		t: t, token: tok, commands: guideCommands(t),
		env: []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
			"JAVO_API_SOCKET=" + sock, "JAVO_CODE_URL=" + onTCP.URL + "/api/code",
			// No preview runs here: report at once instead of waiting for one.
			"JAVO_DRAFT_WAIT=0",
		},
		subst: strings.NewReplacer("OWNER", me.Owner, "NAME", me.Name, "<draft>", "priority",
			"<what it does>", "Add a priority column", "<file>", "app.py"),
	}
}

// guide is the guide's command that starts with prefix (guidetest.Find),
// with its placeholders filled in.
func (a *chatAgent) guide(prefix string) string {
	a.t.Helper()
	c, ok := guidetest.Find(a.commands, prefix)
	if !ok {
		a.t.Fatalf("the guide runs no %q; its commands: %q", prefix, a.commands)
	}
	return a.subst.Replace(c)
}

// guideCommands are the commands of the guide's editingGuide section.
func guideCommands(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "controller", "workspace", "agents_guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	section, ok := guidetest.Section(string(b), editingGuide)
	if !ok {
		t.Fatalf("the guide has no section %q", editingGuide)
	}
	return guidetest.Commands(section)
}

// run runs the guide's command that starts with prefix in dir, answering
// what it printed and its exit code.
func (a *chatAgent) run(dir, prefix string) (string, int) {
	a.t.Helper()
	line := a.guide(prefix)
	cmd := exec.Command("bash", "-c", line)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, a.env, nil
	out, err := cmd.CombinedOutput()
	a.t.Logf("$ %s\n%s", line, out)
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			a.t.Fatalf("%s: %v", prefix, err)
		}
		return string(out), exit.ExitCode()
	}
	return string(out), 0
}

func (a *chatAgent) mustRun(dir, prefix string) string {
	a.t.Helper()
	out, code := a.run(dir, prefix)
	if code != 0 {
		a.t.Fatalf("%s exited %d:\n%s", a.guide(prefix), code, out)
	}
	return out
}

type agentDraft struct {
	Name, Title string
	Author      struct{ ID string }
	Conflicts   []string
}

func (f *codeFixture) bobsDrafts(t *testing.T) []agentDraft {
	t.Helper()
	return apitest.Decode[struct{ Items []agentDraft }](t, f.Do("GET", "/api/workspaces/report/drafts?owner="+apitest.AliceID, "", f.Session(apitest.BobID))).Items
}

// chatAgentOf is a codeFixture with who's chat app, and its agent.
func chatAgentOf(t *testing.T, who string) (*codeFixture, *chatAgent) {
	t.Helper()
	chatTpl := apitest.CodingAgentTemplate()
	chatTpl.Name, chatTpl.Spec.Kind, chatTpl.Spec.APIToken = "chat", "chat", true
	chat := gatewaytest.Workspace("chat", who, "Chat")
	chat.Template = "chat"
	f := newCodeFixture(t, chatTpl, chat)
	tok, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "chat", Owner: who, Scope: token.ScopeReadWrite,
		App: &token.App{Namespace: chat.Namespace, Name: chat.ObjectName(), Short: "chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, newChatAgent(t, f, tok)
}

// Bob asks his chat for a change to alice's app, which she lets him edit:
// his chat's agent follows the guide's "Change an app the person can edit"
// to the letter, with the chat app's own token held by its helper. The
// draft is his, under the title he would read, and the live app does not
// change. When alice then publishes a change to the same file, the guide's
// steps bring the draft up to date from a new folder (a new conversation),
// settle the clash the way bob chose, and the draft no longer clashes.
func TestChatAgentFollowsTheGuideToEditAnApp(t *testing.T) {
	t.Parallel()
	f, a := chatAgentOf(t, apitest.BobID)

	project := t.TempDir()
	if out := a.mustRun(project, "javo-draft list"); !strings.Contains(out, apitest.AliceID+"/report") {
		t.Fatalf("the list does not name alice's app:\n%s", out)
	}
	a.mustRun(project, "javo-draft open")
	work := filepath.Join(project, "report")
	// Nothing changed yet: no draft that is the live app.
	if out, code := a.run(work, `javo-draft save "`); code == 0 || len(f.bobsDrafts(t)) != 0 {
		t.Fatalf("saved a draft with no change:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(work, "app.py"), []byte("print('priority')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.mustRun(work, "javo-draft save \"")
	if d := f.bobsDrafts(t); len(d) != 1 || d[0].Name != "priority" || d[0].Author.ID != apitest.BobID || d[0].Title != "Add a priority column" {
		t.Fatalf("drafts after the save: %+v", d)
	}
	if live := f.liveFile(t); live != "print('hi')\n" {
		t.Fatalf("the live app changed: %q", live)
	}
	a.mustRun(work, "javo-draft status")

	// Alice changes the same file in the live app.
	head := f.pushDraft(t, apitest.AliceID, "colours", "Colour the totals")
	if code, body := f.publish(apitest.AliceID, apitest.AliceID, "colours", head); code != http.StatusOK {
		t.Fatalf("alice publishes: %d %s", code, body)
	}
	if d := f.bobsDrafts(t); len(d) != 1 || strings.Join(d[0].Conflicts, ",") != "app.py" {
		t.Fatalf("bob's draft does not clash on app.py: %+v", d)
	}

	// A new conversation: the clone of the first is not where it starts.
	again := t.TempDir()
	a.mustRun(again, "javo-draft open")
	work = filepath.Join(again, "report")
	if b, _ := os.ReadFile(filepath.Join(work, "app.py")); string(b) != "print('priority')\n" {
		t.Fatalf("open did not bring back the draft: app.py %q", b)
	}
	out, code := a.run(work, "javo-draft update")
	if code != 3 || !strings.Contains(out, "app.py") {
		t.Fatalf("update: exit %d, want 3 naming app.py:\n%s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "app.py")); !strings.Contains(string(b), "your draft") || !strings.Contains(string(b), "the live app") {
		t.Fatalf("app.py does not mark the two versions in plain words:\n%s", b)
	}
	// Saving before the clash is settled is refused, and saves nothing.
	if out, code := a.run(work, "javo-draft save$"); code == 0 {
		t.Fatalf("saved with the clash unsettled:\n%s", out)
	}
	// Bob chose the live app's version.
	a.mustRun(work, "javo-draft keep live")
	a.mustRun(work, "javo-draft save$")
	d := f.bobsDrafts(t)
	if len(d) != 1 || len(d[0].Conflicts) != 0 || d[0].Title != "Add a priority column" {
		t.Fatalf("bob's draft after the update: %+v", d)
	}
	if live := f.liveFile(t); live != "print('Colour the totals')\n" {
		t.Fatalf("the live app changed: %q", live)
	}

	// Once published, the same name in the same folder is a new draft from
	// the live app, not the old one again.
	head = strings.TrimSpace(a.mustRunGit(work, "rev-parse", "HEAD"))
	if code, body := f.publish(apitest.AliceID, apitest.BobID, "priority", head); code != http.StatusOK {
		t.Fatalf("alice publishes bob's draft: %d %s", code, body)
	}
	if out := a.mustRun(again, "javo-draft open"); !strings.Contains(out, "new one") {
		t.Fatalf("open after the draft was published:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "app.py")); string(b) != "print('Colour the totals')\n" {
		t.Fatalf("the new draft is not the live app: app.py %q", b)
	}
}

// mustRunGit runs git in dir as the agent's commands do.
func (a *chatAgent) mustRunGit(dir string, args ...string) string {
	a.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, a.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		a.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// Alice asks her chat to change her own app: the guide's steps end with the
// draft put live at once, with no approval, and the history says who made
// it. While the app holds a secret of hers, and for an editor's draft she
// has not looked at, her chat's publish waits for her.
func TestChatAgentPutsItsOwnersChangeLive(t *testing.T) {
	t.Parallel()
	f, a := chatAgentOf(t, apitest.AliceID)
	project := t.TempDir()
	work := filepath.Join(project, "report")
	change := func(text string) {
		t.Helper()
		a.mustRun(project, "javo-draft open")
		if err := os.WriteFile(filepath.Join(work, "app.py"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		a.mustRun(work, "javo-draft save \"")
	}
	change("print('priority')\n")
	if out := a.mustRun(work, "javo-draft publish"); !strings.Contains(out, "is live") {
		t.Fatalf("publish said:\n%s", out)
	}
	if live := f.liveFile(t); live != "print('priority')\n" {
		t.Fatalf("the live app: %q", live)
	}

	bobs := f.pushDraft(t, apitest.BobID, "colours", "Colour the totals")
	if p := a.propose(t, f, apitest.BobID, "colours", bobs); p.State != "pending" {
		t.Fatalf("bob's draft: %q", p.State)
	}

	f.WithSecretKeys()
	f.CreateSecret(f.Session(apitest.AliceID), "API_KEY", apitest.SecretValue)
	if w := f.Do("PUT", "/api/workspaces/report/env", `{"env":[{"name":"KEY","secret":"API_KEY"}]}`, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("bind a secret: %d %s", w.Code, w.Body)
	}
	change("print('again')\n")
	if out := a.mustRun(work, "javo-draft publish"); !strings.Contains(out, "/approvals/") {
		t.Fatalf("publish to an app with a secret said:\n%s", out)
	}
	if live := f.liveFile(t); live != "print('priority')\n" {
		t.Fatalf("the live app changed: %q", live)
	}
}

// propose asks, with the chat's token, for author's draft to be put live.
func (a *chatAgent) propose(t *testing.T, f *codeFixture, author, draft, head string) apitest.PlanJSON {
	t.Helper()
	w := f.Bearer("POST", "/api/plans", `{"source":"mcp:chat","proposal":{"action":"publish-draft","target":"report","params":{"author":"`+author+`","draft":"`+draft+`","head":"`+head+`"}}}`, a.token, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[apitest.PlanJSON](t, w)
}
