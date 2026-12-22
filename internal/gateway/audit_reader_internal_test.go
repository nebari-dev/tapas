package gateway

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

// What a replica keeps after one more answer: nothing that has expired, and
// never more than maxAdmissions people.
func TestAuditAdmissionsKept(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	person := func(i int) string { return fmt.Sprintf("p%04d", i) }
	full := func() map[string]admission { // p0000 is the oldest
		m := map[string]admission{}
		for i := range maxAdmissions {
			m[person(i)] = admission{admitted: true, at: now.Add(time.Duration(i-maxAdmissions) * time.Millisecond)}
		}
		return m
	}
	fullLess := func(gone string) map[string]admission { m := full(); delete(m, gone); return m }
	for _, tc := range []struct {
		name    string
		before  map[string]admission
		person  string
		without []string // the people of before who are gone after
	}{
		{"the first", nil, "ada", nil},
		{"beside others", map[string]admission{"bob": {at: now.Add(-admissionTTL + 1)}}, "ada", nil},
		{"expired ones go", map[string]admission{"bob": {at: now.Add(-admissionTTL)}, "eve": {at: now.Add(-time.Hour)}, "kim": {at: now}}, "ada", []string{"bob", "eve"}},
		{"full, the oldest goes", full(), "ada", []string{person(0)}},
		{"full, someone who is in it", full(), person(7), nil},
		{"one place left", fullLess(person(3)), "ada", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := maps.Clone(tc.before)
			if want == nil {
				want = map[string]admission{}
			}
			for _, p := range tc.without {
				delete(want, p)
			}
			answer := admission{admitted: true, at: now}
			want[tc.person] = answer
			r := &auditReader{kept: tc.before}
			r.keep(tc.person, answer)
			if !maps.Equal(r.kept, want) {
				t.Errorf("%d kept, want %d; missing or changed: %v", len(r.kept), len(want), slices.DeleteFunc(slices.Sorted(maps.Keys(want)),
					func(p string) bool { return r.kept[p] == want[p] }))
			}
			if len(r.kept) > maxAdmissions {
				t.Errorf("%d kept, more than %d", len(r.kept), maxAdmissions)
			}
		})
	}
}
