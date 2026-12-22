package audit

import (
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/store"
)

// maxCursorMilli is the last millisecond of the year 9999, the last an RFC
// 3339 time can say.
const maxCursorMilli = 253402300799999

// cursorOf is c as the API gives it out: base64url of the time in Unix
// milliseconds, as rows hold it, a dot and the id.
func cursorOf(c store.AuditCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.At.UnixMilli(), 10) + "." + c.ID))
}

// parseCursor reads what cursorOf wrote, and nothing else: one place in the
// log has one spelling.
func parseCursor(s string) (store.AuditCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.AuditCursor{}, false
	}
	at, id, _ := strings.Cut(string(b), ".")
	ms, err := strconv.ParseInt(at, 10, 64)
	if err != nil || ms < 0 || ms > maxCursorMilli || !idPattern.MatchString(id) {
		return store.AuditCursor{}, false
	}
	c := store.AuditCursor{At: time.UnixMilli(ms), ID: id}
	return c, cursorOf(c) == s
}

const (
	// platformPrefix marks a cursor of the platform's events. The dot is in
	// no base64url, so neither kind of cursor reads as the other.
	platformPrefix = "p."
	// seenLen is the length of one lokiread.Cursor.Seen.
	seenLen = 16
	// maxPlatformCursor is the longest cursor that is read. One names every
	// event listed at its nanosecond; that is not capped when it is given
	// out, since a cap would leave events out.
	maxPlatformCursor = 64 << 10
)

// platformCursorOf is c as the API gives it out: the prefix, the time in
// Unix nanoseconds, a dot, and the hashes one after another. All of it is
// plain in a URL.
func platformCursorOf(c lokiread.Cursor) string {
	return platformPrefix + strconv.FormatInt(c.At.UnixNano(), 10) + "." + strings.Join(c.Seen, "")
}

// parsePlatformCursor reads what platformCursorOf wrote for a cursor of
// lokiread's, whose hashes are sorted, and nothing else.
func parsePlatformCursor(s string) (lokiread.Cursor, bool) {
	rest, ok := strings.CutPrefix(s, platformPrefix)
	at, hashes, dot := strings.Cut(rest, ".")
	ns, err := strconv.ParseInt(at, 10, 64)
	if !ok || !dot || len(s) > maxPlatformCursor || err != nil || ns < 0 || len(hashes)%seenLen != 0 {
		return lokiread.Cursor{}, false
	}
	c := lokiread.Cursor{At: time.Unix(0, ns)}
	for hash := range slices.Chunk([]byte(hashes), seenLen) {
		h := string(hash)
		// The length too: decoding passes over a newline.
		if b, err := base64.RawURLEncoding.DecodeString(h); err != nil || len(b) != base64.RawURLEncoding.DecodedLen(seenLen) || len(c.Seen) > 0 && c.Seen[len(c.Seen)-1] >= h {
			return lokiread.Cursor{}, false
		}
		c.Seen = append(c.Seen, h)
	}
	return c, platformCursorOf(c) == s
}
