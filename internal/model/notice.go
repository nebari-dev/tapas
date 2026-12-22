package model

import (
	"net/url"
	"strings"
	"time"
)

// Notice is one thing a job's run told a person on the platform: a line of
// plain words, with an optional link inside the platform. Nothing answers
// it and it waits on nobody; the person sees it among their recent
// activity.
type Notice struct {
	ID    string
	JobID string
	RunID string // the run that told; "" when the request named none
	// Owner is the job's owner, and Person the person told: both names.
	Owner  string
	Person string
	// AskedAs is how the run named the person: "owner" or the username it
	// gave.
	AskedAs   string
	Text      string
	Link      string // a path inside the platform; "" for none
	CreatedAt time.Time
}

// MaxNoticeLink is the longest a notice's link may be.
const MaxNoticeLink = 500

// Validate checks what the run wrote: the text one line of visible text as
// a question's is, and the link, when given, a path inside the platform
// (it starts with one "/", names no other site or scheme, and holds no
// backslash, encoded slash or hidden character).
func (n *Notice) Validate() error {
	var v validator
	v.line("text", n.Text, MaxQuestionText, true)
	if n.Link != "" && !insidePath(n.Link) {
		v.add("link", "must be a path inside the platform, such as /files/Workflows/talk")
	}
	return v.err()
}

// ValidRunResult checks a run's result, the one line people see for the
// run: one line of visible text, as a notice's text is.
func ValidRunResult(s string) error {
	var v validator
	v.line("result", s, MaxQuestionText, true)
	return v.err()
}

// insidePath is whether link is a path of this site: one leading slash,
// no scheme or host however it is read, and nothing a browser might take
// for another site.
func insidePath(link string) bool {
	if len(link) > MaxNoticeLink || !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//") ||
		strings.ContainsAny(link, "\\\n\r\t ") || !VisibleText(link) {
		return false
	}
	lower := strings.ToLower(link)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}
