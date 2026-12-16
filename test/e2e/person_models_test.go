//go:build e2e

package e2e

// TestPersonModels runs Tapas in person mode (ai.identity person) against the
// llm-serving pack in the same kind cluster, both trusting the pack's dev
// Keycloak (realm nebari). It needs the cluster scripts/test/person-models-up.sh
// makes; make e2e-person-models brings it up and runs this test:
//
//	PACK_DIR=<llm-serving-pack checkout> make e2e-person-models
//
// The script writes .dev/person-models.env (the host ports), the
// kubeconfig .dev/person-models.kubeconfig and the people's passwords
// .dev/pm-<name>.password. It runs only with TAPAS_E2E_PERSON_MODELS=1.
//
// People (Keycloak realm nebari):
//
//	alice  person A: llm-users and team-a, so she has mock/team-a
//	bob    person B: llm-users and team-b
//	carol  a Tapas admin (/tapas-admins) outside llm-usage-admins
//	dana   a Tapas admin in llm-usage-admins
//
// What it checks, by journey of the per-person model cost spec:
//
//	1   alice and bob get different model lists from GET /api/ai/agent;
//	    Tapas refuses bob's request for alice's model (MsgModelNotAllowed),
//	    and so does the pack's internal endpoint with bob's own token (403)
//	2   a chat message by alice (her pi chat app, through Tapas's model
//	    proxy) is an OpenMeter event with her subject, surface chat,
//	    agent pi and no API key
//	3   a pi coding-agent app of alice's ("Build with pi") is an event
//	    with surface app and agent pi, beside the chat one; OpenMeter's cost
//	    query shows a cost above zero for her chat/pi and app/pi rows
//	4   a job's own token through the model proxy is an event with surface
//	    job and the job's id as the instance
//	8   carol, shown to be a Tapas admin, gets the pack's refusal (403,
//	    MsgAILimitsForbidden) from the admin limits routes; dana sets alice's
//	    limit through them and the pack's limits API shows it
//	6   alice over her $0.01 limit is refused (429, x-llm-limit: exceeded)
//	    in chat, through the model proxy, at the pack's internal endpoint
//	    with her own token and at its external endpoint with her API key;
//	    bob's same requests are answered
//	7   GET /api/ai/limit tells alice she is over, with spent, limit and
//	    the reset date
//	11  no OTEL_EXPORTER_OTLP_ENDPOINT is set on Tapas or the pack's
//	    limit checker, and all of the above passed
//
// Journey 10 (shared-key mode unchanged) runs the make e2e-ai tests on the
// same cluster after this one, with Tapas re-installed in its default mode
// (the script's shared mode, which changes nothing else):
//
//	PACK_DIR=<llm-serving-pack checkout> PM_CLUSTER=<cluster> scripts/test/person-models-up.sh shared
//	KUBECONFIG=$PWD/.dev/person-models.kubeconfig JAVO_URL=http://javo.localhost:8770 \
//	  JAVO_E2E_TARGET=kind JAVO_E2E_AI=1 go test -tags e2e -count=1 -v -timeout 30m \
//	  -run '^(TestDiagnosisPlansAndMCP|TestAIWithAFakeModel)$' ./test/e2e/
//
// No token, API key or password is ever logged; only decoded claims.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/reasons"
)

const (
	pmIssuerHost = "keycloak.keycloak.svc.cluster.local:8080"
	pmIssuer     = "http://" + pmIssuerHost + "/realms/nebari"
	pmPackNS     = "llm-operator-system"
	pmChecker    = "llm-operator-limit-checker"
	pmModel      = "mock/small"  // every llm-users member's
	pmTeamModel  = "mock/team-a" // team-a's only
	pmLimit      = "0.01"
	pmInternal   = "https://llm-internal.local/v1/chat/completions"
	// pmAdminProbe is an admin route that answers any Tapas admin.
	pmAdminProbe = "/api/admin/storage"
	// pmWait bounds a wait on the pack: usage reaching OpenMeter, the
	// checker's spend refresh (30 s), a pod starting on a loaded host.
	pmWait = 6 * time.Minute
)

// pmEnv is what scripts/test/person-models-up.sh wrote to .dev/person-models.env.
type pmEnv struct {
	uiPort, keycloakPort, gatewayHTTPSPort string
	gatewayCA                              *x509.CertPool
}

func readPMEnv(t *testing.T) pmEnv {
	t.Helper()
	b, err := os.ReadFile(devFile(t, "person-models.env"))
	if err != nil {
		t.Fatalf("read .dev/person-models.env (run scripts/test/person-models-up.sh): %v", err)
	}
	v := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, val, ok := strings.Cut(line, "="); ok {
			v[k] = val
		}
	}
	e := pmEnv{uiPort: v["PM_UI_PORT"], keycloakPort: v["PM_KEYCLOAK_PORT"], gatewayHTTPSPort: v["PM_GATEWAY_HTTPS_PORT"]}
	if e.uiPort == "" || e.keycloakPort == "" || e.gatewayHTTPSPort == "" {
		t.Fatalf(".dev/person-models.env lacks a port: %q", b)
	}
	// The pack's shared listener certificate is self-signed and its own
	// anchor, as the pack's journeys trust it (target.endpoint_from_secret).
	var s corev1.Secret
	if err := kube(t).Get(context.Background(), client.ObjectKey{Namespace: pmPackNS, Name: "nebari-llm-shared-tls"}, &s); err != nil {
		t.Fatalf("the pack's shared TLS secret: %v", err)
	}
	pem := s.Data["ca.crt"]
	if len(bytes.TrimSpace(pem)) == 0 {
		pem = s.Data["tls.crt"]
	}
	e.gatewayCA = x509.NewCertPool()
	if !e.gatewayCA.AppendCertsFromPEM(pem) {
		t.Fatal("the pack's shared TLS secret holds no certificate")
	}
	return e
}

// client is a browser-like client for this cluster: *.localhost and the
// in-cluster issuer go to their host ports, llm.local and
// llm-internal.local to the pack's gateway, trusted by its own CA.
func (e pmEnv) client(t *testing.T) *http.Client {
	t.Helper()
	c := newClient(t)
	tr := c.Transport.(*http.Transport)
	tr.TLSClientConfig = &tls.Config{RootCAs: e.gatewayCA, MinVersion: tls.VersionTLS12}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		switch {
		case addr == pmIssuerHost:
			addr = net.JoinHostPort("127.0.0.1", e.keycloakPort)
		case host == "llm.local" || host == "llm-internal.local":
			addr = net.JoinHostPort("127.0.0.1", e.gatewayHTTPSPort)
		case host == "localhost" || strings.HasSuffix(host, ".localhost"):
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, addr)
	}
	c.Timeout = 2 * time.Minute
	return c
}

func (e pmEnv) uiBase() string { return "http://javo.localhost:" + e.uiPort }

// person is one of the test's people, signed in to Tapas through Keycloak.
type person struct {
	name string
	s    *session
	sub  string
	env  pmEnv
}

func (e pmEnv) signIn(t *testing.T, name string) *person {
	t.Helper()
	s := &session{t: t, base: e.uiBase(), http: e.client(t)}
	s.loginKeycloak(name, readSecret(t, devFile(t, "pm-"+name+".password")))
	p := &person{name: name, s: s, env: e}
	p.sub, _ = tokenClaims(t, p.keycloakToken(t))["sub"].(string)
	if p.sub == "" {
		t.Fatalf("%s's token has no sub", name)
	}
	return p
}

// keycloakToken is the person's own access token from the pack's SPA client
// (password grant, as the pack's journeys get one): what `curl` to the
// internal endpoint would carry. Never logged.
func (p *person) keycloakToken(t *testing.T) string {
	t.Helper()
	form := url.Values{"grant_type": {"password"}, "client_id": {"nebari-frontend-spa"},
		"username": {p.name}, "password": {readSecret(t, devFile(t, "pm-"+p.name+".password"))}, "scope": {"openid"}}
	resp, err := p.env.client(t).PostForm(pmIssuer+"/protocol/openid-connect/token", form)
	if err != nil {
		t.Fatalf("token for %s: %v", p.name, err)
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		t.Fatalf("token for %s: %d %s", p.name, resp.StatusCode, out.Error)
	}
	return out.AccessToken
}

// tokenClaims decodes a JWT's payload without verifying it.
func tokenClaims(t *testing.T, jwt string) map[string]any {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatal("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var c map[string]any
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	return c
}

// agentModels waits for the person's model list (refreshed in the
// background after sign-in) and returns it.
func (p *person) agentModels(t *testing.T) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var st struct {
			Mode   string
			Model  string
			Models []string
		}
		p.s.json(http.MethodGet, "/api/ai/agent", nil, http.StatusOK, &st)
		if st.Mode == "platform" && len(st.Models) > 0 {
			return st.Models
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's agent status never listed models: %+v", p.name, st)
		}
		time.Sleep(3 * time.Second)
	}
}

// reply is a model call's answer: status, the limit header and the body.
type reply struct {
	status int
	limit  string
	body   string
}

func (r reply) refused() bool { return r.status == http.StatusTooManyRequests && r.limit == "exceeded" }

func (r reply) String() string {
	return fmt.Sprintf("%d x-llm-limit=%q %.300s", r.status, r.limit, r.body)
}

// chatCompletion posts one non-streamed chat completion to url with bearer.
func chatCompletion(t *testing.T, c *http.Client, endpoint, bearer, model string) reply {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "hello from TestPersonModels"}}})
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return reply{body: err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return reply{status: resp.StatusCode, limit: resp.Header.Get("x-llm-limit"), body: string(data)}
}

// appToken is the API token of the person's app called name (key token of
// its Secret <object name>.app-api in the apps namespace), which the app's
// helper sends to Tapas's model proxy. The test reads it only to make the
// call the agent makes; it is never logged.
func (p *person) appToken(t *testing.T, c client.Client, name string) string {
	t.Helper()
	var s corev1.Secret
	key := client.ObjectKey{Namespace: appsNS, Name: naming.ObjectName(p.s.me().ID, name) + ".app-api"}
	if err := c.Get(context.Background(), key, &s); err != nil || len(s.Data["token"]) == 0 {
		t.Fatalf("the API token Secret %s of %s's app %s: %v", key.Name, p.name, name, err)
	}
	return string(s.Data["token"])
}

// proxyCall is a call through Tapas's model proxy with token.
func (e pmEnv) proxyCall(t *testing.T, token, model string) reply {
	t.Helper()
	return chatCompletion(t, e.client(t), e.uiBase()+"/api/ai/openai/v1/chat/completions", token, model)
}

// pmPortForward runs kubectl port-forward to svc in ns and returns the local
// base URL; it is stopped when the test ends.
func pmPortForward(t *testing.T, ns, svc string, port int) string {
	t.Helper()
	cmd := exec.Command("kubectl", "-n", ns, "port-forward", "--address", "127.0.0.1", "svc/"+svc, ":"+strconv.Itoa(port))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatalf("port-forward %s/%s: %v", ns, svc, err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("port-forward %s/%s: %v", ns, svc, err)
	}
	// "Forwarding from 127.0.0.1:41235 -> 8080"
	f := strings.Fields(line)
	if len(f) < 3 || !strings.HasPrefix(f[2], "127.0.0.1:") {
		t.Fatalf("port-forward %s/%s: %q", ns, svc, line)
	}
	go func() { _, _ = io.Copy(io.Discard, out) }()
	return "http://" + f[2]
}

// usageEvent is the part of the pack's llm.request event the test reads
// (charts/nebari-llm-serving/files/usage-collector.yaml, label events).
type usageEvent struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Type    string `json:"type"`
	Data    struct {
		AccessPath string `json:"access_path"`
		APIKey     string `json:"api_key"`
		Model      string `json:"model"`
		Surface    string `json:"surface"`
		Agent      string `json:"agent"`
		Instance   string `json:"instance"`
		Subject    string `json:"subject"`
	} `json:"data"`
}

// openMeter reads the pack's OpenMeter API.
type openMeter struct {
	base string
	http *http.Client
}

// events is the llm.request events since from billed to subject.
func (o openMeter) events(t *testing.T, subject string, from time.Time) []usageEvent {
	t.Helper()
	q := url.Values{"subject": {subject}, "from": {from.UTC().Format(time.RFC3339)}, "limit": {"100"}}
	resp, err := o.http.Get(o.base + "/api/v1/events?" + q.Encode())
	if err != nil {
		t.Fatalf("OpenMeter events: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OpenMeter events: %d %.300s", resp.StatusCode, data)
	}
	var raw []struct {
		Event usageEvent `json:"event"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("OpenMeter events: %v: %.300s", err, data)
	}
	var out []usageEvent
	for _, r := range raw {
		if r.Event.Type == "llm.request" {
			out = append(out, r.Event)
		}
	}
	return out
}

// waitEvent waits for an event of subject since from that match accepts.
func (o openMeter) waitEvent(t *testing.T, subject string, from time.Time, what string, match func(usageEvent) bool) usageEvent {
	t.Helper()
	deadline := time.Now().Add(pmWait)
	for {
		evs := o.events(t, subject, from)
		for _, e := range evs {
			if match(e) {
				t.Logf("%s: event %s surface=%q agent=%q instance=%q access_path=%s api_key=%s model=%s",
					what, e.ID, e.Data.Surface, e.Data.Agent, e.Data.Instance, e.Data.AccessPath, e.Data.APIKey, e.Data.Model)
				return e
			}
		}
		if time.Now().After(deadline) {
			for _, e := range evs {
				t.Logf("seen: %s surface=%q agent=%q instance=%q access_path=%s", e.ID, e.Data.Surface, e.Data.Agent, e.Data.Instance, e.Data.AccessPath)
			}
			t.Fatalf("%s: no matching OpenMeter event for %s within %s", what, subject, pmWait)
		}
		time.Sleep(5 * time.Second)
	}
}

// meterRows is the llm_requests meter since from, grouped by subject,
// surface and agent: what journey 3's OpenMeter query shows.
func (o openMeter) meterRows(t *testing.T, from time.Time) []map[string]any {
	t.Helper()
	q := url.Values{"from": {from.UTC().Format(time.RFC3339)}, "groupBy": {"subject", "surface", "agent"}}
	resp, err := o.http.Get(o.base + "/api/v1/meters/llm_requests/query?" + q.Encode())
	if err != nil {
		t.Fatalf("OpenMeter meter query: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OpenMeter meter query: %d %.300s", resp.StatusCode, data)
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("OpenMeter meter query: %v", err)
	}
	return body.Data
}

// costByTag is the cost in USD since from of user's (preferred_username)
// usage by surface/agent: the cost query of every priced (unit_cost llm)
// feature, as the pack's usage console sums them
// (usage-console/server/internal/openmeter/usage.go, costQuery).
func (o openMeter) costByTag(t *testing.T, from time.Time, user string) map[string]float64 {
	t.Helper()
	var fs struct {
		Data []struct {
			ID       string `json:"id"`
			UnitCost *struct {
				Type string `json:"type"`
			} `json:"unit_cost"`
		} `json:"data"`
	}
	o.getJSON(t, http.MethodGet, "/api/v3/openmeter/features?page%5Bnumber%5D=1&page%5Bsize%5D=100", nil, &fs)
	out := map[string]float64{}
	priced := 0
	for _, f := range fs.Data {
		if f.UnitCost == nil || f.UnitCost.Type != "llm" {
			continue
		}
		priced++
		var rows struct {
			Data []struct {
				Cost       *string            `json:"cost"`
				Dimensions map[string]*string `json:"dimensions"`
			} `json:"data"`
		}
		body := map[string]any{"from": from.UTC().Format(time.RFC3339), "to": time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
			"group_by_dimensions": []string{"user", "surface", "agent"}}
		o.getJSON(t, http.MethodPost, "/api/v3/openmeter/features/"+url.PathEscape(f.ID)+"/cost/query", body, &rows)
		for _, r := range rows.Data {
			d := func(k string) string {
				if p := r.Dimensions[k]; p != nil {
					return *p
				}
				return ""
			}
			if d("user") != user || r.Cost == nil {
				continue
			}
			v, err := strconv.ParseFloat(*r.Cost, 64)
			if err != nil {
				t.Fatalf("OpenMeter cost %q: %v", *r.Cost, err)
			}
			out[d("surface")+"/"+d("agent")] += v
		}
	}
	if priced == 0 {
		t.Fatal("OpenMeter has no priced (unit_cost llm) feature: the mock models have no price")
	}
	return out
}

// getJSON calls OpenMeter's API and decodes its JSON answer into out.
func (o openMeter) getJSON(t *testing.T, method, path string, body, out any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, o.base+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		t.Fatalf("OpenMeter %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OpenMeter %s %s: %d %.300s", method, path, resp.StatusCode, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("OpenMeter %s %s: %v: %.300s", method, path, err, data)
	}
}

// chatMessage sends text to the person's chat app in a new conversation and
// returns the reply's stream (server-sent events) as text.
func (p *person) chatMessage(t *testing.T, text string) (int, string) {
	t.Helper()
	id := newUUID(t)
	body, _ := json.Marshal(map[string]any{"text": text})
	req, err := http.NewRequest(http.MethodPost, p.s.base+"/api/chat/conversations/"+id+"/messages", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(authn.RequestHeader, "1")
	resp, err := p.s.http.Do(req)
	if err != nil {
		t.Fatalf("chat message: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func newUUID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := fmt.Sprintf("%x", b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// chatApp creates the person's chat app as Home does and waits until it runs.
func (p *person) chatApp(t *testing.T) app {
	t.Helper()
	a := p.s.createApp(map[string]any{"displayName": "pi chat", "template": "chat", "sample": true})
	return p.s.waitFor(a.Name, 10*time.Minute, func(a app) bool {
		if a.Phase == "Failed" {
			t.Fatalf("%s's chat app failed: %+v", p.name, a.Steps)
		}
		return a.Phase == "Running"
	})
}

// envOf is the value of name in a container of the Deployment, and whether one sets it.
func envOf(t *testing.T, c client.Client, ns, deploy, name string) (string, bool) {
	t.Helper()
	var d appsv1.Deployment
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: deploy}, &d); err != nil {
		t.Fatalf("deployment %s/%s: %v", ns, deploy, err)
	}
	for _, ctr := range d.Spec.Template.Spec.Containers {
		for _, e := range ctr.Env {
			if e.Name == name {
				return e.Value, true
			}
		}
	}
	return "", false
}

func TestPersonModels(t *testing.T) {
	if os.Getenv("TAPAS_E2E_PERSON_MODELS") != "1" {
		t.Skip("set TAPAS_E2E_PERSON_MODELS=1 on the cluster of scripts/test/person-models-up.sh (make e2e-person-models)")
	}
	env := readPMEnv(t)
	c := kube(t)
	start := time.Now()
	om := openMeter{base: pmPortForward(t, "usage-openmeter", "usage-openmeter-api", 80), http: &http.Client{Timeout: time.Minute}}
	keyManager := pmPortForward(t, pmPackNS, "llm-key-manager", 8080)

	// Journey 11: by default Tapas and the limit checker run with no OTLP
	// endpoint, so every check below passes without a collector. With
	// TAPAS_E2E_PM_OTLP set (collector or unreachable) both must have an
	// endpoint, set by hand before the run, and every check must still pass.
	// (The pack's own gateway tracing, from its kind-dev profile, is not part
	// of this.)
	otlpMode := os.Getenv("TAPAS_E2E_PM_OTLP")
	for _, d := range [][2]string{{gatewayNS, "javo"}, {pmPackNS, pmChecker}} {
		v, _ := envOf(t, c, d[0], d[1], "OTEL_EXPORTER_OTLP_ENDPOINT")
		switch {
		case otlpMode == "" && v != "":
			t.Fatalf("journey 11 runs with no OTLP endpoint, but %s/%s sets one", d[0], d[1])
		case otlpMode != "" && v == "":
			t.Fatalf("journey 11 (TAPAS_E2E_PM_OTLP=%s) needs an OTLP endpoint on %s/%s", otlpMode, d[0], d[1])
		}
		t.Logf("journey 11 (%q): %s/%s OTEL_EXPORTER_OTLP_ENDPOINT=%q", otlpMode, d[0], d[1], v)
	}

	alice, bob := env.signIn(t, "alice"), env.signIn(t, "bob")
	carol, dana := env.signIn(t, "carol"), env.signIn(t, "dana")
	t.Logf("subjects: alice %s, bob %s", alice.sub, bob.sub)

	// Journey 1: the lists differ by group, and bob cannot use alice's model.
	aliceModels, bobModels := alice.agentModels(t), bob.agentModels(t)
	t.Logf("journey 1: alice's models %v, bob's %v", aliceModels, bobModels)
	if !slices.Contains(aliceModels, pmTeamModel) || !slices.Contains(aliceModels, pmModel) {
		t.Fatalf("journey 1: alice (team-a) lists %v, want %s and %s", aliceModels, pmTeamModel, pmModel)
	}
	if slices.Contains(bobModels, pmTeamModel) || !slices.Contains(bobModels, pmModel) {
		t.Fatalf("journey 1: bob (team-b) lists %v, want %s and not %s", bobModels, pmModel, pmTeamModel)
	}

	// Each person's chat app; alice's pi coding agent starts on a prompt.
	aliceChat, bobChat := alice.chatApp(t), bob.chatApp(t)
	var built app
	// A new prompt each run: pi sends an app's first prompt once per app
	// name and prompt (pod/files/agents/pi-setup.mjs firstStart), and the
	// home folder outlives the app.
	alice.s.json(http.MethodPost, "/api/ai/agent/build", map[string]any{"request": fmt.Sprintf("Say hello %d", time.Now().Unix())}, http.StatusCreated, &built)
	t.Cleanup(func() { alice.s.do(http.MethodDelete, "/api/workspaces/"+built.Name, nil) })
	built = alice.s.waitFor(built.Name, 10*time.Minute, func(a app) bool {
		if a.Phase == "Failed" {
			t.Fatalf("alice's pi app failed: %+v", a.Steps)
		}
		return a.Phase == "Running"
	})
	// Bob's coding agent, with no prompt: only its token is used, below.
	bobPi := bob.s.createApp(map[string]any{"displayName": fmt.Sprintf("pi %d", time.Now().Unix()), "template": "pi"})
	t.Cleanup(func() { bob.s.do(http.MethodDelete, "/api/workspaces/"+bobPi.Name, nil) })
	bobPi = bob.s.waitFor(bobPi.Name, 10*time.Minute, func(a app) bool {
		if a.Phase == "Failed" {
			t.Fatalf("bob's pi app failed: %+v", a.Steps)
		}
		return a.Phase == "Running"
	})
	aliceChatToken := alice.appToken(t, c, aliceChat.Name)
	bobPiToken := bob.appToken(t, c, bobPi.Name)
	alicePiToken := alice.appToken(t, c, built.Name)
	bobChatToken := bob.appToken(t, c, bobChat.Name)

	// Tapas refuses a model not on bob's list with its own reason ...
	if r := env.proxyCall(t, bobChatToken, pmTeamModel); r.status != http.StatusForbidden || !strings.Contains(r.body, reasons.Msg(reasons.MsgModelNotAllowed)) {
		t.Fatalf("journey 1: bob's request for %s through the model proxy: %s, want 403 %q", pmTeamModel, r, reasons.Msg(reasons.MsgModelNotAllowed))
	} else {
		t.Logf("journey 1: bob's request for %s through Tapas: %d %.200s", pmTeamModel, r.status, r.body)
	}
	// ... and the pack refuses it too, to bob's own token, by group.
	if r := chatCompletion(t, env.client(t), pmInternal, bob.keycloakToken(t), pmTeamModel); r.status != http.StatusForbidden {
		t.Fatalf("journey 1: bob's own token to the pack's internal endpoint for %s: %s, want 403", pmTeamModel, r)
	} else {
		t.Logf("journey 1: bob's own token to the pack's internal endpoint for %s: %d %.200s", pmTeamModel, r.status, r.body)
	}

	// Journey 2: one chat message is billed to alice, tagged chat/pi. The
	// window starts at the message, so no earlier run's event can match.
	chatStart := time.Now()
	if code, stream := alice.chatMessage(t, "Say hello"); code != http.StatusOK || !strings.Contains(stream, "mock") {
		t.Fatalf("journey 2: alice's chat message: %d %.600s", code, stream)
	}
	chatInstance := appsNS + "/" + naming.ObjectName(alice.s.me().ID, aliceChat.Name)
	chatEv := om.waitEvent(t, alice.sub, chatStart, "journey 2 (chat)", func(e usageEvent) bool {
		return e.Data.Surface == "chat" && e.Data.Agent == "pi" && e.Data.Instance == chatInstance
	})
	if chatEv.Data.AccessPath != "jwt" || chatEv.Data.APIKey != "login" || chatEv.Subject != alice.sub {
		t.Fatalf("journey 2: the chat event is not alice's own: subject %s access_path %s api_key %s", chatEv.Subject, chatEv.Data.AccessPath, chatEv.Data.APIKey)
	}

	// Journey 3: the pi coding agent's own call, apart from chat.
	appEv := om.waitEvent(t, alice.sub, start, "journey 3 (pi app)", func(e usageEvent) bool {
		return e.Data.Surface == "app" && e.Data.Agent == "pi"
	})
	if want := appsNS + "/" + naming.ObjectName(alice.s.me().ID, built.Name); appEv.Data.Instance != want {
		t.Fatalf("journey 3: the pi app's event has instance %q, want %q", appEv.Data.Instance, want)
	}
	rows := map[string]float64{}
	for _, r := range om.meterRows(t, start) {
		g, _ := r["groupBy"].(map[string]any)
		if r["subject"] == alice.sub || (g != nil && g["subject"] == alice.sub) {
			v, _ := r["value"].(float64)
			rows[fmt.Sprintf("%v/%v", g["surface"], g["agent"])] += v
		}
	}
	t.Logf("journey 3: alice's requests by surface/agent: %v", rows)
	if rows["chat/pi"] == 0 || rows["app/pi"] == 0 {
		t.Fatalf("journey 3: want rows chat/pi and app/pi for alice, got %v", rows)
	}
	// The same rows in dollars, from OpenMeter's cost query over each priced
	// feature, as the pack's usage console reads them.
	usd := om.costByTag(t, start, "alice")
	t.Logf("journey 3: alice's cost by surface/agent (USD): %v", usd)
	if usd["chat/pi"] <= 0 || usd["app/pi"] <= 0 {
		t.Fatalf("journey 3: want a cost above 0 for alice's chat/pi and app/pi, got %v", usd)
	}

	// Journey 4: a job's own token through the model proxy.
	var aliceJob string
	t.Run("job", func(st *testing.T) { aliceJob = pmJob(st, t, env, alice, om, start) })

	// Journey 8: limits change only for llm-usage-admins, through Tapas.
	// carol is a Tapas admin (another admin route answers her) ...
	if resp, data := carol.s.do(http.MethodGet, pmAdminProbe, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("journey 8: carol is not a Tapas admin: GET %s: %d %.300s", pmAdminProbe, resp.StatusCode, data)
	}
	// ... and the refusal is the pack's, passed on by Tapas, not Tapas's own.
	forbidden := reasons.Msg(reasons.MsgAILimitsForbidden)
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, authn.AILimitsAdminRoute, nil},
		{http.MethodPut, authn.AILimitsAdminRoute + "/people", map[string]any{"subject": bob.sub, "limit": "5"}},
	} {
		resp, data := carol.s.do(call.method, call.path, call.body)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(data), forbidden) {
			t.Fatalf("journey 8: carol %s %s: %d %.300s, want 403 %q", call.method, call.path, resp.StatusCode, data, forbidden)
		}
		t.Logf("journey 8: carol (Tapas admin, not in llm-usage-admins) %s %s: %d %s", call.method, call.path, resp.StatusCode, data)
	}
	dana.s.json(http.MethodPut, authn.AILimitsAdminRoute+"/people", map[string]any{"subject": alice.sub, "limit": pmLimit, "name": "alice"}, http.StatusOK, nil)
	t.Cleanup(func() {
		dana.s.do(http.MethodDelete, authn.AILimitsAdminRoute+"/people?subject="+url.QueryEscape(alice.sub), nil)
	})
	packLimit := packLimitOf(t, env, keyManager, dana, alice.sub)
	t.Logf("journey 8: dana set alice's limit through Tapas; the pack's limits API has %q", packLimit)
	if packLimit != pmLimit {
		t.Fatalf("journey 8: the pack's limits API has alice at %q, want %s", packLimit, pmLimit)
	}

	// Journey 6: alice over her limit is refused on every path; bob is not.
	aliceKey := apiKey(t, env, keyManager, alice)
	bobKey := apiKey(t, env, keyManager, bob)
	internal := pmInternal
	external := "https://llm.local/v1/chat/completions"
	gw := env.client(t)
	paths := []struct {
		name string
		call func(p *person) reply
	}{
		{"internal endpoint with the person's token", func(p *person) reply {
			return chatCompletion(t, gw, internal, p.keycloakToken(t), pmModel)
		}},
		{"external endpoint with the person's API key", func(p *person) reply {
			k := aliceKey
			if p == bob {
				k = bobKey
			}
			return chatCompletion(t, gw, external, k, pmModel)
		}},
		{"Tapas's model proxy with the coding agent's token", func(p *person) reply {
			tok := alicePiToken
			if p == bob {
				tok = bobPiToken
			}
			return env.proxyCall(t, tok, pmModel)
		}},
		{"Tapas's model proxy with the chat app's token", func(p *person) reply {
			tok := aliceChatToken
			if p == bob {
				tok = bobChatToken
			}
			return env.proxyCall(t, tok, pmModel)
		}},
	}
	deadline := time.Now().Add(pmWait)
	for {
		r := paths[0].call(alice)
		if r.refused() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("journey 6: alice was never refused at the internal endpoint: %s", r)
		}
		time.Sleep(5 * time.Second)
	}
	for _, path := range paths {
		r := path.call(alice)
		if !r.refused() || !strings.Contains(r.body, "spend_limit_exceeded") {
			t.Errorf("journey 6: alice, %s: %s, want 429 spend_limit_exceeded", path.name, r)
		} else {
			t.Logf("journey 6: alice, %s: %d x-llm-limit=%s", path.name, r.status, r.limit)
		}
		if b := path.call(bob); b.status != http.StatusOK {
			t.Errorf("journey 6: bob, %s: %s, want 200", path.name, b)
		} else {
			t.Logf("journey 6: bob, %s: 200", path.name)
		}
	}
	code, stream := alice.chatMessage(t, "Say hello again")
	t.Logf("journey 6: alice's chat message over the limit: %d %.400s", code, stream)
	if code != http.StatusOK || !strings.Contains(stream, "spend_limit_exceeded") {
		t.Errorf("journey 6: alice's chat over the limit does not carry the checker's refusal: %d %.600s", code, stream)
	}
	if code, stream := bob.chatMessage(t, "Say hello"); code != http.StatusOK || !strings.Contains(stream, "mock") {
		t.Errorf("journey 6: bob's chat message: %d %.600s", code, stream)
	}

	// Journey 4, the limit half: alice's job, run again now she is over her
	// limit, is refused like any other call of hers.
	if aliceJob == "" {
		t.Errorf("journey 4: no job from the job step to run over the limit")
	} else {
		run := startRun(t, alice.s, aliceJob)
		resp, log := alice.s.do(http.MethodGet, "/api/jobs/"+aliceJob+"/runs/"+run+"/log", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(log), "model call: 429") || !strings.Contains(string(log), "spend_limit_exceeded") {
			t.Errorf("journey 4: alice's job over her limit: log %d %.600s, want model call: 429 spend_limit_exceeded", resp.StatusCode, log)
		} else {
			t.Logf("journey 4: alice's job over her limit (run %s): %.300s", run, strings.TrimSpace(string(log)))
		}
	}

	// Journey 7: Tapas explains the cut-off with the pack's numbers.
	var lim struct {
		Enabled  bool
		Over     *bool
		Spent    string
		Limit    string
		Source   string
		ResetsAt *time.Time
	}
	alice.s.json(http.MethodGet, "/api/ai/limit", nil, http.StatusOK, &lim)
	t.Logf("journey 7: alice's /api/ai/limit: enabled=%v over=%v spent=%s limit=%s source=%s resets=%v", lim.Enabled, lim.Over != nil && *lim.Over, lim.Spent, lim.Limit, lim.Source, lim.ResetsAt)
	nextMonth := time.Date(time.Now().UTC().Year(), time.Now().UTC().Month()+1, 1, 0, 0, 0, 0, time.UTC)
	spent, errSpent := strconv.ParseFloat(lim.Spent, 64)
	limit, errLimit := strconv.ParseFloat(lim.Limit, 64)
	if !lim.Enabled || lim.Over == nil || !*lim.Over || lim.Limit != pmLimit || lim.Source != "person" ||
		errSpent != nil || errLimit != nil || spent < limit ||
		lim.ResetsAt == nil || !lim.ResetsAt.Equal(nextMonth) {
		t.Errorf("journey 7: alice's limit status %+v, want over, limit %s from person, spent at least the limit, resets %s", lim, pmLimit, nextMonth)
	}

	if os.Getenv("TAPAS_E2E_PM_OUTAGE") == "1" {
		pmOutage(t, c, gw, alice, bob)
	}
}

// pmOutage is journey 9 (TAPAS_E2E_PM_OUTAGE=1). With OpenMeter's API down
// the checker keeps its last totals, so alice, over her limit, stays refused
// and bob still gets through. With the checker itself down every call gets
// through (failOpen). Both are put back however the checks end.
func pmOutage(t *testing.T, c client.Client, gw *http.Client, alice, bob *person) {
	const omNS, omAPI = "usage-openmeter", "usage-openmeter-api"
	call := func(p *person) reply { return chatCompletion(t, gw, pmInternal, p.keycloakToken(t), pmModel) }

	omWas := pmScale(t, c, omNS, omAPI, 0)
	t.Cleanup(func() { pmScale(t, c, omNS, omAPI, omWas) })
	// Past one spend refresh (limits.checker.spendRefresh, 30s), so at least
	// one refresh has failed.
	time.Sleep(45 * time.Second)
	t.Logf("journey 9: %s/%s down since %s", omNS, omAPI, time.Now().UTC().Add(-45*time.Second).Format(time.RFC3339))
	if r := call(alice); !r.refused() {
		t.Errorf("journey 9: alice, over her limit, with OpenMeter down: %s, want 429", r)
	} else {
		t.Logf("journey 9: alice, over her limit, with OpenMeter down: %d x-llm-limit=%s", r.status, r.limit)
	}
	if r := call(bob); r.status != http.StatusOK {
		t.Errorf("journey 9: bob, under his limit, with OpenMeter down: %s, want 200", r)
	} else {
		t.Logf("journey 9: bob, under his limit, with OpenMeter down: 200")
	}

	checkerWas := pmScale(t, c, pmPackNS, pmChecker, 0)
	t.Cleanup(func() { pmScale(t, c, pmPackNS, pmChecker, checkerWas) })
	t.Logf("journey 9: %s/%s down since %s", pmPackNS, pmChecker, time.Now().UTC().Format(time.RFC3339))
	for _, p := range []*person{alice, bob} {
		if r := call(p); r.status != http.StatusOK {
			t.Errorf("journey 9: %s with the checker down: %s, want 200 (failOpen)", p.name, r)
		} else {
			t.Logf("journey 9: %s with the checker down: 200", p.name)
		}
	}
}

// pmScale sets a Deployment's replicas and waits until that many are ready,
// or none are left for 0. It returns the replicas the Deployment had.
func pmScale(t *testing.T, c client.Client, ns, name string, replicas int32) int32 {
	t.Helper()
	ctx := context.Background()
	var d appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &d); err != nil {
		t.Fatalf("deployment %s/%s: %v", ns, name, err)
	}
	was := int32(1)
	if d.Spec.Replicas != nil {
		was = *d.Spec.Replicas
	}
	patch := client.MergeFrom(d.DeepCopy())
	d.Spec.Replicas = &replicas
	if err := c.Patch(ctx, &d, patch); err != nil {
		t.Fatalf("scale %s/%s to %d: %v", ns, name, replicas, err)
	}
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &d); err != nil {
			t.Fatalf("deployment %s/%s: %v", ns, name, err)
		}
		if (replicas == 0 && d.Status.Replicas == 0) || (replicas > 0 && d.Status.ReadyReplicas == replicas) {
			return was
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s/%s did not reach %d replicas: %+v", ns, name, replicas, d.Status)
		}
	}
}

// packLimitOf is subject's limit as the pack's limits API lists it, read
// with the admin's own (SPA) token.
func packLimitOf(t *testing.T, env pmEnv, keyManager string, admin *person, subject string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, keyManager+"/api/limits", nil)
	req.Header.Set("Authorization", "Bearer "+admin.keycloakToken(t))
	resp, err := env.client(t).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the pack's limits API: %d %.300s", resp.StatusCode, data)
	}
	var l struct {
		People []struct {
			Subject string
			Limit   *string
		}
	}
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatalf("the pack's limits API: %v: %.300s", err, data)
	}
	for _, p := range l.People {
		if p.Subject == subject && p.Limit != nil {
			return *p.Limit
		}
	}
	return ""
}

// apiKey mints a key for the mock provider's models with the person's own
// token through the pack's key REST API, revoked when the test ends.
func apiKey(t *testing.T, env pmEnv, keyManager string, p *person) string {
	t.Helper()
	do := func(method, path string, body any) (int, []byte) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, keyManager+path, r)
		req.Header.Set("Authorization", "Bearer "+p.keycloakToken(t))
		req.Header.Set("Content-Type", "application/json")
		resp, err := env.client(t).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, data
	}
	code, data := do(http.MethodPost, "/api/keys", map[string]any{"modelName": "mock-provider", "description": "TestPersonModels"})
	if code != http.StatusCreated {
		t.Fatalf("%s's API key: %d %.300s", p.name, code, data)
	}
	var k struct {
		ClientID string `json:"clientId"`
		APIKey   string `json:"apiKey"`
	}
	if err := json.Unmarshal(data, &k); err != nil || k.APIKey == "" {
		t.Fatalf("%s's API key: no key in the answer", p.name)
	}
	t.Cleanup(func() {
		_, list := do(http.MethodGet, "/api/keys", nil)
		var keys []struct{ Namespace, ModelName, ClientID string }
		_ = json.Unmarshal(list, &keys)
		for _, x := range keys {
			if x.ClientID == k.ClientID {
				do(http.MethodDelete, "/api/keys/"+url.PathEscape(x.Namespace)+"/"+url.PathEscape(x.ModelName)+"/"+url.PathEscape(x.ClientID), nil)
			}
		}
	})
	return k.APIKey
}

// pmJob is journey 4: a job of a template with agentModel calls the model
// proxy with its own token; the event carries surface job, the template's
// agent and the job's id. It returns the job's name; the job and its
// template are deleted when owner ends, so the job can run again once
// alice is over her limit.
func pmJob(t, owner *testing.T, env pmEnv, p *person, om openMeter, start time.Time) string {
	const tpl, agent = "e2e-model-job", "e2e-job"
	admin := env.signIn(t, "dana")
	admin.s.json(http.MethodPut, "/api/templates/"+tpl, map[string]any{
		"jobOnly": true, "displayName": "e2e model job", "description": "TestPersonModels", "category": "jobs",
		"kind": "python", "environment": "jobs-python", "port": 8080, "command": []string{"true"}, "appLogin": "Disabled",
		"maxSharing": "Private", "apiToken": true, "agentModel": true, "agent": agent,
		"defaultResources": map[string]string{"cpu": "250m", "memory": "512Mi"},
		"jobs":             map[string]any{"engines": []string{"command"}},
	}, http.StatusOK, nil)
	owner.Cleanup(func() { admin.s.do(http.MethodDelete, "/api/templates/"+tpl, nil) })

	// A refusal prints its status and body, so journey 4's 429 half can read
	// it from the run's log.
	script := `import json, os, urllib.error, urllib.request
base = os.environ.get("JAVO_API_URL") or os.environ["JAVO_URL"]
req = urllib.request.Request(base.rstrip("/") + "/api/ai/openai/v1/chat/completions",
  data=json.dumps({"model": "` + pmModel + `", "messages": [{"role": "user", "content": "hello from a job"}]}).encode(),
  headers={"Authorization": "Bearer " + os.environ["JAVO_TOKEN"], "Content-Type": "application/json"})
try:
  print("model call:", urllib.request.urlopen(req, timeout=60).status, flush=True)
except urllib.error.HTTPError as e:
  print("model call:", e.code, e.read().decode()[:300], flush=True)
  raise SystemExit(1)`
	var job struct{ Name string }
	p.s.json(http.MethodPost, "/api/jobs", map[string]any{
		"displayName": "e2e model job", "template": tpl, "engine": "command",
		"command": "python -c '" + script + "'",
	}, http.StatusCreated, &job)
	owner.Cleanup(func() { p.s.do(http.MethodDelete, "/api/jobs/"+job.Name, nil) })
	for deadline := time.Now().Add(time.Minute); ; {
		resp, data := p.s.do(http.MethodPost, "/api/jobs/"+job.Name+"/run", nil)
		if resp.StatusCode == http.StatusCreated {
			break
		}
		if resp.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
			t.Fatalf("run the job: %d %s", resp.StatusCode, data)
		}
		time.Sleep(2 * time.Second)
	}
	ev := om.waitEvent(t, p.sub, start, "journey 4 (job)", func(e usageEvent) bool { return e.Data.Surface == "job" && e.Data.Agent == agent })
	// The instance is the job's row id, which the API does not show: its
	// run's Kubernetes Job carries it (model.LabelJob), with the owner.
	var runs batchv1.JobList
	if err := kube(t).List(context.Background(), &runs, client.InNamespace(appsNS),
		client.MatchingLabels{model.LabelJob: ev.Data.Instance, model.LabelOwner: p.s.me().ID}); err != nil {
		t.Fatal(err)
	}
	if ev.Data.Instance == "" || len(runs.Items) == 0 {
		t.Fatalf("journey 4: the job event's instance %q is not a job of %s's", ev.Data.Instance, p.name)
	}
	t.Logf("journey 4: the instance %s is the row id of %s's job %s (run %s)", ev.Data.Instance, p.name, job.Name, runs.Items[0].Name)
	return job.Name
}
