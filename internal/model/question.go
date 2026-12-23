package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Question is one question a job's run asked a person on the platform:
// what it asks, in plain words, with optional choices, a due date and a
// short context, and how the person answered. The person sees it on their
// Activity page; the run sees only its own questions and their answers,
// never anything else about the person.
type Question struct {
	ID    string
	JobID string
	// RunID is the run that asked; "" when the request named none.
	RunID string
	// Owner is the job's owner, and Person the person asked: both names
	// (Person.Name).
	Owner  string
	Person string
	// AskedAs is how the run named the person: "owner", or the username
	// it gave. The run is shown this, never the person's record.
	AskedAs string
	Text    string
	Context string
	Choices []string
	// Key is the run's own correlation key, given back with the answer.
	Key   string
	DueAt time.Time // zero: no due date
	State string
	// Answer is the person's answer, as they wrote or picked it: text a
	// person typed, which the workflow treats as untrusted input.
	Answer     string
	AnsweredAt time.Time // when it was answered, declined, overdue or withdrawn
	// WokeRun is the run its answer started (the workflow's answer
	// trigger); "" when it started none.
	WokeRun   string
	CreatedAt time.Time
}

// A question's states: open until the person answers or declines it, its
// due date passes (overdue) or its job is deleted (withdrawn).
const (
	QuestionOpen      = "open"
	QuestionAnswered  = "answered"
	QuestionDeclined  = "declined"
	QuestionOverdue   = "overdue"
	QuestionWithdrawn = "withdrawn"
)

// The inputs a run an answer started is given, when its workflow declares
// them (as JAVO_PARAM_KEY, JAVO_PARAM_ANSWER and JAVO_PARAM_STATUS): the
// question's key, the answer ("" when declined or overdue), and how the
// question ended (answered, declined or overdue).
const (
	AnswerInputKey    = "key"
	AnswerInputAnswer = "answer"
	AnswerInputStatus = "status"
)

// AskOwner is how a run names its job's owner when it asks them.
const AskOwner = "owner"

// The bounds of a question and its answer, in characters.
const (
	MaxQuestionText    = 500
	MaxQuestionContext = 2000
	MaxQuestionChoices = 8
	MaxQuestionChoice  = 100
	MaxQuestionKey     = 200
	MaxAnswer          = 2000
)

// Validate checks what the run wrote: the text one line of visible text,
// the context visible text (line breaks allowed), each choice one line
// once, and the key one line, each within its bound.
func (q *Question) Validate() error {
	var v validator
	v.line("text", q.Text, MaxQuestionText, true)
	v.maxLen("context", q.Context, MaxQuestionContext)
	v.visible("context", q.Context)
	v.maxItems("choices", len(q.Choices), MaxQuestionChoices)
	for i, c := range q.Choices {
		v.line(indexed("choices", i), c, MaxQuestionChoice, true)
		if slices.Index(q.Choices, c) != i {
			v.add(indexed("choices", i), fmt.Sprintf("choice %q is listed more than once", c))
		}
	}
	v.line("key", q.Key, MaxQuestionKey, false)
	return v.err()
}

// line checks one line of visible text of at most n characters, and with
// required not blank.
func (v *validator) line(field, s string, n int, required bool) {
	switch {
	case required && strings.TrimSpace(s) == "":
		v.add(field, "is required")
	case strings.ContainsAny(s, "\n\r"):
		v.add(field, "must be one line")
	}
	v.maxLen(field, s, n)
	v.visible(field, s)
}

// ValidAnswer checks a person's answer: visible text (line breaks and tabs
// allowed), not blank, of at most MaxAnswer characters.
func ValidAnswer(s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return errors.New("an answer is required")
	case charLen(s) > MaxAnswer:
		return fmt.Errorf("an answer is at most %d characters", MaxAnswer)
	case !VisibleText(s):
		return errors.New("an answer must be visible text")
	}
	return nil
}
