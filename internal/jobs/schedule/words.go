package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// maxTimes and maxDays are the most times of day and days of the month Words
// lists.
const (
	maxTimes = 6
	maxDays  = 6
)

// Words is when a schedule runs, with its time zone, for a person to approve:
// "Every Monday at 09:00 (Europe/London)". It is "" for a schedule that has
// no short words, and for one that is not valid or never runs: words never leave a part of
// it out.
func Words(spec, zone string) string {
	parsed, _, err := parse(spec, zone)
	s, ok := parsed.(*cron.SpecSchedule)
	if err != nil || !ok || anyEmpty(s) {
		return ""
	}
	days, times := dayWords(s), timeWords(bits(s.Minute, 0, 59), bits(s.Hour, 0, 23))
	switch {
	case days == "" || times == "":
		return ""
	case strings.HasPrefix(times, "at "):
		return strings.ToUpper(days[:1]) + days[1:] + " " + times + " (" + zone + ")"
	}
	return times + ", " + strings.TrimSuffix(days, ",") + " (" + zone + ")"
}

// bits are the values from lo to hi that field has.
func bits(field uint64, lo, hi int) []int {
	var out []int
	for v := lo; v <= hi; v++ {
		if field&(1<<v) != 0 {
			out = append(out, v)
		}
	}
	return out
}

// dayWords is the days s runs on. With both a day of the month and a weekday
// given, cron runs on either.
func dayWords(s *cron.SpecSchedule) string {
	dom, dow, months := bits(s.Dom, 1, 31), bits(s.Dow, 0, 6), bits(s.Month, 1, 12)
	either := s.Dom&starBit == 0 && s.Dow&starBit == 0
	var parts []string
	if every := len(dom) == 31 && len(dow) == 7 || either && (len(dom) == 31 || len(dow) == 7); !every {
		if len(dom) > maxDays && len(dom) < 31 {
			return ""
		}
		if len(dom) < 31 {
			day := "day "
			if len(dom) > 1 {
				day = "days "
			}
			parts = append(parts, "on "+day+list(dom, strconv.Itoa)+" of the month")
		}
		if len(dow) < 7 {
			parts = append(parts, weekdays(dow))
		}
	}
	out := strings.Join(parts, " and ")
	if out == "" {
		out = "every day"
	}
	if len(months) < 12 {
		out += ", in " + list(months, func(m int) string { return time.Month(m).String() }) + ","
	}
	return out
}

func weekdays(dow []int) string {
	if len(dow) == 5 && dow[0] == 1 && dow[4] == 5 {
		return "Monday to Friday"
	}
	// The week starts on Monday; Sunday is cron's 0.
	if dow[0] == 0 {
		dow = append(dow[1:len(dow):len(dow)], 0)
	}
	return "every " + list(dow, func(d int) string { return time.Weekday(d).String() })
}

// timeWords is the times of day in the minutes of the hours, starting with
// "at " when it lists them.
func timeWords(minutes, hours []int) string {
	clock := func(h, m int) string { return fmt.Sprintf("%02d:%02d", h, m) }
	if len(minutes)*len(hours) <= maxTimes {
		var times []int
		for _, h := range hours {
			for _, m := range minutes {
				times = append(times, h*60+m)
			}
		}
		return "at " + list(times, func(t int) string { return clock(t/60, t%60) })
	}
	every := ""
	if n := 60 / len(minutes); 60%len(minutes) == 0 && len(minutes) > 1 && evenly(minutes, n) {
		every = fmt.Sprintf("Every %d minutes", n)
		if n == 1 {
			every = "Every minute"
		}
	}
	switch last := len(hours) - 1; {
	case last == 23 && every != "":
		return every
	case last == 23 && len(minutes) == 1 && minutes[0] == 0:
		return "Every hour on the hour"
	case last == 23 && len(minutes) <= maxTimes:
		return "Every hour at " + list(minutes, func(m int) string { return fmt.Sprintf(":%02d", m) })
	case every != "" && hours[last]-hours[0] == last:
		return every + " from " + clock(hours[0], 0) + " to " + clock(hours[last], minutes[len(minutes)-1])
	}
	return ""
}

// evenly reports whether minutes are 0, n, 2n and so on.
func evenly(minutes []int, n int) bool {
	for i, m := range minutes {
		if m != i*n {
			return false
		}
	}
	return true
}

// list is vs as "a, b and c".
func list(vs []int, word func(int) string) string {
	var out strings.Builder
	for i, v := range vs {
		switch {
		case i == 0:
		case i == len(vs)-1:
			out.WriteString(" and ")
		default:
			out.WriteString(", ")
		}
		out.WriteString(word(v))
	}
	return out.String()
}
