package oauth

import "testing"

// covers on addresses the fake connector cannot have: default ports, case,
// percent-encoded slashes and dot segments.
func TestCovers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		resource, mcpURL string
		want             coverage
	}{
		{"https://mcp.example.org/mcp", "https://mcp.example.org/mcp", coversExactly},
		{"https://mcp.example.org", "https://mcp.example.org/mcp", coversAbove},
		{"https://mcp.example.org/", "https://mcp.example.org/mcp", coversAbove},
		{"https://MCP.example.org", "https://mcp.example.org/mcp", coversAbove},
		{"https://mcp.example.org/a", "https://mcp.example.org/a/b/mcp", coversAbove},
		{"https://mcp.example.org/m", "https://mcp.example.org/mcp", coversNot},
		{"https://mcp.example.org:443", "https://mcp.example.org/mcp", coversNot},
		{"https://mcp.example.org/x", "https://mcp.example.org/x%2Fy/mcp", coversNot},
		{"https://mcp.example.org/a%2Fb", "https://mcp.example.org/a/b/mcp", coversNot},
		{"https://mcp.example.org/a", "https://mcp.example.org/a/../mcp", coversNot},
		{"https://mcp.example.org/a/%2E%2E", "https://mcp.example.org/a/%2E%2E/mcp", coversNot},
		{"https://mcp.example.org", "https://mcp.example.org/mcp?tenant=a", coversNot},
	} {
		if got := covers(c.resource, c.mcpURL); got != c.want {
			t.Errorf("covers(%q, %q) = %d, want %d", c.resource, c.mcpURL, got, c.want)
		}
	}
}
