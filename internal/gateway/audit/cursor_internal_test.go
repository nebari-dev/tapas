package audit

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
)

// seen is n hashes as lokiread makes them: sorted, 16 characters each.
func seen(n int) []string {
	s := make([]string, n)
	for i := range s {
		s[i] = fmt.Sprintf("%016d", i)
	}
	return s
}

func TestAuditPlatformCursorComesBackAsItWas(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 8, 0, 0, 123456789, time.UTC)
	for _, tc := range []struct {
		name string
		c    lokiread.Cursor
		size int
	}{
		{"none seen", lokiread.Cursor{At: at}, 22},
		{"1970", lokiread.Cursor{At: time.Unix(0, 0)}, 4},
		{"50 seen", lokiread.Cursor{At: at, Seen: seen(50)}, 822},
		{"200 seen", lokiread.Cursor{At: at, Seen: seen(200)}, 3222},
		{"400 seen", lokiread.Cursor{At: at, Seen: seen(400)}, 6422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := platformCursorOf(tc.c)
			if len(s) != tc.size {
				t.Errorf("%d characters, want %d", len(s), tc.size)
			}
			got, ok := parsePlatformCursor(s)
			if !ok || !got.At.Equal(tc.c.At) || !reflect.DeepEqual(got.Seen, tc.c.Seen) {
				t.Errorf("came back as %+v, %v", got, ok)
			}
			if _, ok := parseCursor(s); ok {
				t.Error("it is also a cursor of Tapas's own events")
			}
		})
	}
}

func TestAuditPlatformCursorRefusesWhatWasNotWritten(t *testing.T) {
	t.Parallel()
	const a, b = "AAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBB"
	for name, s := range map[string]string{
		"empty":                   "",
		"no parts":                "p.",
		"no time":                 "p.." + a,
		"no second dot":           "p.1",
		"another prefix":          "q.1.",
		"a negative time":         "p.-1.",
		"a signed time":           "p.+1.",
		"leading zeros":           "p.01.",
		"a time past int64":       "p.9223372036854775808.",
		"a hash cut short":        "p.1." + a[:15],
		"a character no hash has": "p.1." + a[:15] + ".",
		"bad UTF-8":               "p.1." + a[:15] + "\xff",
		"a newline in a hash":     "p.1." + a[:15] + "\n",
		"a hash twice":            "p.1." + a + a,
		"hashes out of order":     "p.1." + b + a,
		"larger than 64 KiB":      platformCursorOf(lokiread.Cursor{At: time.Unix(1, 0), Seen: seen(4096)}),
	} {
		t.Run(name, func(t *testing.T) {
			if c, ok := parsePlatformCursor(s); ok {
				t.Errorf("read as %+v, want it refused", c)
			}
		})
	}
	if s := platformCursorOf(lokiread.Cursor{At: time.Unix(1, 0), Seen: seen(4095)}); len(s) > 64<<10 {
		t.Fatalf("%d characters", len(s))
	} else if _, ok := parsePlatformCursor(s); !ok {
		t.Error("one within 64 KiB is refused")
	}
	if strings.Contains(platformCursorOf(lokiread.Cursor{At: time.Unix(1, 0), Seen: seen(3)}), "%") {
		t.Error("a cursor needs escaping in a URL")
	}
}
