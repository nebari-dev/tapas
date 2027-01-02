package reasons

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// codeConstants returns every constant of type Code declared in this
// package's source, so a new code cannot be added without a catalog entry.
func codeConstants(t *testing.T) []Code {
	t.Helper()
	pkgs, err := parser.ParseDir(token.NewFileSet(), ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []Code
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.CONST {
					continue
				}
				for _, sp := range g.Specs {
					vs := sp.(*ast.ValueSpec)
					if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Code" {
						continue
					}
					for i := range vs.Names {
						lit := vs.Values[i].(*ast.BasicLit)
						out = append(out, Code(strings.Trim(lit.Value, `"`)))
					}
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("no Code constants found")
	}
	return out
}

func TestEveryCodeHasACatalogEntry(t *testing.T) {
	for _, code := range codeConstants(t) {
		if _, ok := Lookup(code); !ok {
			t.Errorf("%s missing from catalog", code)
		}
	}
}

func TestCatalogEntriesHaveCopy(t *testing.T) {
	for _, r := range All() {
		if r.Title == "" || r.What == "" || r.Todo == "" {
			t.Errorf("%s has empty copy: %+v", r.Code, r)
		}
		if r.Blamed == "" {
			t.Errorf("%s has no blamed party", r.Code)
		}
	}
}

func TestCatalogCopyHasNoDashes(t *testing.T) {
	for _, r := range All() {
		for _, s := range []string{r.Title, r.What, r.Todo, r.Blame, r.Who} {
			if strings.ContainsAny(s, "\u2014\u2013") {
				t.Errorf("%s contains an em or en dash: %q", r.Code, s)
			}
		}
	}
}

func TestLookupUnknown(t *testing.T) {
	if _, ok := Lookup(Code("Nope")); ok {
		t.Error("unknown code found")
	}
}

func TestAllHasNoDuplicates(t *testing.T) {
	seen := map[Code]bool{}
	for _, r := range All() {
		if seen[r.Code] {
			t.Errorf("duplicate %s", r.Code)
		}
		seen[r.Code] = true
	}
}

// The buttons the app status page offers. Copy that tells the user to press
// a button must name one of these, or the advice cannot be followed.
var uiActions = []string{"Open", "Start", "Stop", "Restart", "Delete"}

func TestTodoNamesOnlyButtonsThatExist(t *testing.T) {
	press := regexp.MustCompile(`\bpress (\w+)`)
	for _, r := range All() {
		for _, m := range press.FindAllStringSubmatch(r.Todo, -1) {
			if !slices.Contains(uiActions, m[1]) {
				t.Errorf("%s says %q but the page has no %s button", r.Code, m[0], m[1])
			}
		}
	}
	for _, code := range []Code{AppCrashed, OutOfMemory} {
		r, _ := Lookup(code)
		if !strings.Contains(r.Todo, "press Restart") {
			t.Errorf("%s todo does not point at Restart: %q", code, r.Todo)
		}
	}
}

func TestNetworkPolicyNotEnforcedWho(t *testing.T) {
	r, _ := Lookup(NetworkPolicyNotEnforced)
	if r.Who != "A cluster admin can enable a network plugin that enforces NetworkPolicy." {
		t.Errorf("Who = %q", r.Who)
	}
}

// A run of a job whose connector call Tapas refused fails with one of these
// reasons, and the owner's failure notice is their copy: the link to
// reconnect is only in the todo (Q26).
func TestJobConnectorReasonsHaveCopy(t *testing.T) {
	tests := []struct {
		code     Code
		todoHas  string
		blamedBy Party
	}{
		{code: ConnectorCallRefused, blamedBy: PartyUser},
		{code: ConnectorNotConnected, todoHas: "/settings/connections", blamedBy: PartyUser},
		{code: OwnerSignInNeeded, todoHas: "sign in", blamedBy: PartyUser},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			r, ok := Lookup(tt.code)
			if !ok {
				t.Fatalf("%s missing from catalog", tt.code)
			}
			if r.Title == "" || r.What == "" || r.Todo == "" || r.Blame == "" || r.Who == "" {
				t.Errorf("empty copy: %+v", r)
			}
			if r.Blamed != tt.blamedBy {
				t.Errorf("Blamed = %s, want %s", r.Blamed, tt.blamedBy)
			}
			if !strings.Contains(r.Todo, tt.todoHas) {
				t.Errorf("Todo %q lacks %q", r.Todo, tt.todoHas)
			}
		})
	}
}

// Each cause of a refused job call has a message that names the tool, and
// those that carry a rule's reason or a connector show it too.
func TestJobCallRefusalMessagesNameTheirArguments(t *testing.T) {
	tests := []struct {
		code MessageCode
		args []any
	}{
		{MsgJobCallNotListed, []any{"gmail__send_message"}},
		{MsgJobCallGrantJobChanged, []any{"gmail__send_message"}},
		{MsgJobCallGrantToolModeChanged, []any{"gmail__send_message"}},
		{MsgJobCallGrantOwnerEmailChanged, []any{"gmail__send_message"}},
		{MsgJobCallGrantEnded, []any{"gmail__send_message", "31 Jan 2027, 18:00 UTC"}},
		{MsgJobCallDeniedByJobRule, []any{"gmail__send_message", "mail goes only to the owner"}},
		{MsgJobCallDeniedByOrgRule, []any{"gmail__send_message", "no mail on weekends"}},
		{MsgJobCallNeedsApproval, []any{"gmail__send_message", "mail outside the company needs approval"}},
		{MsgJobCallDeniedByJobRuleNoReason, []any{"gmail__send_message"}},
		{MsgJobCallDeniedByOrgRuleNoReason, []any{"gmail__send_message"}},
		{MsgJobCallNeedsApprovalNoReason, []any{"gmail__send_message"}},
		{MsgJobCallToolUnavailable, []any{"gmail__send_message"}},
		{MsgJobCallConnectorChanged, []any{"gmail__send_message"}},
		{MsgJobCallNotConnected, []any{"gmail__send_message", "Gmail", "https://tapas.example.org/settings/connections"}},
		{MsgJobCallSignInNeeded, []any{"gmail__send_message"}},
	}
	seen := map[string]MessageCode{}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			got := Msg(tt.code, tt.args...)
			if got == Msg(MsgInvalidRequest) {
				t.Fatalf("%s is not in the catalog", tt.code)
			}
			if strings.Contains(got, "%!") {
				t.Errorf("text %q does not take %d arguments", got, len(tt.args))
			}
			for _, a := range tt.args {
				if !strings.Contains(got, a.(string)) {
					t.Errorf("text %q lacks argument %q", got, a)
				}
			}
			if other, ok := seen[got]; ok {
				t.Errorf("same text as %s: %q", other, got)
			}
			seen[got] = tt.code
		})
	}
}

// Each refusal of a job-connectors proposal, and each summary of its plan,
// is in the catalog and shows every argument it is given.
func TestJobPlanMessagesTakeTheirArguments(t *testing.T) {
	tests := []struct {
		code MessageCode
		args []any
	}{
		{MsgJobPlanUnsupported, nil},
		{MsgJobPlansOff, nil},
		{MsgJobPlanTokenRefused, nil},
		{MsgJobPlanOwnerOnly, nil},
		{MsgJobPlanBodyInvalid, nil},
		{MsgJobPlanBodyMissing, nil},
		{MsgJobPlanBodyNotJSON, nil},
		{MsgJobPlanBodyTwice, nil},
		{MsgJobPlanBodyField, []any{"schedule"}},
		{MsgJobPlanRuleField, []any{"description"}},
		{MsgJobPlanBodyJobNotObject, nil},
		{MsgJobPlanWords, []any{500}},
		{MsgJobPlanNoCalls, nil},
		{MsgJobPlanTooManyCalls, []any{16}},
		{MsgJobPlanTooManyRules, []any{16}},
		{MsgJobPlanCallTwice, []any{"github__create_branch"}},
		{MsgJobPlanUntilPassed, nil},
		{MsgJobPlanFramesTool, []any{"frames__list_frames"}},
		{MsgJobPlanCallRefused, []any{"github__create_branch", "No such tool."}},
		{MsgJobPlanRulesRefused, []any{"rule 1: no job rule template \"x\""}},
		{MsgJobPlanExampleDenied, []any{"Mail to the job's owner", "gmail__send_message", "no mail on weekends"}},
		{MsgJobPlanExampleHeld, []any{"Mail to the job's owner", "gmail__send_message", "sends need a person"}},
		{MsgJobPlanExampleHeldNoReason, []any{"Mail to the job's owner", "gmail__send_message"}},
		{MsgJobPlanExampleDeniedOnDemand, []any{"Mail to the job's owner", "gmail__send_message", "no mail on weekends"}},
		{MsgJobPlanExampleHeldOnDemand, []any{"Mail to the job's owner", "gmail__send_message", "sends need a person"}},
		{MsgJobPlanExampleHeldOnDemandNoReason, []any{"Mail to the job's owner", "gmail__send_message"}},
		{MsgActionJobCreate, []any{"nightly"}},
		{MsgActionJobChange, []any{"nightly"}},
		{MsgJobPlanTargetName, []any{"nightly", "nightly-sync"}},
		{MsgJobPlanAgentAPIToken, []any{"lab"}},
	}
	seen := map[string]MessageCode{}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			got := Msg(tt.code, tt.args...)
			if got == Msg(MsgInvalidRequest) {
				t.Fatalf("%s is not in the catalog", tt.code)
			}
			if strings.Contains(got, "%!") || len(tt.args) == 0 && strings.Contains(got, "%") {
				t.Errorf("text %q does not take %d arguments", got, len(tt.args))
			}
			for _, a := range tt.args {
				if !strings.Contains(got, fmt.Sprint(a)) {
					t.Errorf("text %q lacks argument %v", got, a)
				}
			}
			if other, ok := seen[got]; ok {
				t.Errorf("same text as %s: %q", other, got)
			}
			seen[got] = tt.code
		})
	}
}

// Each refusal of removing a job's call list, and of a run with other
// values of a job that has one, is in the catalog, with words of its own.
func TestJobConnectorsRemovalMessagesAreInTheCatalog(t *testing.T) {
	seen := map[string]MessageCode{}
	for _, code := range []MessageCode{MsgJobConnectorsSessionOnly, MsgJobConnectorsOwnerOnly, MsgJobRunValuesOwnerSession} {
		got := Msg(code)
		if got == Msg(MsgInvalidRequest) || strings.Contains(got, "%") {
			t.Errorf("%s: %q is not its own text", code, got)
		}
		if other, ok := seen[got]; ok {
			t.Errorf("%s has the same text as %s: %q", code, other, got)
		}
		seen[got] = code
	}
}
