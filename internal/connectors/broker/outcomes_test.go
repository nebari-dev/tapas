package broker

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/audit"
)

// The audit format exports a call's outcome only when it is one of the
// broker's words, which package audit lists because it imports nothing of
// Tapas's. A constant added or renamed here and not there would be exported
// as no outcome, so the two lists are the same.
func TestEveryOutcomeIsExported(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok || !strings.HasPrefix(spec.Names[0].Name, "outcome") || len(spec.Values) != 1 {
				return true
			}
			lit, ok := spec.Values[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			outcome, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			words = append(words, outcome)
			detail, _ := json.Marshal(callDetail{Tool: "echo", ToolOffered: true, Outcome: outcome})
			e := audit.Translate(audit.Row{Action: actionCall, Detail: detail})
			if e.Outcome != outcome || e.Operation != "echo" {
				t.Errorf("%s: the event has outcome %q and operation %q: add the outcome to actions in internal/audit/translate.go", outcome, e.Outcome, e.Operation)
			}
			return true
		})
	}
	slices.Sort(words)
	if got := audit.Outcomes(actionCall); len(words) == 0 || !slices.Equal(got, words) {
		t.Errorf("the broker's outcomes are %q, and those of actions in internal/audit/translate.go %q: make them the same", words, got)
	}
}
