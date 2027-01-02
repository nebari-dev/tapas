package vault

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"

	"github.com/nebari-dev/javo/internal/audit"
)

// The audit format exports how revoking the tokens of a disconnect went,
// and why a refresh failed, only when the word is one package audit lists;
// it lists them because it imports nothing of Tapas's. The words are read
// from the code that writes them, so that one added, renamed or removed on
// either side fails here and is not exported as no outcome.
func TestEveryOutcomeIsExported(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		action string
		words  []string
	}{
		{"connector.disconnect", revokeWords(t)},
		{"connector.unshare", revokeWords(t)},
		{"connector.refresh_failed", reauthReasons(t)},
	} {
		t.Run(tc.action, func(t *testing.T) {
			slices.Sort(tc.words)
			words := slices.Compact(tc.words)
			if got := audit.Outcomes(tc.action); len(words) == 0 || !slices.Equal(got, words) {
				t.Errorf("the vault writes %q, and actions in internal/audit/translate.go has %q: make them the same", words, got)
			}
		})
	}
}

func parse(t *testing.T, file string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// revokeWords are the texts revoke and revokeTokens return, themselves or
// through their variable outcome.
func revokeWords(t *testing.T) []string {
	t.Helper()
	var words []string
	add := func(e ast.Expr) {
		switch e := e.(type) {
		case *ast.BasicLit:
			words = append(words, unquote(t, e))
			return
		case *ast.Ident:
			if e.Name == "outcome" {
				return // its assignments are read
			}
		case *ast.CallExpr:
			if fn, ok := e.Fun.(*ast.Ident); ok && fn.Name == "revokeTokens" {
				return // read itself
			}
		}
		t.Errorf("revoking answers a %T this test cannot read", e)
	}
	read := 0
	for _, d := range parse(t, "vault.go").Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "revoke" && fn.Name.Name != "revokeTokens" {
			continue
		}
		read++
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ReturnStmt:
				add(n.Results[0])
			case *ast.AssignStmt:
				if v, ok := n.Lhs[0].(*ast.Ident); ok && v.Name == "outcome" {
					add(n.Rhs[0])
				}
			}
			return true
		})
	}
	if read != 2 {
		t.Errorf("read %d functions, want revoke and revokeTokens", read)
	}
	return words
}

// reauthReasons are the values of the store's constants needsReauth is
// called with.
func reauthReasons(t *testing.T) []string {
	t.Helper()
	values := map[string]string{}
	ast.Inspect(parse(t, "../../store/connector_connections.go"), func(n ast.Node) bool {
		if spec, ok := n.(*ast.ValueSpec); ok && len(spec.Values) == 1 {
			if lit, ok := spec.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				values[spec.Names[0].Name] = unquote(t, lit)
			}
		}
		return true
	})
	var words []string
	ast.Inspect(parse(t, "vault.go"), func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if fn, ok := c.Fun.(*ast.SelectorExpr); !ok || fn.Sel.Name != "needsReauth" {
			return true
		}
		if reason, ok := c.Args[len(c.Args)-1].(*ast.SelectorExpr); ok && values[reason.Sel.Name] != "" {
			words = append(words, values[reason.Sel.Name])
		} else {
			t.Error("needsReauth is called with a reason that is no constant of the store")
		}
		return true
	})
	return words
}

func unquote(t *testing.T, lit *ast.BasicLit) string {
	t.Helper()
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
