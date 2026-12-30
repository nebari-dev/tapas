//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/nebari-dev/javo/internal/controller/jobs"
	execkube "github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Jobs that make approved connector calls (spec
// docs/superpowers/specs/2026-12-04-job-connector-calls-design.md, test row
// "Whole path"): a job proposed with POST /api/plans and approved once in
// the browser runs a script that calls the fake connector
// (fakeconnector_test.go) through its agent helper at JAVO_MCP_URL.
//
// Every job runs jobScript, a small MCP client in Python's standard
// library, with what to do in its environment: E2E_STEPS, a JSON list of
// steps ({"call": tool, "arguments": {...}}, {"propose": body} to POST
// /api/plans through the helper, {"write": path under the home}), with
// @TAG@ replaced by the run's tag parameter. With E2E_FIRST set, a run's
// first attempt does those steps instead, prints E2E-FIRST-DONE and waits
// to be evicted. The script prints one line per step and exits 0, so a
// failed run is the platform's verdict on its calls, not the script's.
//
// The subtests that change the install or state every other subtest
// shares (the fake's pod, a tool's mode, the org rules, the gateway's
// environment, Landlock) run one after another on one owner; the others run
// in parallel, each with an owner of its own. Each subtest marks its calls
// with a value of its own and asserts only on calls carrying it.

// jobScript is the job's program (run as python -c, from E2E_SCRIPT).
const jobScript = `import json, os, sys, time, urllib.request, urllib.error
MCP = os.environ["JAVO_MCP_URL"]
TAG = os.environ.get("JAVO_PARAM_TAG", "")
HOME = os.path.expanduser("~")
sid = None
version = "2025-06-18"
seq = 0

def steps(name):
    raw = os.environ.get(name, "")
    return json.loads(raw.replace("@TAG@", TAG)) if raw else []

def post(msg):
    global sid
    h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
    if sid:
        h["Mcp-Session-Id"] = sid
        h["MCP-Protocol-Version"] = version
    req = urllib.request.Request(MCP, data=json.dumps(msg).encode(), headers=h, method="POST")
    with urllib.request.urlopen(req, timeout=120) as r:
        sid = r.headers.get("Mcp-Session-Id") or sid
        ctype = r.headers.get("Content-Type", "")
        body = r.read().decode()
    if "id" not in msg:
        return None
    if ctype.startswith("text/event-stream"):
        for line in body.splitlines():
            if line.startswith("data:"):
                m = json.loads(line[5:])
                if m.get("id") == msg["id"]:
                    return m
        raise RuntimeError("no answer in the event stream")
    return json.loads(body)

def request(method, params):
    global seq
    seq += 1
    m = post({"jsonrpc": "2.0", "id": seq, "method": method, "params": params})
    if "error" in m:
        raise RuntimeError(json.dumps(m["error"]))
    return m["result"]

def call(tool, args):
    global version
    if sid is None:
        r = request("initialize", {"protocolVersion": version, "capabilities": {}, "clientInfo": {"name": "e2e-job", "version": "1"}})
        version = r.get("protocolVersion", version)
        post({"jsonrpc": "2.0", "method": "notifications/initialized"})
    r = request("tools/call", {"name": tool, "arguments": args})
    text = " ".join(c.get("text", "") for c in r.get("content", []))
    print("CALL", tool, "error" if r.get("isError") else "ok", text[:600], flush=True)

def close():
    global sid
    if sid:
        req = urllib.request.Request(MCP, headers={"Mcp-Session-Id": sid, "MCP-Protocol-Version": version}, method="DELETE")
        try:
            urllib.request.urlopen(req, timeout=30).close()
        except Exception as e:
            print("CLOSE", e, flush=True)
        sid = None

def propose(body):
    req = urllib.request.Request(MCP[:-len("/mcp")] + "/api/plans", data=json.dumps(body).encode(), headers={"Content-Type": "application/json"}, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            print("PROPOSE", r.status, r.read().decode()[:600], flush=True)
    except urllib.error.HTTPError as e:
        print("PROPOSE", e.code, e.read().decode()[:600], flush=True)

def write(rel):
    try:
        with open(os.path.join(HOME, rel), "w") as f:
            f.write("e2e\n")
        print("WRITE", rel, "ok", flush=True)
    except OSError as e:
        print("WRITE", rel, "refused", e.errno, flush=True)

def run(todo):
    for s in todo:
        if "call" in s:
            call(s["call"], s.get("arguments", {}))
        elif "propose" in s:
            propose(s["propose"])
        elif "write" in s:
            write(s["write"])
    close()

first = steps("E2E_FIRST")
mark = os.path.join(HOME, ".e2e-first-" + TAG)
if first and not os.path.exists(mark):
    open(mark, "w").close()
    run(first)
    print("E2E-FIRST-DONE", flush=True)
    time.sleep(1200)
    sys.exit(1)
run(steps("E2E_STEPS"))
print("E2E-DONE", flush=True)
`

// jobCommand runs jobScript from the job's environment; changedCommand
// runs it too, but is another command (a "# comment" would not do: the
// command line drops it as a shell would).
const (
	jobCommand     = `python -c "import os;exec(os.environ['E2E_SCRIPT'])"`
	changedCommand = `python -c "import os;exec(os.environ['E2E_SCRIPT']);0"`
)

const (
	searchTool = fakeConnectorSlug + "__search_messages"
	sendTool   = fakeConnectorSlug + "__send_message"
	// emailRegoDeny is the description of deploy/policy/examples/email.rego's
	// deny "A job's mail goes only to its owner", which the kind install
	// loads (scripts/dev/up.sh).
	emailRegoDeny = "A job sends mail with nobody there to approve it, so it may address mail only to its owner, must name every recipient in the call, and may pass only the arguments the tool is known to take"
	// recipientDeny is the description of recipient-is-owner's rule "Mail
	// goes only to the job's owner"
	// (internal/connectors/policy/opa/jobtemplates/recipient_is_owner.rego).
	recipientDeny = "The mail names a recipient other than the job's owner, or one that could not be read as the owner's address"
)

// jcStep is one thing a job's script does (see jobScript).
type jcStep map[string]any

func callStep(tool string, args map[string]any) jcStep {
	return jcStep{"call": tool, "arguments": args}
}

// search is a call of the fake's read tool with query.
func search(query string) jcStep { return callStep(searchTool, map[string]any{"query": query}) }

// send is a call of the fake's write tool to the recipient to.
func send(to, subject string) jcStep {
	return callStep(sendTool, map[string]any{"to": []string{to}, "subject": subject, "body": "from an e2e job"})
}

// jobForm is the jobs form of a job that runs jobScript with steps (and
// first, for a run's first attempt, when not nil); its tag parameter
// defaults to tag.
func jobForm(display, tag string, steps, first []jcStep) map[string]any {
	env := []map[string]string{
		{"name": "E2E_SCRIPT", "value": jobScript},
		{"name": "E2E_STEPS", "value": mustJSON(steps)},
	}
	if first != nil {
		env = append(env, map[string]string{"name": "E2E_FIRST", "value": mustJSON(first)})
	}
	return map[string]any{
		"displayName": display, "template": "jobs-python", "engine": "command", "command": jobCommand,
		"parameters": []map[string]string{{"name": "tag", "type": "string", "default": tag}},
		"env":        env,
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// jcOwner is a person who owns jobs with connector calls: signed in with
// the dev Keycloak, which gives Tapas a verified email (local accounts have
// none, and recipient-is-owner needs one). propose is their personal token
// of scope propose, which an agent would hold; it is never printed.
type jcOwner struct {
	s       *session
	id      string
	name    string
	email   string
	propose string
}

// in is o reporting to t.
func (o *jcOwner) in(t *testing.T) *jcOwner {
	c := *o
	c.s = o.s.with(t)
	return &c
}

// newMailOwner makes a Keycloak account for t alone, with a verified email
// whose domain has a k (see WriteOutsideRulesRefused), signs it in, and
// removes the account, its Tapas person and its home when the test ends.
func newMailOwner(t *testing.T) *jcOwner {
	t.Helper()
	requireKeycloak(t)
	name := userName(t.Name())
	email := name + "@kelvin.example"
	pw := make([]byte, 18)
	if _, err := rand.Read(pw); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString(pw)
	k := newKeycloakAdmin(t)
	k.send(http.MethodPost, "/users", map[string]any{
		"username": name, "email": email, "emailVerified": true, "enabled": true, "firstName": "E2E", "lastName": "Owner",
		"credentials": []map[string]any{{"type": "password", "value": password, "temporary": false}},
	})
	t.Cleanup(func() { k.send(http.MethodDelete, "/users/"+k.id("/users?exact=true&username="+name), nil) })
	s := newSession(t)
	var id string
	t.Cleanup(func() {
		if id != "" {
			if err := kube(t).DeleteAllOf(context.Background(), &batchv1.Job{}, client.InNamespace(appsNS),
				client.MatchingLabels{model.LabelOwner: id, model.LabelRole: model.RoleHomePrepare},
				client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
				t.Errorf("delete the home prepare Job of %s: %v", name, err)
			}
		}
		javoCLI(t, "user", "remove", name, "--delete-home")
	})
	s.loginKeycloak(name, password)
	id = s.me().ID
	ensureHomeClaim(t, kube(t), id)
	tok := s.newAPIToken("e2e job connectors", "propose")
	return &jcOwner{s: s, id: id, name: name, email: email, propose: tok.Token}
}

// send calls the Keycloak admin API with a JSON body.
func (k *keycloakAdmin) send(method, path string, body any) {
	k.t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader([]byte(mustJSON(body)))
	}
	req, err := http.NewRequest(method, keycloakBase()+"/admin/realms/"+realm+path, r)
	if err != nil {
		k.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+k.token())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.http.Do(req)
	if err != nil {
		k.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		k.t.Fatalf("Keycloak admin %s %s: %d %s", method, path, resp.StatusCode, data)
	}
}

// proposal is the job-connectors plan body for the job named name.
func proposal(name string, form map[string]any, calls []string, rules []map[string]any) map[string]any {
	if rules == nil {
		rules = []map[string]any{}
	}
	job := mustJSON(map[string]any{"job": form, "calls": calls, "rules": rules})
	return map[string]any{"source": "mcp:e2e", "proposal": map[string]any{
		"action": "job-connectors", "target": name, "params": map[string]string{"job": job, "words": "Runs " + name + " with the connector calls it lists."},
	}}
}

// proposeAs posts body to /api/plans with token and returns the plan's id.
// Past the per-person limit (5 at once, one more every 10 s) it waits and
// tries again, as an agent would after a 429.
func proposeAs(t *testing.T, token string, body map[string]any) string {
	t.Helper()
	b := newBearer(t, token)
	for deadline := time.Now().Add(2 * time.Minute); ; {
		code, data := b.do(http.MethodPost, "/api/plans", body)
		if code == http.StatusTooManyRequests && time.Now().Before(deadline) {
			time.Sleep(11 * time.Second)
			continue
		}
		var p struct{ ID, State string }
		if code != http.StatusCreated || json.Unmarshal(data, &p) != nil || p.ID == "" || p.State != "pending" {
			t.Fatalf("propose: %d %s", code, data)
		}
		return p.ID
	}
}

// approve approves plan id as o in the browser.
func (o *jcOwner) approve(id string) {
	o.s.t.Helper()
	var p struct{ State, Error string }
	o.s.json(http.MethodPost, "/api/plans/"+id+"/approve", nil, http.StatusOK, &p)
	if p.State != "applied" {
		o.s.t.Fatalf("plan %s after approval: %+v", id, p)
	}
}

// jcJob is the part of GET /api/jobs/{name} these tests read.
type jcJob struct {
	Name       string
	AgentMade  bool
	Runs       []jcRun
	Connectors *struct {
		Calls      []struct{ Tool, Mode string }
		Valid      bool
		VoidReason string
	}
}

// jcRun is a run as GET /api/jobs/{name} shows it.
type jcRun struct {
	ID, Trigger, Outcome, Reason, Message, OutputPath string
}

func (o *jcOwner) job(name string) jcJob {
	o.s.t.Helper()
	var j jcJob
	o.s.json(http.MethodGet, "/api/jobs/"+name, nil, http.StatusOK, &j)
	return j
}

// makeJob proposes the job with the owner's token, approves it in the
// browser, checks the grant is shown valid, and deletes the job when the
// test ends.
func (o *jcOwner) makeJob(name string, form map[string]any, calls []string, rules []map[string]any) jcJob {
	t := o.s.t
	t.Helper()
	id := proposeAs(t, o.propose, proposal(name, form, calls, rules))
	o.approve(id)
	t.Cleanup(func() { o.s.do(http.MethodDelete, "/api/jobs/"+name, nil) })
	j := o.job(name)
	if j.Connectors == nil || !j.Connectors.Valid || len(j.Connectors.Calls) != len(calls) {
		t.Fatalf("job %s after approval: connectors %+v", name, j.Connectors)
	}
	return j
}

// start starts a run of job with the tag parameter and returns its id.
func (o *jcOwner) start(job, tag string) string {
	t := o.s.t
	t.Helper()
	var run struct{ ID string }
	body := map[string]any{"parameters": map[string]string{"tag": tag}}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
		resp, data := o.s.do(http.MethodPost, "/api/jobs/"+job+"/run", body)
		// The first run waits (503) until the owner has a uid.
		if resp.StatusCode == http.StatusServiceUnavailable && time.Now().Before(deadline) {
			continue
		}
		if resp.StatusCode != http.StatusCreated || json.Unmarshal(data, &run) != nil || run.ID == "" {
			t.Fatalf("run %s: %d %s", job, resp.StatusCode, data)
		}
		return run.ID
	}
}

// wait waits until run of job has ended and returns it, with its log
// written to the test's output.
func (o *jcOwner) wait(job, run string) jcRun {
	t := o.s.t
	t.Helper()
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		for _, r := range o.job(job).Runs {
			if r.ID == run && r.Outcome != "" && r.Outcome != "Running" {
				t.Logf("run %s of %s: %s %s %s\n%s", r.ID, job, r.Outcome, r.Reason, r.Message, o.log(job, run))
				return r
			}
		}
	}
	t.Fatalf("run %s of %s did not end", run, job)
	return jcRun{}
}

// runOnce starts a run of job with tag and waits for its end.
func (o *jcOwner) runOnce(job, tag string) jcRun {
	o.s.t.Helper()
	return o.wait(job, o.start(job, tag))
}

// log is the run's log ("" when it cannot be read yet).
func (o *jcOwner) log(job, run string) string {
	resp, data := o.s.do(http.MethodGet, "/api/jobs/"+job+"/runs/"+run+"/log", nil)
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("(log: %d %s)", resp.StatusCode, data)
	}
	return string(data)
}

func wantSucceeded(t *testing.T, r jcRun) {
	t.Helper()
	if r.Outcome != "Succeeded" {
		t.Fatalf("run %s ended %s %s %q, want Succeeded", r.ID, r.Outcome, r.Reason, r.Message)
	}
}

// wantRefused checks run failed with reason and exactly message.
func wantRefused(t *testing.T, r jcRun, reason reasons.Code, message string) {
	t.Helper()
	if r.Outcome != "Failed" || r.Reason != string(reason) || r.Message != message {
		t.Fatalf("run %s ended %s %s %q,\nwant Failed %s %q", r.ID, r.Outcome, r.Reason, r.Message, reason, message)
	}
}

// wantCalls checks the fake answered exactly n calls of tool carrying
// marker, and none of another tool.
func wantCalls(t *testing.T, f *fakeConnector, marker, tool string, n int) []fakeCall {
	t.Helper()
	got := f.callsWith(t, marker)
	for _, c := range got {
		if fakeConnectorSlug+"__"+c.Tool != tool {
			t.Fatalf("the fake answered %s with %q: %s", c.Tool, marker, c.Arguments)
		}
	}
	if len(got) != n {
		t.Fatalf("the fake answered %d calls of %s with %q, want %d: %+v", len(got), tool, marker, n, got)
	}
	return got
}

// pending is the owner's plans waiting for a decision.
func (o *jcOwner) pending() []json.RawMessage {
	o.s.t.Helper()
	var list []json.RawMessage
	o.s.json(http.MethodGet, "/api/plans", nil, http.StatusOK, &list)
	return list
}

// runPods are the pods of run (the run's row id) of the owner's job.
func (o *jcOwner) runPods(t *testing.T, job, run string) []corev1.Pod {
	t.Helper()
	k8sJob := jobs.RunName(&model.Job{Owner: o.id, Name: job}, run)
	var pods corev1.PodList
	if err := kube(t).List(context.Background(), &pods, client.InNamespace(appsNS), client.MatchingLabels{execkube.LabelJobName: k8sJob}); err != nil {
		t.Fatal(err)
	}
	return pods.Items
}

// upgrade runs helm upgrade --reset-then-reuse-values with args, which set
// the user value key (in --set syntax, a dot in a name escaped), and waits
// for the release; the cleanup gives key back the user-supplied value it had
// before (null when it had none), and is registered first so a partial
// upgrade is restored too. Not helm rollback, for the reason
// TestNamespaceModes gives. Not --reuse-values: with it, Helm v4 kept
// rendering a rules file set to null, though the stored values no longer had
// it.
func upgrade(t *testing.T, key string, args ...string) {
	t.Helper()
	c := kube(t)
	undo := []string{"--set-json", key + "=" + userValue(t, key)}
	base := []string{"upgrade", "javo", "deploy/helm/javo", "--reset-then-reuse-values", "--wait", "--timeout", "3m"}
	t.Cleanup(func() {
		helm(t, append(base, undo...)...)
		waitRelease(t, c)
	})
	helm(t, append(base, args...)...)
	waitRelease(t, c)
}

// userValue is the release's user-supplied value of key (in --set syntax)
// as JSON, "null" when it has none. helm runs here without the helm helper,
// which logs its output: the user values hold secrets, and only key's value
// leaves this function.
func userValue(t *testing.T, key string) string {
	t.Helper()
	cmd := exec.Command("helm", "get", "values", "javo", "--namespace", gatewayNS, "-o", "json")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm get values: %v", err)
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("helm get values: not JSON: %v", err)
	}
	for _, name := range splitKey(key) {
		m, ok := v.(map[string]any)
		if !ok {
			return "null"
		}
		if v, ok = m[name]; !ok {
			return "null"
		}
	}
	return mustJSON(v)
}

// splitKey splits a --set key at its dots, keeping escaped ones in names.
func splitKey(key string) []string {
	var names []string
	var b strings.Builder
	for i := 0; i < len(key); i++ {
		switch {
		case key[i] == '\\' && i+1 < len(key):
			i++
			b.WriteByte(key[i])
		case key[i] == '.':
			names = append(names, b.String())
			b.Reset()
		default:
			b.WriteByte(key[i])
		}
	}
	return append(names, b.String())
}

// releaseEnv is the value of name in the first container of every
// Deployment of the release, "" where it is not set.
func releaseEnv(t *testing.T, name string) map[string]string {
	t.Helper()
	var l appsv1.DeploymentList
	if err := kube(t).List(context.Background(), &l, client.InNamespace(gatewayNS), client.MatchingLabels{"app.kubernetes.io/instance": "javo", "app.kubernetes.io/name": "javo"}); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range l.Items {
		out[d.Name] = ""
		for _, e := range d.Spec.Template.Spec.Containers[0].Env {
			if e.Name == name {
				out[d.Name] = e.Value
			}
		}
	}
	return out
}

// TestJobConnectors proves the whole path, from proposal to approved job
// to scheduled and manual runs that call the fake connector, refusals and
// lapsed connections included. It is not parallel with other tests: some
// subtests restart the fake connector, change a tool's mode for everyone,
// or upgrade the release.
func TestJobConnectors(t *testing.T) {
	if !onKind() {
		t.Skip("needs the kind install: the fake connector, its rules and helm access to the release")
	}
	requireFakeConnector(t)
	requireKeycloak(t)
	// The fake's tools in the modes every subtest expects, whatever a run
	// stopped midway left them in.
	setToolModes(t, adminSession(t), registerFakeConnector(t), map[string]string{"send_message": "write", "search_messages": "read"})
	o := newMailOwner(t)

	// Journey 8. First, since it restarts the fake: every connection made
	// before then lapses.
	t.Run("LapsedConnection", func(t *testing.T) {
		o := o.in(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-lapsed"
		o.makeJob(name, jobForm(name, marker+"-schedule", []jcStep{search("@TAG@")}, nil), []string{searchTool}, nil)
		wantSucceeded(t, o.runOnce(name, marker+"-before"))
		wantCalls(t, f, marker+"-before", searchTool, 1)

		// The vendor forgets every token: the fake's authorization server
		// keeps them in memory, so a new pod knows none, refuses the access
		// token and then the refresh token (invalid_grant).
		c := kube(t)
		if err := c.DeleteAllOf(context.Background(), &corev1.Pod{}, client.InNamespace(e2eNS), client.MatchingLabels{"app": "fakeconnector"}); err != nil {
			t.Fatal(err)
		}
		waitFakeConnector(t)

		var connectorName string
		r := o.runOnce(name, marker+"-lapsed")
		var mine struct {
			Items []struct{ Slug, Name, Status string }
		}
		o.s.json(http.MethodGet, "/api/connectors", nil, http.StatusOK, &mine)
		for _, it := range mine.Items {
			if it.Slug == fakeConnectorSlug {
				connectorName = it.Name
				if it.Status != "needs_reauth" {
					t.Fatalf("the connection is %q after the vendor refused it, want needs_reauth", it.Status)
				}
			}
		}
		wantRefused(t, r, reasons.ConnectorNotConnected,
			reasons.Msg(reasons.MsgJobCallNotConnected, searchTool, connectorName, uiBase()+"/settings/connections"))

		f = connectFake(t, o.s)
		wantSucceeded(t, o.runOnce(name, marker+"-after"))
		wantCalls(t, f, marker+"-after", searchTool, 1)
		wantCalls(t, f, marker+"-lapsed", searchTool, 0)
	})

	// After the fake's restart: a port-forward to its new pod.
	fake := connectFake(t, o.s)

	// Journey 6 (Q39): an admin's change of a listed tool's mode voids the
	// grant; the next run's call is refused, naming the change.
	t.Run("ToolModeChangeVoids", func(t *testing.T) {
		o := o.in(t)
		marker := userName(t.Name())
		name := "jc-mode"
		o.makeJob(name, jobForm(name, marker, []jcStep{search("@TAG@")}, nil), []string{searchTool}, nil)

		admin := adminSession(t)
		t.Cleanup(func() { setToolModes(t, admin, fake.ID, map[string]string{"search_messages": "read"}) })
		setToolModes(t, admin, fake.ID, map[string]string{"search_messages": "write"})

		if c := o.job(name).Connectors; c == nil || c.Valid || c.VoidReason != "tool-mode-changed" {
			t.Fatalf("the job's grant after the mode change: %+v", c)
		}
		wantRefused(t, o.runOnce(name, marker+"-void"), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallGrantToolModeChanged, searchTool))
		wantCalls(t, fake, marker, searchTool, 0)
	})

	// Journey 5: with an org rule that denies, and one that asks for
	// approval, the listed call is refused with the org rule's reason, though
	// the job's own rule allows it; the same call with another query passes.
	t.Run("OrgRuleWins", func(t *testing.T) {
		o := o.in(t)
		marker := userName(t.Name())
		const denyText = "The e2e org rule refuses a job's search for this query"
		const holdText = "The e2e org rule wants a person to approve a job's search for this query"
		rules := filepath.Join(t.TempDir(), "e2ejobs.rego")
		if err := os.WriteFile(rules, []byte(`package tapas.rules.e2ejobs

# METADATA
# title: E2E org deny for job searches
# description: `+denyText+`
deny contains rego.metadata.rule() if {
	input.job
	input.where.connector == "gmail"
	input.where.tool == "search_messages"
	startswith(input.what.arguments.query, "e2e-org-deny-")
}

# METADATA
# title: E2E org hold for job searches
# description: `+holdText+`
require_approval contains rego.metadata.rule() if {
	input.job
	input.where.connector == "gmail"
	input.where.tool == "search_messages"
	startswith(input.what.arguments.query, "e2e-org-hold-")
}
`), 0o600); err != nil {
			t.Fatal(err)
		}
		admin := adminSession(t)
		key := `connectorPolicy.rules.e2ejobs\.rego`
		t.Cleanup(func() { waitOrgRules(t, admin, false) })
		upgrade(t, key, "--set-file", key+"="+rules)
		waitOrgRules(t, admin, true)

		name := "jc-org"
		o.makeJob(name, jobForm(name, marker, []jcStep{search("@TAG@")}, nil), []string{searchTool},
			[]map[string]any{{"template": "max-calls-per-run", "params": map[string]any{"tool": searchTool, "n": 5}}})
		wantRefused(t, o.runOnce(name, "e2e-org-deny-"+marker), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, searchTool, denyText))
		wantRefused(t, o.runOnce(name, "e2e-org-hold-"+marker), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallNeedsApproval, searchTool, holdText))
		wantCalls(t, fake, "e2e-org-", searchTool, 0)
		wantSucceeded(t, o.runOnce(name, marker+"-allowed"))
		wantCalls(t, fake, marker, searchTool, 1)
	})

	// Journey 10: with the gateway's OTLP endpoint unreachable, a run's
	// connector call still goes through.
	t.Run("UnreachableCollector", func(t *testing.T) {
		o := o.in(t)
		marker := userName(t.Name())
		const endpoint = "http://127.0.0.1:1"
		// Registered first, so it runs after the restore.
		t.Cleanup(func() {
			for d, v := range releaseEnv(t, "OTEL_EXPORTER_OTLP_ENDPOINT") {
				if v != "" {
					t.Errorf("%s still has OTEL_EXPORTER_OTLP_ENDPOINT=%s after the restore", d, v)
				}
			}
		})
		upgrade(t, "telemetry.otlpEndpoint", "--set", "telemetry.otlpEndpoint="+endpoint)
		for d, v := range releaseEnv(t, "OTEL_EXPORTER_OTLP_ENDPOINT") {
			if v != endpoint {
				t.Fatalf("%s has OTEL_EXPORTER_OTLP_ENDPOINT=%q, want %s", d, v, endpoint)
			}
		}
		name := "jc-otel"
		o.makeJob(name, jobForm(name, marker, []jcStep{search("@TAG@")}, nil), []string{searchTool}, nil)
		wantSucceeded(t, o.runOnce(name, marker+"-run"))
		wantCalls(t, fake, marker+"-run", searchTool, 1)
	})

	// Q46: a job a coding agent proposed keeps the agent's mark through the
	// owner's approval in the browser, so with Landlock on its runs are
	// locked in as that agent is: the call goes through, a write outside
	// the agent's folders and the job's runs is refused.
	t.Run("AgentProposedJobKeepsLandlock", func(t *testing.T) {
		o := o.in(t)
		marker := userName(t.Name())
		upgrade(t, "config.workloads.landlock", "--set", "config.workloads.landlock=true")

		agent := o.s.create(fmt.Sprintf("jc agent %d", time.Now().Unix()%100000), "claude-code", "")
		t.Cleanup(func() { o.s.do(http.MethodDelete, "/api/workspaces/"+agent.Name, nil) })
		o.s.waitFor(agent.Name, 8*time.Minute, running(t))

		name := "jc-agent"
		inside := path.Join("jobs", name, "e2e-inside-"+marker)
		outside := "e2e-outside-" + marker
		form := jobForm(name, marker, []jcStep{search("@TAG@"), {"write": inside}, {"write": outside}}, nil)
		// The agent proposes from its pod, through its own helper, which
		// holds its token; pod-user.sh puts the agents environment (node)
		// on PATH, as for the agent itself.
		script := `const r = require('http').request({host: '127.0.0.1', port: 7690, path: '/api/plans', method: 'POST',
  headers: {'Content-Type': 'application/json'}}, (res) => {
  let b = ''; res.on('data', (d) => (b += d)); res.on('end', () => console.log(res.statusCode + ' ' + b))
}); r.end(process.argv[1])`
		pod := appPod(t, kube(t), o.id, agent.Name)
		out := kubectl(t, "-n", appsNS, "exec", pod.Name, "-c", podspec.ContainerName, "--", "/opt/javo/pod-user.sh", "node", "-e", script,
			mustJSON(proposal(name, form, []string{searchTool}, nil)))
		status, body, _ := strings.Cut(out, " ")
		var plan struct{ ID, State string }
		if status != "201" || json.Unmarshal([]byte(body), &plan) != nil || plan.State != "pending" {
			t.Fatalf("the agent's proposal: %s", out)
		}
		o.approve(plan.ID)
		t.Cleanup(func() { o.s.do(http.MethodDelete, "/api/jobs/"+name, nil) })
		if j := o.job(name); !j.AgentMade || j.Connectors == nil || !j.Connectors.Valid {
			t.Fatalf("the agent's job after the owner approved it: agentMade %v, connectors %+v", j.AgentMade, j.Connectors)
		}

		run := o.start(name, marker+"-run")
		r := o.wait(name, run)
		log := o.log(name, run)
		wantSucceeded(t, r)
		wantCalls(t, fake, marker+"-run", searchTool, 1)
		if !strings.Contains(log, "WRITE "+inside+" ok\n") || !strings.Contains(log, "WRITE "+outside+" refused 13\n") {
			t.Fatalf("the run was not locked in as its agent: want %s written and %s refused (EACCES):\n%s", inside, outside, log)
		}
		pods := o.runPods(t, name, run)
		if len(pods) == 0 {
			t.Fatalf("no pod of run %s", run)
		}
		for _, p := range pods {
			for _, ctr := range p.Spec.Containers {
				if ctr.Name == podspec.ContainerName && !strings.Contains(strings.Join(append(ctr.Command, ctr.Args...), " "), "agent-lock.sh") {
					t.Fatalf("pod %s runs %q %q, not under agent-lock.sh", p.Name, ctr.Command, ctr.Args)
				}
			}
		}
	})

	// Journey 2: a manual run and a scheduled run of the approved job both
	// succeed, the fake saw both reads, and no plan waits for the owner.
	t.Run("RunsUnattended", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-unattended"
		form := jobForm(name, marker+"-schedule", []jcStep{search("@TAG@")}, nil)
		form["schedule"] = map[string]any{"cron": "* * * * *", "timeZone": "UTC"}
		o.makeJob(name, form, []string{searchTool}, nil)

		// The script got the read's answer, not only the fake the call.
		readOK := "CALL " + searchTool + " ok "
		manual := o.start(name, marker+"-manual")
		wantSucceeded(t, o.wait(name, manual))
		wantCalls(t, f, marker+"-manual", searchTool, 1)
		if log := o.log(name, manual); !strings.Contains(log, readOK+`{"query":"`+marker+`-manual"}`) {
			t.Fatalf("the manual run's script did not get the read's answer:\n%s", log)
		}

		// A slot skipped or missed (the manual run still going, say) is not
		// the scheduled run looked for; a scheduled run that failed is.
		var scheduled jcRun
		for deadline := time.Now().Add(5 * time.Minute); scheduled.ID == ""; time.Sleep(5 * time.Second) {
			for _, r := range o.job(name).Runs {
				if r.Trigger != "schedule" {
					continue
				}
				switch r.Outcome {
				case model.RunOutcomeSucceeded:
					scheduled = r
				case "", model.RunOutcomeRunning, model.RunOutcomeSkipped, model.RunOutcomeMissed:
				default:
					t.Fatalf("scheduled run %s ended %s %s %q:\n%s", r.ID, r.Outcome, r.Reason, r.Message, o.log(name, r.ID))
				}
			}
			if scheduled.ID == "" && time.Now().After(deadline) {
				t.Fatal("no scheduled run succeeded within 5 minutes")
			}
		}
		log := o.log(name, scheduled.ID)
		t.Logf("scheduled run %s:\n%s", scheduled.ID, log)
		if !strings.Contains(log, readOK+`{"query":"`+marker+`-schedule"}`) {
			t.Fatalf("the scheduled run's script did not get the read's answer")
		}
		if n := len(f.callsWith(t, marker+"-schedule")); n < 1 {
			t.Fatalf("the fake saw no call of a scheduled run")
		}
		if p := o.pending(); len(p) != 0 {
			t.Fatalf("plans wait for the owner after the runs: %s", p)
		}
	})

	// Journey 3: a listed write within the job's rule is made with no plan.
	t.Run("WriteWithinRules", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-write"
		o.makeJob(name, jobForm(name, marker, []jcStep{send(o.email, "@TAG@")}, nil), []string{sendTool},
			[]map[string]any{{"template": "recipient-is-owner", "params": map[string]any{"tool": sendTool}}})
		wantSucceeded(t, o.runOnce(name, marker+"-to-owner"))
		got := wantCalls(t, f, marker+"-to-owner", sendTool, 1)
		var args struct{ To []string }
		if err := json.Unmarshal(got[0].Arguments, &args); err != nil || len(args.To) != 1 || args.To[0] != o.email {
			t.Fatalf("the fake got %s, want the owner as the only recipient", got[0].Arguments)
		}
		if p := o.pending(); len(p) != 0 {
			t.Fatalf("the job's write became a plan: %s", p)
		}
	})

	// Journey 3: a write to anyone but the owner is refused. A plain other
	// address is refused by the install's org rule (email.rego) too, whose
	// answer is given first; an address email.rego reads as the owner's (it
	// lower-cases with Unicode, so the Kelvin sign is a k) is refused by the
	// job's own rule alone, which names it.
	t.Run("WriteOutsideRulesRefused", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-outside"
		o.makeJob(name, jobForm(name, o.email, []jcStep{send("@TAG@", marker)}, nil), []string{sendTool},
			[]map[string]any{{"template": "recipient-is-owner", "params": map[string]any{"tool": sendTool}}})

		wantRefused(t, o.runOnce(name, "someone-else@example.com"), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, sendTool, emailRegoDeny))
		// Relies on email.rego's Unicode lower() letting this through (nebari-dev/tapas#237); change this case when that is fixed.
		kelvin := strings.Replace(o.email, "@kelvin.", "@\u212aelvin.", 1)
		wantRefused(t, o.runOnce(name, kelvin), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallDeniedByJobRule, sendTool, recipientDeny))
		wantCalls(t, f, marker, sendTool, 0)
	})

	// Journey 4: a call of a tool not on the list is refused, and the run
	// fails naming it, though the script exits 0.
	t.Run("UnlistedToolRefused", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-unlisted"
		o.makeJob(name, jobForm(name, marker, []jcStep{search("@TAG@"), send(o.email, "@TAG@")}, nil), []string{searchTool}, nil)
		run := o.start(name, marker+"-run")
		r := o.wait(name, run)
		wantRefused(t, r, reasons.ConnectorCallRefused, reasons.Msg(reasons.MsgJobCallNotListed, sendTool))
		if !strings.Contains(o.log(name, run), "E2E-DONE") {
			t.Fatal("the script did not finish: the run must fail on the refusal alone")
		}
		wantCalls(t, f, marker+"-run", searchTool, 1)
	})

	// Journey 6: a change of the job's command voids the grant; calls and
	// rules change only by a plan, and the owner removes them without one.
	t.Run("CommandChangeVoids", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-command"
		form := jobForm(name, marker, []jcStep{search("@TAG@")}, nil)
		o.makeJob(name, form, []string{searchTool}, nil)

		// A direct write carrying calls is refused.
		withCalls := map[string]any{}
		for k, v := range form {
			withCalls[k] = v
		}
		withCalls["connectors"] = map[string]any{"calls": []map[string]string{{"tool": sendTool}}}
		if resp, body := o.s.do(http.MethodPut, "/api/jobs/"+name, withCalls); resp.StatusCode/100 != 4 {
			t.Fatalf("a job write carrying connectors: %d %s", resp.StatusCode, body)
		}
		if c := o.job(name).Connectors; c == nil || !c.Valid || len(c.Calls) != 1 || c.Calls[0].Tool != searchTool {
			t.Fatalf("the grant after a direct write: %+v", c)
		}

		changed := map[string]any{"displayName": name, "template": "jobs-python", "engine": "command", "command": changedCommand,
			"parameters": form["parameters"]}
		var after struct{ Command string }
		o.s.json(http.MethodPut, "/api/jobs/"+name, changed, http.StatusOK, &after)
		if after.Command != changed["command"] {
			t.Fatalf("the job runs %q after the change, want %q", after.Command, changed["command"])
		}
		if c := o.job(name).Connectors; c == nil || c.Valid || c.VoidReason != "job-changed" {
			t.Fatalf("the grant after the command changed: %+v", c)
		}
		wantRefused(t, o.runOnce(name, marker+"-void"), reasons.ConnectorCallRefused,
			reasons.Msg(reasons.MsgJobCallGrantJobChanged, searchTool))
		wantCalls(t, f, marker, searchTool, 0)

		// Until a new plan is approved: the job as it now runs, proposed and
		// approved again, makes its call.
		again := jobForm(name, marker, []jcStep{search("@TAG@")}, nil)
		again["command"] = changedCommand
		o.approve(proposeAs(t, o.propose, proposal(name, again, []string{searchTool}, nil)))
		if c := o.job(name).Connectors; c == nil || !c.Valid || len(c.Calls) != 1 {
			t.Fatalf("the grant after the new plan: %+v", c)
		}
		wantSucceeded(t, o.runOnce(name, marker+"-replanned"))
		wantCalls(t, f, marker+"-replanned", searchTool, 1)

		// Removing the list needs no plan, only the owner's browser: an API
		// token, even the owner's, is refused.
		sessionOnly, _ := json.Marshal(reasons.Msg(reasons.MsgJobConnectorsSessionOnly))
		if code, body := newBearer(t, o.propose).do(http.MethodDelete, "/api/jobs/"+name+"/connectors", nil); code != http.StatusForbidden || !bytes.Contains(body, sessionOnly) {
			t.Fatalf("a token removing the call list: %d %s, want 403 with %s", code, body, sessionOnly)
		}
		o.s.json(http.MethodDelete, "/api/jobs/"+name+"/connectors", nil, http.StatusNoContent, nil)
		if c := o.job(name).Connectors; c != nil {
			t.Fatalf("the call list after the owner removed it: %+v", c)
		}
	})

	// Journey 6: the job's own token cannot propose: the job's code reaches
	// the API only through its helper, whose token is for connector calls.
	t.Run("JobTokenCannotPropose", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		name := "jc-propose"
		// The job asks to widen its own list to the write tool. Its form is
		// a short one: the whole proposal travels in one environment value
		// of the job (4 KiB at most), so it cannot carry jobScript.
		short := map[string]any{"displayName": name, "template": "jobs-python", "engine": "command", "command": "true"}
		widen := proposal(name, short, []string{searchTool, sendTool},
			[]map[string]any{{"template": "recipient-is-owner", "params": map[string]any{"tool": sendTool}}})
		o.makeJob(name, jobForm(name, marker, []jcStep{{"propose": widen}, search("@TAG@")}, nil), []string{searchTool}, nil)
		run := o.start(name, marker+"-run")
		wantSucceeded(t, o.wait(name, run))
		log := o.log(name, run)
		problem, _ := json.Marshal(reasons.Msg(reasons.MsgTokenConnectorsOnly))
		if !strings.Contains(log, "PROPOSE 403 ") || !strings.Contains(log, string(problem)) {
			t.Fatalf("the job's proposal was not refused with 403 %s:\n%s", problem, log)
		}
		wantCalls(t, f, marker+"-run", searchTool, 1)
		if p := o.pending(); len(p) != 0 {
			t.Fatalf("the job's proposal is waiting for the owner: %s", p)
		}
		if c := o.job(name).Connectors; c == nil || len(c.Calls) != 1 {
			t.Fatalf("the job's calls after its proposal: %+v", c)
		}
	})

	// Design Risks: the attempt the helper names is the newest attempt the
	// executor sees, so only the last attempt's refusals decide the run
	// (Q51, Q59). A run's first attempt is evicted (an infrastructure
	// failure, retried); a refusal in the first attempt alone leaves the run
	// Succeeded, one in the last attempt alone fails it.
	t.Run("NewestAttemptMatches", func(t *testing.T) {
		t.Parallel()
		o := newMailOwner(t)
		marker := userName(t.Name())
		f := connectFake(t, o.s)
		retried := func(name string, first, last []jcStep) (jcRun, string) {
			form := jobForm(name, marker, last, first)
			form["run"] = map[string]any{"retries": 1}
			o.makeJob(name, form, []string{searchTool}, nil)
			run := o.start(name, marker+"-"+name)
			evicted, firstLog := evictFirst(t, o, name, run)
			r := o.wait(name, run)
			// The evicted pod is deleted; the run ended in another one.
			pods := o.runPods(t, name, run)
			if len(pods) == 0 || slices.ContainsFunc(pods, func(p corev1.Pod) bool { return p.Name == evicted }) {
				t.Fatalf("run %s ended with pods %v; want a newer attempt than the evicted %s", r.ID, podNames(pods), evicted)
			}
			return r, firstLog
		}

		notListed := reasons.Msg(reasons.MsgJobCallNotListed, sendTool)
		r, firstLog := retried("jc-refused-first", []jcStep{send(o.email, "@TAG@-1")}, []jcStep{search("@TAG@-2")})
		if !strings.Contains(firstLog, "CALL "+sendTool+" error "+notListed) {
			t.Fatalf("the first attempt's log shows no refused call of %s:\n%s", sendTool, firstLog)
		}
		wantSucceeded(t, r)
		wantCalls(t, f, marker+"-jc-refused-first-2", searchTool, 1)

		r, _ = retried("jc-refused-last", []jcStep{search("@TAG@-1")}, []jcStep{send(o.email, "@TAG@-2")})
		wantRefused(t, r, reasons.ConnectorCallRefused, notListed)
		wantCalls(t, f, marker+"-jc-refused-last-1", searchTool, 1)
	})
}

// evictFirst waits until the first attempt of run has done its first steps
// and evicts its pod, which the run's Job retries (a disruption is never
// the job's fault). It returns the pod's name and its log up to then.
func evictFirst(t *testing.T, o *jcOwner, job, run string) (string, string) {
	t.Helper()
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		for _, p := range o.runPods(t, job, run) {
			if p.Status.Phase != corev1.PodRunning {
				continue
			}
			log := podLog(t, &p)
			if !strings.Contains(log, "E2E-FIRST-DONE") {
				continue
			}
			ev := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace}}
			if err := cs.PolicyV1().Evictions(p.Namespace).Evict(context.Background(), ev); err != nil {
				t.Fatalf("evict %s: %v", p.Name, err)
			}
			t.Logf("evicted the first attempt of run %s, pod %s", run, p.Name)
			return p.Name, log
		}
	}
	t.Fatalf("the first attempt of run %s did not finish its first steps", run)
	return "", ""
}

func podNames(pods []corev1.Pod) []string {
	out := make([]string, len(pods))
	for i, p := range pods {
		out[i] = p.Name
	}
	return out
}

// waitFakeConnector waits until the fake connector's Deployment has a new
// ready pod.
func waitFakeConnector(t *testing.T) {
	t.Helper()
	c := kube(t)
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
		var pods corev1.PodList
		if err := c.List(context.Background(), &pods, client.InNamespace(e2eNS), client.MatchingLabels{"app": "fakeconnector"}); err != nil {
			t.Fatal(err)
		}
		ready := 0
		for i := range pods.Items {
			if pods.Items[i].DeletionTimestamp == nil && podReady(&pods.Items[i]) {
				ready++
			}
		}
		if ready == 1 && len(pods.Items) == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake connector has %d pods, %d ready", len(pods.Items), ready)
		}
	}
}

// setToolModes sets the admin mode of each tool in set on connector id, as
// an admin in the browser, keeping every other field.
func setToolModes(t *testing.T, admin *session, id string, set map[string]string) {
	t.Helper()
	admin = admin.with(t)
	var c struct {
		Rev, Name, URL string
		Enabled        bool
		OAuth          struct{ ClientID, AuthorizeURL, TokenURL, RevokeURL string }
		Scopes         []string
		AllowedGroups  []string
		ToolModes      map[string]string
	}
	admin.json(http.MethodGet, "/api/admin/connectors/"+id, nil, http.StatusOK, &c)
	modes := map[string]string{}
	for k, v := range c.ToolModes {
		modes[k] = v
	}
	for tool, mode := range set {
		modes[tool] = mode
	}
	admin.json(http.MethodPut, "/api/admin/connectors/"+id, map[string]any{
		"name": c.Name, "url": c.URL, "enabled": c.Enabled,
		"oauth":  map[string]string{"clientId": c.OAuth.ClientID, "authorizeUrl": c.OAuth.AuthorizeURL, "tokenUrl": c.OAuth.TokenURL, "revokeUrl": c.OAuth.RevokeURL},
		"scopes": c.Scopes, "allowedGroups": c.AllowedGroups, "toolModes": modes, "rev": c.Rev,
	}, http.StatusOK, nil)
}

// waitOrgRules waits until the gateway has loaded (or, with loaded false,
// dropped) the OrgRuleWins rules: the ConfigMap reaches the mount within
// about a minute, and the gateway reads it every 10 s.
func waitOrgRules(t *testing.T, admin *session, loaded bool) {
	t.Helper()
	admin = admin.with(t)
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(3 * time.Second) {
		var p struct {
			Rules  []struct{ Title string }
			Failed *struct{ Error string }
		}
		admin.json(http.MethodGet, "/api/admin/connector-policies", nil, http.StatusOK, &p)
		if p.Failed != nil {
			t.Fatalf("the org rules did not load: %s", p.Failed.Error)
		}
		n := 0
		for _, r := range p.Rules {
			if strings.HasPrefix(r.Title, "E2E org ") {
				n++
			}
		}
		if loaded && n == 2 || !loaded && n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gateway has %d of the e2e org rules, want loaded=%v", n, loaded)
		}
	}
}
