package workflows_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/gateway/workflows/workflowstest"
	"github.com/nebari-dev/javo/internal/workflow/gitsrc"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

const repoURL = "https://code.example.com/example/flows"

// sources plays the repositories and registries an import reads: a Git
// folder by URL and path at one commit (a token, when private), and OCI
// bundles by digest.
type sources struct {
	mu      sync.Mutex
	commit  string
	folder  map[string]string
	private string // the token a fetch needs; "" for a public repository
	tokens  []string
	bundles map[string]map[string]string
}

func (s *sources) set(commit string, files map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commit, s.folder = commit, files
}

func mapFS(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for p, c := range files {
		out[p] = &fstest.MapFile{Data: []byte(c), Mode: 0o644}
	}
	return out
}

func (s *sources) Git(_ context.Context, src gitsrc.Source, token string) (gitsrc.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = append(s.tokens, token)
	if s.private != "" && token != s.private {
		return gitsrc.Folder{}, gitsrc.ErrAuth
	}
	if !strings.HasSuffix(src.URL, "/flows") || src.Path != "workflows/talks" {
		return gitsrc.Folder{}, fmt.Errorf("%w: no such folder", gitsrc.ErrNotFound)
	}
	if src.Ref != "" && src.Ref != "main" && src.Ref != s.commit {
		return gitsrc.Folder{}, fmt.Errorf("%w: no such ref", gitsrc.ErrNotFound)
	}
	return gitsrc.Folder{Commit: s.commit, Files: mapFS(s.folder)}, nil
}

func (s *sources) OCI(_ context.Context, ref oci.Ref) (oci.Manifest, fs.FS, error) {
	files, ok := s.bundles[ref.Digest]
	if !ok {
		return oci.Manifest{}, nil, fmt.Errorf("fetch manifest: not found")
	}
	return oci.Manifest{Ref: ref}, mapFS(files), nil
}

// tokens is the people's GitHub connections: a token by person.
type tokens map[string]string

func (t tokens) GitHubToken(_ context.Context, person string) (string, error) { return t[person], nil }

var talks = map[string]string{
	"SKILL.md":      "---\nname: talks\ndescription: Lists this week's talks.\n---\nRun it on Mondays.\n",
	"workflow.yaml": "task: run\ntriggers:\n  - kind: schedule\n",
	"pixi.toml":     "[workspace]\nname = \"talks\"\n[tasks]\nrun = \"python run.py\"\n",
	"pixi.lock":     "version: 6\n",
	"run.py":        "print('talks')\n",
}

var (
	commitA = strings.Repeat("a", 40)
	commitB = strings.Repeat("b", 40)
	digestA = "sha256:" + strings.Repeat("c", 64)
)

// importing is a gateway with sharing on, an empty workflows registry and
// the sources src.
func importing(t *testing.T, src *sources, tweak ...func(*workflows.Options)) (*apitest.Fixture, *workflowstest.Registry) {
	t.Helper()
	reg := workflowstest.NewRegistry()
	opts := workflows.Options{Enabled: true, Bundles: reg, Sources: src}
	for _, fn := range tweak {
		fn(&opts)
	}
	o := apitest.Options{Homes: apitest.NewMemHomes(nil), Workflows: opts}
	o.People = []apitest.TestPerson{apitest.SignedIn("alice", time.Time{}), apitest.SignedIn("bob", time.Time{})}
	return apitest.JobFixture(t, o), reg
}

type importPreviewJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      struct {
		Kind, URL, Path, Revision string
	} `json:"source"`
	Workflow *struct {
		Task string `json:"task"`
	} `json:"workflow"`
	SpecWritten bool     `json:"specWritten"`
	Tasks       []string `json:"tasks"`
	TaskNeeded  bool     `json:"taskNeeded"`
	Plan        string   `json:"plan"`
	Files       []struct {
		Path string  `json:"path"`
		Text *string `json:"text"`
	} `json:"files"`
	Latest int64 `json:"latest"`
}

func gitBody(ref, extra string) string {
	return `{"git":{"url":"` + repoURL + `","ref":"` + ref + `","path":"workflows/talks"}` + extra + `}`
}

// A person reviews a folder of a repository, pinned to the commit its
// branch names, then imports exactly that: the files go to the workflows
// registry as a bundle and the catalogue keeps where they came from. A new
// commit is the next version; the same commit again is unchanged.
func TestImportFromGit(t *testing.T) {
	t.Parallel()
	src := &sources{}
	src.set(commitA, talks)
	f, reg := importing(t, src)
	alice := f.Session(apitest.AliceID)

	w := f.Do("POST", "/api/workflows/import-preview", gitBody("main", ""), alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[importPreviewJSON](t, w)
	if p.Name != "talks" || p.Source.Kind != "git" || p.Source.URL != repoURL || p.Source.Path != "workflows/talks" ||
		p.Source.Revision != commitA || p.Workflow == nil || p.Workflow.Task != "run" || p.Plan == "" || p.SpecWritten || p.Latest != 0 {
		t.Fatalf("preview %+v", p)
	}
	if len(p.Files) != 5 || p.Files[0].Text == nil {
		t.Fatalf("files %+v", p.Files)
	}

	w = f.Do("POST", "/api/workflows/import", gitBody(commitA, `,"plan":"`+p.Plan+`"`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	pub := apitest.Decode[publishedJSON](t, w)
	if pub.Workflow.Name != "talks" || pub.Workflow.Publisher != apitest.AliceID || pub.Version.Version != 1 {
		t.Fatalf("imported %+v", pub)
	}
	if got := reg.Pushed(pub.Version.Repository, pub.Version.Digest); got["run.py"] != "print('talks')\n" || len(got) != 5 {
		t.Fatalf("pushed %v", got)
	}
	var detail struct {
		Source   struct{ Kind, URL, Path string } `json:"source"`
		Versions []struct {
			SourceRevision string `json:"sourceRevision"`
		} `json:"versions"`
	}
	w = f.Do("GET", "/api/workflows/"+pub.Workflow.ID, "", f.Session(apitest.BobID))
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || detail.Source.URL != repoURL || detail.Source.Path != "workflows/talks" ||
		len(detail.Versions) != 1 || detail.Versions[0].SourceRevision != commitA {
		t.Fatalf("workflow %d %s", w.Code, w.Body)
	}

	if w := f.Do("POST", "/api/workflows/import", gitBody(commitA, ""), alice); w.Code != http.StatusConflict {
		t.Fatalf("the same commit again: %d %s", w.Code, w.Body)
	}
	next := map[string]string{}
	for k, v := range talks {
		next[k] = v
	}
	next["run.py"] = "print('talks, newer')\n"
	src.set(commitB, next)
	w = f.Do("POST", "/api/workflows/import-preview", gitBody("main", ""), alice)
	if p := apitest.Decode[importPreviewJSON](t, w); p.Latest != 1 || p.Source.Revision != commitB {
		t.Fatalf("preview of the next commit %+v", p)
	}
	w = f.Do("POST", "/api/workflows/import", gitBody("main", ""), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("import of the next commit: %d %s", w.Code, w.Body)
	}
	if pub := apitest.Decode[publishedJSON](t, w); pub.Version.Version != 2 {
		t.Fatalf("next version %+v", pub)
	}
}

// What was reviewed is what is imported: a plan of other files is refused
// and nothing is pushed.
func TestImportRefusesFilesChangedSinceTheReview(t *testing.T) {
	t.Parallel()
	src := &sources{}
	src.set(commitA, talks)
	f, reg := importing(t, src)
	alice := f.Session(apitest.AliceID)
	p := apitest.Decode[importPreviewJSON](t, f.Do("POST", "/api/workflows/import-preview", gitBody("main", ""), alice))
	next := map[string]string{}
	for k, v := range talks {
		next[k] = v
	}
	next["run.py"] = "print('something else')\n"
	src.set(commitB, next)
	if w := f.Do("POST", "/api/workflows/import", gitBody("main", `,"plan":"`+p.Plan+`"`), alice); w.Code != http.StatusConflict {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatalf("%d bundles pushed", reg.Count())
	}
}

// A folder without workflow.yaml imports as it is: with several tasks the
// review lists them to pick from, and the import writes a workflow.yaml
// that runs the one picked into the bundle.
func TestImportWithoutWorkflowYAML(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for k, v := range talks {
		files[k] = v
	}
	delete(files, "workflow.yaml")
	files["pixi.toml"] = "[workspace]\nname = \"talks\"\n[tasks]\nrun = \"python run.py\"\nweekly = \"python weekly.py\"\n"
	src := &sources{}
	src.set(commitA, files)
	f, reg := importing(t, src)
	alice := f.Session(apitest.AliceID)

	p := apitest.Decode[importPreviewJSON](t, f.Do("POST", "/api/workflows/import-preview", gitBody("main", ""), alice))
	if !p.TaskNeeded || strings.Join(p.Tasks, ",") != "run,weekly" || p.Plan != "" || p.Workflow != nil || p.Name != "talks" {
		t.Fatalf("preview %+v", p)
	}
	if w := f.Do("POST", "/api/workflows/import", gitBody(commitA, ""), alice); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "run, weekly") {
		t.Fatalf("import without a task: %d %s", w.Code, w.Body)
	}
	p = apitest.Decode[importPreviewJSON](t, f.Do("POST", "/api/workflows/import-preview", gitBody("main", `,"task":"weekly"`), alice))
	if p.TaskNeeded || !p.SpecWritten || p.Workflow == nil || p.Workflow.Task != "weekly" || p.Plan == "" {
		t.Fatalf("preview with a task %+v", p)
	}
	w := f.Do("POST", "/api/workflows/import", gitBody(commitA, `,"task":"weekly","plan":"`+p.Plan+`"`), alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	pub := apitest.Decode[publishedJSON](t, w)
	if spec := reg.Pushed(pub.Version.Repository, pub.Version.Digest)["workflow.yaml"]; !strings.Contains(spec, "task: weekly") {
		t.Fatalf("pushed workflow.yaml %q", spec)
	}
}

// A bundle from a registry is named by digest; a tag is refused with a
// message saying to pin one.
func TestImportFromOCI(t *testing.T) {
	t.Parallel()
	src := &sources{bundles: map[string]map[string]string{digestA: talks}}
	f, reg := importing(t, src)
	alice := f.Session(apitest.AliceID)
	w := f.Do("POST", "/api/workflows/import-preview", `{"oci":{"ref":"registry.example.com/flows/talks:latest"}}`, alice)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "digest") {
		t.Fatalf("a tag: %d %s", w.Code, w.Body)
	}
	ref := "registry.example.com/flows/talks@" + digestA
	p := apitest.Decode[importPreviewJSON](t, f.Do("POST", "/api/workflows/import-preview", `{"oci":{"ref":"`+ref+`"}}`, alice))
	if p.Source.Kind != "oci" || p.Source.URL != "registry.example.com/flows/talks" || p.Source.Revision != digestA || p.Plan == "" {
		t.Fatalf("preview %+v", p)
	}
	w = f.Do("POST", "/api/workflows/import", `{"oci":{"ref":"`+ref+`"},"plan":"`+p.Plan+`"}`, alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	if pub := apitest.Decode[publishedJSON](t, w); reg.Pushed(pub.Version.Repository, pub.Version.Digest)["run.py"] == "" {
		t.Fatalf("not pushed: %+v", pub)
	}
}

// An import is refused as a publish is: a folder holding a credentials
// file, both kinds of source at once, an address that is not https. Only a
// person in the browser imports.
func TestImportRefusals(t *testing.T) {
	t.Parallel()
	withKey := map[string]string{}
	for k, v := range talks {
		withKey[k] = v
	}
	withKey["deploy/id_rsa"] = "key"
	src := &sources{}
	src.set(commitA, withKey)
	f, _ := importing(t, src)
	alice := f.Session(apitest.AliceID)
	for name, c := range map[string]struct {
		body string
		want int
		says string
	}{
		"credentials": {gitBody("main", ""), http.StatusUnprocessableEntity, "id_rsa"},
		"both":        {`{"git":{"url":"` + repoURL + `"},"oci":{"ref":"registry.example.com/a@` + digestA + `"}}`, http.StatusUnprocessableEntity, "not both"},
		"neither":     {`{}`, http.StatusUnprocessableEntity, "not both"},
		"http":        {`{"git":{"url":"http://code.example.com/example/flows","path":"workflows/talks"}}`, http.StatusUnprocessableEntity, "https"},
		"no folder":   {`{"git":{"url":"` + repoURL + `","path":"workflows/nope"}}`, http.StatusUnprocessableEntity, "no such folder"},
	} {
		if w := f.Do("POST", "/api/workflows/import-preview", c.body, alice); w.Code != c.want || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	tok := f.NewToken(alice, `{"name":"cli","scope":"read-write"}`)
	for _, route := range []string{"/api/workflows/import-preview", "/api/workflows/import"} {
		if w := f.Bearer("POST", route, gitBody("main", ""), tok.Token, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s with a token: %d %s", route, w.Code, w.Body)
		}
	}
}

// A private GitHub repository is read with the person's own GitHub
// connection, asked for only when the repository needs it, and only for
// github.com.
func TestImportUsesThePersonsGitHubConnection(t *testing.T) {
	t.Parallel()
	src := &sources{private: "tok-alice"}
	src.set(commitA, talks)
	f, _ := importing(t, src, func(o *workflows.Options) { o.GitHub = tokens{apitest.AliceID: "tok-alice"} })
	body := `{"git":{"url":"https://github.com/example/flows","path":"workflows/talks"}}`
	if w := f.Do("POST", "/api/workflows/import-preview", body, f.Session(apitest.AliceID)); w.Code != http.StatusOK {
		t.Fatalf("alice: %d %s", w.Code, w.Body)
	}
	if strings.Join(src.tokens, ",") != ",tok-alice" {
		t.Fatalf("tokens sent %q, want none first, then alice's", src.tokens)
	}
	if w := f.Do("POST", "/api/workflows/import-preview", body, f.Session(apitest.BobID)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "connect your GitHub account") {
		t.Fatalf("bob, not connected: %d %s", w.Code, w.Body)
	}
	src.tokens = nil
	if w := f.Do("POST", "/api/workflows/import-preview", gitBody("main", ""), f.Session(apitest.AliceID)); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("another host: %d %s", w.Code, w.Body)
	}
	if strings.Join(src.tokens, ",") != "" {
		t.Fatalf("tokens sent to another host %q", src.tokens)
	}
}

// The JSON Schema of workflow.yaml is served for editors and agents.
func TestWorkflowSchema(t *testing.T) {
	t.Parallel()
	f, _ := importing(t, &sources{})
	w := f.Do("GET", "/api/workflows/schema", "", f.Session(apitest.BobID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"$schema"`) || !strings.Contains(w.Body.String(), `"triggers"`) {
		t.Fatalf("schema: %d %s", w.Code, w.Body)
	}
}
