package appmcp

import (
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
)

// Bounds of what an app's tools may say. An app's code is not its caller's:
// whatever it sends reaches the caller's agent, so it is kept small.
const (
	// MaxTools is the most tools of one app offered; the rest are left out.
	MaxTools = 50
	// MaxDescriptionRunes is the most characters of a tool's description
	// kept.
	MaxDescriptionRunes = 1000
	// MaxSchema is the largest input schema (as JSON) of a tool offered.
	MaxSchema = 16 << 10
	// MaxResult is the largest answer (as JSON) of a call passed on.
	MaxResult = 256 << 10
)

// toolName is a name an app's tool may have: letters, digits, "_" and "-",
// at most 48 of them, so app-<slug>__<name> stays within the 64
// characters model APIs take. It may not hold connectors.ToolSeparator, so
// no name reads as another connector's tool (app-<slug>__github__x).
var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`)

// cleanTools are the app's tools as they are offered: at most MaxTools of
// them, in its order, each once and only with a name toolName takes and an
// input schema that is an object of at most MaxSchema bytes. Each keeps its
// name, its description cut to size, its schema, every text without
// control, format or separator characters, and of its annotations whether
// it says it only reads and whether it says it destroys: nothing else (no
// title, which clients show in place of the name and could pass for a
// connector's tool, no output schema, icons or metadata).
func cleanTools(in []*sdk.Tool) []*sdk.Tool {
	out := make([]*sdk.Tool, 0, min(len(in), MaxTools))
	seen := map[string]bool{}
	for _, t := range in {
		if len(out) == MaxTools {
			slog.Info("app_tools.too_many", "kept", MaxTools, "listed", len(in))
			break
		}
		if t == nil || !toolName.MatchString(t.Name) || strings.Contains(t.Name, connectors.ToolSeparator) || seen[t.Name] {
			continue
		}
		schema, ok := cleanSchema(t.InputSchema)
		if !ok {
			continue
		}
		seen[t.Name] = true
		c := &sdk.Tool{
			Name: t.Name, Description: text(t.Description, MaxDescriptionRunes),
			InputSchema: schema, Annotations: &sdk.ToolAnnotations{},
		}
		if a := t.Annotations; a != nil {
			c.Annotations.ReadOnlyHint = a.ReadOnlyHint
			c.Annotations.DestructiveHint = a.DestructiveHint
		}
		out = append(out, c)
	}
	return out
}

// cleanSchema is schema as a JSON object whose type is "object", of at most
// MaxSchema bytes; false otherwise.
func cleanSchema(schema any) (map[string]any, bool) {
	if schema == nil {
		return map[string]any{"type": "object"}, true
	}
	raw, err := json.Marshal(schema)
	if err != nil || len(raw) > MaxSchema {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil || m["type"] != "object" {
		return nil, false
	}
	return scrubAll(m).(map[string]any), true
}

// scrubAll is v, a decoded JSON value, with scrub applied to every string
// in it, keys included: a schema's descriptions and enums reach the agent
// as the tool's description does.
func scrubAll(v any) any {
	switch v := v.(type) {
	case string:
		return scrub(v)
	case []any:
		for i := range v {
			v[i] = scrubAll(v[i])
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[scrub(k)] = scrubAll(e)
		}
		return out
	}
	return v
}

// scrub is s with control characters other than line breaks and tabs,
// format characters (zero-width, text direction), line and paragraph
// separators and private use characters as spaces.
func scrub(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co) || r == utf8.RuneError:
			return ' '
		}
		return r
	}, s)
}

// text is s without control characters other than line breaks and tabs,
// format characters (zero-width, text direction) or line and paragraph
// separators, at most n characters long.
func text(s string, n int) string {
	s = scrub(s)
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return strings.TrimSpace(s)
}

// cleanResult is res as it is passed on: its text and its structured
// content, whether it is an error, and nothing else (no pictures, audio,
// links or embedded resources, which could carry what no person reads). An
// answer larger than MaxResult is client.ErrTooLarge.
func cleanResult(res *sdk.CallToolResult) (*sdk.CallToolResult, error) {
	out := &sdk.CallToolResult{IsError: res.IsError, StructuredContent: res.StructuredContent}
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			out.Content = append(out.Content, &sdk.TextContent{Text: t.Text})
		}
	}
	if out.Content == nil {
		out.Content = []sdk.Content{}
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > MaxResult {
		return nil, client.ErrTooLarge
	}
	return out, nil
}
