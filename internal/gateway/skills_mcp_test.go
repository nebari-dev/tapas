//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// An agent reads the person's skills with MCP tools of their own, and asks
// for any change to one with propose_plan; no tool changes a skill.
func TestAnAgentReadsSkillsAndProposesTheirChanges(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	cs := f.connect(t, f.NewToken(f.alice, `{"name":"agent","scope":"read-write"}`).Token)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*sdk.Tool{}
	for _, tl := range list.Tools {
		by[tl.Name] = tl
	}
	for _, name := range []string{"list_skills", "get_skill", "get_skill_version"} {
		if by[name] == nil {
			t.Errorf("tool %s missing", name)
		}
	}
	for _, name := range []string{"set_skill_off", "keep_skill", "remove_skill", "restore_skill"} {
		if by[name] != nil {
			t.Errorf("tool %s must not exist: a change is a plan", name)
		}
	}
	propose := by["propose_plan"]
	if propose == nil {
		t.Fatal("no propose_plan")
	}
	schema, _ := json.Marshal(propose.InputSchema)
	if !strings.Contains(string(schema), `"skill-change"`) || !strings.Contains(propose.Description, "skill-change") {
		t.Errorf("propose_plan does not offer skill-change: %s / %s", schema, propose.Description)
	}
}
