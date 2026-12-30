//go:build unix

package chatbridge

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The bridge of a pod that works for a channel says so in every answer, and
// gives its files; the one of a person's chat does neither.
func TestABridgeOfAChannelSaysSoAndGivesItsFiles(t *testing.T) {
	t.Parallel()
	home, out := t.TempDir(), t.TempDir()
	for p, body := range map[string]string{home + "/work/plot.csv": "1,2", home + "/work/.hidden": "x", out + "/other": "other"} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(out, home+"/linked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out+"/other", home+"/work/link"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(home+"/work/pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(channel, path string) (*http.Response, string) {
		b := New(Config{Channel: channel, Home: home, Sessions: t.TempDir()})
		t.Cleanup(b.Close)
		rec := httptest.NewRecorder()
		b.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		body, _ := io.ReadAll(rec.Result().Body)
		return rec.Result(), string(body)
	}
	for _, path := range []string{"/healthz", "/v1/files/work/plot.csv", "/v1/files/none"} {
		if r, _ := get("ch-1", path); r.Header.Get(ChannelHeader) != "ch-1" {
			t.Errorf("%s: %v", path, r.Header)
		}
	}
	if r, _ := get("", "/healthz"); len(r.Header.Values(ChannelHeader)) != 0 {
		t.Errorf("a person's chat says %v", r.Header)
	}
	if r, body := get("ch-1", "/v1/files/work/plot.csv"); r.StatusCode != 200 || body != "1,2" || r.ContentLength != 3 {
		t.Errorf("answered %d %q, %d bytes", r.StatusCode, body, r.ContentLength)
	}
	if r, _ := get("", "/v1/files/work/plot.csv"); r.StatusCode != 404 {
		t.Errorf("a person's chat gave a file: %d", r.StatusCode)
	}
	for _, p := range []string{"none", "work", "work/link", "work/pipe", "linked/other", "work/.hidden", ".pi/x", "work%2f..%2f..%2fx"} {
		if r, body := get("ch-1", "/v1/files/"+p); r.StatusCode != 404 {
			t.Errorf("%s: %d %q", p, r.StatusCode, body)
		}
	}
}
