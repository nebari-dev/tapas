package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func load(t *testing.T, yaml string) (Platform, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestLoadAppliesDefaults(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Namespaces.Mode != "shared" || p.Namespaces.Shared != "javo-apps" || p.Namespaces.Prefix != "javo" {
		t.Fatalf("namespaces = %+v", p.Namespaces)
	}
	if p.URLs.Mode != "path" {
		t.Fatalf("urls.mode = %q", p.URLs.Mode)
	}
	if p.Identity.UIDMode != "allocated" || p.Identity.UIDRange.First != 100000 || p.Identity.UIDRange.Last != 199999 {
		t.Fatalf("identity = %+v", p.Identity)
	}
	if p.Sessions.TTL.Duration.Hours() != 12 {
		t.Fatalf("sessions.ttl = %v", p.Sessions.TTL)
	}
	if p.Sessions.SweepEvery.Duration.Minutes() != 5 {
		t.Fatalf("sessions.sweepEvery = %v", p.Sessions.SweepEvery)
	}
}

func TestLoadReadsSessionSweepInterval(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nsessions:\n  sweepEvery: 10s\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Sessions.SweepEvery.Duration.Seconds() != 10 {
		t.Fatalf("sessions.sweepEvery = %v", p.Sessions.SweepEvery)
	}
}

func TestLoadOIDCDefaults(t *testing.T) {
	p, err := load(t, "urls:\n  uiHost: javo.example.com\nauth:\n  local:\n    enabled: false\n  oidc:\n    issuer: https://idp.example.com/auth/realms/javo\n    clientID: javo\n")
	if err != nil {
		t.Fatal(err)
	}
	o := p.Auth.OIDC
	if o.UsernameClaim != "preferred_username" || o.GroupsClaim != "groups" ||
		o.RevalidateInterval.Duration.Minutes() != 5 || o.OutageGrace.Duration.Minutes() != 15 {
		t.Fatalf("oidc defaults = %+v", o)
	}
}

func TestLoadRejectsBadConfig(t *testing.T) {
	cases := []struct{ name, yaml, key string }{
		{"unknown key", "auth:\n  local:\n    enabled: true\n  oidc:\n    issuerr: x\n", "auth.oidc.issuerr"},
		{"subdomain without domain", "auth:\n  local:\n    enabled: true\nurls:\n  mode: subdomain\n", "urls.appsDomain"},
		{"per-team without teams", "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: per-team\n", "namespaces.teams"},
		{"bad team slug", "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: per-team\n  teams:\n    - {group: /a, slug: Not_Valid}\n", "namespaces.teams[0].slug"},
		{"no way to sign in", "auth:\n  local:\n    enabled: false\n", "auth"},
		{"unknown namespace mode", "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: weird\n", "namespaces.mode"},
		{"negative session ttl", "auth:\n  local:\n    enabled: true\nsessions:\n  ttl: -1h\n", "sessions.ttl"},
		{"negative sweep interval", "auth:\n  local:\n    enabled: true\nsessions:\n  sweepEvery: -1m\n", "sessions.sweepEvery"},
		{"negative revalidate interval", "auth:\n  local:\n    enabled: false\n  oidc:\n    issuer: https://idp.example.com\n    clientID: javo\n    revalidateInterval: -5m\n", "auth.oidc.revalidateInterval"},
		{"negative outage grace", "auth:\n  local:\n    enabled: false\n  oidc:\n    issuer: https://idp.example.com\n    clientID: javo\n    outageGrace: -1m\n", "auth.oidc.outageGrace"},
		{"apps host without ui host", "auth:\n  local:\n    enabled: true\nurls:\n  appsHost: apps.example.com\n", "urls.uiHost"},
		{"subdomain apps without ui host", "auth:\n  local:\n    enabled: true\nurls:\n  mode: subdomain\n  appsDomain: apps.example.com\n", "urls.uiHost"},
		{"apps domain in path mode", "auth:\n  local:\n    enabled: true\nurls:\n  mode: path\n  uiHost: javo.example.com\n  appsDomain: apps.example.com\n", "urls.appsDomain"},
		{"oidc without issuer", "auth:\n  local:\n    enabled: false\n  oidc:\n    clientID: javo\n", "auth.oidc.issuer"},
		{"nebi without url", oidcOn + pixiOn + "nebi:\n  enabled: true\n", "nebi.url"},
		{"nebi url not http", oidcOn + pixiOn + "nebi:\n  enabled: true\n  url: nebi.example.com\n", "nebi.url"},
		{"nebi without pixi image", oidcOn + "nebi:\n  enabled: true\n  url: https://nebi.example.com\n", "environments.pixiImage"},
		{"nebi without oidc", "auth:\n  local:\n    enabled: true\n" + pixiOn + "nebi:\n  enabled: true\n  url: https://nebi.example.com\n", "nebi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
		})
	}
}

// oidcOn is the auth section of a platform that signs in with OIDC.
const oidcOn = "urls:\n  uiHost: javo.example.com\nauth:\n  local:\n    enabled: false\n  oidc:\n    issuer: https://idp.example.com\n    clientID: javo\n"

// pixiOn names the image that installs environments.
const pixiOn = "environments:\n  pixiImage: example.com/pixi:1\n"

func TestLoadReadsNebi(t *testing.T) {
	p, err := load(t, oidcOn+pixiOn+"nebi:\n  enabled: true\n  url: https://nebi.example.com\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Nebi.Enabled || p.Nebi.URL != "https://nebi.example.com" || p.Environments.PixiImage != "example.com/pixi:1" {
		t.Fatalf("nebi = %+v, environments = %+v", p.Nebi, p.Environments)
	}
}

// memoryOn is a memory section that is on with only what is required.
const memoryOn = "memory:\n  enabled: true\n  url: http://mem0-nebari-mem0.mem0.svc:8000\n  apiKeySecret:\n    namespace: mem0\n"

func TestLoadReadsMemory(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nexecutor: kubernetes\n"+memoryOn)
	if err != nil {
		t.Fatal(err)
	}
	m := p.Memory
	if !m.Enabled || m.URL != "http://mem0-nebari-mem0.mem0.svc:8000" {
		t.Fatalf("memory = %+v", m)
	}
	if m.Timeout.Duration != 10*time.Second || m.AddTimeout.Duration != 120*time.Second {
		t.Fatalf("timeouts = %v, %v; want 10s, 120s", m.Timeout.Duration, m.AddTimeout.Duration)
	}
	if want := (SecretKeyRef{Namespace: "mem0", Name: "mem0-admin-key", Key: "api-key"}); m.APIKeySecret != want {
		t.Fatalf("apiKeySecret = %+v, want %+v", m.APIKeySecret, want)
	}
}

func TestLoadKeepsExplicitMemoryValues(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nmemory:\n  enabled: true\n  url: https://mem0.example.com\n  timeout: 3s\n  addTimeout: 5m\n  apiKeySecret:\n    namespace: mem0\n    name: my-key\n    key: k\n")
	if err != nil {
		t.Fatal(err)
	}
	m := p.Memory
	if m.Timeout.Duration != 3*time.Second || m.AddTimeout.Duration != 5*time.Minute {
		t.Fatalf("timeouts = %v, %v; want 3s, 5m", m.Timeout.Duration, m.AddTimeout.Duration)
	}
	if want := (SecretKeyRef{Namespace: "mem0", Name: "my-key", Key: "k"}); m.APIKeySecret != want {
		t.Fatalf("apiKeySecret = %+v, want %+v", m.APIKeySecret, want)
	}
}

func TestMemoryRecallTimeoutDefaultsAndMustBePositive(t *testing.T) {
	cases := []struct {
		name    string
		extra   string
		want    time.Duration
		wantErr bool
	}{
		{"unset defaults to 2s", "", 2 * time.Second, false},
		{"explicit value is kept", "  recallTimeout: 500ms\n", 500 * time.Millisecond, false},
		{"explicit zero means the default", "  recallTimeout: 0s\n", 2 * time.Second, false},
		{"negative is rejected", "  recallTimeout: -1s\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, "auth:\n  local:\n    enabled: true\nexecutor: kubernetes\n"+memoryOn+tc.extra)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "memory.recallTimeout") {
					t.Fatalf("err = %v, want it to name memory.recallTimeout", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Memory.RecallTimeout.Duration; got != tc.want {
				t.Fatalf("recallTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMemoryIsOffByDefault(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Memory.Enabled {
		t.Fatalf("memory = %+v, want it off", p.Memory)
	}
}

func TestLoadRejectsBadMemoryConfig(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	mem := func(url, ns string) string {
		return "memory:\n  enabled: true\n  url: " + url + "\n  apiKeySecret:\n    namespace: " + ns + "\n"
	}
	cases := []struct{ name, yaml, key string }{
		{"enabled without url", local + "memory:\n  enabled: true\n  apiKeySecret:\n    namespace: mem0\n", "memory.url"},
		{"url not http", local + mem("ftp://x", "mem0"), "memory.url"},
		{"url without host", local + mem("http://", "mem0"), "memory.url"},
		{"url with user and password", local + mem("http://admin:hunter2@mem0:8000", "mem0"), "memory.url"},
		{"url with user only", local + mem("http://admin@mem0:8000", "mem0"), "memory.url"},
		{"url with password and bad port", local + mem("http://u:hunter2@mem0:badport", "mem0"), "memory.url"},
		{"url with password and wrong scheme", local + mem("ftp://u:hunter2@mem0", "mem0"), "memory.url"},
		{"url with password and no scheme", local + mem("//u:hunter2@", "mem0"), "memory.url"},
		{"url with password and bad escape", local + mem("http://u:hunter2@mem0/%zz", "mem0"), "memory.url"},
		{"url with secret in query", local + mem("http://mem0/?token=hunter2", "mem0"), "memory.url"},
		{"url with query", local + mem("http://mem0:8000/?token=abc", "mem0"), "memory.url"},
		{"url with fragment", local + mem("http://mem0:8000/#frag", "mem0"), "memory.url"},
		{"enabled without namespace", local + "memory:\n  enabled: true\n  url: http://mem0:8000\n", "memory.apiKeySecret.namespace"},
		{"namespace not a DNS label", local + mem("http://mem0:8000", "Mem0_NS"), "memory.apiKeySecret.namespace"},
		{"negative timeout", local + memoryOn + "  timeout: -1s\n", "memory.timeout"},
		{"negative addTimeout", local + memoryOn + "  addTimeout: -5s\n", "memory.addTimeout"},
		{"secret name not a DNS subdomain", local + memoryOn + "    name: Bad_Name\n", "memory.apiKeySecret.name"},
		{"secret key with a slash", local + memoryOn + "    key: a/b\n", "memory.apiKeySecret.key"},
		{"secret key with a space", local + memoryOn + "    key: \"a b\"\n", "memory.apiKeySecret.key"},
		{"memory under docker", local + "executor: docker\nkeysDir: /k\ndocker:\n  gateway: javo\n" + mem("http://mem0:8000", "mem0"), "memory"},
		{"memory under process", local + "executor: process\nkeysDir: /h/keys\nprocess:\n  stateDir: /h/state\n  homesDir: /h/homes\n" + mem("http://mem0:8000", "mem0"), "memory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("err = %v, must not echo a secret from the config", err)
			}
		})
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	_, err := load(t, "auth:\n  local:\n    enabled: false\nurls:\n  mode: subdomain\nnamespaces:\n  mode: per-team\n")
	if err == nil {
		t.Fatal("want error")
	}
	for _, key := range []string{"auth", "urls.appsDomain", "namespaces.teams"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("err %q does not name %q", err, key)
		}
	}
}

func TestContainerImagesDefaultToEnabledForAnyRegistry(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.ContainerImages.IsEnabled() || len(p.ContainerImages.AllowedRegistries) != 0 {
		t.Fatalf("containerImages = %+v", p.ContainerImages)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\ncontainerImages:\n  enabled: false\n  allowedRegistries: [ghcr.io/example]\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.ContainerImages.IsEnabled() || p.ContainerImages.AllowedRegistries[0] != "ghcr.io/example" {
		t.Fatalf("containerImages = %+v", p.ContainerImages)
	}
}

func TestContainerImagesRegistriesAreHostsNotURLs(t *testing.T) {
	for _, entry := range []string{"https://ghcr.io", "", "ghcr.io example"} {
		_, err := load(t, "auth:\n  local:\n    enabled: true\ncontainerImages:\n  allowedRegistries: ['"+entry+"']\n")
		if err == nil || !strings.Contains(err.Error(), "containerImages.allowedRegistries[0]") {
			t.Fatalf("entry %q: err = %v", entry, err)
		}
	}
}

func TestLoadReadsAPITokensAndDocs(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\napi:\n  docs:\n    enabled: true\n  tokens:\n    groupsMaxAge: 72h\n    maxLifetime: 2160h\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.API.Docs.Enabled || p.API.Tokens.GroupsMaxAge.Duration.Hours() != 72 || p.API.Tokens.MaxLifetime.Duration.Hours() != 2160 {
		t.Fatalf("api = %+v", p.API)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.API.Docs.Enabled || p.API.Tokens.MaxLifetime.Duration != 0 {
		t.Fatalf("api defaults = %+v", p.API)
	}
	if _, err := load(t, "auth:\n  local:\n    enabled: true\napi:\n  tokens:\n    maxLifetime: -1h\n"); err == nil || !strings.Contains(err.Error(), "api.tokens.maxLifetime") {
		t.Fatalf("negative maxLifetime: %v", err)
	}
}

func TestAuditPageIsOnUnlessTurnedOff(t *testing.T) {
	const base = "auth:\n  local:\n    enabled: true\n"
	for _, tc := range []struct {
		name, yaml string
		want       bool
		err        string
	}{
		{"no audit section", base, true, ""},
		{"an audit section without page", base + "audit:\n  export:\n    enabled: false\n", true, ""},
		{"a page section without the key", base + "audit:\n  page: {}\n", true, ""},
		{"turned off", base + "audit:\n  page:\n    enabled: false\n", false, ""},
		{"turned on", base + "audit:\n  page:\n    enabled: true\n", true, ""},
		{"a key that is not there", base + "audit:\n  pages:\n    enabled: true\n", false, "pages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, tc.yaml)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want one naming %s", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Audit.Page.IsEnabled(); got != tc.want {
				t.Errorf("audit.page.enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

// Audit export is off by default. With it on, the URL must be the
// receiver's http or https address with a host and nothing that could hold
// a credential, and the error names audit.export.url without repeating the
// value. With it off the URL is not checked or used, so a bad one loads.
func TestAuditExportConfig(t *testing.T) {
	const base = "auth:\n  local:\n    enabled: true\n"
	export := func(on bool, url string) string {
		y := base + "audit:\n  export:\n    enabled: " + strconv.FormatBool(on) + "\n"
		if url != "" {
			y += "    url: " + url + "\n"
		}
		return y
	}
	for _, tc := range []struct {
		name, yaml string
		on         bool
		url, err   string
	}{
		{"no audit section", base, false, "", ""},
		{"on with a receiver", export(true, "http://collector.audit.svc:4319/v1/logs"), true, "http://collector.audit.svc:4319/v1/logs", ""},
		{"on with https", export(true, "https://collector:4319/v1/logs"), true, "https://collector:4319/v1/logs", ""},
		{"on with no url", export(true, ""), false, "", "audit.export.url"},
		{"on with ftp", export(true, "ftp://collector/v1/logs"), false, "", "audit.export.url"},
		{"on with no host", export(true, "http:///v1/logs"), false, "", "audit.export.url"},
		{"on with a port and no host", export(true, "http://:4319/v1/logs"), false, "", "audit.export.url"},
		{"on with a user", export(true, "http://admin:hunter2@collector:4319/v1/logs"), false, "", "audit.export.url"},
		{"on with a user only", export(true, "http://hunter2@collector:4319/v1/logs"), false, "", "audit.export.url"},
		{"on with a query", export(true, "http://collector:4319/v1/logs?token=hunter2"), false, "", "audit.export.url"},
		{"on with an empty query", export(true, "http://collector:4319/v1/logs?"), false, "", "audit.export.url"},
		{"on with a fragment", export(true, "http://collector:4319/v1/logs#hunter2"), false, "", "audit.export.url"},
		{"off with a bad url", export(false, "ftp://admin:hunter2@collector/?x#y"), false, "ftp://admin:hunter2@collector/?x#y", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, tc.yaml)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want one naming %s", err, tc.err)
				}
				if strings.Contains(err.Error(), "hunter2") {
					t.Fatalf("err = %v, must not echo the url", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Audit.Export; got.Enabled != tc.on || got.URL != tc.url {
				t.Errorf("audit.export = %+v, want enabled %v, url %q", got, tc.on, tc.url)
			}
		})
	}
}

// Reading the audit log through the audit route is off by default, and
// nothing about it is checked while audit.read.url is empty. With a URL, it
// must be an http or https address with a host and nothing that could hold a
// credential, agentTokens must be on, and audit.read.service (audit unless
// set) must name one of its services. The error names the key and never
// repeats the URL.
func TestAuditReadConfig(t *testing.T) {
	const (
		local = "auth:\n  local:\n    enabled: true\n"
		route = "https://audit.example.com"
	)
	tokens := func(on bool, service string) string {
		return oidcWithSecret + "agentTokens:\n  enabled: " + strconv.FormatBool(on) + "\n  services:\n    - {name: " + service + ", audience: a}\n"
	}
	read := func(url, service string) string {
		y := "audit:\n  read:\n    url: '" + url + "'\n"
		if service != "" {
			y += "    service: " + service + "\n"
		}
		return y
	}
	broker := tokens(true, "audit")
	for _, tc := range []struct {
		name, yaml   string
		url, service string
		err          string
	}{
		{"no audit section", local, "", "audit", ""},
		{"an empty url checks nothing", local + read("", "nothing-has-this-name"), "", "nothing-has-this-name", ""},
		{"a route", broker + read(route, ""), route, "audit", ""},
		{"a route over http with a port and a path", broker + read("http://audit-route.audit.svc:8080/audit", ""), "http://audit-route.audit.svc:8080/audit", "audit", ""},
		{"another service", tokens(true, "org-audit") + read(route, "org-audit"), route, "org-audit", ""},
		{"no scheme", broker + read("audit.example.com", ""), "", "", "audit.read.url"},
		{"ftp", broker + read("ftp://audit.example.com", ""), "", "", "audit.read.url"},
		{"no host", broker + read("https:///audit", ""), "", "", "audit.read.url"},
		{"a port and no host", broker + read("http://:8080", ""), "", "", "audit.read.url"},
		{"a user and password", broker + read("https://admin:hunter2@audit.example.com", ""), "", "", "audit.read.url"},
		{"a user only", broker + read("https://hunter2@audit.example.com", ""), "", "", "audit.read.url"},
		{"a password and a bad port", broker + read("https://admin:hunter2@audit.example.com:port", ""), "", "", "audit.read.url"},
		{"a query", broker + read(route+"/?token=hunter2", ""), "", "", "audit.read.url"},
		{"an empty query", broker + read(route+"/?", ""), "", "", "audit.read.url"},
		{"a fragment", broker + read(route+"/#hunter2", ""), "", "", "audit.read.url"},
		{"agentTokens off", tokens(false, "audit") + read(route, ""), "", "", "agentTokens.enabled"},
		{"no agentTokens", local + read(route, ""), "", "", "agentTokens.enabled"},
		{"no service of the default name", tokens(true, "frames") + read(route, ""), "", "", "audit.read.service"},
		{"no service of the name set", broker + read(route, "org-audit"), "", "", "audit.read.service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, tc.yaml)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err+":") || !strings.Contains(err.Error(), "audit.read.") {
					t.Fatalf("err = %v, want one naming %s and the audit.read key", err, tc.err)
				}
				if strings.Contains(err.Error(), "hunter2") {
					t.Fatalf("err = %v, must not echo the url", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Audit.Read; got.URL != tc.url || got.Service != tc.service {
				t.Errorf("audit.read = %+v, want url %q, service %q", got, tc.url, tc.service)
			}
		})
	}
}

// Chat is on unless chat.enabled is false.
func TestChatIsOnUnlessTurnedOff(t *testing.T) {
	for yaml, want := range map[string]bool{
		"auth:\n  local:\n    enabled: true\n":                          true,
		"auth:\n  local:\n    enabled: true\nchat:\n  enabled: true\n":  true,
		"auth:\n  local:\n    enabled: true\nchat:\n  enabled: false\n": false,
	} {
		p, err := load(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Chat.IsEnabled(); got != want {
			t.Errorf("%q: chat enabled %v, want %v", yaml, got, want)
		}
	}
}

// Home starts a stopped chat app unless chat.startOnHome is false.
func TestChatStartsOnHomeUnlessTurnedOff(t *testing.T) {
	for yaml, want := range map[string]bool{
		"auth:\n  local:\n    enabled: true\n":                              true,
		"auth:\n  local:\n    enabled: true\nchat:\n  startOnHome: true\n":  true,
		"auth:\n  local:\n    enabled: true\nchat:\n  startOnHome: false\n": false,
	} {
		p, err := load(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Chat.StartsOnHome(); got != want {
			t.Errorf("%q: start on home %v, want %v", yaml, got, want)
		}
	}
}

// A file uploaded to the chat may be 25 MiB unless chat.uploadBytes says
// otherwise; it must be at least one byte.
func TestChatUploadLimit(t *testing.T) {
	for yaml, want := range map[string]int64{
		"auth:\n  local:\n    enabled: true\n":                             25 << 20,
		"auth:\n  local:\n    enabled: true\nchat:\n  uploadBytes: 1024\n": 1024,
	} {
		p, err := load(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Chat.UploadLimit(); got != want {
			t.Errorf("%q: upload limit %d, want %d", yaml, got, want)
		}
	}
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nchat:\n  uploadBytes: -1\n"); err == nil || !strings.Contains(err.Error(), "chat.uploadBytes") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadReadsAPILimitsWithSafeDefaults(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\napi:\n  limits:\n    streamsPerPerson: 3\n    thumbnailDecodes: 2\n    bodyReadTimeout: 15s\n    uploadBytes: 1048576\n    uploadFiles: 50\n    uploadReadTimeout: 30m\n")
	if err != nil {
		t.Fatal(err)
	}
	if l := p.API.Limits; l.StreamsPerPerson != 3 || l.ThumbnailDecodes != 2 || l.BodyReadTimeout.Duration != 15*time.Second || l.UploadBytes != 1<<20 ||
		l.UploadFiles != 50 || l.UploadReadTimeout.Duration != 30*time.Minute {
		t.Fatalf("limits = %+v", l)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if l := p.API.Limits; l.StreamsPerPerson != 8 || l.ThumbnailDecodes != 4 || l.BodyReadTimeout.Duration != time.Minute || l.UploadBytes != 100<<20 ||
		l.UploadFiles != 10000 || l.UploadReadTimeout.Duration != 10*time.Minute {
		t.Fatalf("limit defaults = %+v", l)
	}
	for key, yaml := range map[string]string{
		"api.limits.streamsPerPerson":  "streamsPerPerson: -1",
		"api.limits.thumbnailDecodes":  "thumbnailDecodes: -1",
		"api.limits.bodyReadTimeout":   "bodyReadTimeout: -1s",
		"api.limits.uploadBytes":       "uploadBytes: -1",
		"api.limits.uploadFiles":       "uploadFiles: -1",
		"api.limits.uploadReadTimeout": "uploadReadTimeout: -1s",
	} {
		if _, err := load(t, "auth:\n  local:\n    enabled: true\napi:\n  limits:\n    "+yaml+"\n"); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: err = %v", yaml, err)
		}
	}
}

func TestIdleStopDefaultsToOffWithAWeekAtMost(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.IdleStop; got.DefaultMinutes != 0 || got.MinMinutes != 10 || got.MaxMinutes != 7*24*60 || !got.MayTurnOff() {
		t.Fatalf("idleStop = %+v", got)
	}
}

func TestIdleStopRejectsADefaultOutsideItsRange(t *testing.T) {
	for _, c := range []struct{ yaml, key string }{
		{"idleStop: {defaultMinutes: 5, minMinutes: 10, maxMinutes: 60}", "idleStop.defaultMinutes"},
		{"idleStop: {defaultMinutes: 90, minMinutes: 10, maxMinutes: 60}", "idleStop.defaultMinutes"},
		{"idleStop: {defaultMinutes: 0, allowOff: false}", "idleStop.defaultMinutes"},
		{"idleStop: {minMinutes: 60, maxMinutes: 30}", "idleStop.maxMinutes"},
		{"idleStop: {minMinutes: -1}", "idleStop.minMinutes"},
	} {
		_, err := load(t, "auth:\n  local:\n    enabled: true\n"+c.yaml+"\n")
		if err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: err = %v, want one naming %s", c.yaml, err, c.key)
		}
	}
	p, err := load(t, "auth:\n  local:\n    enabled: true\nidleStop: {defaultMinutes: 60, minMinutes: 1, maxMinutes: 120, allowOff: false}\n")
	if err != nil || p.IdleStop.MayTurnOff() || p.IdleStop.MinMinutes != 1 {
		t.Fatalf("valid idleStop: %+v, %v", p.IdleStop, err)
	}
}

func TestATeamsStorageLimitIsReadAsAQuantity(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: per-team\n  teams:\n    - {group: /a, slug: a, storageLimit: 100Gi}\n    - {group: /b, slug: b}\n")
	if err != nil {
		t.Fatal(err)
	}
	teams := p.Namespaces.Teams
	if teams[0].StorageLimit == nil || teams[0].StorageLimit.String() != "100Gi" || teams[1].StorageLimit != nil {
		t.Fatalf("limits = %v, %v", teams[0].StorageLimit, teams[1].StorageLimit)
	}
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: per-team\n  teams:\n    - {group: /a, slug: a, storageLimit: lots}\n"); err == nil {
		t.Fatal("a limit that is not a quantity must be refused")
	}
}

// The storage section defaults like the old ClusterStorage object did, and
// its rules are checked at load.
func TestStorageDefaultsAndRules(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	s := p.Storage
	if s.Home.Mode != "auto" || s.Home.Size.String() != "10Gi" || s.Scratch.SizeLimit.String() != "20Gi" ||
		s.Migration.KeepOldFor.Duration != 168*time.Hour {
		t.Fatalf("storage = %+v", s)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nstorage:\n  home: {mode: shared, storageClassName: nfs, size: 5Gi, maxSize: 50Gi}\n  classOverrides: [{name: longhorn, rwxFile: false}]\n")
	if err != nil || p.Storage.Home.Mode != "shared" || p.Storage.ClassOverrides[0].Name != "longhorn" {
		t.Fatalf("storage = %+v, %v", p.Storage, err)
	}
	_, err = load(t, "auth:\n  local:\n    enabled: true\nstorage:\n  home: {mode: fast, size: 50Gi, maxSize: 20Gi}\n")
	if err == nil || !strings.Contains(err.Error(), "storage.home.mode") || !strings.Contains(err.Error(), "size is larger than maxSize") {
		t.Fatalf("err = %v", err)
	}
	// Probe and schedule requests are made at run time, not in the file.
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nstorage:\n  probe: {nonce: x}\n"); err == nil {
		t.Fatal("a probe request in the config file was accepted")
	}
}

// Group folder gids come from their own range, which must not overlap uids.
func TestGIDRange(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Identity.GIDRange; r.First != 200000 || r.Last != 299999 {
		t.Fatalf("gidRange = %+v", r)
	}
	_, err = load(t, "auth:\n  local:\n    enabled: true\nidentity:\n  uidRange: {first: 1000, last: 5000}\n  gidRange: {first: 4000, last: 6000}\n")
	if err == nil || !strings.Contains(err.Error(), "identity.gidRange") {
		t.Fatalf("overlapping ranges: %v", err)
	}
}

func TestSourcePreviewsDefaultsToOffWithAGentlePoll(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	pv := p.Source.Previews
	if pv.Enabled || pv.PollInterval.Duration != 2*time.Minute || pv.MaxPerApp != 10 || pv.GitHub.APIURL != "https://api.github.com" || pv.GitHub.TokenFile != "" {
		t.Fatalf("source.previews = %+v", pv)
	}
}

func TestSourceGitConfigIsReadAndEmptyByDefault(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Source.GitConfig != "" {
		t.Fatalf("default git config = %q", p.Source.GitConfig)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nsource:\n  gitConfig: http.sslVerify:false\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Source.GitConfig != "http.sslVerify:false" {
		t.Fatalf("git config = %q", p.Source.GitConfig)
	}
}

func TestSourcePreviewsReadsItsSettings(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nsource:\n  previews:\n    enabled: true\n    pollInterval: 45s\n    maxPerApp: 4\n    github:\n      apiURL: https://ghe.example.com/api/v3\n      tokenFile: /etc/javo/github/token\n")
	if err != nil {
		t.Fatal(err)
	}
	pv := p.Source.Previews
	if !pv.Enabled || pv.PollInterval.Duration != 45*time.Second || pv.MaxPerApp != 4 || pv.GitHub.APIURL != "https://ghe.example.com/api/v3" || pv.GitHub.TokenFile != "/etc/javo/github/token" {
		t.Fatalf("source.previews = %+v", pv)
	}
}

func TestSourcePreviewsRejectsBadValues(t *testing.T) {
	const head = "auth:\n  local:\n    enabled: true\nsource:\n  previews:\n"
	for name, tc := range map[string]struct{ yaml, key string }{
		"poll under 30s":        {head + "    pollInterval: 10s\n", "source.previews.pollInterval"},
		"negative poll":         {head + "    pollInterval: -1m\n", "source.previews.pollInterval"},
		"cap above ten":         {head + "    maxPerApp: 11\n", "source.previews.maxPerApp"},
		"negative cap":          {head + "    maxPerApp: -1\n", "source.previews.maxPerApp"},
		"api url without host":  {head + "    github:\n      apiURL: https://\n", "source.previews.github.apiURL"},
		"api url not http(s)":   {head + "    github:\n      apiURL: ftp://api.example.com\n", "source.previews.github.apiURL"},
		"api url with password": {head + "    github:\n      apiURL: https://u:p@api.example.com\n", "source.previews.github.apiURL"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
			if strings.Contains(err.Error(), "u:p") {
				t.Fatalf("err repeats the password: %v", err)
			}
		})
	}
}

func TestS3BackupTargetIsOffUnlessSetAndGetsDefaults(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Backup.S3 != nil {
		t.Fatalf("no target set, got %+v", p.Backup.S3)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nbackup:\n  s3:\n    endpoint: https://s3.example.com\n    bucket: backups\n")
	if err != nil {
		t.Fatal(err)
	}
	s := p.Backup.S3
	if s.Prefix != "javo" || s.BucketLookup != "auto" ||
		s.Homes.KeepDaily != 7 || s.Homes.KeepWeekly != 4 || s.Homes.KeepMonthly != 6 {
		t.Fatalf("defaults = %+v", s)
	}
}

func TestS3BackupTargetIsChecked(t *testing.T) {
	_, err := load(t, "auth:\n  local:\n    enabled: true\nbackup:\n  s3:\n    endpoint: ftp://user:pw@s3.example.com\n    bucketLookup: virtual\n    homes:\n      keepDaily: -1\n")
	if err == nil {
		t.Fatal("want error")
	}
	for _, key := range []string{"backup.s3.endpoint", "backup.s3.bucket", "backup.s3.bucketLookup", "backup.s3.homes"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("err %q does not name %q", err, key)
		}
	}
	if strings.Contains(err.Error(), "pw") {
		t.Errorf("err repeats the address with its password: %q", err)
	}
}

func TestS3BackupTargetReadsItsSecretsFromFiles(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{"access-key-id": "id\n", "secret-access-key": "key\n", "password": "pw\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := S3Cfg{Endpoint: "https://s3.example.com", Bucket: "b", Region: "eu-west-1", CredentialsDir: dir, PasswordFile: filepath.Join(dir, "password")}
	got, err := s.Target()
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessKeyID != "id" || got.SecretAccessKey != "key" || got.Password != "pw" || got.Bucket != "b" || got.Region != "eu-west-1" {
		t.Fatalf("target = %+v", got)
	}
	s.PasswordFile = filepath.Join(dir, "none")
	if _, err := s.Target(); err == nil {
		t.Fatal("a missing password file is an error")
	}
}

// Agents get absolute approve links once the UI host is known; an explicit
// mcp.publicURL wins, and with no host the links stay relative.
func TestMCPPublicURLDefaultsToTheUIHost(t *testing.T) {
	for _, tc := range []struct{ name, yaml, want string }{
		{"from the UI host", "urls:\n  uiHost: javo.example.com\n", "https://javo.example.com"},
		{"with the URL scheme", "urls:\n  uiHost: localhost:8080\n  scheme: http\n", "http://localhost:8080"},
		{"explicit", "urls:\n  uiHost: javo.example.com\nmcp:\n  publicURL: https://agents.example.com\n", "https://agents.example.com"},
		{"no UI host", "", ""},
	} {
		p, err := load(t, "auth:\n  local:\n    enabled: true\n"+tc.yaml)
		if err != nil {
			t.Fatal(err)
		}
		if p.MCP.PublicURL != tc.want {
			t.Errorf("%s: mcp.publicURL = %q, want %q", tc.name, p.MCP.PublicURL, tc.want)
		}
	}
}

// The OIDC redirect address is built from urls.uiHost, never from a request's
// Host header, so OIDC needs it set.
func TestOIDCNeedsTheUIHost(t *testing.T) {
	_, err := load(t, "auth:\n  oidc:\n    issuer: https://idp.example.com\n    clientID: javo\n")
	if err == nil || !strings.Contains(err.Error(), "urls.uiHost") {
		t.Fatalf("oidc without uiHost: %v", err)
	}
	if _, err := load(t, "urls:\n  uiHost: javo.example.com\nauth:\n  oidc:\n    issuer: https://idp.example.com\n    clientID: javo\n"); err != nil {
		t.Fatalf("oidc with uiHost: %v", err)
	}
}

func TestLimitsHaveDefaultsAndRefuseNonPositiveValues(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nlimits:\n  runningApps: 3\n")
	if err != nil {
		t.Fatal(err)
	}
	l := p.Limits
	if l.RunningApps != 3 {
		t.Errorf("runningApps = %d, want the 3 set", l.RunningApps)
	}
	// Every count left out gets a cap: none is unlimited.
	for name, n := range map[string]int32{"apps": l.Apps, "previews": l.Previews, "jobs": l.Jobs,
		"activeRunsPerJob": l.ActiveRunsPerJob, "activeRunsPerPerson": l.ActiveRunsPerPerson,
		"apiTokens": l.APITokens, "pendingPlans": l.PendingPlans} {
		if n < 1 {
			t.Errorf("%s = %d, want a positive default", name, n)
		}
	}
	if l.JobMaxTimeout.Duration <= 0 {
		t.Errorf("jobMaxTimeout = %s, want a positive default", l.JobMaxTimeout.Duration)
	}
	_, err = load(t, "auth:\n  local:\n    enabled: true\nlimits:\n  jobs: -1\n  jobMaxTimeout: -1h\n")
	if err == nil || !strings.Contains(err.Error(), "limits.jobs") || !strings.Contains(err.Error(), "limits.jobMaxTimeout") {
		t.Fatalf("err = %v, want limits.jobs and limits.jobMaxTimeout refused", err)
	}
}

func TestNamespaceLimitsAreReadAndOnlyForOwnNamespaces(t *testing.T) {
	const limits = "limits:\n  namespace:\n    quota: {requests.cpu: \"8\", pods: \"20\"}\n    containerDefaults: {ephemeral-storage: 10Gi}\n"
	p, err := load(t, "auth:\n  local:\n    enabled: true\nnamespaces:\n  mode: per-user\n"+limits)
	if err != nil {
		t.Fatal(err)
	}
	if q := p.Limits.Namespace.Quota["requests.cpu"]; q.String() != "8" {
		t.Errorf("quota = %v", p.Limits.Namespace.Quota)
	}
	if d := p.Limits.Namespace.ContainerDefaults["ephemeral-storage"]; d.String() != "10Gi" {
		t.Errorf("containerDefaults = %v", p.Limits.Namespace.ContainerDefaults)
	}
	// In the shared namespace one quota would cap everyone together.
	if _, err := load(t, "auth:\n  local:\n    enabled: true\n"+limits); err == nil || !strings.Contains(err.Error(), "limits.namespace") {
		t.Fatalf("shared mode: err = %v, want limits.namespace refused", err)
	}
}

// People's pods share the node's user namespace and default runtime unless
// the admin asks otherwise; a runtime class must be a valid object name.
func TestWorkloadsIsolationIsOffByDefaultAndChecked(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if i := p.Workloads.Isolation(); i.UserNamespace || i.RuntimeClassName != "" {
		t.Fatalf("default isolation = %+v", i)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nworkloads:\n  hostUsers: false\n  runtimeClassName: gvisor\n")
	if err != nil {
		t.Fatal(err)
	}
	if i := p.Workloads.Isolation(); !i.UserNamespace || i.RuntimeClassName != "gvisor" {
		t.Fatalf("isolation = %+v", i)
	}
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nworkloads:\n  runtimeClassName: 'Not A Name'\n"); err == nil || !strings.Contains(err.Error(), "workloads.runtimeClassName") {
		t.Fatalf("bad runtime class: err = %v", err)
	}
}

// An admin may say a model's context window and longest answer, for a
// provider whose model list does not; a number that cannot be a model's
// limit is refused, naming the model.
func TestAIAgentLimits(t *testing.T) {
	const base = "auth: {local: {enabled: true}}\nai: {enabled: true, provider: openai, model: m1, agent: {limits: %s}}\n"
	p, err := load(t, fmt.Sprintf(base, `{"local/qwen": {contextWindow: 65536, maxOutput: 8192}, m1: {contextWindow: 200000}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]ModelLimits{"local/qwen": {ContextWindow: 65536, MaxOutput: 8192}, "m1": {ContextWindow: 200000}}
	if !maps.Equal(p.AI.Agent.Limits, want) {
		t.Fatalf("limits %+v, want %+v", p.AI.Agent.Limits, want)
	}
	for limits, key := range map[string]string{
		`{m: {contextWindow: -1}}`:                     "ai.agent.limits[m].contextWindow",
		`{m: {contextWindow: 20000000}}`:               "ai.agent.limits[m].contextWindow",
		`{m: {maxOutput: -5}}`:                         "ai.agent.limits[m].maxOutput",
		`{m: {contextWindow: 8192, maxOutput: 16384}}`: "ai.agent.limits[m].maxOutput",
		`{m: {}}`:                     "ai.agent.limits[m]",
		`{"": {contextWindow: 8192}}`: "ai.agent.limits[]",
		`{m: {contextWindow: 8192, contextLength: 9}}`: "contextLength",
	} {
		if _, err := load(t, fmt.Sprintf(base, limits)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: err = %v, want one naming %s", limits, err, key)
		}
	}
}

// The coding agents' model is on with AI, on the admin's model, and only for
// an OpenAI-compatible provider: the gateway forwards their requests as they
// come, in the OpenAI chat completions format.
func TestAIAgentDefaultsToTheAIModel(t *testing.T) {
	p, err := load(t, "auth: {local: {enabled: true}}\nai: {enabled: true, provider: openai, model: m1, baseURL: https://llm.example.com/v1}\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.AI.AgentModel(); got != "m1" {
		t.Fatalf("AgentModel = %q, want the AI model", got)
	}
	if p.AI.Agent.Template != "pi" || p.AI.Agent.MaxRequestBytes != 8<<20 {
		t.Fatalf("agent defaults = %+v", p.AI.Agent)
	}
	if !p.AI.AgentAllows("m1") || p.AI.AgentAllows("other") {
		t.Fatal("only the agent model is allowed by default")
	}

	p, err = load(t, "auth: {local: {enabled: true}}\nai: {enabled: true, provider: openai, model: m1, agent: {model: m2, models: [m3]}}\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.AI.AgentModel() != "m2" || !p.AI.AgentAllows("m2") || !p.AI.AgentAllows("m3") || p.AI.AgentAllows("m1") {
		t.Fatalf("agent model %q, allow-list %v", p.AI.AgentModel(), p.AI.Agent.Models)
	}

	for _, off := range []string{
		"auth: {local: {enabled: true}}\nai: {enabled: false, provider: openai, model: m1}\n",
		"auth: {local: {enabled: true}}\nai: {enabled: true, provider: openai, model: m1, agent: {enabled: false}}\n",
		"auth: {local: {enabled: true}}\nai: {enabled: true, provider: anthropic, model: m1}\n",
	} {
		p, err := load(t, off)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.AI.AgentModel(); got != "" {
			t.Errorf("%s: AgentModel = %q, want off", off, got)
		}
	}
}

// Owners may let their coding agents act without asking unless
// agents.allowTrusted is false.
func TestAgentsAllowTrustedDefaultsToOn(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Agents.TrustedAllowed() {
		t.Fatal("agents.allowTrusted unset refuses trusted agents")
	}
	if p, err = load(t, "auth:\n  local:\n    enabled: true\nagents:\n  allowTrusted: false\n"); err != nil {
		t.Fatal(err)
	}
	if p.Agents.TrustedAllowed() {
		t.Fatal("agents.allowTrusted false allows trusted agents")
	}
}

// The coding agents run unlocked unless the admin turns the Landlock lock
// on (workloads.landlock).
func TestAgentLockIsOffByDefault(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Workloads.Landlock {
		t.Fatal("agents locked by default")
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nworkloads:\n  landlock: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Workloads.Landlock {
		t.Fatal("workloads.landlock true left the agents unlocked")
	}
}

// A coding agent may sign in by a person's approval in the browser unless
// auth.deviceLogin.enabled is false.
func TestDeviceLoginDefaultsToOn(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Auth.DeviceLogin.IsEnabled() {
		t.Fatal("auth.deviceLogin.enabled unset turns device login off")
	}
	if p, err = load(t, "auth:\n  local:\n    enabled: true\n  deviceLogin:\n    enabled: false\n"); err != nil {
		t.Fatal(err)
	}
	if p.Auth.DeviceLogin.IsEnabled() {
		t.Fatal("auth.deviceLogin.enabled false leaves device login on")
	}
}

// offline_access in auth.oidc.scopes would put an offline token in every
// browser session, so the config fails to load, naming the setting, with the
// agentTokens switch on and off (Q92, Q99). A list without it loads.
func TestLoadRefusesOfflineAccessInScopes(t *testing.T) {
	switchOn := "agentTokens:\n  enabled: true\n  services:\n    - {name: frames, audience: frames-mcp}\n"
	for _, sw := range []struct{ name, base, tail string }{
		{"switch off", oidcOn, ""},
		{"switch on", oidcWithSecret, switchOn},
	} {
		for _, tc := range []struct {
			name, scopes string
			refused      bool
		}{
			{"offline_access with openid", "[openid, offline_access]", true},
			{"offline_access alone", "[offline_access]", true},
			{"offline_access inside one space-separated item", `["openid offline_access"]`, true},
			{"offline_access among doubled spaces in one item", `["email  offline_access openid"]`, true},
			{"no offline_access", "[openid, email]", false},
			{"a longer word holding offline_access", "[openid, offline_access_extra]", false},
		} {
			t.Run(sw.name+"/"+tc.name, func(t *testing.T) {
				_, err := load(t, sw.base+"    scopes: "+tc.scopes+"\n"+sw.tail)
				if !tc.refused {
					if err != nil {
						t.Fatalf("load failed: %v", err)
					}
					return
				}
				if err == nil {
					t.Fatal("loaded a config whose auth.oidc.scopes lists offline_access")
				}
				if !strings.Contains(err.Error(), "auth.oidc.scopes") || !strings.Contains(err.Error(), "offline_access") {
					t.Fatalf("err = %v, want it to name auth.oidc.scopes and offline_access", err)
				}
				if strings.Contains(err.Error(), "sekrit-value") {
					t.Fatalf("err prints the secret file path: %v", err)
				}
			})
		}
	}
}

// oidcWithSecret is an OIDC platform that holds a client secret file, which
// agentTokens needs once it is on.
const oidcWithSecret = oidcOn + "    clientSecretFile: /run/secrets/sekrit-value\n"

func TestAgentTokensAreOffByDefault(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.AgentTokens.Enabled || len(p.AgentTokens.Services) != 0 {
		t.Fatalf("agentTokens = %+v, want off and empty", p.AgentTokens)
	}
}

func TestLoadAgentTokensFillsServiceDefaults(t *testing.T) {
	p, err := load(t, oidcWithSecret+"agentTokens:\n  enabled: true\n  services:\n    - {name: frames, audience: frames-mcp}\n    - {name: other, audience: o, scope: 'openid email o-audience', minTokenScope: read}\n")
	if err != nil {
		t.Fatal(err)
	}
	got := p.AgentTokens.Services
	if len(got) != 2 {
		t.Fatalf("services = %+v", got)
	}
	if got[0].Scope != "openid email" || got[0].MinTokenScope != "read-write" {
		t.Errorf("defaults = %+v, want scope %q and minTokenScope read-write", got[0], "openid email")
	}
	if got[1].Scope != "openid email o-audience" || got[1].MinTokenScope != "read" {
		t.Errorf("explicit values changed: %+v", got[1])
	}
}

func TestLoadRejectsBadAgentTokens(t *testing.T) {
	svc := "    - {name: frames, audience: frames-mcp}\n"
	on := "agentTokens:\n  enabled: true\n  services:\n"
	cases := []struct{ name, yaml, key string }{
		{"enabled without oidc", "auth:\n  local:\n    enabled: true\nagentTokens:\n  enabled: true\n  services:\n" + svc, "auth.oidc"},
		{"enabled without a client secret file", oidcOn + on + svc, "auth.oidc.clientSecretFile"},
		{"enabled without services", oidcWithSecret + "agentTokens:\n  enabled: true\n", "agentTokens.services"},
		{"empty name", oidcWithSecret + on + "    - {audience: a}\n", "agentTokens.services[0].name"},
		{"repeated name", oidcWithSecret + on + svc + svc, "agentTokens.services[1].name"},
		{"empty audience", oidcWithSecret + on + "    - {name: frames}\n", "agentTokens.services[0].audience"},
		{"admin minTokenScope", oidcWithSecret + on + "    - {name: frames, audience: a, minTokenScope: admin}\n", "agentTokens.services[0].minTokenScope"},
		{"unknown minTokenScope", oidcWithSecret + on + "    - {name: frames, audience: a, minTokenScope: root}\n", "agentTokens.services[0].minTokenScope"},
		{"malformed service while off", "auth:\n  local:\n    enabled: true\nagentTokens:\n  enabled: false\n  services:\n    - {name: frames}\n", "agentTokens.services[0].audience"},
		{"bad minTokenScope while off", "auth:\n  local:\n    enabled: true\nagentTokens:\n  services:\n    - {name: frames, audience: a, minTokenScope: admin}\n", "agentTokens.services[0].minTokenScope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
			if strings.Contains(err.Error(), "sekrit-value") {
				t.Fatalf("err prints the secret file path: %v", err)
			}
		})
	}
}

func TestAgentTokensOffNeedsNothingElse(t *testing.T) {
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nagentTokens:\n  enabled: false\n  services:\n    - {name: frames, audience: a}\n"); err != nil {
		t.Fatalf("a well-formed list with the switch off needs no oidc: %v", err)
	}
}

// framesAgentTokens is an agentTokens section whose frames service is the
// one Frames takes: a read-capable token with the frames audience.
const framesAgentTokens = framesConnectors + "agentTokens:\n  enabled: true\n  services:\n    - {name: frames, audience: frames-mcp, scope: 'openid email frames-audience', minTokenScope: read}\n"

// framesConnectors turns on MCP and connectors, which Frames needs: agents
// reach Frames as the built-in connector frames.
const framesConnectors = "mcp:\n  enabled: true\nconnectors:\n  enabled: true\n  policy:\n    rulesDir: /etc/javo-policy\n"

// framesOn is a frames section that is on with only what is required.
const framesOn = "frames:\n  enabled: true\n  url: http://nebari-frames.frames.svc:8080\n"

func TestFramesAreOffByDefault(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Frames.Enabled || p.Frames.URL != "" {
		t.Fatalf("frames = %+v, want off", p.Frames)
	}
	if p.Frames.Timeout.Duration != 10*time.Second || p.Frames.Service != "frames" {
		t.Fatalf("frames defaults = %+v, want 10s and frames", p.Frames)
	}
}

func TestLoadReadsFramesAndKeepsExplicitValues(t *testing.T) {
	cases := []struct {
		name, yaml, service string
		timeout             time.Duration
	}{
		{"defaults", oidcWithSecret + framesAgentTokens + framesOn, "frames", 10 * time.Second},
		{"explicit", oidcWithSecret + framesConnectors + "agentTokens:\n  enabled: true\n  services:\n    - {name: org-frames, audience: f, minTokenScope: read}\n" +
			framesOn + "  timeout: 3s\n  service: org-frames\n", "org-frames", 3 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, tc.yaml)
			if err != nil {
				t.Fatal(err)
			}
			f := p.Frames
			if !f.Enabled || f.URL != "http://nebari-frames.frames.svc:8080" || f.Timeout.Duration != tc.timeout || f.Service != tc.service {
				t.Fatalf("frames = %+v", f)
			}
		})
	}
}

func TestLoadRejectsBadFramesConfig(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	frames := func(url string) string { return "frames:\n  enabled: true\n  url: " + url + "\n" }
	svc := func(minScope string) string {
		return "agentTokens:\n  enabled: true\n  services:\n    - {name: frames, audience: a" + minScope + "}\n"
	}
	cases := []struct{ name, yaml, key string }{
		{"no url", oidcWithSecret + framesAgentTokens + "frames:\n  enabled: true\n", "frames.url"},
		{"url not http", oidcWithSecret + framesAgentTokens + frames("ftp://x"), "frames.url"},
		{"url without host", oidcWithSecret + framesAgentTokens + frames("http://"), "frames.url"},
		{"url with user and password", oidcWithSecret + framesAgentTokens + frames("http://admin:hunter2@frames:8080"), "frames.url"},
		{"url with user only", oidcWithSecret + framesAgentTokens + frames("http://admin@frames:8080"), "frames.url"},
		{"url with password and bad port", oidcWithSecret + framesAgentTokens + frames("http://u:hunter2@frames:badport"), "frames.url"},
		{"url with secret in query", oidcWithSecret + framesAgentTokens + frames("http://frames/?token=hunter2"), "frames.url"},
		{"url with fragment", oidcWithSecret + framesAgentTokens + frames("http://frames:8080/#frag"), "frames.url"},
		{"negative timeout", oidcWithSecret + framesAgentTokens + framesOn + "  timeout: -1s\n", "frames.timeout"},
		{"agentTokens off", oidcWithSecret + framesConnectors + framesOn, "agentTokens.enabled"},
		{"connectors off", oidcWithSecret + "agentTokens:\n  enabled: true\n  services:\n    - {name: frames, audience: a, minTokenScope: read}\n" + framesOn, "connectors.enabled"},
		{"agentTokens enabled without the service", oidcWithSecret + "agentTokens:\n  enabled: true\n  services:\n    - {name: other, audience: a, minTokenScope: read}\n" + framesOn, "frames.service"},
		{"named service missing", oidcWithSecret + framesAgentTokens + framesOn + "  service: nope\n", "frames.service"},
		{"minTokenScope left out", oidcWithSecret + svc("") + framesOn, "agentTokens.services[].minTokenScope"},
		{"minTokenScope propose", oidcWithSecret + svc(", minTokenScope: propose") + framesOn, "agentTokens.services[].minTokenScope"},
		{"minTokenScope read-write", oidcWithSecret + svc(", minTokenScope: read-write") + framesOn, "agentTokens.services[].minTokenScope"},
		{"frames under docker", local + "executor: docker\nkeysDir: /k\ndocker:\n  gateway: javo\n" + frames("http://frames:8080"), "frames"},
		{"frames under process", local + "executor: process\nkeysDir: /h/keys\nprocess:\n  stateDir: /h/state\n  homesDir: /h/homes\n" + frames("http://frames:8080"), "frames"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("err = %v, must not echo a secret from the config", err)
			}
		})
	}
}

func TestConnectorsAreOffByDefaultAndNeedAPublicURLAndMCP(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Connectors.Enabled || len(p.Connectors.InternalHosts) != 0 {
		t.Fatalf("connectors = %+v", p.Connectors)
	}
	p, err = load(t, "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.org\nmcp:\n  enabled: true\nconnectors:\n  enabled: true\n  internalHosts: [mcp-slack.tapas.svc]\n  policy:\n    rulesDir: /etc/javo-policy\n")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Connectors.Enabled || p.Connectors.InternalHosts[0] != "mcp-slack.tapas.svc" || p.Connectors.Policy.RulesDir != "/etc/javo-policy" {
		t.Fatalf("connectors = %+v", p.Connectors)
	}
	// The OAuth redirect address is built from the public URL, never from a
	// request's Host header.
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nconnectors:\n  enabled: true\n"); err == nil || !strings.Contains(err.Error(), "mcp.publicURL") {
		t.Fatalf("connectors without a public URL: %v", err)
	}
	// Agents reach connectors only through the MCP endpoint.
	if _, err := load(t, "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.org\nconnectors:\n  enabled: true\n"); err == nil || !strings.Contains(err.Error(), "mcp.enabled") {
		t.Fatalf("connectors without the MCP endpoint: %v", err)
	}
	// Every connector call is checked against the rules: there are none to
	// check against without a directory to read them from.
	base := "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.org\nmcp:\n  enabled: true\nconnectors:\n  enabled: true\n"
	for _, policy := range []string{"", "  policy:\n    rulesDir: relative/rules\n"} {
		if _, err := load(t, base+policy); err == nil || !strings.Contains(err.Error(), "connectors.policy.rulesDir") {
			t.Errorf("connectors with policy %q: %v", policy, err)
		}
	}
	for _, host := range []string{`""`, "http://mcp.tapas.svc", "mcp.tapas.svc:8080", "mcp.tapas.svc/mcp", `"two words"`} {
		_, err := load(t, "auth:\n  local:\n    enabled: true\nconnectors:\n  internalHosts: ["+host+"]\n")
		if err == nil || !strings.Contains(err.Error(), "connectors.internalHosts") {
			t.Errorf("internal host %s: %v", host, err)
		}
	}
}

// Workflow imports reach private addresses only at the host names an admin
// lists, given as plain names.
func TestWorkflowImportAllowHosts(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  imports:\n    allowHosts: [git.corp.example.com]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Workflows.Imports.AllowHosts; len(got) != 1 || got[0] != "git.corp.example.com" {
		t.Fatalf("allowHosts %v", got)
	}
	for _, host := range []string{`""`, "https://git.corp.example.com", "git.corp.example.com:443", "git.corp.example.com/flows"} {
		_, err := load(t, "auth:\n  local:\n    enabled: true\nworkflows:\n  imports:\n    allowHosts: ["+host+"]\n")
		if err == nil || !strings.Contains(err.Error(), "workflows.imports.allowHosts") {
			t.Errorf("allow host %s: %v", host, err)
		}
	}
}

// Slack direct messages are off by default. On, they need connectors (the
// sender is found by their Slack connection), chat (the turn runs in it),
// the workspace's id and both secrets as files, named by absolute paths.
// The files need not exist yet: the Slack app's Secret may be created
// after Slack is turned on.
func TestSlackIsOffByDefaultAndNeedsItsParts(t *testing.T) {
	p, err := load(t, "auth:\n  local:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Slack.Enabled {
		t.Fatalf("slack = %+v", p.Slack)
	}
	conns := "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.org\nmcp:\n  enabled: true\nconnectors:\n  enabled: true\n  policy:\n    rulesDir: /etc/javo-policy\n"
	slack := "slack:\n  enabled: true\n  teamID: T0001\n  signingSecretFile: /etc/javo-slack/signing-secret\n  botTokenFile: /etc/javo-slack/bot-token\n"
	p, err = load(t, conns+slack)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Slack.Enabled || p.Slack.TeamID != "T0001" || p.Slack.Connector != "slack" {
		t.Fatalf("slack = %+v", p.Slack)
	}
	for name, tc := range map[string]struct{ yaml, key string }{
		"connectors off":         {"auth:\n  local:\n    enabled: true\n" + slack, "connectors.enabled"},
		"chat off":               {conns + "chat:\n  enabled: false\n" + slack, "chat.enabled"},
		"no team":                {conns + strings.Replace(slack, "  teamID: T0001\n", "", 1), "slack.teamID"},
		"bad team":               {conns + strings.Replace(slack, "T0001", "t0001", 1), "slack.teamID"},
		"no secret":              {conns + strings.Replace(slack, "  signingSecretFile: /etc/javo-slack/signing-secret\n", "", 1), "slack.signingSecretFile"},
		"no bot token":           {conns + strings.Replace(slack, "  botTokenFile: /etc/javo-slack/bot-token\n", "", 1), "slack.botTokenFile"},
		"secret not absolute":    {conns + strings.Replace(slack, "/etc/javo-slack/signing-secret", "signing-secret", 1), "slack.signingSecretFile"},
		"bot token not absolute": {conns + strings.Replace(slack, "/etc/javo-slack/bot-token", "bot-token", 1), "slack.botTokenFile"},
		"bad connector":          {conns + slack + "  connector: Slack\n", "slack.connector"},
	} {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: %v, want an error naming %s", name, err, tc.key)
		}
	}
}

// Coding agents' plans for jobs that call connectors are off by default
// (Q88) and on only when set; set with connectors off, it loads and changes
// nothing (the action says connectors are off).
func TestJobConnectorPlansAreOffByDefault(t *testing.T) {
	const on = "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.org\nmcp:\n  enabled: true\n" +
		"connectors:\n  enabled: true\n  policy:\n    rulesDir: /etc/javo-policy\n"
	tests := []struct {
		name    string
		yaml    string
		enabled bool
	}{
		{name: "no connectors block is off", yaml: "auth:\n  local:\n    enabled: true\n"},
		{name: "connectors on without jobs is off", yaml: on},
		{name: "jobs set false is off", yaml: on + "  jobs:\n    enabled: false\n"},
		{name: "jobs set true with connectors on is on", yaml: on + "  jobs:\n    enabled: true\n", enabled: true},
		{name: "jobs set true with connectors off loads", yaml: "auth:\n  local:\n    enabled: true\nconnectors:\n  jobs:\n    enabled: true\n", enabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := load(t, tt.yaml)
			if err != nil {
				t.Fatal(err)
			}
			if p.Connectors.Jobs.Enabled != tt.enabled {
				t.Fatalf("connectors.jobs.enabled = %v, want %v", p.Connectors.Jobs.Enabled, tt.enabled)
			}
		})
	}
}

func TestEnvironmentsLocation(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		location string
		size     string // "" means Node.SizeLimit stays nil
		wantErr  []string
	}{
		{name: "no environments block is home", yaml: localAuth, location: "home"},
		{name: "node alone gets the default size", yaml: localAuth + "environments:\n  location: node\n", location: "node", size: "8Gi"},
		{
			name: "a size the disk limit cannot hold is refused", yaml: localAuth + "environments:\n  location: node\n  node:\n    sizeLimit: 12Gi\n",
			location: "node", size: "12Gi", wantErr: []string{"storage.scratch.diskLimit", "environments.node.sizeLimit"},
		},
		{
			name: "a raised disk limit holds it", yaml: localAuth + "environments:\n  location: node\n  node:\n    sizeLimit: 12Gi\nstorage:\n  scratch:\n    diskLimit: 34Gi\n",
			location: "node", size: "12Gi",
		},
		{name: "an unknown location is refused", yaml: localAuth + "environments:\n  location: elsewhere\n", location: "elsewhere", wantErr: []string{"environments.location"}},
		{
			name: "a zero size is refused", yaml: localAuth + "environments:\n  location: node\n  node:\n    sizeLimit: 0\n",
			location: "node", size: "0", wantErr: []string{"environments.node.sizeLimit"},
		},
		{
			name: "node settings with no location are refused", yaml: localAuth + "environments:\n  node:\n    sizeLimit: 4Gi\n",
			location: "home", size: "4Gi", wantErr: []string{"environments.node"},
		},
		{
			name: "node settings with location home are refused", yaml: localAuth + "environments:\n  location: home\n  node:\n    sizeLimit: 4Gi\n",
			location: "home", size: "4Gi", wantErr: []string{"environments.node"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := load(t, tt.yaml)
			if len(tt.wantErr) == 0 && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, w := range tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Errorf("error %v does not name %s", err, w)
				}
			}
			if p.Environments.Location != tt.location {
				t.Errorf("location %q, want %q", p.Environments.Location, tt.location)
			}
			got := ""
			if q := p.Environments.Node.SizeLimit; q != nil {
				got = q.String()
			}
			if got != tt.size {
				t.Errorf("node.sizeLimit %q, want %q", got, tt.size)
			}
		})
	}
}

func TestEnvironmentsMirror(t *testing.T) {
	const mirror = "environments:\n  mirror:\n"
	tests := []struct {
		name    string
		yaml    string
		want    EnvironmentMirror
		wantErr []string
		absent  []string // text the error must not repeat
	}{
		{name: "no mirror is zero", yaml: localAuth},
		{
			name: "an oci url gets the trust defaults", yaml: localAuth + mirror + "    url: oci://m.ns.svc/channel-mirrors/conda-forge\n",
			want: EnvironmentMirror{URL: "oci://m.ns.svc/channel-mirrors/conda-forge", TrustBundle: TrustBundle{ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}},
		},
		{
			name: "an https url is accepted", yaml: localAuth + mirror + "    url: https://m.example.com/conda-forge\n",
			want: EnvironmentMirror{URL: "https://m.example.com/conda-forge", TrustBundle: TrustBundle{ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}},
		},
		{
			name: "a set trust bundle is kept", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    trustBundle:\n      configMap: my-ca\n      key: ca.pem\n",
			want: EnvironmentMirror{URL: "oci://m.ns.svc/x", TrustBundle: TrustBundle{ConfigMap: "my-ca", Key: "ca.pem"}},
		},
		{
			name: "a half-set trust bundle gets the other default", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    trustBundle:\n      configMap: my-ca\n",
			want: EnvironmentMirror{URL: "oci://m.ns.svc/x", TrustBundle: TrustBundle{ConfigMap: "my-ca", Key: "ca-certificates.crt"}},
		},
		{name: "an http url is refused", yaml: localAuth + mirror + "    url: http://x\n", wantErr: []string{"environments.mirror.url"}},
		{name: "a url with no host is refused", yaml: localAuth + mirror + "    url: oci://\n", wantErr: []string{"environments.mirror.url"}},
		{name: "a url with a space is refused", yaml: localAuth + mirror + "    url: \"oci://m.ns.svc/a b\"\n", wantErr: []string{"environments.mirror.url"}},
		{name: "a url with a quote is refused", yaml: localAuth + mirror + "    url: \"oci://m.ns.svc/a\\\"b\"\n", wantErr: []string{"environments.mirror.url"}},
		{name: "a url with a newline is refused", yaml: localAuth + mirror + "    url: \"oci://m.ns.svc/a\\nb\"\n", wantErr: []string{"environments.mirror.url"}},
		{name: "a url that does not parse is refused", yaml: localAuth + mirror + "    url: \"oci://%zz\"\n", wantErr: []string{"environments.mirror.url"}},
		{
			name: "a url with a user name and password is refused without repeating them", yaml: localAuth + mirror + "    url: https://bob:s3cret@m.example.com/x\n",
			wantErr: []string{"environments.mirror.url"}, absent: []string{"s3cret", "bob"},
		},
		{
			name: "a url with a user name only is refused", yaml: localAuth + mirror + "    url: oci://bob@m.ns.svc/x\n",
			wantErr: []string{"environments.mirror.url"}, absent: []string{"bob"},
		},
		{
			name: "a url with a query string is refused without repeating it", yaml: localAuth + mirror + "    url: https://m.example.com/conda-forge?token=s3cret\n",
			wantErr: []string{"environments.mirror.url"}, absent: []string{"s3cret"},
		},
		{
			name: "a url with an empty query string is refused", yaml: localAuth + mirror + "    url: https://m.example.com/conda-forge?\n",
			wantErr: []string{"environments.mirror.url"},
		},
		{
			name: "a url with a fragment is refused without repeating it", yaml: localAuth + mirror + "    url: oci://m.ns.svc/conda-forge#s3cret\n",
			wantErr: []string{"environments.mirror.url"}, absent: []string{"s3cret"},
		},
		{
			name: "a url with an empty fragment is refused", yaml: localAuth + mirror + "    url: \"oci://m.ns.svc/conda-forge#\"\n",
			wantErr: []string{"environments.mirror.url"},
		},
		{
			name: "a url with a space is not repeated", yaml: localAuth + mirror + "    url: \"oci://m.ns.svc/zzz b\"\n",
			wantErr: []string{"environments.mirror.url"}, absent: []string{"zzz"},
		},
		{
			name: "a trust bundle without a url is refused", yaml: localAuth + mirror + "    trustBundle:\n      configMap: x\n",
			want: EnvironmentMirror{TrustBundle: TrustBundle{ConfigMap: "x"}}, wantErr: []string{"environments.mirror.trustBundle"},
		},
		{
			name: "an auth Secret is kept", yaml: localAuth + mirror + "    url: https://m.example.com/conda-forge\n    authSecret: mirror-auth\n",
			want: EnvironmentMirror{URL: "https://m.example.com/conda-forge", AuthSecret: "mirror-auth", TrustBundle: TrustBundle{ConfigMap: "nebari-trust-bundle", Key: "ca-certificates.crt"}},
		},
		{
			name: "an auth Secret that is not a Secret name is refused", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    authSecret: Bad_Name\n",
			wantErr: []string{"environments.mirror.authSecret"},
		},
		{
			name: "an auth Secret without a url is refused", yaml: localAuth + mirror + "    authSecret: mirror-auth\n",
			wantErr: []string{"environments.mirror.authSecret"},
		},
		{
			name: "a configMap that is not a DNS name is refused", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    trustBundle:\n      configMap: Bad_Name\n",
			wantErr: []string{"environments.mirror.trustBundle.configMap"},
		},
		{
			name: "a key with a quote is refused", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    trustBundle:\n      key: 'a\"b'\n",
			wantErr: []string{"environments.mirror.trustBundle.key"},
		},
		{
			name: "a key with a slash is refused", yaml: localAuth + mirror + "    url: oci://m.ns.svc/x\n    trustBundle:\n      key: a/b\n",
			wantErr: []string{"environments.mirror.trustBundle.key"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := load(t, tt.yaml)
			if len(tt.wantErr) == 0 && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, w := range tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Errorf("error %v does not name %s", err, w)
				}
			}
			for _, a := range tt.absent {
				if err != nil && strings.Contains(err.Error(), a) {
					t.Errorf("error %v repeats %q", err, a)
				}
			}
			if len(tt.wantErr) == 0 && p.Environments.Mirror != tt.want {
				t.Errorf("mirror %+v, want %+v", p.Environments.Mirror, tt.want)
			}
		})
	}
}

// No config may name the connectors scope as a service's minimum: a person's
// token is never connectors, and only the jobs controller mints one.
func TestMinTokenScopeRefusesConnectors(t *testing.T) {
	on := "agentTokens:\n  enabled: true\n  services:\n"
	for _, tc := range []struct{ name, yaml string }{
		{"enabled", oidcWithSecret + on + "    - {name: frames, audience: a, minTokenScope: connectors}\n"},
		{"off", "auth:\n  local:\n    enabled: true\nagentTokens:\n  services:\n    - {name: frames, audience: a, minTokenScope: connectors}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), "agentTokens.services[0].minTokenScope") {
				t.Fatalf("err = %v, want it to name agentTokens.services[0].minTokenScope", err)
			}
		})
	}
}

// App approvals are decided in the approver's browser, so no other
// person's app may run on the UI's origin: shares on one host are refused
// with approvals on, and allowed with an apps host of their own.
func TestAppApprovalsRefuseSharedAppsOnTheUIHost(t *testing.T) {
	const on = "auth:\n  local:\n    enabled: true\nappApprovals:\n  enabled: true\n"
	if _, err := load(t, on+"sharing:\n  allowOneHost: true\n"); err == nil || !strings.Contains(err.Error(), "appApprovals.enabled") {
		t.Fatalf("approvals with shares on the UI host: err = %v", err)
	}
	if _, err := load(t, on); err != nil {
		t.Fatalf("approvals on one host without shares: %v", err)
	}
	if _, err := load(t, on+"sharing:\n  allowOneHost: true\nurls:\n  uiHost: tapas.example.com\n  appsHost: apps.example.com\n"); err != nil {
		t.Fatalf("approvals with an apps host: %v", err)
	}
}

const personBase = oidcWithSecret
const personTokens = "agentTokens:\n  enabled: true\n  services:\n    - {name: llm, audience: llm-gateway}\n"

func personAI(identity, provider, baseURL, service, kmURL string) string {
	s := "ai:\n  identity: " + identity + "\n  provider: " + provider + "\n"
	if baseURL != "" {
		s += "  baseURL: " + baseURL + "\n"
	}
	s += "  person:\n    service: " + service + "\n    keyManagerURL: " + kmURL + "\n"
	return s
}

func TestLoadRejectsBadPersonModeConfig(t *testing.T) {
	ok := personAI("person", "openai", "http://pack:8080/v1", "llm", "http://km:8080")
	tests := []struct {
		name string
		yaml string
		key  string
	}{
		{"unknown identity", personBase + personTokens + personAI("team", "openai", "http://pack/v1", "llm", "http://km"), "ai.identity"},
		{"provider not openai", personBase + personTokens + personAI("person", "anthropic", "http://pack/v1", "llm", "http://km"), "ai.provider"},
		{"no baseURL", personBase + personTokens + personAI("person", "openai", "", "llm", "http://km"), "ai.baseURL"},
		{"agentTokens off", personBase + ok, "agentTokens.enabled"},
		{"service not named", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "nope", "http://km"), "ai.person.service"},
		{"no service", personBase + personTokens + personAI("person", "openai", "http://pack/v1", `""`, "http://km"), "ai.person.service"},
		{"no keyManagerURL", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", `""`), "ai.person.keyManagerURL"},
		{"no scheme", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "km:8080"), "ai.person.keyManagerURL"},
		{"ftp", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "ftp://km"), "ai.person.keyManagerURL"},
		{"no host", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "http://"), "ai.person.keyManagerURL"},
		{"user", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "http://u:hunter2@km"), "ai.person.keyManagerURL"},
		{"query", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "http://km/?t=hunter2"), "ai.person.keyManagerURL"},
		{"fragment", personBase + personTokens + personAI("person", "openai", "http://pack/v1", "llm", "http://km/#hunter2"), "ai.person.keyManagerURL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want it to name %q", err, tc.key)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("err = %v, must not echo a secret from the config", err)
			}
		})
	}
}

func TestLoadAIIdentity(t *testing.T) {
	tests := []struct {
		name       string
		yaml       string
		wantPerson bool
	}{
		{"unset is shared (journey 10)", personBase, false},
		{"empty is shared", personBase + "ai:\n  identity: \"\"\n", false},
		{"shared", personBase + "ai:\n  identity: shared\n", false},
		{"valid person", personBase + personTokens + personAI("person", "openai", "http://pack:8080/v1", "llm", "https://km.example.org/api"), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := load(t, tc.yaml)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.AI.PersonMode(); got != tc.wantPerson {
				t.Fatalf("PersonMode() = %v, want %v", got, tc.wantPerson)
			}
		})
	}
	p, err := load(t, personBase+personTokens+personAI("person", "openai", "http://pack:8080/v1", "llm", "http://km")+"    hiddenModels: [text-embedding-3-small]\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.AI.Person.Service != "llm" || p.AI.Person.KeyManagerURL != "http://km" || len(p.AI.Person.HiddenModels) != 1 {
		t.Fatalf("person = %+v", p.AI.Person)
	}
}

// Report a gap is on unless an admin turns it off.
func TestGapReportsOnByDefault(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	p, err := load(t, local)
	if err != nil {
		t.Fatal(err)
	}
	if !p.GapReports.IsEnabled() {
		t.Fatal("gapReports off by default, want on")
	}
	if p, err = load(t, local+"gapReports:\n  enabled: false\n"); err != nil || p.GapReports.IsEnabled() {
		t.Fatalf("enabled: false = %v, %v; want off", p.GapReports.IsEnabled(), err)
	}
}

// Reports become issues in one repository, named owner/name, with a token
// read from a file; a repository without its token file is refused, and
// none is fine (no issues).
func TestLoadChecksGapReportsGitHub(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	gh := func(body string) string { return local + "gapReports:\n  enabled: true\n  github:\n" + body }
	p, err := load(t, gh("    repository: acme/tapas-feedback\n    tokenFile: /etc/javo-gap-reports/github-token\n    labels: [from-tapas]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if g := p.GapReports.GitHub; g.Repository != "acme/tapas-feedback" || g.TokenFile != "/etc/javo-gap-reports/github-token" || len(g.Labels) != 1 {
		t.Fatalf("github = %+v", g)
	}
	if _, err := load(t, local+"gapReports:\n  enabled: true\n"); err != nil {
		t.Fatalf("no repository: %v", err)
	}
	for name, body := range map[string]string{
		"not owner/name":      "    repository: tapas-feedback\n    tokenFile: /t\n",
		"a URL":               "    repository: https://github.com/acme/x\n    tokenFile: /t\n",
		"no token file":       "    repository: acme/x\n",
		"relative token file": "    repository: acme/x\n    tokenFile: token\n",
		"api URL not https":   "    repository: acme/x\n    tokenFile: /t\n    apiURL: http://github.example.com/api/v3\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, gh(body)); err == nil || !strings.Contains(err.Error(), "gapReports.github") {
				t.Fatalf("load = %v, want an error naming gapReports.github", err)
			}
		})
	}
}

// Reports are announced in one Slack channel with a bot token read from a
// file; a channel without its token file is refused.
func TestLoadChecksGapReportsSlack(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	sl := func(body string) string { return local + "gapReports:\n  enabled: true\n  slack:\n" + body }
	p, err := load(t, sl("    channel: C0123ABCD\n    botTokenFile: /etc/javo-gap-reports/slack-bot-token\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := p.GapReports.Slack; s.Channel != "C0123ABCD" || s.BotTokenFile != "/etc/javo-gap-reports/slack-bot-token" {
		t.Fatalf("slack = %+v", s)
	}
	for name, body := range map[string]string{
		"no token file":        "    channel: C0123ABCD\n",
		"relative token file":  "    channel: C0123ABCD\n    botTokenFile: token\n",
		"a channel with space": "    channel: \"dev team\"\n    botTokenFile: /t\n",
		// A name cannot be read back to check for an earlier message.
		"a channel name":    "    channel: product-feedback\n    botTokenFile: /t\n",
		"a channel # name":  "    channel: \"#product-feedback\"\n    botTokenFile: /t\n",
		"api URL not https": "    channel: C0123ABCD\n    botTokenFile: /t\n    apiURL: http://slack.example.com/api/\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, sl(body)); err == nil || !strings.Contains(err.Error(), "gapReports.slack") {
				t.Fatalf("load = %v, want an error naming gapReports.slack", err)
			}
		})
	}
}

// Closed reports are kept for gapReports.retention.closedDays, off (0) by
// default; a negative number is refused.
func TestLoadGapReportsRetention(t *testing.T) {
	local := "auth:\n  local:\n    enabled: true\n"
	p, err := load(t, local+"gapReports:\n  enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.GapReports.Retention.ClosedDays != 0 {
		t.Fatalf("default closedDays = %d, want 0 (off)", p.GapReports.Retention.ClosedDays)
	}
	p, err = load(t, local+"gapReports:\n  enabled: true\n  retention:\n    closedDays: 90\n")
	if err != nil || p.GapReports.Retention.ClosedDays != 90 {
		t.Fatalf("load = %+v, %v", p.GapReports.Retention, err)
	}
	if _, err := load(t, local+"gapReports:\n  enabled: true\n  retention:\n    closedDays: -1\n"); err == nil || !strings.Contains(err.Error(), "gapReports.retention.closedDays") {
		t.Fatalf("load = %v, want an error naming gapReports.retention.closedDays", err)
	}
}

// How the coding agents reach Tapas's own app tools on the tapas MCP
// server (ai.agent.appTools): deferred unless the admin picks hidden or
// direct; any other word is refused, naming the key.
func TestAIAgentAppTools(t *testing.T) {
	const base = "auth: {local: {enabled: true}}\n%s"
	p, err := load(t, fmt.Sprintf(base, ""))
	if err != nil {
		t.Fatal(err)
	}
	if p.AI.Agent.AppTools != "deferred" {
		t.Fatalf("default appTools %q", p.AI.Agent.AppTools)
	}
	for _, v := range []string{"hidden", "deferred", "direct"} {
		p, err := load(t, fmt.Sprintf(base, "ai: {agent: {appTools: "+v+"}}\n"))
		if err != nil || p.AI.Agent.AppTools != v {
			t.Errorf("%s: %q %v", v, p.AI.Agent.AppTools, err)
		}
	}
	for _, v := range []string{"codemode", "Direct", "on"} {
		if _, err := load(t, fmt.Sprintf(base, "ai: {agent: {appTools: "+v+"}}\n")); err == nil || !strings.Contains(err.Error(), "ai.agent.appTools") {
			t.Errorf("%s: err = %v", v, err)
		}
	}
}

// Skills the operator gives every coding agent (ai.agent.skills): a
// SKILL.md by skill name, which agents skip unless its front matter names it
// and says what it is for. An empty one turns a shipped skill off.
func TestAIAgentSkills(t *testing.T) {
	const base = "auth: {local: {enabled: true}}\nai: {agent: {skills: {%s: %q}}}\n"
	good := "---\nname: house-style\ndescription: How we write.\n---\nBe brief.\n"
	for _, text := range []string{good, ""} {
		p, err := load(t, fmt.Sprintf(base, "house-style", text))
		if err != nil || p.AI.Agent.Skills["house-style"] != text {
			t.Errorf("%q: %q %v", text, p.AI.Agent.Skills, err)
		}
	}
	for name, text := range map[string]string{
		"../up":       good,
		"House":       good,
		"other-name":  good,
		"no-front":    "Be brief.",
		"no-words":    "---\nname: no-words\n---\n",
		"house-style": good + strings.Repeat("a", 64<<10),
	} {
		if _, err := load(t, fmt.Sprintf(base, name, text)); err == nil || !strings.Contains(err.Error(), "ai.agent.skills") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// OAuth sign-in on /mcp is off by default. On, it needs the endpoint and an
// OIDC provider to sign in at, and the audience a token must carry defaults
// to the endpoint's own address.
func TestMCPOAuthIsOffByDefaultAndNeedsMCPAndOIDC(t *testing.T) {
	const oidc = "urls:\n  uiHost: tapas.example.com\nauth:\n  oidc:\n    issuer: https://idp.example.com/realms/tapas\n    clientID: tapas\n"
	p, err := load(t, oidc+"mcp:\n  enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.MCP.OAuth.Enabled || p.MCP.OAuth.Audience != "" {
		t.Fatalf("mcp.oauth by default = %+v, want off with no audience", p.MCP.OAuth)
	}
	p, err = load(t, oidc+"mcp:\n  enabled: true\n  oauth:\n    enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.MCP.OAuth.Audience != "https://tapas.example.com/mcp" {
		t.Errorf("mcp.oauth.audience = %q, want the endpoint's address", p.MCP.OAuth.Audience)
	}
	p, err = load(t, oidc+"mcp:\n  enabled: true\n  oauth:\n    enabled: true\n    audience: https://agents.example.com/mcp\n")
	if err != nil || p.MCP.OAuth.Audience != "https://agents.example.com/mcp" {
		t.Fatalf("explicit audience: %q, %v", p.MCP.OAuth.Audience, err)
	}
	for _, tc := range []struct{ name, yaml, key string }{
		{"no OIDC", "auth:\n  local:\n    enabled: true\nurls:\n  uiHost: tapas.example.com\nmcp:\n  enabled: true\n  oauth:\n    enabled: true\n", "mcp.oauth.enabled"},
		{"MCP off", oidc + "mcp:\n  enabled: false\n  oauth:\n    enabled: true\n", "mcp.oauth.enabled"},
		{"relative audience", oidc + "mcp:\n  enabled: true\n  oauth:\n    enabled: true\n    audience: /mcp\n", "mcp.oauth.audience"},
		{"audience with a fragment", oidc + "mcp:\n  enabled: true\n  oauth:\n    enabled: true\n    audience: https://tapas.example.com/mcp#x\n", "mcp.oauth.audience"},
	} {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want one naming %s", tc.name, err, tc.key)
		}
	}
}
