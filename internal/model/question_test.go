package model

import (
	"strings"
	"testing"
)

func TestAQuestionIsOneLineOfVisibleTextWithBoundedParts(t *testing.T) {
	ok := Question{Text: "What is your view on the release date?", Context: "Alice and Bob disagree.\nTwo lines are fine here.", Choices: []string{"Friday", "Monday"}, Key: "talk:view:bob"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a good question: %v", err)
	}
	for name, change := range map[string]func(*Question){
		"no text":                func(q *Question) { q.Text = "" },
		"text too long":          func(q *Question) { q.Text = strings.Repeat("a", MaxQuestionText+1) },
		"text over two lines":    func(q *Question) { q.Text = "one\ntwo" },
		"hidden text":            func(q *Question) { q.Text = "pick ‮A" },
		"context too long":       func(q *Question) { q.Context = strings.Repeat("a", MaxQuestionContext+1) },
		"hidden context":         func(q *Question) { q.Context = "zero​width" },
		"too many choices":       func(q *Question) { q.Choices = make([]string, MaxQuestionChoices+1) },
		"an empty choice":        func(q *Question) { q.Choices = []string{"yes", ""} },
		"a choice too long":      func(q *Question) { q.Choices = []string{strings.Repeat("a", MaxQuestionChoice+1)} },
		"a choice of two lines":  func(q *Question) { q.Choices = []string{"yes\nno"} },
		"a choice given twice":   func(q *Question) { q.Choices = []string{"yes", "yes"} },
		"key too long":           func(q *Question) { q.Key = strings.Repeat("k", MaxQuestionKey+1) },
		"key with a line break":  func(q *Question) { q.Key = "a\nb" },
		"key with hidden text":   func(q *Question) { q.Key = "a⁦b" },
		"text of spaces only":    func(q *Question) { q.Text = "   " },
		"choice of spaces only":  func(q *Question) { q.Choices = []string{"  "} },
		"context with a control": func(q *Question) { q.Context = "bell\a" },
	} {
		t.Run(name, func(t *testing.T) {
			q := ok
			q.Choices = append([]string(nil), ok.Choices...)
			change(&q)
			if q.Validate() == nil {
				t.Errorf("%+v passed", q)
			}
		})
	}
}

func TestAnAnswerIsBoundedVisibleText(t *testing.T) {
	for _, a := range []string{"Friday works.", "Two\nlines\twith a tab."} {
		if err := ValidAnswer(a); err != nil {
			t.Errorf("%q: %v", a, err)
		}
	}
	for _, a := range []string{"", "  \n ", strings.Repeat("a", MaxAnswer+1), "hidden‮text", "bell\a"} {
		if ValidAnswer(a) == nil {
			t.Errorf("%q passed", a)
		}
	}
}
