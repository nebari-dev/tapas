package reasons

import (
	"strings"
	"testing"
)

// Every connector message is in the catalog, and those that take arguments
// show them. Several are first emitted by later work on connectors (sign-in,
// the broker); they are all added here at once so that work does not edit
// this file.
func TestConnectorMessagesAreInCatalogAndTakeTheirArguments(t *testing.T) {
	plain := []MessageCode{
		MsgConnectorNotFound, MsgConnectorsOff, MsgConnectorURLNotAllowed, MsgConnectorSecretForNewAddress,
		MsgConnectorSignInExpired, MsgConnectorNeedsOAuthClient, MsgConnectorToolNotFound, MsgConnectorNotForAppTokens,
		MsgConnectorSessionOnly, MsgConnectorChangeSessionOnly, MsgConnectorChanged, MsgConnectorSlugInvalid, MsgConnectorNameInvalid,
		MsgConnectorScopesInvalid, MsgConnectorGroupsInvalid, MsgConnectorToolModesInvalid,
		MsgConnectorEndpointsPaired, MsgConnectorCatalogUnknown, MsgConnectorServerMoved, MsgConnectorClientRejected,
		MsgConnectorArgumentsInvalid, MsgConnectorNoAnswer, MsgConnectorCallFailed, MsgConnectorRangeNotNarrowed,
		MsgConnectorCheckTooSoon, MsgConnectorKeyHeaderNotAllowed, MsgConnectorKeyInvalid, MsgConnectorSharedNotFound,
		MsgConnectorSharedName, MsgConnectorSharedNameTaken, MsgConnectorSharedSameAccount, MsgConnectorSharedOtherAccount, MsgConnectorConnectionMoved, MsgConnectorAnswerWithheld, MsgCalendarSessionOnly, MsgCalendarRange, MsgCalendarOff, MsgCalendarNone, MsgCalendarFailed,
		MsgFramesPageSessionOnly, MsgFramesPageOff, MsgFramesPageSignIn, MsgFramesPageDenied, MsgFramesPageFailed, MsgFrameName,
	}
	for _, c := range plain {
		if Msg(c) == Msg(MsgInvalidRequest) {
			t.Errorf("%s is not in the catalog", c)
		}
		if strings.Contains(Msg(c), "%") {
			t.Errorf("%s takes no argument but has a verb: %q", c, Msg(c))
		}
	}
	withArgs := []struct {
		code MessageCode
		args []any
	}{
		{MsgConnectorSlugTaken, []any{"slack"}},
		{MsgConnectorNotConnected, []any{"Slack", "https://tapas.example.org/settings/connections"}},
		{MsgConnectorSignInFailed, []any{"access_denied"}},
		{MsgConnectorDeniedByPolicy, []any{"writes to Slack need approval on weekends"}},
		{MsgConnectorEventsWithheld, []any{"2026-12-08T09:00:00 to 2026-12-08T09:30:00"}},
		{MsgConnectorEventsNotAsked, []any{"2026-12-08T12:00:00 to 2026-12-09T00:00:00"}},
		{MsgConnectorSettingsChanged, []any{"Google Drive", "https://tapas.example.org/settings/connections"}},
		{MsgConnectorUnavailable, []any{"Google Drive"}},
		{MsgCalendarNotConnected, []any{"Google Calendar"}},
		{MsgCalendarDenied, []any{"Google Calendar"}},
		{MsgFrameNotFound, []any{"brand-voice"}},
		{MsgJobCallSettingsChanged, []any{"gdrive__search", "Google Drive", "https://tapas.example.org/settings/connections"}},
		{MsgJobCallUnavailable, []any{"gdrive__search", "Google Drive"}},
		{MsgJobCallConnectionChanged, []any{"gdrive__search"}},
		{MsgJobCallSharedLapsed, []any{"gdrive__search", "Sales (sales@example.com)", "Google Drive"}},
		{MsgConnectorSharedLapsed, []any{"Sales (sales@example.com)", "Google Drive"}},
		{MsgConnectorSharedGone, []any{"Google Drive", "https://tapas.example.org/settings/connections"}},
		{MsgConnectorViaShared, []any{"Sales (sales@example.com)"}},
		{MsgConnectorToolShared, []any{"Google Drive", "Sales (sales@example.com)"}},
		{MsgConnectorAnswerShared, []any{"Google Drive", "Sales (sales@example.com)"}},
	}
	for _, c := range withArgs {
		got := Msg(c.code, c.args...)
		if got == Msg(MsgInvalidRequest) || strings.Contains(got, "%!") {
			t.Errorf("%s = %q", c.code, got)
		}
		for _, a := range c.args {
			if !strings.Contains(got, a.(string)) {
				t.Errorf("%s text %q lacks argument %q", c.code, got, a)
			}
		}
	}
}
