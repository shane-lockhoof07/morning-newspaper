package edition

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Small models are bad at dates: told of an interview on December 17, one
// wrote that it was "tomorrow". So the sums are done here, and the model is
// told in words how far away each date is.

const longDay = "Monday, January 2"

const monthPat = `(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\b\.?`

var (
	reMonthDay = regexp.MustCompile(`(?i)\b` + monthPat + `\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s+(\d{4})\b)?`)
	reDayMonth = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+` + monthPat + `(?:,?\s+(\d{4})\b)?`)
	reISODate  = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	reUSDate   = regexp.MustCompile(`\b(\d{1,2})/(\d{1,2})/(\d{4})\b`)
)

// datesIn finds the calendar dates written in text, each once. A date
// without a year is the one nearest to today.
func datesIn(text string, today time.Time) []time.Time {
	today = midnight(today)
	var out []time.Time
	seen := map[time.Time]bool{}
	add := func(year, month, day string) {
		m, _ := strconv.Atoi(month)
		if m == 0 && len(month) >= 3 {
			m = (strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(month[:3])) + 3) / 3
		}
		d, _ := strconv.Atoi(day)
		y, _ := strconv.Atoi(year)
		guess := y == 0
		if guess {
			y = today.Year()
		}
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if guess {
			if n := daysBetween(today, t); n > 183 {
				t = time.Date(y-1, time.Month(m), d, 0, 0, 0, 0, time.UTC)
			} else if n < -183 {
				t = time.Date(y+1, time.Month(m), d, 0, 0, 0, 0, time.UTC)
			}
		}
		if t.Day() != d || int(t.Month()) != m || seen[t] {
			return // not a real date, or already found
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, m := range reMonthDay.FindAllStringSubmatch(text, -1) {
		add(m[3], m[1], m[2])
	}
	for _, m := range reDayMonth.FindAllStringSubmatch(text, -1) {
		add(m[3], m[2], m[1])
	}
	for _, m := range reISODate.FindAllStringSubmatch(text, -1) {
		add(m[1], m[2], m[3])
	}
	for _, m := range reUSDate.FindAllStringSubmatch(text, -1) {
		add(m[3], m[1], m[2])
	}
	return out
}

// dateNotes says how far away each date in text is, for a prompt:
// "Thursday, December 17 is 5 days from now". Empty without dates.
func dateNotes(text string, today time.Time) string {
	var notes []string
	for _, d := range datesIn(text, today) {
		notes = append(notes, d.Format(longDay)+" is "+whenIs(d, today))
	}
	return strings.Join(notes, "; ")
}

func whenIs(d, today time.Time) string {
	switch n := daysBetween(today, d); {
	case n == 0:
		return "today"
	case n == 1:
		return "tomorrow"
	case n == -1:
		return "yesterday"
	case n < 0:
		return fmt.Sprintf("%d days ago", -n)
	default:
		return fmt.Sprintf("%d days from now", n)
	}
}

// midnight is t's calendar day, free of time zones and clock changes.
func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func daysBetween(from, to time.Time) int {
	return int(midnight(to).Sub(midnight(from)).Hours() / 24)
}
