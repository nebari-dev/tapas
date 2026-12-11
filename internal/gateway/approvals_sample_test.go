package gateway_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workload"
)

// The issue's sample flow, run with the sample app in
// docs/examples/approvals/purchases.py as a real process: Alice asks for a
// laptop in the app, Bob approves, then Carol for finance, and the app,
// called back and reading the outcome with its own token, writes the order.
// The AI steps are comments in the sample until apps can call the model.
func TestTheSamplePurchasesAppRunsTheWholeFlow(t *testing.T) {
	t.Parallel()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	port := freePort(t)
	dave := apitest.PersonID("dave")
	app := gatewaytest.Workspace("purchases", dave, "Purchases")
	app.APIAccess = model.APIAccessReadWrite
	tpl := gatewaytest.Template("streamlit", "streamlit")
	tpl.Spec.BasePath = "Strip"
	f := apitest.New(t, apitest.Options{
		Approvals: true,
		People:    []apitest.TestPerson{{Username: "alice"}, {Username: "bob"}, {Username: "carol"}, {Username: "dave"}},
		AppAddr:   func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:" + port, nil },
	}, tpl, app)
	gw := httptest.NewServer(f.Srv)
	t.Cleanup(gw.Close)

	var out bytes.Buffer
	cmd := exec.Command(python, "-I", filepath.Join("..", "..", "docs", "examples", "approvals", "purchases.py"))
	cmd.Env = []string{
		"PORT=" + port, "JAVO_API_URL=" + gw.URL, "JAVO_TOKEN=" + f.AppToken(f.GetWorkspace(dave, "purchases"), token.ScopeReadWrite),
		"MANAGER_ID=" + apitest.PersonID("bob"), "FINANCE_GROUP=finance",
	}
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("the app said:\n%s", out.String())
		}
	})
	base := "http://127.0.0.1:" + port
	alice := func(method, path string, body io.Reader) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, base+path, body)
		// What the app proxy tells the app about who is using it.
		req.Header.Set("X-Tapas-Id", apitest.PersonID("alice"))
		req.Header.Set("X-Tapas-Name", "Alice")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	waitServing(t, base)

	// 1. Alice asks.
	resp := alice("POST", "/request", strings.NewReader(url.Values{"item": {"Laptop"}, "amount": {"£1,200"}}.Encode()))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("alice asks: %d", resp.StatusCode)
	}
	// 3. Bob, her manager, approves under Approvals.
	bob := f.Session(apitest.PersonID("bob"))
	inbox := apitest.Decode[[]approvalJSON](t, f.Do("GET", "/api/approval-requests", "", bob))
	if len(inbox) != 1 || inbox[0].Title != "Laptop for Alice, £1,200" {
		t.Fatalf("bob's inbox %+v", inbox)
	}
	id := inbox[0].ID
	if w := f.Do("POST", "/api/approval-requests/"+id+"/decide", `{"decision":"approve"}`, bob); w.Code != http.StatusOK {
		t.Fatalf("bob approves: %d %s", w.Code, w.Body)
	}
	if n, err := f.ApprovalCallbacks.SendDue(context.Background()); n != 1 || err != nil {
		t.Fatalf("callback after bob: %d %v", n, err)
	}
	// 4. Carol, in finance, approves.
	if w := f.Do("POST", "/api/approval-requests/"+id+"/decide", `{"decision":"approve"}`, f.Session(apitest.PersonID("carol"), "finance")); w.Code != http.StatusOK {
		t.Fatalf("carol approves: %d %s", w.Code, w.Body)
	}
	if n, err := f.ApprovalCallbacks.SendDue(context.Background()); n != 1 || err != nil {
		t.Fatalf("callback after carol: %d %v", n, err)
	}
	// 5. The app has written the order.
	resp = alice("GET", "/", nil)
	page, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(page), "Laptop: approved Order for Laptop") {
		t.Fatalf("alice's page:\n%s", page)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

func waitServing(t *testing.T, base string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(base + "/")
		if err == nil {
			_ = resp.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the app did not start: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
