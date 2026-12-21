package broker

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/model"
)

// askedNames are the arguments a call's summary keeps, in the order it
// shows them: the ones that say what a call is about (who a mail goes to
// and its subject, which repository, pull request or search). Every other
// argument (a body, a file, an attachment, anything unknown) is left out,
// so a summary never holds what a call sends or a credential a script put
// in an argument of its own.
var askedNames = []string{
	"to", "cc", "bcc", "subject", "title",
	"owner", "repo", "pullNumber", "pull_number", "issue_number", "issueNumber",
	"state", "query", "q", "labels", "branch", "ref", "path", "since", "sort", "order", "method",
	"perPage", "per_page", "page", "maxResults",
}

// Bounds of a summary.
const (
	maxAsked      = 8
	maxAskedRunes = 100
)

// askedOf is the summary of a call's arguments: each of askedNames it
// has, as one line of at most maxAskedRunes; a list as its items joined,
// an object left out. Arguments that are not a JSON object have none.
func askedOf(args json.RawMessage) []model.Asked {
	var obj map[string]json.RawMessage
	if json.Unmarshal(args, &obj) != nil {
		return nil
	}
	var out []model.Asked
	for _, name := range askedNames {
		v, ok := valueText(obj[name])
		if !ok || len(out) == maxAsked {
			continue
		}
		out = append(out, model.Asked{Name: name, Value: v})
	}
	return out
}

// valueText is a scalar, or a list of scalars, as one short line.
func valueText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var items []string
		for _, item := range list {
			if s, ok := scalarText(item); ok {
				items = append(items, s)
			}
		}
		if len(items) == 0 {
			return "", false
		}
		return cut(strings.Join(items, ", ")), true
	}
	s, ok := scalarText(raw)
	return cut(s), ok && s != ""
}

func scalarText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "", false
	}
	switch v.(type) {
	case float64, bool:
		return string(raw), true
	}
	return "", false
}

// cut is s on one line, at most maxAskedRunes.
func cut(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxAskedRunes {
		return s
	}
	return string([]rune(s)[:maxAskedRunes-1]) + "…"
}
