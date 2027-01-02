package schedule

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A schedule in words says its days, times and zone; one with no short words
// has none, rather than words that leave something out.
func TestWords(t *testing.T) {
	for _, tc := range []struct{ spec, want string }{
		{"0 9 * * 1", "Every Monday at 09:00"},
		{"0 9 * * MON", "Every Monday at 09:00"},
		{"30 7 * * 1-5", "Monday to Friday at 07:30"},
		{"0 8 * * 0,6", "Every Saturday and Sunday at 08:00"},
		{"0 8 * * 1,3,5", "Every Monday, Wednesday and Friday at 08:00"},
		{"0 6 * * *", "Every day at 06:00"},
		{"0 6 * * 0-6", "Every day at 06:00"},
		{"@daily", "Every day at 00:00"},
		{"0 8,20 * * *", "Every day at 08:00 and 20:00"},
		{"15 9-11 * * 2", "Every Tuesday at 09:15, 10:15 and 11:15"},
		{"0 9 1 * *", "On day 1 of the month at 09:00"},
		{"0 9 1,15 * *", "On days 1 and 15 of the month at 09:00"},
		{"0 9 1 1,7 *", "On day 1 of the month, in January and July, at 09:00"},
		{"0 9 * 12 1", "Every Monday, in December, at 09:00"},
		{"0 9 * 12 *", "Every day, in December, at 09:00"},
		// Cron runs on either when both are given.
		{"0 9 1 * 1", "On day 1 of the month and every Monday at 09:00"},
		{"0 9 1 * 1-5", "On day 1 of the month and Monday to Friday at 09:00"},
		{"0 9 1-31 * 1", "Every day at 09:00"},
		{"* * * * *", "Every minute, every day"},
		{"*/15 * * * *", "Every 15 minutes, every day"},
		{"*/15 * * * 1", "Every 15 minutes, every Monday"},
		{"0 * * * *", "Every hour on the hour, every day"},
		{"5,35 * * * *", "Every hour at :05 and :35, every day"},
		{"0 * * 12 1", "Every hour on the hour, every Monday, in December"},
		{"*/15 9-17 * * 1-5", "Every 15 minutes from 09:00 to 17:45, Monday to Friday"},
		// No short words.
		{"*/7 * * * *", ""},
		{"*/7 9-17 * * *", ""},
		{"0,1,2,3,4,5,6 1,3,5 * * *", ""},
		{"0 9 */2 * *", ""},
		{"@every 90m", ""},
		{"nonsense", ""},
	} {
		want := tc.want
		if want != "" {
			want += " (Europe/London)"
		}
		if got := Words(tc.spec, "Europe/London"); got != want {
			t.Errorf("Words(%q) = %q, want %q", tc.spec, got, want)
		}
	}
	if got := Words("0 9 * * 1", "Mars/Base"); got != "" {
		t.Errorf("a zone that does not exist reads %q", got)
	}
}

// The same words never stand for schedules that run at different times: what
// a person reads is what is stored.
func TestTheSameWordsRunAtTheSameTimes(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	field := func(lo, hi int, common ...string) string {
		n := func() string { return strconv.Itoa(lo + r.IntN(hi-lo+1)) }
		switch r.IntN(6) {
		case 0, 1:
			return "*"
		case 2:
			return common[r.IntN(len(common))]
		case 3:
			return n() + "," + n()
		default:
			return n()
		}
	}
	from := at(t, "2026-01-01T00:00:00Z")
	runs := map[string][]time.Time{}
	of := map[string]string{}
	worded := 0
	for range 4000 {
		spec := strings.Join([]string{field(0, 59, "*/15", "*/20", "0-5"), field(0, 23, "9-17", "*/6", "0-23"), field(1, 31, "1-31", "1-5", "*/10"),
			field(1, 12, "1-12", "1-3"), field(0, 6, "1-5", "0-6", "0,6")}, " ")
		words := Words(spec, "UTC")
		if words == "" {
			continue
		}
		worded++
		p, err := Next(spec, "UTC", from, 60)
		if err != nil {
			t.Fatal(err)
		}
		if had, ok := runs[words]; ok && !slices.EqualFunc(had, p.Next, time.Time.Equal) {
			t.Fatalf("%q and %q both read %q", of[words], spec, words)
		}
		runs[words], of[words] = p.Next, spec
	}
	if worded < 1000 {
		t.Fatalf("only %d of 4000 schedules have words", worded)
	}
}

// A schedule with a field that names no time is refused for a job. One stored
// before it was is read as it always was, and has no words.
func TestAScheduleWithAnEmptyField(t *testing.T) {
	for spec, runs := range map[string]bool{
		", 9 * * *": false, "0 , * * *": false, "0 9 , * *": false, "0 9 * , *": false, "0 9 * * ,": false,
		"0 9 , * 1": true, "0 9 1 * ,": true,
	} {
		if err := Validate(spec, "Europe/London"); !errors.Is(err, ErrCronInvalid) || !errors.Is(err, ErrCronRefused) {
			t.Errorf("Validate(%q) = %v, want a refusal", spec, err)
		}
		if got := Words(spec, "Europe/London"); got != "" {
			t.Errorf("Words(%q) = %q", spec, got)
		}
		if p, err := Next(spec, "Europe/London", at(t, "2027-01-01T00:00:00Z"), 1); err != nil || (len(p.Next) == 1) != runs {
			t.Errorf("Next(%q) = %v, %v", spec, p.Next, err)
		}
	}
}

// No text a schedule may be makes Words panic, nor speak for one that never
// runs or that no job may have.
func FuzzWords(f *testing.F) {
	for _, s := range []string{"0 9 * * 1", "0 9 * * ,", "0 , * * *", "0 9 , * 1", "*/5 0-23/2 1,15 * 1-5", "0 9 31 2 *", "@daily", "@every 90m", "? ? ? ? ?", "0 9 ,,1 JAN MON-FRI"} {
		f.Add(s, "Europe/London")
	}
	f.Fuzz(func(t *testing.T, spec, zone string) {
		if words := Words(spec, zone); words != "" && Validate(spec, zone) != nil {
			t.Errorf("Words(%q) = %q, but no job may have it", spec, words)
		}
	})
}
