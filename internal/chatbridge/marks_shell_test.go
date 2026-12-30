package chatbridge

import (
	"encoding/json"
	"testing"
)

// A change proposed with a shell command waits for the person as one a tool
// proposed does, so it is marked too: else nobody is shown the card.
func TestAChangeProposedFromTheShellIsMarked(t *testing.T) {
	t.Parallel()
	const at = "https://tapas.example.org/approvals/p-1"
	for name, tc := range map[string]struct {
		tool, text string
		isError    bool
		want       string
	}{
		"the MCP answer as it came": {tool: "bash", text: `{"result":{"content":[{"type":"text","text":"{\"approveUrl\":\"` + at + `\",\"planId\":\"p-1\"}"}]}}`, want: "p-1"},
		"the API's answer":          {tool: "bash", text: "{\n  \"id\": \"p-1\",\n  \"approveURL\": \"" + at + "\"\n}", want: "p-1"},
		"as node prints it":         {tool: "bash", text: "{ planId: 'p-1', approveUrl: '" + at + "' }", want: "p-1"},
		"a failed command":          {tool: "bash", text: `{"approveUrl":"` + at + `"}`, isError: true},
		"no plan's address":         {tool: "bash", text: "see /approvals/p-1 in the docs"},
		"a file it read":            {tool: "read", text: `{"approveUrl":"` + at + `"}`},
		"another server's tool":     {tool: "mcp__other__x", text: `{"approveUrl":"` + at + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			content, err := json.Marshal([]map[string]string{{"type": "text", "text": tc.text}})
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if m := toolMetadata(tc.tool, tc.isError, nil, nil, content); m != nil {
				mark := m["tapas"].(map[string]any)
				if mark["kind"] != MarkApproval || len(mark) != 2 {
					t.Errorf("mark %v", mark)
				}
				got = mark["planId"].(string)
			}
			if got != tc.want {
				t.Errorf("plan %q, want %q", got, tc.want)
			}
		})
	}
}
