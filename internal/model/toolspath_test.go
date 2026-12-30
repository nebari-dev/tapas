package model_test

import (
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
)

func TestValidToolsPath(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"/mcp", "/api/mcp", "/mcp/", "/a-b_c.d~e"} {
		if !model.ValidToolsPath(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{
		"", "/", "mcp", "//evil.example/mcp", "/a//b", "/../mcp", "/a/..", "/a/./b", "/mcp?x", "/mcp#x",
		"http://evil.example/mcp", `/a\b`, "/a b", "/a%2fb", "/\u00e9", "/a\x00", "/" + strings.Repeat("a", model.MaxToolsPath),
	} {
		if model.ValidToolsPath(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
