package opa

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// Bounds of an argument-limits use.
const (
	maxLimits       = 8
	maxLimitValues  = 32
	maxArguments    = 256
	maxArgumentName = 128
	maxValueBytes   = 512
)

// argLimit is one limit of an argument-limits use: on argument, a kind
// (equals, oneOf or isOwner) and the values it allows (none for isOwner),
// each a string, a bool or a whole json.Number. list is whether the tool
// takes a list there.
type argLimit struct {
	argument string
	kind     string
	values   []any
	list     bool
}

// The kinds of a limit, as its key in the use's params.
const (
	limitEquals  = "equals"
	limitOneOf   = "oneOf"
	limitIsOwner = "isOwner"
)

var wholeNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,14})$`)

// parseLimits reads an argument-limits use's arguments and limits from its
// params, refusing anything it would not enforce exactly as written: a key
// given twice anywhere, a key spelled otherwise than declared, an argument
// listed twice or limited twice, a limit on an argument not in arguments,
// none or several kinds in a limit, and a value that is not a string, a
// whole number or a boolean.
func parseLimits(params json.RawMessage, raw map[string]json.RawMessage) ([]string, []argLimit, error) {
	if !keysOnce(params) {
		return nil, nil, errors.New("params name a key twice")
	}
	var arguments []string
	if json.Unmarshal(raw["arguments"], &arguments) != nil || len(arguments) == 0 || len(arguments) > maxArguments {
		return nil, nil, fmt.Errorf("parameter arguments must be a list of 1 to %d argument names", maxArguments)
	}
	for i, a := range arguments {
		if a == "" || len(a) > maxArgumentName {
			return nil, nil, fmt.Errorf("parameter arguments: %s is not an argument name", strconv.QuoteToASCII(a))
		}
		if slices.Contains(arguments[:i], a) {
			return nil, nil, fmt.Errorf("parameter arguments names %s twice", strconv.QuoteToASCII(a))
		}
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(raw["limits"], &items) != nil || len(items) == 0 || len(items) > maxLimits {
		return nil, nil, fmt.Errorf("parameter limits must be a list of 1 to %d limits", maxLimits)
	}
	limits := make([]argLimit, 0, len(items))
	for i, item := range items {
		l, err := parseLimit(item)
		if err != nil {
			return nil, nil, fmt.Errorf("limit %d: %w", i+1, err)
		}
		if !slices.Contains(arguments, l.argument) {
			return nil, nil, fmt.Errorf("limit %d: %s is not in arguments", i+1, strconv.QuoteToASCII(l.argument))
		}
		if slices.ContainsFunc(limits, func(o argLimit) bool { return o.argument == l.argument }) {
			return nil, nil, fmt.Errorf("limit %d: %s already has a limit; give it one", i+1, strconv.QuoteToASCII(l.argument))
		}
		limits = append(limits, l)
	}
	return arguments, limits, nil
}

func parseLimit(item map[string]json.RawMessage) (argLimit, error) {
	var l argLimit
	for _, k := range slices.Sorted(maps.Keys(item)) {
		if !slices.Contains([]string{"argument", limitEquals, limitOneOf, limitIsOwner, "list"}, k) {
			return l, fmt.Errorf("a limit has no key %s: it takes argument, one of equals, oneOf or isOwner, and list", strconv.QuoteToASCII(k))
		}
	}
	if json.Unmarshal(item["argument"], &l.argument) != nil || l.argument == "" {
		return l, errors.New("argument must be an argument's name")
	}
	if v, ok := item["list"]; ok && json.Unmarshal(v, &l.list) != nil {
		return l, errors.New("list must be true or false")
	}
	var kinds []string
	for _, k := range []string{limitEquals, limitOneOf, limitIsOwner} {
		if _, ok := item[k]; ok {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) != 1 {
		return l, fmt.Errorf("a limit on %s needs exactly one of equals, oneOf or isOwner", strconv.QuoteToASCII(l.argument))
	}
	l.kind = kinds[0]
	switch l.kind {
	case limitEquals:
		v, err := limitValue(item[limitEquals])
		if err != nil {
			return l, fmt.Errorf("equals of %s: %w", strconv.QuoteToASCII(l.argument), err)
		}
		l.values = []any{v}
	case limitOneOf:
		var raws []json.RawMessage
		if json.Unmarshal(item[limitOneOf], &raws) != nil || len(raws) == 0 || len(raws) > maxLimitValues {
			return l, fmt.Errorf("oneOf of %s must be a list of 1 to %d values", strconv.QuoteToASCII(l.argument), maxLimitValues)
		}
		for _, r := range raws {
			v, err := limitValue(r)
			if err != nil {
				return l, fmt.Errorf("oneOf of %s: %w", strconv.QuoteToASCII(l.argument), err)
			}
			if slices.Contains(l.values, v) {
				return l, fmt.Errorf("oneOf of %s names %s twice", strconv.QuoteToASCII(l.argument), valueText(v))
			}
			l.values = append(l.values, v)
		}
	case limitIsOwner:
		var b bool
		if json.Unmarshal(item[limitIsOwner], &b) != nil || !b {
			return l, errors.New("isOwner must be true")
		}
	}
	return l, nil
}

// limitValue is one value of a limit: a string of at most maxValueBytes, a
// boolean, or a whole number of at most 15 digits.
func limitValue(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errors.New("a value must be a string, a whole number, or true or false")
	}
	switch x := v.(type) {
	case string:
		if len(x) > maxValueBytes {
			return nil, fmt.Errorf("a value may be at most %d bytes", maxValueBytes)
		}
		return x, nil
	case bool:
		return x, nil
	case json.Number:
		if !wholeNumber.MatchString(x.String()) {
			return nil, errors.New("a number must be a whole number of at most 15 digits")
		}
		return x, nil
	}
	return nil, errors.New("a value must be a string, a whole number, or true or false")
}

// keysOnce reports whether no object in raw names a key twice.
func keysOnce(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() bool
	walk = func() bool {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				name, ok := k.(string)
				if err != nil || !ok || seen[name] {
					return false
				}
				seen[name] = true
				if !walk() {
					return false
				}
			}
			_, err = dec.Token()
			return err == nil
		case json.Delim('['):
			for dec.More() {
				if !walk() {
					return false
				}
			}
			_, err = dec.Token()
			return err == nil
		}
		return true
	}
	if !walk() {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

// knowsLimits says why the argument-limits use p cannot guard ut: the tool
// lists no input schema, its arguments are not exactly p.arguments, or a
// limited argument's listed type is not one the limit can be checked
// against (one string, whole number, number or boolean, or with list a
// list of one of them) or not the type of the limit's values. An unlisted
// tool is not compared.
func knowsLimits(p useParams, ut policy.UsedTool) error {
	if ut.Unlisted {
		return nil
	}
	if len(bytes.TrimSpace(ut.Schema)) == 0 {
		return fmt.Errorf("%s has no listed input schema to compare the limits with", ut.Tool)
	}
	var schema map[string]json.RawMessage
	var props map[string]json.RawMessage
	if json.Unmarshal(ut.Schema, &schema) != nil || json.Unmarshal(schema["properties"], &props) != nil && schema["properties"] != nil {
		return fmt.Errorf("%s: its listed input schema cannot be read", ut.Tool)
	}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		if !slices.Contains(p.arguments, name) {
			return fmt.Errorf("%s takes %s, which arguments does not name: list every argument the tool takes", ut.Tool, strconv.QuoteToASCII(name))
		}
	}
	for _, name := range p.arguments {
		if _, ok := props[name]; !ok {
			return fmt.Errorf("%s does not take %s, which arguments names", ut.Tool, strconv.QuoteToASCII(name))
		}
	}
	for _, l := range p.limits {
		if err := typeFits(l, props[l.argument]); err != nil {
			return fmt.Errorf("%s: the limit on %s: %w", ut.Tool, strconv.QuoteToASCII(l.argument), err)
		}
	}
	return nil
}

// typeFits says why limit l cannot be checked against an argument whose
// listed schema is prop.
func typeFits(l argLimit, prop json.RawMessage) error {
	typ, err := schemaType(prop)
	if err != nil {
		return err
	}
	if typ == "array" {
		if !l.list {
			return errors.New(`the tool takes a list there: add "list": true`)
		}
		var s map[string]json.RawMessage
		_ = json.Unmarshal(prop, &s)
		if typ, err = schemaType(s["items"]); err != nil {
			return fmt.Errorf("its items: %w", err)
		}
	} else if l.list {
		return errors.New(`the tool takes one value there, not a list: leave out "list"`)
	}
	if !slices.Contains([]string{"string", "integer", "number", "boolean"}, typ) {
		return fmt.Errorf("the tool's schema gives it type %s, which a limit cannot check", typ)
	}
	if l.kind == limitIsOwner && typ != "string" {
		return fmt.Errorf("isOwner needs text, and the tool's schema gives it type %s", typ)
	}
	for _, v := range l.values {
		var fits bool
		switch v.(type) {
		case string:
			fits = typ == "string"
		case bool:
			fits = typ == "boolean"
		case json.Number:
			fits = typ == "integer" || typ == "number"
		}
		if !fits {
			return fmt.Errorf("%s is not of type %s, which the tool takes there", valueText(v), typ)
		}
	}
	return nil
}

// schemaType is the one type a JSON schema names, exactly as "type".
func schemaType(raw json.RawMessage) (string, error) {
	var s map[string]json.RawMessage
	var typ string
	if json.Unmarshal(raw, &s) != nil || json.Unmarshal(s["type"], &typ) != nil || typ == "" {
		return "", errors.New("the tool's schema gives it no single type, so a value cannot be checked against it")
	}
	return typ, nil
}

// valueText is v as words show it: a string quoted with anything but
// printable ASCII escaped, so a lookalike or hidden character shows.
func valueText(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.QuoteToASCII(x)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

// limitWords is an argument-limits use's title and description: one
// sentence per limit, naming where the call goes by the noun nouns give the
// argument (the catalogue's destinations; nil in CheckJob, which needs only
// the title), else by the argument's name.
func limitWords(p useParams, nouns map[string]string) (string, string) {
	var desc strings.Builder
	for _, l := range p.limits {
		values := make([]string, len(l.values))
		for j, v := range l.values {
			values[j] = valueText(v)
		}
		arg := nameText(l.argument)
		noun, named := nouns[l.argument]
		switch {
		case l.kind == limitIsOwner && named:
			fmt.Fprintf(&desc, "Only to the job's owner as %s (%s).", noun, arg)
		case l.kind == limitIsOwner:
			fmt.Fprintf(&desc, "Only when %s is the job owner's verified email address.", arg)
		case named:
			fmt.Fprintf(&desc, "Only to %s %s (%s).", noun, orList(values), arg)
		default:
			fmt.Fprintf(&desc, "Only when %s is %s.", arg, orList(values))
		}
		if l.list {
			fmt.Fprintf(&desc, " %s is a list of at least one item, each of which must be so.", arg)
		}
		desc.WriteString(" ")
	}
	if free := freeWords(p, nouns); free != "" {
		fmt.Fprintf(&desc, "Any value is allowed for %s. ", free)
	}
	desc.WriteString("Values are compared exactly, letter case included. A call that leaves out a limited argument, " +
		"gives it another type, or passes an argument the tool did not take when this was approved is refused.")
	return "Limits on " + nameText(p.tool), desc.String()
}

// maxFreeNamed is how many free arguments without a noun the words name
// before saying how many more there are.
const maxFreeNamed = 16

// freeWords names the arguments of p no limit holds: each destination by its
// noun and name, all of them, then the others by name, at most maxFreeNamed
// and then how many more; "" when every argument is limited.
func freeWords(p useParams, nouns map[string]string) string {
	var named, plain []string
	for _, a := range slices.Sorted(slices.Values(p.arguments)) {
		if slices.ContainsFunc(p.limits, func(l argLimit) bool { return l.argument == a }) {
			continue
		}
		if noun, ok := nouns[a]; ok {
			named = append(named, fmt.Sprintf("%s (%s)", noun, nameText(a)))
		} else {
			plain = append(plain, nameText(a))
		}
	}
	if more := len(plain) - maxFreeNamed; more > 0 {
		plain = append(plain[:maxFreeNamed], fmt.Sprintf("%d other arguments", more))
	}
	return andList(append(named, plain...))
}

// nameText is an argument's name as words show it: as it is when it is
// printable ASCII without spaces or quotes, else quoted and escaped, so a
// name cannot hide or reorder the words around it.
func nameText(a string) string {
	for _, r := range a {
		if r <= ' ' || r > '~' || r == '"' {
			return strconv.QuoteToASCII(a)
		}
	}
	return a
}

// allowedValue is a value of the call l allows: its first value, or the
// owner's address, as a list for a list argument.
func (l argLimit) allowedValue(owner string) any {
	v := any(owner)
	if l.kind != limitIsOwner {
		v = l.values[0]
	}
	if l.list {
		return []any{v}
	}
	return v
}

// outsideValue is a value of the argument's type that l refuses; false
// when every value of the type is allowed.
func (l argLimit) outsideValue(owner string) (any, bool) {
	var v any
	if l.kind == limitIsOwner {
		v = "someone.else@example.com"
		if strings.EqualFold(owner, "someone.else@example.com") {
			v = "another.person@example.com"
		}
	} else {
		switch first := l.values[0].(type) {
		case string:
			s := "someone-else"
			for n := 2; slices.Contains(l.values, any(s)); n++ {
				s = fmt.Sprintf("someone-else-%d", n)
			}
			v = s
		case bool:
			if slices.Contains(l.values, any(!first)) {
				return nil, false
			}
			v = !first
		case json.Number:
			most, _ := first.Int64()
			for _, x := range l.values {
				if n, _ := x.(json.Number).Int64(); n > most {
					most = n
				}
			}
			v = json.Number(strconv.FormatInt(most+1, 10))
		}
	}
	if l.list {
		return []any{v}, true
	}
	return v, true
}

// limitExamples is the examples of an argument-limits use, given base, a
// call every use on the tool allows: base itself, then for each limit base
// with that argument outside it, or left out when no value is.
func limitExamples(p useParams, base map[string]any, owner string) []policy.Example {
	out := []policy.Example{example(fmt.Sprintf("A call of %s inside its limits", nameText(p.tool)), p.tool, base, false, 0)}
	for _, l := range p.limits {
		args := maps.Clone(base)
		if v, ok := l.outsideValue(owner); ok {
			args[l.argument] = v
			out = append(out, example(fmt.Sprintf("A call with %s outside its limit", nameText(l.argument)), p.tool, args, true, 0))
			continue
		}
		delete(args, l.argument)
		out = append(out, example(fmt.Sprintf("A call without %s", nameText(l.argument)), p.tool, args, true, 0))
	}
	return out
}
