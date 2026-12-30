package consent_test

import (
	"encoding/json"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/consent"
)

// Every row of the list: what the person's own agent does at once, and what
// still asks them.
func TestAtOnce(t *testing.T) {
	t.Parallel()
	own := consent.Asker{OwnAgent: true}
	for _, c := range []struct {
		what   string
		asker  consent.Asker
		change consent.Change
		want   bool
	}{
		{"create an app", own, consent.Change{Action: actions.CreateApp, OwnApp: true, NoCredentials: true}, true},
		{"create an app that acts as the person", own, consent.Change{Action: actions.CreateApp, OwnApp: true}, false},
		{"update an app", own, consent.Change{Action: actions.PublishDraft, OwnApp: true, NoCredentials: true, OwnWork: true}, true},
		{"update an app that holds a secret", own, consent.Change{Action: actions.PublishDraft, OwnApp: true, OwnWork: true}, false},
		{"put someone else's draft live", own, consent.Change{Action: actions.PublishDraft, OwnApp: true, NoCredentials: true}, false},
		{"start an app", own, consent.Change{Action: actions.Start, OwnApp: true}, true},
		{"restart an app", own, consent.Change{Action: actions.Restart, OwnApp: true}, true},
		{"resize an app", own, consent.Change{Action: actions.Resize, OwnApp: true}, true},
		{"stop an app only they open", own, consent.Change{Action: actions.Stop, OwnApp: true, OnlyPerson: true}, true},
		{"stop an app others open", own, consent.Change{Action: actions.Stop, OwnApp: true}, false},
		{"a call that reaches only them", own, consent.Change{Action: actions.ConnectorCall, OnlyPerson: true}, true},
		{"a call that reaches others, or may", own, consent.Change{Action: actions.ConnectorCall}, false},

		{"delete an app", own, consent.Change{Action: actions.Delete, OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},
		{"give an app a secret", own, consent.Change{Action: actions.AttachSecret, OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},
		{"take a secret off an app", own, consent.Change{Action: actions.DetachSecret, OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},
		{"a job's connector calls", own, consent.Change{Action: actions.JobConnectors, OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},
		{"import a workflow", own, consent.Change{Action: actions.ImportWorkflow, OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},
		{"an action not on the list", own, consent.Change{Action: "report-gap", OwnApp: true, OnlyPerson: true, NoCredentials: true}, false},

		{"restart someone else's app", own, consent.Change{Action: actions.Restart}, false},
		{"anyone else asks to restart", consent.Asker{}, consent.Change{Action: actions.Restart, OwnApp: true}, false},
		{"anyone else asks for a call", consent.Asker{}, consent.Change{Action: actions.ConnectorCall, OnlyPerson: true}, false},
	} {
		if got := consent.AtOnce(c.asker, c.change); got != c.want {
			t.Errorf("%s: at once %v, want %v", c.what, got, c.want)
		}
	}
}

// What a connector's call does to others is read from the tool and its
// arguments; anything not known to reach only the person may reach others.
func TestReach(t *testing.T) {
	t.Parallel()
	const me = "alice@example.com"
	const cal, mail, chat = "google-calendar", "google-gmail", "slack"
	for _, c := range []struct {
		what, catalog, tool, args string
		want                      consent.Reach
	}{
		{"an event with nobody else", cal, "create_event", `{"summary":"Focus","startTime":"2026-12-31T10:00:00","endTime":"2026-12-31T11:00:00"}`, consent.OnlyPerson},
		{"an event on the main calendar", cal, "create_event", `{"summary":"Focus","calendarId":"primary","visibility":"private","eventType":"DEFAULT"}`, consent.OnlyPerson},
		{"an event with an empty guest list", cal, "create_event", `{"summary":"Focus","attendees":[],"attendeeEmails":[]}`, consent.OnlyPerson},
		{"an event with only the person invited", cal, "create_event", `{"summary":"Focus","attendees":[{"email":"Alice@example.com"}]}`, consent.OnlyPerson},
		{"an event with a guest", cal, "create_event", `{"summary":"Sync","attendees":[{"email":"bob@example.com"}]}`, consent.Others},
		{"an event with a guest in the old field", cal, "create_event", `{"summary":"Sync","attendeeEmails":["bob@example.com"]}`, consent.Others},
		{"the person and others with them", cal, "create_event", `{"summary":"Sync","attendees":[{"email":"alice@example.com","additionalGuests":2}]}`, consent.Others},
		{"a guest list that cannot be read", cal, "create_event", `{"summary":"Sync","attendees":"bob@example.com"}`, consent.Others},
		{"a guest with no address", cal, "create_event", `{"summary":"Sync","attendees":[{"displayName":"Bob"}]}`, consent.Others},
		{"an event on another calendar", cal, "create_event", `{"summary":"Sync","calendarId":"team@example.com"}`, consent.Others},
		{"an event that declines others' meetings", cal, "create_event", `{"summary":"Away","eventType":"OUT_OF_OFFICE"}`, consent.Others},
		{"an event everyone may read", cal, "create_event", `{"summary":"Sync","visibility":"public"}`, consent.Others},
		{"a field not known", cal, "create_event", `{"summary":"Sync","guests":["bob@example.com"]}`, consent.Others},
		{"a field in other letters", cal, "create_event", `{"summary":"Sync","Attendees":[{"email":"bob@example.com"}]}`, consent.Others},

		{"moving an event", cal, "update_event", `{"eventId":"e-1","startTime":"2026-12-31T15:00:00"}`, consent.Ask},
		{"inviting someone to an event", cal, "update_event", `{"eventId":"e-1","addedAttendees":[{"email":"bob@example.com"}]}`, consent.Others},
		{"inviting someone in the old field", cal, "update_event", `{"eventId":"e-1","addedAttendeeEmails":["bob@example.com"]}`, consent.Others},
		{"taking someone off an event", cal, "update_event", `{"eventId":"e-1","removedAttendeeEmails":["bob@example.com"]}`, consent.Others},
		{"moving no event", cal, "update_event", `{"startTime":"2026-12-31T15:00:00"}`, consent.Others},
		{"cancelling an event", cal, "delete_event", `{"eventId":"e-1"}`, consent.Others},
		{"answering an invitation", cal, "respond_to_event", `{"eventId":"e-1"}`, consent.Others},

		{"a draft email", mail, "create_draft", `{"to":["bob@example.com"],"subject":"Hi"}`, consent.OnlyPerson},
		{"an email", mail, "send_message", `{"to":["alice@example.com"]}`, consent.Others},
		{"a draft Slack message", chat, "slack_send_message_draft", `{"channel_id":"C1","message":"Hi"}`, consent.OnlyPerson},
		{"a Slack message", chat, "slack_send_message", `{"channel_id":"C1","message":"Hi"}`, consent.Others},
		{"a GitHub issue", "github", "issue_write", `{}`, consent.Others},
		{"sharing a Drive file", "google-drive", "share_file", `{}`, consent.Others},
		{"the same tool name of a connector not in the catalogue", "", "create_draft", `{}`, consent.Others},
	} {
		got, look := consent.ReachOf(c.catalog, c.tool, json.RawMessage(c.args), me)
		if got != c.want || (look != nil) != (c.want == consent.Ask) {
			t.Errorf("%s: %v (look %v), want %v", c.what, got, look, c.want)
		}
	}
	// With no address known for the person, nobody named is them.
	if got, _ := consent.ReachOf(cal, "create_event", json.RawMessage(`{"attendees":[{"email":""}]}`), ""); got != consent.Others {
		t.Errorf("a guest with no address, for a person with none: %v", got)
	}
}

// Moving an event looks its guests up first, and only an event known to
// have nobody else in it reaches only the person.
func TestAnEventsGuestsAreLookedUp(t *testing.T) {
	t.Parallel()
	_, look := consent.ReachOf("google-calendar", "update_event", json.RawMessage(`{"eventId":"e-1","calendarId":"primary","summary":"New"}`), "alice@example.com")
	if look == nil || look.Tool != "get_event" || string(look.Args) != `{"calendarId":"primary","eventId":"e-1"}` {
		t.Fatalf("look %+v", look)
	}
	for _, c := range []struct {
		what, answer string
		want         bool
	}{
		{"nobody invited", `{"id":"e-1","organizer":{"self":true}}`, true},
		{"only the person", `{"id":"e-1","eventType":"DEFAULT","organizer":{"self":true},"attendees":[{"self":true}]}`, true},
		{"a guest", `{"id":"e-1","organizer":{"self":true},"attendees":[{"self":true},{"email":"bob@example.com"}]}`, false},
		{"a room", `{"id":"e-1","organizer":{"self":true},"attendees":[{"self":true},{"email":"room@example.com","resource":true}]}`, false},
		{"the person and others with them", `{"id":"e-1","organizer":{"self":true},"attendees":[{"self":true,"additionalGuests":1}]}`, false},
		{"someone else's event, its guests hidden", `{"id":"e-1","organizer":{"email":"bob@example.com"}}`, false},
		{"no organizer told", `{"id":"e-1"}`, false},
		{"another event", `{"id":"e-2","organizer":{"self":true}}`, false},
		{"an event of another kind", `{"id":"e-1","eventType":"OUT_OF_OFFICE","organizer":{"self":true}}`, false},
		{"guests that cannot be read", `{"id":"e-1","organizer":{"self":true},"attendees":"bob@example.com"}`, false},
		{"not an event", `no such event`, false},
		{"nothing", ``, false},
	} {
		if got := look.OnlyPerson([]byte(c.answer)); got != c.want {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}
