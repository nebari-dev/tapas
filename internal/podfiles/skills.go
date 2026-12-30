package podfiles

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nebari-dev/javo/internal/workload"
)

// SkillsEnv carries the operator's skills (ai.agent.skills) to the copy
// step: a JSON object of SKILL.md texts by skill name, in standard base64.
const SkillsEnv = "TAPAS_SKILLS"

// AddSkills has s's copy step write skills over the shipped ones
// (WriteSkills). Without any, s stays as it is.
func AddSkills(s *workload.Spec, skills map[string]string) {
	if len(skills) == 0 {
		return
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false) // six bytes for a "<"; config.maxSkills counts on at most two
	_ = enc.Encode(skills)
	for i := range s.Steps {
		if s.Steps[i].Name == CopyContainer {
			s.Steps[i].SetEnv(workload.Env{Name: SkillsEnv, Value: base64.StdEncoding.EncodeToString(text.Bytes())})
		}
	}
}

// WriteSkills writes the skills of encoded ($TAPAS_SKILLS) into the pod
// files at to: each a skills/NAME/SKILL.md, in place of a shipped one and
// beside its other files. An empty text removes the shipped skill.
func WriteSkills(encoded, to string) error {
	if encoded == "" {
		return nil
	}
	text, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("%s: %w", SkillsEnv, err)
	}
	var skills map[string]string
	if err := json.Unmarshal(text, &skills); err != nil {
		return fmt.Errorf("%s: %w", SkillsEnv, err)
	}
	for name, skill := range skills {
		if clean := filepath.Clean(name); clean == "." || !filepath.IsLocal(name) {
			return fmt.Errorf("%s: %q is not a skill's name", SkillsEnv, name)
		}
		dir := filepath.Join(to, "skills", name)
		if skill == "" {
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o644); err != nil {
			return err
		}
	}
	return nil
}
