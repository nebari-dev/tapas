package slackbot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every Web API method the code calls has its scope in BotScopes, every
// scope there is needed, and the admin guide's manifest and the Slack
// connector's setup text list exactly those: a new call that needs a scope
// the app was not installed with fails here, not in someone's workspace.
func TestTheScopesAreCompleteAndDocumented(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	called := regexp.MustCompile(`\.call\([^,]+, [^,]+, "([a-z]+\.[A-Za-z.]+)"`)
	var methods []string
	for _, name := range sources {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range called.FindAllStringSubmatch(string(b), -1) {
			methods = append(methods, m[1])
		}
	}
	if len(methods) < len(methodScopes) {
		t.Fatalf("found only the calls %v: the pattern no longer matches the code", methods)
	}
	needed := slices.Clone(eventScopes)
	for _, m := range methods {
		scopes, ok := methodScopes[m]
		if !ok {
			t.Errorf("%s is called but has no scope in methodScopes", m)
		}
		needed = append(needed, scopes...)
	}
	for _, s := range needed {
		if !slices.Contains(BotScopes, s) {
			t.Errorf("%s is needed but not in BotScopes", s)
		}
	}
	for _, s := range BotScopes {
		if !slices.Contains(needed, s) {
			t.Errorf("%s is in BotScopes but nothing needs it", s)
		}
	}

	guide, err := os.ReadFile("../../../site/src/content/docs/admin/connectors.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)oauth_config:.*?\n *bot:\n((?: *- [a-z_:.]+\n)+)`).FindSubmatch(guide)
	if m == nil {
		t.Fatal("the admin guide has no app manifest with bot scopes")
	}
	var listed []string
	for line := range strings.Lines(string(m[1])) {
		listed = append(listed, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")))
	}
	if !slices.Equal(listed, BotScopes) {
		t.Errorf("the manifest's bot scopes are %v, want %v", listed, BotScopes)
	}

	raw, err := os.ReadFile("../../connectors/catalog/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Entries []struct{ ID, Setup string }
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(catalog.Entries, func(e struct{ ID, Setup string }) bool { return e.ID == "slack" })
	if i < 0 {
		t.Fatal("no Slack connector in the catalog")
	}
	if want := "bot token scopes " + strings.Join(BotScopes, ", "); !strings.Contains(catalog.Entries[i].Setup, want) {
		t.Errorf("the Slack connector's setup text does not say %q", want)
	}
}
