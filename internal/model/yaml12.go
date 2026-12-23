package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	yaml "go.yaml.in/yaml/v3"
)

// YAMLToJSON reads a YAML document as YAML 1.2 and gives it as JSON, for
// files people write by hand (workflow.yaml, SKILL.md's front matter).
// YAML 1.1, which sigs.k8s.io/yaml follows, reads an unquoted n, y, yes,
// no, on or off as a boolean, also as a key: a rule's {tool: x, n: 1} would
// become {"false": 1, "tool": "x"}. Here keys are the text written, only
// true and false are booleans, and a date stays text. A key given twice is
// an error, as is anything that is not a single document.
func YAMLToJSON(b []byte) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		return []byte("null"), nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, errors.New("not a single YAML document")
	}
	v, err := plain(doc.Content[0], 0)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// maxYAMLDepth bounds nesting and alias following, so a crafted document
// (an alias bomb) cannot run away.
const maxYAMLDepth = 64

// plain is n as a value encoding/json writes. A mapping keeps its keys'
// order (orderedMap), so the JSON reads like the file.
func plain(n *yaml.Node, depth int) (any, error) {
	if depth > maxYAMLDepth {
		return nil, fmt.Errorf("line %d: nested too deep", n.Line)
	}
	switch n.Kind {
	case yaml.AliasNode:
		return plain(n.Alias, depth+1)
	case yaml.MappingNode:
		m := orderedMap{}
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("line %d: a key must be plain text", k.Line)
			}
			if seen[k.Value] {
				return nil, fmt.Errorf("line %d: key %q is given twice", k.Line, k.Value)
			}
			seen[k.Value] = true
			val, err := plain(v, depth+1)
			if err != nil {
				return nil, err
			}
			m = append(m, pair{k.Value, val})
		}
		return m, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := plain(c, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!null":
			return nil, nil
		case "!!bool":
			return strconv.ParseBool(n.Value)
		case "!!int", "!!float":
			// The number as written, so 1 stays 1 and 1.0 stays 1.0; one
			// JSON cannot hold (0x1F, .inf) is an error.
			if !json.Valid([]byte(n.Value)) {
				return nil, fmt.Errorf("line %d: %q is not a number JSON can hold", n.Line, n.Value)
			}
			return json.Number(n.Value), nil
		default:
			return n.Value, nil
		}
	}
	return nil, fmt.Errorf("line %d: unexpected YAML", n.Line)
}

type pair struct {
	k string
	v any
}

// orderedMap is a JSON object in the order its keys were written.
type orderedMap []pair

func (m orderedMap) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range m {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(p.k)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(p.v)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
