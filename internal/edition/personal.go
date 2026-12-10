package edition

import (
	"sort"
	"strings"
	"time"

	"ai-newspaper/internal/store"
)

// Personal builds the reader's own sections from their private sources:
// "Your day" (calendar, today and tomorrow) and "Your inbox" (the last
// day's mail). now must be in the reader's time zone.
func Personal(items []store.DigestItem, now time.Time) []store.SectionInput {
	var out []store.SectionInput
	if sec, ok := calendarSection(items, now); ok {
		out = append(out, sec)
	}
	if sec, ok := mailSection(items, now); ok {
		out = append(out, sec)
	}
	return out
}

// calendarSection lists the events of the latest calendar fetch: an event
// deleted since an earlier fetch must not be printed.
func calendarSection(items []store.DigestItem, now time.Time) (store.SectionInput, bool) {
	loc := now.Location()
	latest := map[int64]time.Time{}
	for _, it := range items {
		if it.SourceKind == "google_calendar" && it.FetchedAt.After(latest[it.SourceID]) {
			latest[it.SourceID] = it.FetchedAt
		}
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	type ev struct {
		start time.Time
		m     map[string]any
	}
	days := [2][]ev{}
	seen := map[string]bool{}
	for _, it := range items {
		if it.SourceKind != "google_calendar" || !it.FetchedAt.Equal(latest[it.SourceID]) {
			continue
		}
		start, err := time.Parse(time.RFC3339, str(it.Data["start"]))
		if err != nil {
			continue
		}
		end, _ := time.Parse(time.RFC3339, str(it.Data["end"]))
		allDay, _ := it.Data["all_day"].(bool)
		for d := 0; d < 2; d++ {
			dayStart, dayEnd := today.AddDate(0, 0, d), today.AddDate(0, 0, d+1)
			// On this day: starts that day, or (all-day / multi-day) spans it.
			if !(start.Before(dayEnd) && (end.After(dayStart) || !start.Before(dayStart))) {
				continue
			}
			key := it.Title + "|" + start.String() + "|" + string(rune('0'+d))
			if seen[key] {
				continue // the same event on two calendars
			}
			seen[key] = true
			m := map[string]any{"title": it.Title, "calendar": str(it.Data["calendar"]), "item": it.ID}
			if loc := str(it.Data["location"]); loc != "" {
				m["location"] = loc
			}
			if it.URL != "" {
				m["url"] = it.URL
			}
			switch {
			case allDay:
				m["time"] = "All day"
			case start.Before(dayStart):
				m["time"] = "Continues"
			default:
				t := start.In(loc).Format("3:04 PM")
				if !end.IsZero() && end.Before(dayEnd) {
					t += " – " + end.In(loc).Format("3:04 PM")
				}
				m["time"] = t
			}
			days[d] = append(days[d], ev{start, m})
		}
	}
	if len(latest) == 0 {
		return store.SectionInput{}, false
	}
	var out []any
	for d, list := range days {
		sort.SliceStable(list, func(i, j int) bool { return list[i].start.Before(list[j].start) })
		var evs []any
		for _, e := range list {
			evs = append(evs, e.m)
		}
		day := today.AddDate(0, 0, d)
		label := day.Format("Monday, January 2")
		out = append(out, map[string]any{"label": label, "date": day.Format("2006-01-02"), "events": evs})
	}
	return store.SectionInput{Kind: "calendar", Status: "ok", Content: map[string]any{"days": out}}, true
}

// mailSection is the last day's mail: mail from people before newsletters.
// The AI later keeps only what matters and says what each is about.
func mailSection(items []store.DigestItem, now time.Time) (store.SectionInput, bool) {
	var mails []store.DigestItem
	have := false
	for _, it := range items {
		if it.SourceKind != "gmail" {
			continue
		}
		have = true
		if now.Sub(it.PublishedAt) > Window {
			continue
		}
		mails = append(mails, it)
	}
	if !have {
		return store.SectionInput{}, false
	}
	sort.SliceStable(mails, func(i, j int) bool {
		bi, _ := mails[i].Data["bulk"].(bool)
		bj, _ := mails[j].Data["bulk"].(bool)
		if bi != bj {
			return !bi
		}
		return mails[i].PublishedAt.After(mails[j].PublishedAt)
	})
	const printed, choose = 6, 25
	var arts []store.ArticleInput
	var cands []int64
	for i, m := range mails {
		if i >= choose {
			break
		}
		cands = append(cands, m.ID)
		if i < printed {
			arts = append(arts, store.ArticleInput{ItemID: m.ID, SourceID: m.SourceID, SourceName: sender(m),
				Headline: m.Title, Summary: Shorten(m.Body, 220), URL: m.URL, Topic: "Mail", PublishedAt: m.PublishedAt})
		}
	}
	return store.SectionInput{Kind: "mail", NeedsAI: len(cands) > 0, Status: "fallback", Provider: "none", Articles: arts,
		Content: map[string]any{"title": "Your inbox", "limit": printed, "candidates": cands}}, true
}

func sender(it store.DigestItem) string {
	if s := strings.TrimSpace(str(it.Data["from"])); s != "" {
		return s
	}
	if s := str(it.Data["address"]); s != "" {
		return s
	}
	return "Unknown sender"
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
