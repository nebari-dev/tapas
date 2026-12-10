package store_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// An approved job-connectors plan is the owner's own write in the browser,
// which takes the MadeBy mark off; a plan with a proposing agent sets the
// mark to that agent when it changes what the job runs, and otherwise
// keeps the stored mark (Q75), so approval neither lifts an agent's limits
// from the job's runs nor moves one agent's code under another's. A later
// change by the owner to what the job runs takes it off as before.
func TestMadeByKeptThroughGrant(t *testing.T) {
	t.Parallel()
	owner := model.Actor{Person: "alice"}                           // in the browser
	agent := model.Actor{Person: "alice", Token: "t1", Agent: "pi"} // the agent's token
	command := func(j *model.Job) error { j.Spec.Source.Path = "other.ipynb"; return nil }
	rename := func(j *model.Job) error { j.Spec.DisplayName = "Nightly"; return nil }
	tests := []struct {
		name string
		// made is who creates the job; write is how the grant is stored:
		// "grant" (Jobs.Grant by the owner in the browser, after made
		// creates the job) or "create" (made's CreateWith with the grant).
		made     model.Actor
		write    string
		fn       func(*model.Job) error
		proposer string
		want     string
	}{
		{"an agent's connectors-only grant leaves a person-made job unmarked", owner, "grant", nil, "pi", ""},
		{"an owner grant proposed by an agent sets its mark with a change to what runs", owner, "grant", command, "pi", "pi"},
		{"an owner grant proposed by an agent keeps that agent's mark", agent, "grant", command, "pi", "pi"},
		{"another agent's connectors-only grant keeps the maker's mark", agent, "grant", nil, "otto", "pi"},
		{"another agent's grant that changes what runs sets that agent's mark", agent, "grant", command, "otto", "otto"},
		{"another agent's grant that only renames the job keeps the maker's mark", agent, "grant", rename, "otto", "pi"},
		{"an owner create with an agent's grant sets its mark", owner, "create", nil, "pi", "pi"},
		{"an owner grant with no proposer and no change keeps the mark", agent, "grant", nil, "", "pi"},
		{"an owner grant with no proposer and a change to what runs takes the mark off", agent, "grant", command, "", ""},
		{"an owner create with no proposer leaves no mark", owner, "create", nil, "", ""},
		{"an agent create with no proposer marks it with the agent", agent, "create", nil, "", "pi"},
		{"an agent create with another agent's grant marks it with the proposer", agent, "create", nil, "otto", "otto"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			var got model.Job
			var err error
			switch tt.write {
			case "create":
				in := newJob("alice", "nightly")
				c := grantOf(in, tt.proposer)
				got, err = s.Jobs().CreateWith(ctx, tt.made, in, store.JobExtras{Connectors: &c})
			case "grant":
				j, cerr := s.Jobs().Create(ctx, tt.made, newJob("alice", "nightly"))
				if cerr != nil {
					t.Fatal(cerr)
				}
				got, err = s.Jobs().Grant(ctx, owner, j.ID, j.Version, grantOf(&j, tt.proposer), tt.fn)
			}
			if err != nil || got.MadeBy != tt.want {
				t.Fatalf("MadeBy = %q, %v; want %q", got.MadeBy, err, tt.want)
			}
			if stored, _ := s.Jobs().Get(ctx, got.ID); stored.MadeBy != tt.want {
				t.Fatalf("stored MadeBy = %q, want %q", stored.MadeBy, tt.want)
			}
		})
	}
}

// After an agent's grant, the owner's own change in the browser to what the
// job runs takes the mark off as it does without a grant; a change to
// something else, or a write with a token, keeps it.
func TestMadeByAfterGrantFollowsTheExistingRule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		actor model.Actor
		fn    func(*model.Job)
		want  string
	}{
		{"the owner changes what runs in the browser", model.Actor{Person: "alice"}, func(j *model.Job) { j.Spec.Source.Path = "other.ipynb" }, ""},
		{"the owner renames the job in the browser", model.Actor{Person: "alice"}, func(j *model.Job) { j.Spec.DisplayName = "Nightly" }, "pi"},
		{"the owner changes what runs with a personal token", model.Actor{Person: "alice", Token: "t2"}, func(j *model.Job) { j.Spec.Source.Path = "other.ipynb" }, "pi"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			in := newJob("alice", "nightly")
			c := grantOf(in, "pi")
			j, err := s.Jobs().CreateWith(ctx, alice, in, store.JobExtras{Connectors: &c})
			if err != nil || j.MadeBy != "pi" {
				t.Fatalf("CreateWith = %q, %v", j.MadeBy, err)
			}
			got, err := s.Jobs().UpdateSpec(ctx, tt.actor, j.ID, j.Version, func(job *model.Job) error { tt.fn(job); return nil })
			if err != nil || got.MadeBy != tt.want {
				t.Fatalf("MadeBy = %q, %v; want %q", got.MadeBy, err, tt.want)
			}
			if got.Connectors == nil {
				t.Fatal("UpdateSpec dropped the connectors")
			}
		})
	}
}
