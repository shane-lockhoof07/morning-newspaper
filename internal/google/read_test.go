package google

import "testing"

func TestWhose(t *testing.T) {
	for _, c := range []struct {
		cal  string
		e    calEvent
		want string
	}{
		{"Keara's Schedule", calEvent{Creator: person{Email: "k@example.com", DisplayName: "Keara McGraw"}}, "Keara"},
		{"James’ Work", calEvent{}, "James"},
		{"Family", calEvent{Creator: person{Email: "k@example.com", DisplayName: "Keara McGraw"}}, "Keara"},
		// The calendar organizing its own events is not a person.
		{"Family", calEvent{Creator: person{Email: "x1@group.calendar.google.com", DisplayName: "Family"},
			Organizer: person{Email: "x1@group.calendar.google.com", DisplayName: "Family"}}, ""},
		{"Keara", calEvent{Creator: person{Email: "k@example.com", DisplayName: "Keara's Schedule"}}, "Keara"},
		{"Family", calEvent{Creator: person{Email: "élodie.martin@example.com"}}, "Élodie"},
		{"keara.mcgraw@gmail.com", calEvent{Creator: person{Email: "keara.mcgraw@gmail.com"}}, "Keara"},
		{"Family", calEvent{Creator: person{Email: "abc123@group.calendar.google.com"}}, ""},
		{"Family", calEvent{}, ""},
	} {
		if got := whose(c.cal, c.e); got != c.want {
			t.Errorf("whose(%q) = %q, want %q", c.cal, got, c.want)
		}
	}
	if (calEvent{Creator: person{Self: true}}).mine() != true || (calEvent{}).mine() {
		t.Error("mine")
	}
}
