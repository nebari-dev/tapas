package opa

import "github.com/open-policy-agent/opa/v1/ast"

// SetDescribeRuleHook sets a function that runs first as each rule is
// written up, and restores the last one when the test ends.
func SetDescribeRuleHook(cleanup func(func()), hook func(title string)) {
	old := describeRuleHook
	describeRuleHook = func(r *ast.Rule) {
		if a := ruleAnnotation(r); a != nil {
			hook(a.Title)
		}
	}
	cleanup(func() { describeRuleHook = old })
}

// NewJobRulesFrom is NewJobRules over files (name to Rego) in place of the
// embedded templates.
func NewJobRulesFrom(c JobConfig, files map[string]string) (*JobRules, error) {
	return newJobRules(c, files)
}

// JobTemplateSources is the embedded templates, test files left out.
func JobTemplateSources(t interface{ Fatal(...any) }) map[string]string {
	files, err := embeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	return files
}
