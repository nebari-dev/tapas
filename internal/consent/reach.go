package consent

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Reach is whom a connector's call affects.
type Reach int

const (
	// Others: someone else, or it is not known.
	Others Reach = iota
	// OnlyPerson: nobody but the person.
	OnlyPerson
	// Ask: it depends on what the connector answers to a Look.
	Ask
)

// Look is a read of the same connector that tells whom a call affects.
type Look struct {
	Tool string
	Args json.RawMessage
	// OnlyPerson reads the answer: true only when it says that nobody but
	// the person is affected.
	OnlyPerson func(answer []byte) bool
}

// tool is a connector's tool, by the catalogue entry of its connector.
type tool struct{ catalogID, name string }

// reaches are the write tools that may affect nobody but the person, as the
// vendors document them. Any other tool may affect others.
var reaches = map[tool]func(args map[string]json.RawMessage, email string) (Reach, *Look){
	{"google-calendar", "create_event"}:   newEvent,
	{"google-calendar", "update_event"}:   changedEvent,
	{"google-gmail", "create_draft"}:      draft,
	{"slack", "slack_send_message_draft"}: draft,
}

// ReachOf is whom a call of tool name with args affects, email being the
// person's own address: Ask comes with the read that tells.
func ReachOf(catalogID, name string, args json.RawMessage, email string) (Reach, *Look) {
	f := reaches[tool{catalogID, name}]
	var fields map[string]json.RawMessage
	if f == nil || json.Unmarshal(args, &fields) != nil {
		return Others, nil
	}
	return f(fields, email)
}

// MayStayWithin is whether some call of tool name affects nobody but the
// person.
func MayStayWithin(catalogID, name string) bool { return reaches[tool{catalogID, name}] != nil }

// draft is a message kept for the person to send themselves.
func draft(map[string]json.RawMessage, string) (Reach, *Look) { return OnlyPerson, nil }

// field reports whether an argument's value affects nobody but the person.
type field func(v json.RawMessage, email string) bool

func anyValue(json.RawMessage, string) bool { return true }

// oneOf is a text argument with one of values.
func oneOf(values ...string) field {
	return func(v json.RawMessage, _ string) bool {
		var s string
		if json.Unmarshal(v, &s) != nil {
			return false
		}
		for _, ok := range values {
			if s == ok {
				return true
			}
		}
		return false
	}
}

// eventFields are the arguments of an event's own details. An argument not
// listed may affect others: attachments, guest permissions, a kind of event
// that declines other people's meetings.
var eventFields = map[string]field{
	"summary": anyValue, "description": anyValue, "location": anyValue, "colorId": anyValue,
	"startTime": anyValue, "endTime": anyValue, "allDay": anyValue, "timeZone": anyValue, "availability": anyValue,
	"overrideReminders": anyValue, "useDefaultReminders": anyValue, "notificationLevel": anyValue,
	"addGoogleMeetUrl": anyValue, "googleMeetUrl": anyValue,
	"calendarId": oneOf("primary"), "visibility": oneOf("default", "private"),
}

// newEventFields and changedEventFields are what each tool takes besides.
var (
	newEventFields = map[string]field{
		"recurrenceData": anyValue, "eventType": oneOf("DEFAULT", "EVENT_TYPE_UNSPECIFIED"),
		"attendees": noOtherGuest, "attendeeEmails": noOtherEmail,
	}
	changedEventFields = map[string]field{
		"eventId": anyValue, "addedAttendees": noOtherGuest, "addedAttendeeEmails": noOtherEmail,
	}
)

func onlyFields(args map[string]json.RawMessage, email string, more map[string]field) bool {
	for name, v := range args {
		f := eventFields[name]
		if f == nil {
			f = more[name]
		}
		if f == nil || !f(v, email) {
			return false
		}
	}
	return true
}

func newEvent(args map[string]json.RawMessage, email string) (Reach, *Look) {
	if !onlyFields(args, email, newEventFields) {
		return Others, nil
	}
	return OnlyPerson, nil
}

// changedEvent depends on who is in the event already, which the call does
// not say.
func changedEvent(args map[string]json.RawMessage, email string) (Reach, *Look) {
	var id string
	if !onlyFields(args, email, changedEventFields) || json.Unmarshal(args["eventId"], &id) != nil || id == "" {
		return Others, nil
	}
	which := map[string]json.RawMessage{"eventId": args["eventId"]}
	if c, ok := args["calendarId"]; ok {
		which["calendarId"] = c
	}
	b, _ := json.Marshal(which) // values that were read from JSON
	return Ask, &Look{Tool: "get_event", Args: b, OnlyPerson: func(answer []byte) bool { return onlyPersonIn(id, answer) }}
}

// guest is an event's attendee, in a call or an event.
type guest struct {
	Email            string `json:"email"`
	Self             bool   `json:"self"`
	AdditionalGuests int    `json:"additionalGuests"`
}

func isPerson(address, email string) bool { return email != "" && strings.EqualFold(address, email) }

func noOtherGuest(v json.RawMessage, email string) bool {
	var gs []guest
	if json.Unmarshal(v, &gs) != nil {
		return false
	}
	for _, g := range gs {
		if !isPerson(g.Email, email) || g.AdditionalGuests != 0 {
			return false
		}
	}
	return true
}

func noOtherEmail(v json.RawMessage, email string) bool {
	var es []string
	if json.Unmarshal(v, &es) != nil {
		return false
	}
	for _, e := range es {
		if !isPerson(e, email) {
			return false
		}
	}
	return true
}

// onlyPersonIn reports whether answer is the event id, the person's own,
// with nobody else in it. An event someone else organizes may hide its
// guests, so it never is.
func onlyPersonIn(id string, answer []byte) bool {
	var e struct {
		ID        string `json:"id"`
		EventType string `json:"eventType"`
		Organizer struct {
			Self bool `json:"self"`
		} `json:"organizer"`
		Attendees []guest `json:"attendees"`
	}
	if json.Unmarshal(bytes.TrimSpace(answer), &e) != nil || e.ID != id || !e.Organizer.Self {
		return false
	}
	if e.EventType != "" && !strings.EqualFold(e.EventType, "DEFAULT") {
		return false
	}
	for _, g := range e.Attendees {
		if !g.Self || g.AdditionalGuests != 0 {
			return false
		}
	}
	return true
}
