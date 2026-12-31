package actions

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// maxCallText is the most characters the laid out arguments of a call may
// take. Each value repeats where it is, so a deep and wide object could take
// far more than its own size.
const maxCallText = 1 << 20

// CallChanges is the arguments of a ConnectorCall as one change per value,
// in their order: Field is where the value is (guests › #1 › email) and To
// the value whole, a text as it is and a number as it was written. One with
// nothing to show says so in its Field, in brackets, as does a text that
// reads as a number, a yes or no or nothing: private (text). A name that
// could read as anything else than a name is in quotes (plainName). It is the same for every tool, and false when
// args is not one object or would be too large to show.
func CallChanges(args string) ([]Change, bool) {
	l := &layout{dec: json.NewDecoder(strings.NewReader(args)), out: []Change{}}
	l.dec.UseNumber()
	if strings.TrimSpace(args) == "" {
		return l.out, true
	}
	if t, err := l.dec.Token(); err != nil || t != json.Delim('{') || !l.fields() {
		return nil, false
	}
	_, err := l.dec.Token()
	return l.out, err == io.EOF
}

// layout lays out what dec reads; at is where it is.
type layout struct {
	dec  *json.Decoder
	at   []string
	out  []Change
	size int
}

// fields lays out the rest of an object.
func (l *layout) fields() bool {
	for l.dec.More() {
		t, err := l.dec.Token()
		name, ok := t.(string)
		if err != nil || !ok || !l.value(named(name)) {
			return false
		}
	}
	_, err := l.dec.Token() // the closing brace
	return err == nil
}

// items lays out the rest of a list.
func (l *layout) items() bool {
	for n := 1; l.dec.More(); n++ {
		if !l.value("#" + strconv.Itoa(n)) {
			return false
		}
	}
	_, err := l.dec.Token() // the closing bracket
	return err == nil
}

// value lays out the next value, which is at name.
func (l *layout) value(name string) bool {
	l.at = append(l.at, name)
	defer func() { l.at = l.at[:len(l.at)-1] }()
	t, err := l.dec.Token()
	if err != nil {
		return false
	}
	switch v := t.(type) {
	case json.Delim:
		list := v == '['
		if l.dec.More() {
			if list {
				return l.items()
			}
			return l.fields()
		}
		if _, err := l.dec.Token(); err != nil {
			return false
		}
		if list {
			return l.add(" (empty list)", "")
		}
		return l.add(" (nothing in it)", "")
	case string:
		if v == "" {
			return l.add(" (empty text)", "")
		}
		if readsAsValue(v) {
			return l.add(" (text)", v)
		}
		return l.add("", v)
	case json.Number:
		return l.add("", v.String())
	case bool:
		return l.add("", strconv.FormatBool(v))
	}
	return l.add(" (no value)", "")
}

// add adds the value to, with note after where it is.
func (l *layout) add(note, to string) bool {
	c := Change{Field: strings.Join(l.at, " › ") + note, To: to}
	l.size += len(c.Field) + len(c.To)
	l.out = append(l.out, c)
	return l.size <= maxCallText
}

// readsAsValue reports whether the text s, shown, reads as a value that is
// no text: a number, true, false or null.
func readsAsValue(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	_, err := strconv.ParseFloat(s, 64)
	return err == nil || errors.Is(err, strconv.ErrRange) || s == "true" || s == "false" || s == "null"
}

// named is a field's name, in quotes unless it is plain.
func named(name string) string {
	if plainName(name) {
		return name
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

// plainName reports whether name can only read as a name: letters, digits,
// single spaces inside it, and _ - . and $. Its letters are all of one
// script, so none is there for how it looks beside the others (a Cyrillic o
// among Latin letters); Japanese mixes its own. Letters that only modify
// others, some of which look like a colon, are not plain.
func plainName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name || strings.Contains(name, "  ") {
		return false
	}
	var script string
	for _, r := range name {
		if r == ' ' || strings.ContainsRune("_-.$", r) || unicode.Is(unicode.Nd, r) {
			continue
		}
		if !unicode.In(r, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Lo) {
			return false
		}
		s := scriptOf(r)
		if s == "" || script != "" && s != script || s == "Latin" && unicode.Is(unicode.Lo, r) {
			return false
		}
		script = s
	}
	return true
}

// scriptOf is the script r is written in, Japanese's three as one with
// Chinese's; "" for a letter of none, such as a mathematical bold one.
func scriptOf(r rune) string {
	if r <= unicode.MaxASCII {
		return "Latin"
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		return "Han"
	}
	for name, table := range unicode.Scripts {
		if name != "Common" && name != "Inherited" && unicode.Is(table, r) {
			return name
		}
	}
	return ""
}
