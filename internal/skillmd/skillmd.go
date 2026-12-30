// Package skillmd reads the front matter of SKILL.md, the open skill format
// (agentskills.io): a skill's name and description, as every reader of a
// skill in Tapas (workflows, Knowledge) checks them.
package skillmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nebari-dev/javo/internal/model"
)

// MaxDescription is the longest description, in characters.
const MaxDescription = 1024

// Front is SKILL.md's front matter as Tapas reads it: the name and
// description, and the format's metadata map, each value as JSON. Other
// fields of the format (license, compatibility, allowed-tools) are allowed
// and not read.
type Front struct {
	Name, Description string
	Metadata          map[string]json.RawMessage
}

// Parse reads b's front matter. A key given twice is refused, and keys match
// exactly: another reader of SKILL.md must not see another name than Tapas
// does. The name is 1 to 64 lowercase letters, digits and single hyphens;
// the description 1 to MaxDescription characters of visible text.
func Parse(b []byte) (Front, error) {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(b, []byte("---\n"))
	if !ok {
		return Front{}, errors.New("starts with front matter between --- lines")
	}
	head, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		head, ok = bytes.CutSuffix(rest, []byte("\n---"))
	}
	if !ok {
		return Front{}, errors.New("front matter has no closing --- line")
	}
	j, err := model.YAMLToJSON(head)
	if err != nil {
		return Front{}, fmt.Errorf("front matter: %w", err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(j, &keys); err != nil {
		return Front{}, fmt.Errorf("front matter: %w", err)
	}
	var f Front
	for k, dst := range map[string]*string{"name": &f.Name, "description": &f.Description} {
		if raw, ok := keys[k]; ok && json.Unmarshal(raw, dst) != nil {
			return Front{}, fmt.Errorf("front matter: %s must be text", k)
		}
	}
	if !model.ValidWorkflowName(f.Name) {
		return Front{}, fmt.Errorf("name %q must be 1 to 64 lowercase letters, digits and single hyphens, not starting or ending with one", f.Name)
	}
	if f.Description == "" || len([]rune(f.Description)) > MaxDescription {
		return Front{}, errors.New("description must be 1 to 1024 characters")
	}
	if !model.VisibleText(f.Description) {
		return Front{}, errors.New("description must be visible text: no control, format, bidirectional or private-use characters")
	}
	if raw, ok := keys["metadata"]; ok && json.Unmarshal(raw, &f.Metadata) != nil {
		return Front{}, errors.New("front matter: metadata must be a map")
	}
	return f, nil
}
