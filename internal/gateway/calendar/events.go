package calendar

import (
	"cmp"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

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
	// Location is where the event is, as its organizer wrote it.
	Location string `json:"location,omitempty" doc:"Where it is, as its organizer wrote it: a room, an address or a link"`
	// Attendees are the others invited, by name.
	Attendees     []string `json:"attendees" doc:"The others invited, each by their name, else their address: not you, and not rooms booked for it. At most 20"`
	AttendeeCount int      `json:"attendeeCount" doc:"How many others are invited, all of them"`
	// Transcript is the meeting's Google Meet transcript, when one is
	// attached to the event.
	Transcript *Transcript `json:"transcript,omitempty" doc:"The Google Meet transcript attached to the event, when there is one"`
}

// Transcript is a Google Doc attached to an event whose title says it is the
// meeting's transcript, as Google Meet names one.
type Transcript struct {
	Title  string `json:"title"`
	FileID string `json:"fileId" doc:"The Google Drive file id of the transcript"`
	Link   string `json:"link,omitempty" doc:"The transcript in Google Docs"`
}

// googleDoc is the MIME type of a Google Doc.
const googleDoc = "application/vnd.google-apps.document"

// driveID is the form of a Google Drive file id.
var driveID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// maxAttendees is the most attendees an event names; attendeeCount counts
// them all.
const maxAttendees = 20

// googleEvent is the part of an event of Google Calendar's list_events
// read here: the Calendar API's own event fields.
type googleEvent struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Summary   string `json:"summary"`
	HTMLLink  string `json:"htmlLink"`
	Location  string `json:"location"`
	Start     gTime  `json:"start"`
	End       gTime  `json:"end"`
	Organizer *struct {
		Self bool `json:"self"`
	} `json:"organizer"`
	Attendees []struct {
		Email          string `json:"email"`
		DisplayName    string `json:"displayName"`
		Self           bool   `json:"self"`
		Resource       bool   `json:"resource"`
		ResponseStatus string `json:"responseStatus"`
	} `json:"attendees"`
	Attachments []struct {
		Title    string `json:"title"`
		FileID   string `json:"fileId"`
		FileURL  string `json:"fileUrl"`
		MimeType string `json:"mimeType"`
	} `json:"attachments"`
}

type gTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

// eventsOf reads a list_events answer: its events by start (byStart),
// cancelled ones left out, and whether it says there is another page. false when it is not a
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
		e := CalendarEvent{ID: g.ID, Title: g.Summary, Start: g.Start.DateTime, End: g.End.DateTime, RSVP: rsvpOf(g), Link: g.HTMLLink, Location: g.Location}
		e.Attendees, e.AttendeeCount = attendeesOf(g)
		e.Transcript = transcriptOf(g)
		if e.Start == "" {
			e.Start, e.End, e.AllDay = g.Start.Date, g.End.Date, true
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, byStart)
	return out, l.NextPageToken != "", true
}

// byStart orders events by start, as the connector's order is not
// promised: by the day each starts on (as written: the calendar's own
// date), that day's all-day events first, then the timed ones by the
// instant they start. A time that does not parse sorts last in its day.
func byStart(a, b CalendarEvent) int {
	if c := cmp.Compare(dayOf(a.Start), dayOf(b.Start)); c != 0 {
		return c
	}
	if a.AllDay != b.AllDay {
		if a.AllDay {
			return -1
		}
		return 1
	}
	return instantOf(a.Start).Compare(instantOf(b.Start))
}

func dayOf(s string) string { return s[:min(len(s), len(time.DateOnly))] }

// farFuture is where a start that does not parse sorts.
var farFuture = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

func instantOf(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return farFuture
	}
	return t
}

// attendeesOf are the others invited to g, by name, else address, at most
// maxAttendees, and how many there are: not the person, not a room.
func attendeesOf(g googleEvent) ([]string, int) {
	names, n := []string{}, 0
	for _, a := range g.Attendees {
		if a.Self || a.Resource {
			continue
		}
		n++
		if len(names) == maxAttendees {
			continue
		}
		name := a.DisplayName
		if name == "" {
			name = a.Email
		}
		names = append(names, name)
	}
	return names, n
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

// transcriptOf is the first attachment of g that is a Google Doc with
// "transcript" in its title (any case), as Google Meet attaches one; nil
// when there is none. Whoever invites the person writes the event's
// attachments, so the file id must be of Drive's own form (driveID), and its
// link is kept only on https Google Docs or Drive. Meet names it in the organizer's language, so a
// transcript titled in another language is not found.
func transcriptOf(g googleEvent) *Transcript {
	for _, a := range g.Attachments {
		if a.MimeType == googleDoc && driveID.MatchString(a.FileID) && strings.Contains(strings.ToLower(a.Title), "transcript") {
			t := &Transcript{Title: a.Title, FileID: a.FileID}
			if u, err := url.Parse(a.FileURL); err == nil && u.Scheme == "https" && (u.Host == "docs.google.com" || u.Host == "drive.google.com") {
				t.Link = a.FileURL
			}
			return t
		}
	}
	return nil
}
