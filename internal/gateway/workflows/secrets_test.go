package workflows_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
)

// tokenValue is alice's secret GITHUB_TOKEN, a placeholder.
const tokenValue = "placeholder-0451-token-value-77"

type secretsPreviewJSON struct {
	Plan    string `json:"plan"`
	Secrets []struct {
		Path   string `json:"path"`
		Secret string `json:"secret"`
	} `json:"secrets"`
	Warnings []struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Kind string `json:"kind"`
	} `json:"warnings"`
}

// withSecret stores alice's secret GITHUB_TOKEN with its fingerprint, as
// the controller would, and gives the gateway the fingerprint key.
func withSecret(t *testing.T) (func(*apitest.Options), func(*apitest.Fixture)) {
	t.Helper()
	fp, err := secrets.FingerprinterFromBytes([]byte(strings.Repeat("f", secrets.KEKSize)))
	if err != nil {
		t.Fatal(err)
	}
	opt := func(o *apitest.Options) { o.Workflows.Fingerprints = fp }
	store := func(f *apitest.Fixture) {
		f.WithSecretKeys()
		if w := f.Do("POST", "/api/secrets", `{"name":"GITHUB_TOKEN","value":"`+tokenValue+`"}`, f.Session(apitest.AliceID)); w.Code != http.StatusCreated {
			t.Fatalf("store secret: %d %s", w.Code, w.Body)
		}
		s, err := f.Db.Secrets().Get(t.Context(), apitest.AliceID, "GITHUB_TOKEN")
		if err != nil {
			t.Fatal(err)
		}
		m := fp.Fingerprint("GITHUB_TOKEN", []byte(tokenValue))
		if err := f.Db.Secrets().SetFingerprint(t.Context(), storeFingerprint(s.ID, s.Version, m)); err != nil {
			t.Fatal(err)
		}
	}
	return opt, store
}

func storeFingerprint(id string, version int64, m secrets.Fingerprint) store.SecretFingerprint {
	return store.SecretFingerprint{SecretID: id, Version: version, KeyID: m.KeyID, Length: m.Length, MAC: m.MAC}
}

// A job whose command holds the value of one of the owner's secrets would
// publish it in the pixi.toml Tapas writes. The preview names the secret
// and the file, never the value, and the publish is refused with nothing
// pushed.
func TestPublishRefusesTheOwnersSecretValue(t *testing.T) {
	t.Parallel()
	opt, storeSecret := withSecret(t)
	f, reg, _ := commandJob(t, "python samples/chat/pr-summary/run.py --token "+tokenValue, opt)
	storeSecret(f)
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[secretsPreviewJSON](t, w)
	if len(p.Secrets) != 1 || p.Secrets[0].Path != "pixi.toml" || p.Secrets[0].Secret != "GITHUB_TOKEN" {
		t.Fatalf("secrets %+v", p.Secrets)
	}
	w = f.Do("POST", "/api/jobs/morning-pr-summary/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "GITHUB_TOKEN") || strings.Contains(w.Body.String(), tokenValue) {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatal("a bundle was pushed")
	}
}

// Words that look like credentials are pointed out, by file, line and
// kind, never by value; they do not stop the publish.
func TestPublishWarnsOfWhatLooksLikeACredential(t *testing.T) {
	t.Parallel()
	aws := "AKIA" + strings.Repeat("Q", 16)
	gh := "ghp_" + strings.Repeat("a1", 18)
	f, reg, _ := commandJob(t, "python samples/chat/pr-summary/run.py password=hunter2hunter2 "+aws+" "+gh)
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/morning-pr-summary/publish-preview", "", alice)
	p := apitest.Decode[secretsPreviewJSON](t, w)
	kinds := map[string]bool{}
	for _, x := range p.Warnings {
		if x.Path != "pixi.toml" || x.Line == 0 {
			t.Errorf("warning %+v", x)
		}
		kinds[x.Kind] = true
	}
	if w.Code != http.StatusOK || !kinds["password="] || !kinds["AWS access key (AKIA...)"] || !kinds["GitHub token (ghp_...)"] || len(p.Secrets) != 0 {
		t.Fatalf("preview %d: %+v", w.Code, p)
	}
	warnings := fmt.Sprint(p.Warnings)
	if strings.Contains(warnings, "hunter2") || strings.Contains(warnings, aws) {
		t.Fatalf("a warning holds the value: %s", warnings)
	}
	if w := f.Do("POST", "/api/jobs/morning-pr-summary/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice); w.Code != http.StatusCreated || reg.Count() != 1 {
		t.Fatalf("publish with warnings: %d %s", w.Code, w.Body)
	}
}
