package broker_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// guideExample is a fenced block the coding agents' API guide marks as a
// job-connectors proposal body.
var guideExample = regexp.MustCompile("(?s)```json job-connectors\n(.*?)```")

// guideAppExample is a fenced block the guide marks as an app-connectors
// proposal's app param.
var guideAppExample = regexp.MustCompile("(?s)```json app-connectors\n(.*?)```")

// TestAgentsGuideExamplesAreProposalsTheActionTakes reads the worked
// examples of internal/controller/workspace/agents_guide.md and checks each
// as the job-connectors action does: it parses strictly (exactly the keys
// job, calls and rules), every call is listed once, every rule names a
// built-in template with exactly its parameters and guards a listed tool,
// every write tool the guide shows has a rule, and the job is a jobs form
// with what a command job needs. An example that drifts from the code fails
// here, so the guide cannot teach a body the action refuses.
func TestAgentsGuideExamplesAreProposalsTheActionTakes(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile(filepath.Join("..", "..", "controller", "workspace", "agents_guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := guideExample.FindAllStringSubmatch(string(guide), -1)
	if len(blocks) < 2 {
		t.Fatalf("the guide has %d worked examples, want at least 2 (one per example of the feature's intent)", len(blocks))
	}
	templates := map[string][]string{}
	for _, def := range policy.JobTemplates() {
		for _, p := range def.Params {
			templates[def.ID] = append(templates[def.ID], p.Name)
		}
	}
	var sends int
	for _, b := range blocks {
		body := b[1]
		var form struct {
			DisplayName string `json:"displayName"`
			Template    string `json:"template"`
			Engine      string `json:"engine"`
			Command     string `json:"command"`
			Schedule    struct {
				Cron     string `json:"cron"`
				TimeZone string `json:"timeZone"`
			} `json:"schedule"`
		}
		job, calls, rules, ok := broker.ReadJobProposal(body)
		if !ok {
			t.Errorf("the action refuses this guide example:\n%s", body)
			continue
		}
		if err := json.Unmarshal(job, &form); err != nil {
			t.Errorf("%s: job is not a jobs form: %v", body, err)
			continue
		}
		if form.DisplayName == "" || form.Template == "" || form.Engine == "" || form.Command == "" || form.Schedule.Cron == "" || form.Schedule.TimeZone == "" {
			t.Errorf("%s: job %+v lacks a field a scheduled command job needs", form.DisplayName, form)
		}
		for _, u := range rules {
			want, known := templates[u.Template]
			if !known {
				t.Errorf("%s: rule template %q is not a built-in template", form.DisplayName, u.Template)
				continue
			}
			var params map[string]json.RawMessage
			if err := json.Unmarshal(u.Params, &params); err != nil {
				t.Errorf("%s: %s params: %v", form.DisplayName, u.Template, err)
				continue
			}
			var got []string
			for k := range params {
				got = append(got, k)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s: %s takes params %v, the example gives %v", form.DisplayName, u.Template, want, got)
			}
			var tool string
			if err := json.Unmarshal(params["tool"], &tool); err != nil || !slices.Contains(calls, tool) {
				t.Errorf("%s: %s guards %q, which is not on calls %v", form.DisplayName, u.Template, tool, calls)
			}
		}
		// Every send_message call an example lists (the Gmail write tool, by
		// whatever prefix the example gives its connector) needs its
		// argument-checking rule, not only a call cap.
		for _, c := range calls {
			if !strings.HasSuffix(c, "__send_message") {
				continue
			}
			sends++
			var found bool
			for _, u := range rules {
				var params struct {
					Tool string `json:"tool"`
				}
				_ = json.Unmarshal(u.Params, &params)
				found = found || (u.Template == policy.TemplateRecipientIsOwner && params.Tool == c)
			}
			if !found {
				t.Errorf("%s: %s has no %s rule", form.DisplayName, c, policy.TemplateRecipientIsOwner)
			}
		}
	}
	if sends == 0 {
		t.Error("no guide example lists a send_message write tool, so the recipient-is-owner check ran on nothing")
	}
}

// TestAgentsGuideAppExamplesAreProposalsTheActionTakes reads the guide's
// app-connectors examples and checks each as the app-connectors action
// does: it parses strictly, its rules are ones apps may use, and each rule
// names a built-in template with exactly its parameters and guards a
// listed tool.
func TestAgentsGuideAppExamplesAreProposalsTheActionTakes(t *testing.T) {
	t.Parallel()
	guide, err := os.ReadFile(filepath.Join("..", "..", "controller", "workspace", "agents_guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := guideAppExample.FindAllStringSubmatch(string(guide), -1)
	if len(blocks) == 0 {
		t.Fatal("the guide has no app-connectors example")
	}
	templates := map[string][]string{}
	for _, def := range policy.JobTemplates() {
		for _, p := range def.Params {
			templates[def.ID] = append(templates[def.ID], p.Name)
		}
	}
	for _, b := range blocks {
		calls, rules, refused := broker.ReadAppProposal(b[1])
		if refused != "" {
			t.Errorf("the action refuses this guide example (%s):\n%s", refused, b[1])
			continue
		}
		for _, u := range rules {
			var params map[string]json.RawMessage
			if err := json.Unmarshal(u.Params, &params); err != nil {
				t.Errorf("%s params: %v", u.Template, err)
				continue
			}
			var got []string
			for k := range params {
				got = append(got, k)
			}
			want := slices.Clone(templates[u.Template])
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s takes params %v, the example gives %v", u.Template, want, got)
			}
			var tool string
			if err := json.Unmarshal(params["tool"], &tool); err != nil || !slices.Contains(calls, tool) {
				t.Errorf("%s guards %q, which is not on calls %v", u.Template, tool, calls)
			}
		}
	}
}
