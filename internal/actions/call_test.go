package actions_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
)

// What a call sends is laid out a line per value, in order, under where it
// is: never as JSON, never shortened, and no name can pass for another place.
func TestACallsArgumentsAreLaidOutByTheirStructure(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("long ", 2000)
	for name, tc := range map[string]struct {
		args string
		want []actions.Change
	}{
		"nothing":   {`{}`, []actions.Change{}},
		"not given": {``, []actions.Change{}},
		"plain values": {`{"text":"say \"hi\"\n<b>","draft":true,"id":12345678901234567890,"rate":1.50}`, []actions.Change{
			{Field: "text", To: "say \"hi\"\n<b>"}, {Field: "draft", To: "true"}, {Field: "id", To: "12345678901234567890"}, {Field: "rate", To: "1.50"}}},
		"in full": {`{"text":"` + long + `"}`, []actions.Change{{Field: "text", To: long}}},
		"nested": {`{"guests":[{"email":"bob@example.com","roles":["a","b"]},{"email":"carol@example.com"}],"room":{"Floor no":2}}`, []actions.Change{
			{Field: "guests › #1 › email", To: "bob@example.com"}, {Field: "guests › #1 › roles › #1", To: "a"}, {Field: "guests › #1 › roles › #2", To: "b"},
			{Field: "guests › #2 › email", To: "carol@example.com"}, {Field: "room › Floor no", To: "2"}}},
		"empty values": {`{"a":"","b":null,"c":[],"d":{},"e":[null]}`, []actions.Change{
			{Field: "a (empty text)"}, {Field: "b (no value)"}, {Field: "c (empty list)"}, {Field: "d (nothing in it)"}, {Field: "e › #1 (no value)"}}},
		"names that look like places": {`{"a › b":"1","a":{"b":"2"},"#1":"3","to: me":"4","a (no value)":"5","":"6","q\"":"7","\"x\"":"8"}`, []actions.Change{
			{Field: `"a › b"`, To: "1"}, {Field: "a › b", To: "2"}, {Field: `"#1"`, To: "3"}, {Field: `"to: me"`, To: "4"},
			{Field: `"a (no value)"`, To: "5"}, {Field: `""`, To: "6"}, {Field: `"q\""`, To: "7"}, {Field: `"\"x\""`, To: "8"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := actions.CallChanges(tc.args)
			if !ok || !slices.Equal(got, tc.want) {
				t.Errorf("laid out %t %+v\nwant %+v", ok, got, tc.want)
			}
		})
	}
}

// Arguments that are no object, or that lay out far larger than they are, are
// refused rather than shown in part.
func TestArgumentsThatCannotBeLaidOutAreRefused(t *testing.T) {
	t.Parallel()
	for name, args := range map[string]string{
		"a list": `[1]`, "text": `"a"`, "cut off": `{"a":[1`, "more after it": `{} {}`,
		"deep and wide": `{"a":` + strings.Repeat("[", 5000) + strings.Repeat("1,", 20000) + "1" + strings.Repeat("]", 5000) + `}`,
	} {
		if got, ok := actions.CallChanges(args); ok {
			t.Errorf("%s: laid out as %d changes", name, len(got))
		}
	}
}
