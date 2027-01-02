package model_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

// digestApp is an app with every field RunsDigest covers set.
func digestApp() model.App {
	return model.App{
		ID: "a1", Owner: "alice-aaaaaaaa", Name: "board", DisplayName: "Board", Template: "web", File: "app.py",
		Command: "python app.py", Image: "registry.example/board:1", Port: 8080,
		Env:         []model.EnvVar{{Name: "B", Value: "2"}, {Name: "A", Value: "1"}},
		Source:      &model.Source{URL: "https://git.example/alice/board", Ref: "main", Path: "web"},
		Environment: &model.Environment{Source: "nebi", ID: "e1", Name: "py", Digest: "d1"},
		Sharing:     model.Sharing{Access: model.AccessSignedIn},
	}
}

func TestAppRunsDigest(t *testing.T) {
	base := digestApp()
	was := base.RunsDigest()
	if len(was) != 64 {
		t.Fatalf("digest %q is not a hex SHA-256", was)
	}
	changes := map[string]func(*model.App){
		"template":    func(a *model.App) { a.Template = "streamlit" },
		"file":        func(a *model.App) { a.File = "other.py" },
		"command":     func(a *model.App) { a.Command = "python other.py" },
		"image":       func(a *model.App) { a.Image = "registry.example/board:2" },
		"env value":   func(a *model.App) { a.Env[0].Value = "3" },
		"env name":    func(a *model.App) { a.Env[1].Name = "C" },
		"source url":  func(a *model.App) { a.Source.URL = "https://git.example/mallory/board" },
		"source ref":  func(a *model.App) { a.Source.Ref = "dev" },
		"source path": func(a *model.App) { a.Source.Path = "other" },
		"build":       func(a *model.App) { a.Source.Build = &model.SourceBuild{Command: "make"} },
		"environment": func(a *model.App) { a.Environment.Digest = "d2" },
		"fixed files": func(a *model.App) { a.FixedFiles = "c2" },
		"no source":   func(a *model.App) { a.Source = nil },
	}
	for name, edit := range changes {
		a := digestApp()
		edit(&a)
		if a.RunsDigest() == was {
			t.Errorf("changing the %s keeps the digest", name)
		}
	}
	same := map[string]func(*model.App){
		"display name": func(a *model.App) { a.DisplayName = "My board" },
		"sharing":      func(a *model.App) { a.Sharing.Access = model.AccessPublic },
		"size":         func(a *model.App) { a.Size = "large" },
		"paused":       func(a *model.App) { a.Paused = true },
		"env order":    func(a *model.App) { a.Env[0], a.Env[1] = a.Env[1], a.Env[0] },
		"version":      func(a *model.App) { a.Version = 9 },
	}
	for name, edit := range same {
		a := digestApp()
		edit(&a)
		if a.RunsDigest() != was {
			t.Errorf("changing the %s changes the digest", name)
		}
	}
}

// newAppConnectors is a valid app grant: a read call with no rule and a
// write call with no rule, which an app may list (its writes then ask the
// person using it).
func newAppConnectors(edit func(*model.AppConnectors)) *model.AppConnectors {
	c := &model.AppConnectors{
		Calls: []model.JobConnectorCall{
			{Tool: "github__list_issues", ConnectorID: "c1", ConnectorURL: "https://gh.example/mcp", Mode: "read"},
			{Tool: "github__issue_write", ConnectorID: "c1", ConnectorURL: "https://gh.example/mcp", Mode: "write"},
		},
		Plan: "plan-1", ApprovedBy: "alice-aaaaaaaa", ApprovedAt: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), RunsDigest: "abc",
	}
	if edit != nil {
		edit(c)
	}
	return c
}

func TestAppConnectorsValidate(t *testing.T) {
	rule := model.JobRuleUse{Template: "repo-in-orgs", Params: json.RawMessage(`{"tool":"github__issue_write","orgs":["example"]}`)}
	for _, tc := range []struct {
		name string
		edit func(*model.AppConnectors)
		subs []string // empty when valid
	}{
		{name: "a write with no rule is allowed", edit: nil},
		{name: "a rule on a listed tool is allowed", edit: func(c *model.AppConnectors) {
			c.Rules, c.Described = []model.JobRuleUse{rule}, []model.JobRule{{Title: "t", Description: "d", Template: "repo-in-orgs"}}
		}},
		{name: "no calls", edit: func(c *model.AppConnectors) { c.Calls = nil }, subs: []string{"at least one call"}},
		{name: "17 calls", edit: func(c *model.AppConnectors) { c.Calls = manyCalls(17) }, subs: []string{"at most 16"}},
		{name: "a tool twice", edit: func(c *model.AppConnectors) { c.Calls = append(c.Calls, c.Calls[0]) }, subs: []string{"more than once"}},
		{name: "an unknown mode", edit: func(c *model.AppConnectors) { c.Calls[0].Mode = "off" }, subs: []string{"mode"}},
		{name: "a rule on an unlisted tool", edit: func(c *model.AppConnectors) {
			r := rule
			r.Params = json.RawMessage(`{"tool":"github__delete_repository","orgs":["example"]}`)
			c.Rules, c.Described = []model.JobRuleUse{r}, []model.JobRule{{Title: "t"}}
		}, subs: []string{"names no call"}},
		{name: "rules without their words", edit: func(c *model.AppConnectors) { c.Rules = []model.JobRuleUse{rule} }, subs: []string{"described"}},
		{name: "an end before the approval", edit: func(c *model.AppConnectors) {
			at := c.ApprovedAt.Add(-time.Hour)
			c.Until = &at
		}, subs: []string{"until"}},
		{name: "a plan with no approver", edit: func(c *model.AppConnectors) { c.ApprovedBy = "" }, subs: []string{"set together"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := newAppConnectors(tc.edit).Validate()
			if len(tc.subs) == 0 {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Validate passed")
			}
			for _, s := range tc.subs {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not say %q", err, s)
				}
			}
		})
	}
}
