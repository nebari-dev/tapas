package reasons

import "testing"

func TestATextIsSaidWithoutWhatWasFilledIn(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		Msg(MsgNameTakenByYou, "divorce"):        `You already have an app called ....`,
		Msg(MsgSessionEnded):                     Msg(MsgSessionEnded),
		Msg(MsgSizeTooBig, "8", "divorce"):       "Bigger than any machine here: the largest has ... CPU and ....",
		"She said: divorce, which is no message": "",
	} {
		if got := Unfilled(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
