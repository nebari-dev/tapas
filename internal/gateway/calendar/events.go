package calendar

import "encoding/json"

// RSVP is the person's answer to an event's invitation.
type RSVP string

const (
	RSVPGoing    RSVP = "going"
	RSVPMaybe    RSVP = "maybe"
	RSVPDeclined RSVP = "declined"
	// RSVPInvited: invited, not answered yet.
	RSVPInvited RSVP = "invited"
	// RSVPNone: nobody answers it, such as an all-day event on a shared
	// calendar.
	RSVPNone RSVP = "none"
)

// CalendarEvent is one event of the person's calendar.
type CalendarEvent struct {
	ID    string `json:"id"`
	Title string `json:"title" doc:"The event's title; empty when it has none"`
	Start string `json:"start" doc:"RFC 3339 with the calendar's offset, or YYYY-MM-DD for an all-day event"`
	End   string `json:"end" doc:"As start; for an all-day event the day after its last"`
	// AllDay is true when start and end are dates.
	AllDay bool   `json:"allDay"`
	RSVP   RSVP   `json:"rsvp" enum:"going,maybe,declined,invited,none" doc:"Your answer to it. Your own event with nobody invited is going"`
	Link   string `json:"link,omitempty" doc:"The event in Google Calendar"`
}

// googleEvent is the part of an event of Google Calendar's list_events
// read here: the Calendar API's own event fields.
type googleEvent struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Summary   string `json:"summary"`
	HTMLLink  string `json:"htmlLink"`
	Start     gTime  `json:"start"`
	End       gTime  `json:"end"`
	Organizer *struct {
		Self bool `json:"self"`
	} `json:"organizer"`
	Attendees []struct {
		Self           bool   `json:"self"`
		ResponseStatus string `json:"responseStatus"`
	} `json:"attendees"`
}

type gTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

// eventsOf reads a list_events answer: its events, cancelled ones left
// out, and whether it says there is another page. false when it is not a
// listing.
func eventsOf(raw []byte) ([]CalendarEvent, bool, bool) {
	var l struct {
		Events        []googleEvent `json:"events"`
		NextPageToken string        `json:"nextPageToken"`
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil || json.Unmarshal(raw, &l) != nil {
		return nil, false, false
	}
	out := []CalendarEvent{}
	for _, g := range l.Events {
		if g.Status == "cancelled" {
			continue
		}
		e := CalendarEvent{ID: g.ID, Title: g.Summary, Start: g.Start.DateTime, End: g.End.DateTime, RSVP: rsvpOf(g), Link: g.HTMLLink}
		if e.Start == "" {
			e.Start, e.End, e.AllDay = g.Start.Date, g.End.Date, true
		}
		out = append(out, e)
	}
	return out, l.NextPageToken != "", true
}

// rsvpOf is the person's answer to g: their own attendee entry's, else
// going for their own event, else none.
func rsvpOf(g googleEvent) RSVP {
	for _, a := range g.Attendees {
		if !a.Self {
			continue
		}
		switch a.ResponseStatus {
		case "accepted":
			return RSVPGoing
		case "tentative":
			return RSVPMaybe
		case "declined":
			return RSVPDeclined
		}
		return RSVPInvited
	}
	if g.Organizer != nil && g.Organizer.Self {
		return RSVPGoing
	}
	return RSVPNone
}
