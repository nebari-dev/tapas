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
			{Field: "guests › #2 › email", To: "carol@example.com"}, {Field: `room › "Floor no"`, To: "2"}}},
		"empty values": {`{"a":"","b":null,"c":[],"d":{},"e":[null]}`, []actions.Change{
			{Field: "a (empty text)"}, {Field: "b (no value)"}, {Field: "c (empty list)"}, {Field: "d (nothing in it)"}, {Field: "e › #1 (no value)"}}},
		// A text that reads as another kind of value says that it is text.
		"text that reads as a value": {`{"a":"false","b":"12","c":"NULL","d":"-1.5e3","e":" true ","f":"12 apples","g":["5",5]}`, []actions.Change{
			{Field: "a (text)", To: "false"}, {Field: "b (text)", To: "12"}, {Field: "c (text)", To: "NULL"}, {Field: "d (text)", To: "-1.5e3"},
			{Field: "e (text)", To: " true "}, {Field: "f", To: "12 apples"}, {Field: "g › #1 (text)", To: "5"}, {Field: "g › #2", To: "5"}}},
		// A bare name is ASCII letters, digits and _-.$ alone.
		"plain names": {`{"send_to":"a","x-y.z$1":"a"}`, []actions.Change{{Field: "send_to", To: "a"}, {Field: "x-y.z$1", To: "a"}}},
		"other names": {`{"то":"a","to":"b","send to":"a","名前":"a","٣":"a"}`, []actions.Change{
			{Field: `"то"`, To: "a"}, {Field: "to", To: "b"}, {Field: `"send to"`, To: "a"}, {Field: `"名前"`, To: "a"}, {Field: `"٣"`, To: "a"}}},
		"names that pass for others": {`{"to： a":"a","to꞉":"a","toː":"a","a ＃1":"a","a ᐳ b":"a","tо":"a","a  b":"a","𝐭𝐨":"a"}`, []actions.Change{
			{Field: `"to： a"`, To: "a"}, {Field: `"to꞉"`, To: "a"}, {Field: `"toː"`, To: "a"}, {Field: `"a ＃1"`, To: "a"}, {Field: `"a ᐳ b"`, To: "a"},
			{Field: `"tо"`, To: "a"}, {Field: `"a  b"`, To: "a"}, {Field: `"𝐭𝐨"`, To: "a"}}},
		"names that look like places": {`{"a › b":"p","a":{"b":"q"},"#1":"r","to: me":"s","a (no value)":"t","":"u","q\"":"v","\"x\"":"w"}`, []actions.Change{
			{Field: `"a › b"`, To: "p"}, {Field: "a › b", To: "q"}, {Field: `"#1"`, To: "r"}, {Field: `"to: me"`, To: "s"},
			{Field: `"a (no value)"`, To: "t"}, {Field: `""`, To: "u"}, {Field: `"q\""`, To: "v"}, {Field: `"\"x\""`, To: "w"}}},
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
