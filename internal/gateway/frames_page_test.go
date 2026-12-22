//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// framesListing is list_frames' answer as Frames writes it: one line per
// Frame, "- name@version: description".
const framesListing = "- brand-voice@1.2.0: How we write: tone, words to use and avoid\n- nebari-platform@0.3.1: Terms: app, job, template\n"

type framesAnswer struct {
	State   string `json:"state"`
	Message string `json:"message"`
	Frames  []struct {
		Name, Version, Description string
		Parents                    []struct{ Ref, Name, Version string }
	} `json:"frames"`
	Incomplete bool `json:"incomplete"`
}

type frameAnswer struct {
	State    string `json:"state"`
	Message  string `json:"message"`
	Name     string `json:"name"`
	Markdown string `json:"markdown"`
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func getFrames(t *testing.T, f *apitest.Fixture, c *http.Cookie) (int, framesAnswer) {
	t.Helper()
	return getFramesAt(t, f, c, "/api/frames")
}

func getFramesAt(t *testing.T, f *apitest.Fixture, c *http.Cookie, path string) (int, framesAnswer) {
	t.Helper()
	w := f.Do(http.MethodGet, path, "", c)
	var a framesAnswer
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, a
}

func getFrame(t *testing.T, f *apitest.Fixture, c *http.Cookie, name string) (int, frameAnswer) {
	t.Helper()
	w := f.Do(http.MethodGet, "/api/frames/"+name, "", c)
	var a frameAnswer
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, a
}

// Knowledge lists the Frames the person may read, read from Frames with the
// person's own token, and audits the read as a page's.
func TestKnowledgeListsTheFramesThePersonMayRead(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("list_frames", framesListing, false)
	code, a := getFrames(t, f.Fixture, f.LoginAlice())
	if code != http.StatusOK || a.State != "ok" || len(a.Frames) != 2 {
		t.Fatalf("%d %+v", code, a)
	}
	if got := a.Frames[0]; got.Name != "brand-voice" || got.Version != "1.2.0" || got.Description != "How we write: tone, words to use and avoid" {
		t.Errorf("first %+v", got)
	}
	if got := a.Frames[1]; got.Name != "nebari-platform" || got.Version != "0.3.1" {
		t.Errorf("second %+v", got)
	}
	if auths := f.fake.callAuths(); !slices.Equal(auths, []string{"Bearer frames-token-off-alice"}) {
		t.Errorf("Frames was called with %v", auths)
	}
	rows, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var framesRows int
	for _, r := range rows {
		if r.Action == "connector.call" && r.ObjectName == "frames" {
			framesRows++
			if !strings.Contains(string(r.Detail), `"client":"tapas-page"`) || !strings.Contains(string(r.Detail), `"outcome":"ok"`) {
				t.Errorf("row detail %s", r.Detail)
			}
		}
	}
	if framesRows != 1 {
		t.Errorf("%d audit rows for Frames, want 1", framesRows)
	}
}

// Frames says in a sentence that there are none: the list is empty.
func TestKnowledgeListsNoFramesWhenThereAreNone(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("list_frames", "No readable Frames in your organization.", false)
	if code, a := getFrames(t, f.Fixture, f.LoginAlice()); code != http.StatusOK || a.State != "ok" || a.Frames == nil || len(a.Frames) != 0 {
		t.Fatalf("%d %+v", code, a)
	}
}

// One Frame is its Markdown, as get_frame composes it.
func TestKnowledgeReadsOneFrame(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("get_frame", "# Brand voice\n\nWrite plainly.", false)
	code, a := getFrame(t, f.Fixture, f.LoginAlice(), "brand-voice")
	if code != http.StatusOK || a.State != "ok" || a.Name != "brand-voice" || a.Markdown != "# Brand voice\n\nWrite plainly." {
		t.Fatalf("%d %+v", code, a)
	}
	var args struct{ Name string }
	if err := json.Unmarshal([]byte(f.fake.callArguments()[0]), &args); err != nil || args.Name != "brand-voice" {
		t.Errorf("arguments %v", f.fake.callArguments())
	}
}

// A Frame the person may not read is answered as Frames answers it, as
// one that does not exist: 404, with no word of which.
func TestKnowledgeSaysAFrameIsNotFound(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("get_frame", "frame not found: secret-plans", true)
	if code, _ := getFrame(t, f.Fixture, f.LoginAlice(), "secret-plans"); code != http.StatusNotFound {
		t.Fatalf("%d, want 404", code)
	}
}

// A name Frames could never have is refused before Frames is called.
func TestKnowledgeRefusesAFrameNameFramesNeverHas(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	for _, name := range []string{"Brand", "brand_voice", strings.Repeat("a", 101)} {
		if code, _ := getFrame(t, f.Fixture, f.LoginAlice(), name); code != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d, want 422", name, code)
		}
	}
	if n := framesCalls(f); n != 0 {
		t.Errorf("Frames was called %d times", n)
	}
}

// With no usable stored agent token the person is told to sign in again,
// and Frames is not called.
func TestKnowledgeFramesSayToSignInAgain(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	c := f.LoginAlice()
	if err := f.AgentTokens.Revoke(context.Background(), model.Actor{Person: apitest.LocalAlice()}, apitest.LocalAlice()); err != nil {
		t.Fatal(err)
	}
	code, a := getFrames(t, f.Fixture, c)
	if code != http.StatusOK || a.State != "not_connected" || a.Message == "" || len(a.Frames) != 0 {
		t.Fatalf("%d %+v", code, a)
	}
	if code, b := getFrame(t, f.Fixture, c, "brand-voice"); code != http.StatusOK || b.State != "not_connected" {
		t.Fatalf("one frame: %d %+v", code, b)
	}
	if n := framesCalls(f); n != 0 {
		t.Errorf("Frames was called %d times", n)
	}
}

// Frames failing is a 502, not an empty list.
func TestKnowledgeFramesFailingIsAGatewayError(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("list_frames", "could not list frames", true)
	if code, _ := getFrames(t, f.Fixture, f.LoginAlice()); code != http.StatusBadGateway {
		t.Fatalf("%d, want 502", code)
	}
}

// An agent reads Frames through /mcp; any API token here is refused.
func TestKnowledgeFramesAreForTheBrowserOnly(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	for _, scope := range []token.Scope{token.ScopeRead, token.ScopeReadWrite} {
		tok := f.personal(scope)
		for _, path := range []string{"/api/frames", "/api/frames/brand-voice"} {
			if w := f.DoWith(http.MethodGet, path, "", nil, bearer(tok)); w.Code != http.StatusForbidden {
				t.Errorf("%s with a %s token: %d, want 403", path, scope, w.Code)
			}
		}
	}
	if w := f.DoWith(http.MethodGet, "/api/frames", "", nil, bearer(f.AppToken(f.apps["framer"], token.ScopeReadWrite))); w.Code != http.StatusForbidden {
		t.Errorf("an agent's token: %d, want 403", w.Code)
	}
}

// With Frames off there is nothing to read: state off, for both routes.
func TestKnowledgeFramesAreOffWithFramesOff(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	c := f.LoginAlice()
	if code, a := getFrames(t, f, c); code != http.StatusOK || a.State != "off" || a.Message == "" || a.Frames == nil {
		t.Fatalf("%d %+v", code, a)
	}
	if code, a := getFrame(t, f, c, "brand-voice"); code != http.StatusOK || a.State != "off" {
		t.Fatalf("one frame: %d %+v", code, a)
	}
}

// composed is get_frame's answer for a Frame that inherits from parents, as
// Frames composes it.
func composed(name, parents string) string {
	md := "# Frame: " + name + "\n\n> Version: 1.0.0\n"
	if parents != "" {
		md += "> Inherits from: " + parents + "\n"
	}
	return md + "> Resolved at: 2026-12-21T12:00:00Z\n\n## Rules\n\n- Be plain.\n"
}

// With parents=true each Frame carries the Frames it inherits from, read
// from its get_frame answer; without it, Frames gets one call.
func TestKnowledgeListsWhatEachFrameInheritsFrom(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("list_frames", framesListing, false)
	f.fake.frame("brand-voice", composed("brand-voice", ""), false)
	f.fake.frame("nebari-platform", composed("nebari-platform", "openteams/brand-voice@1.2.0, acme/legal@2.0.0"), false)
	c := f.LoginAlice()
	if _, a := getFrames(t, f.Fixture, c); len(a.Frames) != 2 || a.Frames[1].Parents != nil || framesCalls(f) != 1 {
		t.Fatalf("without parents: %+v, %d calls", a, framesCalls(f))
	}
	code, a := getFramesAt(t, f.Fixture, c, "/api/frames?parents=true")
	if code != http.StatusOK || a.State != "ok" || a.Incomplete || len(a.Frames) != 2 {
		t.Fatalf("%d %+v", code, a)
	}
	if got := a.Frames[0].Parents; len(got) != 0 {
		t.Errorf("brand-voice parents %+v, want none", got)
	}
	got := a.Frames[1].Parents
	if len(got) != 2 || got[0].Ref != "openteams/brand-voice" || got[0].Name != "brand-voice" || got[0].Version != "1.2.0" ||
		got[1].Ref != "acme/legal" || got[1].Name != "legal" || got[1].Version != "2.0.0" {
		t.Errorf("nebari-platform parents %+v", got)
	}
}

// A Frame whose get_frame fails still shows, with no parents, and the
// answer says the hierarchy is incomplete.
func TestKnowledgeSaysTheHierarchyIsIncomplete(t *testing.T) {
	t.Parallel()
	f := newFramesFixture(t, nil)
	f.fake.answer("list_frames", framesListing, false)
	f.fake.frame("brand-voice", composed("brand-voice", ""), false)
	f.fake.frame("nebari-platform", "could not load frame", true)
	code, a := getFramesAt(t, f.Fixture, f.LoginAlice(), "/api/frames?parents=true")
	if code != http.StatusOK || a.State != "ok" || !a.Incomplete || len(a.Frames) != 2 || len(a.Frames[1].Parents) != 0 {
		t.Fatalf("%d %+v", code, a)
	}
}
