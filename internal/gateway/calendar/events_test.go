package calendar

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// A listing as Google Calendar's list_events answers it, events in the
// Calendar API's own shape.
const listing = `{"summary":"alice@example.org","timeZone":"America/New_York","events":[
 {"id":"standup","status":"confirmed","summary":"Standup","htmlLink":"https://www.google.com/calendar/event?eid=1",
  "start":{"dateTime":"2026-12-14T09:00:00-05:00"},"end":{"dateTime":"2026-12-14T09:15:00-05:00"},
  "attendees":[{"email":"bob@example.org","responseStatus":"accepted"},{"email":"alice@example.org","self":true,"responseStatus":"accepted"}]},
 {"id":"rate","summary":"Halcyon rate review","start":{"dateTime":"2026-12-14T10:00:00-05:00"},"end":{"dateTime":"2026-12-14T11:00:00-05:00"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"tentative"}]},
 {"id":"lunch","summary":"Lunch & learn","start":{"dateTime":"2026-12-14T13:00:00-05:00"},"end":{"dateTime":"2026-12-14T14:00:00-05:00"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"declined"}]},
 {"id":"invite","summary":"Offsite plan","start":{"dateTime":"2026-12-14T15:00:00-05:00"},"end":{"dateTime":"2026-12-14T15:30:00-05:00"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"needsAction"}]},
 {"id":"focus","summary":"Focus time","organizer":{"email":"alice@example.org","self":true},
  "start":{"dateTime":"2026-12-14T16:00:00-05:00"},"end":{"dateTime":"2026-12-14T17:00:00-05:00"}},
 {"id":"holiday","summary":"Company holiday","start":{"date":"2026-12-14"},"end":{"date":"2026-12-15"}},
 {"id":"gone","status":"cancelled","summary":"Old sync","start":{"dateTime":"2026-12-14T18:00:00-05:00"},"end":{"dateTime":"2026-12-14T18:30:00-05:00"}}
]}`

func TestEventsOfAListing(t *testing.T) {
	got, more, ok := eventsOf([]byte(listing))
	if !ok || more {
		t.Fatalf("ok %v, more %v", ok, more)
	}
	want := []CalendarEvent{
		// An all-day event gives dates; nobody answers it, and it comes first in its day.
		{ID: "holiday", Title: "Company holiday", Start: "2026-12-14", End: "2026-12-15", AllDay: true, RSVP: RSVPNone, Attendees: []string{}},
		{ID: "standup", Title: "Standup", Start: "2026-12-14T09:00:00-05:00", End: "2026-12-14T09:15:00-05:00", RSVP: RSVPGoing, Link: "https://www.google.com/calendar/event?eid=1", Attendees: []string{"bob@example.org"}, AttendeeCount: 1},
		{ID: "rate", Title: "Halcyon rate review", Start: "2026-12-14T10:00:00-05:00", End: "2026-12-14T11:00:00-05:00", RSVP: RSVPMaybe, Attendees: []string{}},
		{ID: "lunch", Title: "Lunch & learn", Start: "2026-12-14T13:00:00-05:00", End: "2026-12-14T14:00:00-05:00", RSVP: RSVPDeclined, Attendees: []string{}},
		{ID: "invite", Title: "Offsite plan", Start: "2026-12-14T15:00:00-05:00", End: "2026-12-14T15:30:00-05:00", RSVP: RSVPInvited, Attendees: []string{}},
		// Your own event, with nobody invited, is one you are going to.
		{ID: "focus", Title: "Focus time", Start: "2026-12-14T16:00:00-05:00", End: "2026-12-14T17:00:00-05:00", RSVP: RSVPGoing, Attendees: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events\n got %+v\nwant %+v", got, want)
	}
}

func TestAListingWithAnotherPageSaysSo(t *testing.T) {
	_, more, ok := eventsOf([]byte(`{"events":[],"nextPageToken":"p2"}`))
	if !ok || !more {
		t.Errorf("ok %v, more %v", ok, more)
	}
}

func TestAnAnswerThatIsNotAListingIsRefused(t *testing.T) {
	for _, s := range []string{``, `[]`, `"text"`, `{"events":"x"}`} {
		if _, _, ok := eventsOf([]byte(s)); ok {
			t.Errorf("%q read as a listing", s)
		}
	}
}

// The connector's order is not promised, so events are sorted by start:
// each day's all-day events first, then its timed ones by time, whatever
// offset each is given in.
func TestEventsAreSortedByStart(t *testing.T) {
	got, _, ok := eventsOf([]byte(`{"events":[
 {"id":"four","start":{"dateTime":"2026-12-14T16:00:00-05:00"},"end":{"dateTime":"2026-12-14T17:00:00-05:00"}},
 {"id":"tomorrow-all-day","start":{"date":"2026-12-15"},"end":{"date":"2026-12-16"}},
 {"id":"nine-utc-minus-five","start":{"dateTime":"2026-12-14T09:00:00-05:00"},"end":{"dateTime":"2026-12-14T10:00:00-05:00"}},
 {"id":"eight-thirty-utc-minus-five-in-utc","start":{"dateTime":"2026-12-14T13:30:00Z"},"end":{"dateTime":"2026-12-14T14:00:00Z"}},
 {"id":"all-day","start":{"date":"2026-12-14"},"end":{"date":"2026-12-15"}},
 {"id":"tomorrow-eight","start":{"dateTime":"2026-12-15T08:00:00-05:00"},"end":{"dateTime":"2026-12-15T09:00:00-05:00"}}
]}`))
	if !ok {
		t.Fatal("not a listing")
	}
	var ids []string
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	want := []string{"all-day", "eight-thirty-utc-minus-five-in-utc", "nine-utc-minus-five", "four", "tomorrow-all-day", "tomorrow-eight"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("order\n got %v\nwant %v", ids, want)
	}
}

// An event names where it is and who else is invited: each by their name,
// else their address, leaving out the person and rooms booked for it, at
// most maxAttendees, with the count of them all.
func TestAnEventNamesItsLocationAndOtherAttendees(t *testing.T) {
	var many strings.Builder
	for i := range maxAttendees + 5 {
		fmt.Fprintf(&many, `,{"email":"p%d@example.org"}`, i)
	}
	got, _, ok := eventsOf([]byte(`{"events":[
 {"id":"review","summary":"Rate review","location":"Room 4 / Zoom","start":{"dateTime":"2026-12-14T10:00:00Z"},"end":{"dateTime":"2026-12-14T11:00:00Z"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"accepted"},{"email":"bob@example.org","displayName":"Bob Ruiz"},
   {"email":"carol@example.org"},{"email":"room-4@resource.calendar.google.com","displayName":"Room 4","resource":true}]},
 {"id":"all-hands","start":{"dateTime":"2026-12-14T12:00:00Z"},"end":{"dateTime":"2026-12-14T13:00:00Z"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"accepted"}` + many.String() + `]},
 {"id":"focus","start":{"dateTime":"2026-12-14T15:00:00Z"},"end":{"dateTime":"2026-12-14T16:00:00Z"}}
]}`))
	if !ok || len(got) != 3 {
		t.Fatalf("ok %v, events %+v", ok, got)
	}
	if r := got[0]; r.Location != "Room 4 / Zoom" || !reflect.DeepEqual(r.Attendees, []string{"Bob Ruiz", "carol@example.org"}) || r.AttendeeCount != 2 {
		t.Errorf("review %+v", r)
	}
	if a := got[1]; len(a.Attendees) != maxAttendees || a.AttendeeCount != maxAttendees+5 || a.Attendees[0] != "p0@example.org" {
		t.Errorf("all hands: %d names, count %d", len(a.Attendees), a.AttendeeCount)
	}
	if f := got[2]; f.Location != "" || f.Attendees == nil || len(f.Attendees) != 0 || f.AttendeeCount != 0 {
		t.Errorf("focus %+v", f)
	}
}
