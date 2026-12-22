package audit

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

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
