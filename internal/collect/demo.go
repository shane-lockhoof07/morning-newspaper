package collect

import (
	"context"
	"fmt"
	"time"

	"ai-newspaper/internal/store"
)

// Demo returns made-up items for any source and never touches the network.
type Demo struct{}

func (Demo) Collect(_ context.Context, src store.Source) ([]store.Item, error) {
	today := time.Now().Format("2006-01-02")
	switch src.Kind {
	case "weather":
		return []store.Item{{ExternalID: "forecast:" + today, Title: src.Name + ": Partly cloudy, high 54°F, low 31°F",
			Data: map[string]any{"place": src.Name, "today": map[string]any{"date": today, "high": 54, "low": 31,
				"condition": "Partly cloudy", "rain_chance": 10}}}}, nil
	case "workout":
		// The demo reader's day (seedDemo), wherever the server is.
		if loc, err := time.LoadLocation("America/Denver"); err == nil {
			today = time.Now().In(loc).Format("2006-01-02")
		}
		return []store.Item{workoutDay(today, []workoutSession{{Title: "Easy run", StartTime: "06:30", DurationMin: 45, Distance: "4.5 mi",
			Description: "- 10 min easy to warm up\n- 30 min steady\n  - able to hold a conversation\n- 5 min walk"}})}, nil
	case "rss":
		topic := src.Config["topic"]
		var out []store.Item
		for i, h := range []string{
			"Researchers report a cheaper way to recycle lithium batteries",
			"City council approves a new protected bike lane downtown",
			"Small telescope network spots a rare stellar flare",
		} {
			out = append(out, store.Item{ExternalID: fmt.Sprintf("demo:%d:%d", src.ID, i),
				URL: "https://example.com/", Title: h, Body: "A sample article summary used in demo mode.",
				Data: map[string]any{"feed": src.Name, "topic": topic}, PublishedAt: time.Now().Add(-time.Duration(i+1) * time.Hour)})
		}
		return out, nil
	case "search":
		var out []store.Item
		for i, h := range []string{
			"Archaeologists uncover a Bronze Age workshop under a car park",
			"Ancient DNA traces how early farmers crossed the Alps",
		} {
			out = append(out, store.Item{ExternalID: fmt.Sprintf("demo:%d:%d", src.ID, i), URL: "https://example.com/", Title: h,
				Data:        map[string]any{"feed": src.Name, "topic": src.Config["topic"], "publisher": []string{"Example Science", "The Example Times"}[i]},
				PublishedAt: time.Now().Add(-time.Duration(i+2) * time.Hour)})
		}
		return out, nil
	}
	return nil, errUnavailable("Not available in demo mode.")
}
