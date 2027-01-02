package actions_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
)

// A field nobody listed is noticed once it holds something, however deep.
func TestUnlistedFindsAFieldNobodyListed(t *testing.T) {
	t.Parallel()
	type inner struct{ Known, New string }
	type outer struct {
		Name  string
		One   *inner
		Many  []inner
		At    time.Time
		Added bool
	}
	listed := map[reflect.Type][]string{
		reflect.TypeFor[outer]():     {"Name", "One", "Many", "At"},
		reflect.TypeFor[inner]():     {"Known"},
		reflect.TypeFor[time.Time](): nil,
	}
	for name, tc := range map[string]struct {
		v    outer
		want bool
	}{
		"nothing":          {outer{}, false},
		"what is listed":   {outer{Name: "n", One: &inner{Known: "k"}, Many: []inner{{Known: "k"}}, At: time.Unix(1, 0)}, false},
		"a new field":      {outer{Added: true}, true},
		"behind a pointer": {outer{One: &inner{New: "x"}}, true},
		"in a list":        {outer{Many: []inner{{}, {New: "x"}}}, true},
	} {
		if got := actions.Unlisted(tc.v, listed); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	delete(listed, reflect.TypeFor[time.Time]())
	if !actions.Unlisted(outer{At: time.Unix(1, 0)}, listed) {
		t.Error("a struct of a type that is not listed goes unnoticed")
	}
}
