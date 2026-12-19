package puzzle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ai-newspaper/internal/ai"
)

func TestSampleGrids(t *testing.T) {
	minis, err := SampleMinis()
	if err != nil || len(minis) != 10 {
		t.Fatalf("%d minis, %v", len(minis), err)
	}
	n := 0
	for _, g := range minis {
		n += len(g.Entries())
	}
	if n != 100 {
		t.Errorf("%d answers in the minis", n)
	}
	dailies, err := SampleDailies()
	if err != nil || len(dailies) != 1 || dailies[0].Size != 15 {
		t.Fatalf("dailies %v %v", dailies, err)
	}
}

func TestEntriesAreNumbered(t *testing.T) {
	g, err := ParseGrid("#VIA#LEGITAGILEMAVEN#NED#")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range g.Entries() {
		got = append(got, e.Label()+" "+e.Answer)
	}
	want := "1 Across VIA|4 Across LEGIT|6 Across AGILE|7 Across MAVEN|8 Across NED|" +
		"1 Down VEGAN|2 Down IGIVE|3 Down AILED|4 Down LAM|5 Down TEN"
	if strings.Join(got, "|") != want {
		t.Errorf("got %s", strings.Join(got, "|"))
	}
}

func TestParseGridRefuses(t *testing.T) {
	for _, s := range []string{"", "ABCD", "ABCDEFGH", "ab#def#hi", "AB#CDEFGH", "ABCBXXCXX", "#########"} {
		if _, err := ParseGrid(s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
}

func TestCheckClue(t *testing.T) {
	for _, c := range []struct {
		answer, clue string
		ok           bool
	}{
		{"STUN", "Shock", true},
		{"ART", "Part of a museum's collection", true},
		{"ART", "Modern art, e.g.", false},
		{"ACT", "Actor's job", false},
		{"INTWO", "How to cut a sandwich, in two", false},
		{"ADORE", "Adoring fans do this", true}, // only ADOR shared: the solver check is the backstop
		{"HONOR", "Honorable trait", false},
		{"BREAK", "Breaking news", false},
		{"MARSH", strings.Repeat("wet ", 30), false},
	} {
		if p := checkClue(c.answer, c.clue); (p == "") != c.ok {
			t.Errorf("%s / %s: %q", c.answer, c.clue, p)
		}
	}
}

func TestTidy(t *testing.T) {
	for in, want := range map[string]string{" Wet  land. ": "Wet land.", "It gets flooded.": "It gets flooded", "Moon-landing org.": "Moon-landing org."} {
		if got := tidy(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// fakeModel answers each call with the next function; the last one repeats.
type fakeModel struct {
	kinds   []string
	prompts []string
	answer  func(kind string, call int, prompt string) (string, error)
}

type fakeCall struct {
	*fakeModel
	kind string
}

func (f fakeCall) Provider() string { return "local" }
func (f fakeCall) Name() string     { return "fake" }
func (f fakeCall) Generate(_ context.Context, r ai.Request) (string, error) {
	f.kinds, f.prompts = append(f.kinds, f.kind), append(f.prompts, r.Prompt)
	return f.answer(f.kind, len(f.kinds), r.Prompt)
}

func (f *fakeModel) writer() *Writer {
	return &Writer{Model: func(kind, _ string) ai.Model { return fakeCall{f, kind} }}
}

var testGrid = Grid{Size: 3, Cells: "ABCDEFGHI"} // ABC DEF GHI, ADG BEH CFI
var testAnswers = []string{"ABC", "DEF", "GHI", "ADG", "BEH", "CFI"}

func cluesFor(clue func(string) string) string {
	var l []map[string]string
	for _, a := range testAnswers {
		l = append(l, map[string]string{"answer": strings.ToLower(a), "clue": clue(a)})
	}
	b, _ := json.Marshal(map[string]any{"clues": l})
	return string(b)
}

func TestWriteRetriesOnlyWhatFailed(t *testing.T) {
	f := &fakeModel{answer: func(kind string, call int, prompt string) (string, error) {
		if kind == "clue" {
			if call > 1 {
				return `{"clues":[{"answer":"GHI","clue":"Second try"},{"answer":"DEF","clue":"Second go"}]}`, nil
			}
			// DEF's clue gives the answer away, so it never reaches the solver.
			return cluesFor(func(a string) string {
				if a == "DEF" {
					return "Def leppard"
				}
				return "First try"
			}), nil
		}
		if strings.Contains(prompt, "ABC") || strings.Contains(prompt, "GHI") {
			t.Errorf("the solver was shown an answer:\n%s", prompt)
		}
		if call == 2 { // ABC, GHI, ADG, BEH, CFI: GHI is missed
			return `{"answers":[{"clue_number":1,"guesses":["xyz","a.b.c."]},{"clue_number":2,"guesses":["GOT"]},{"clue_number":3,"guesses":["ADG"]},{"clue_number":4,"guesses":["BEH"]},{"clue_number":5,"guesses":["CFI"]}]}`, nil
		}
		return `{"answers":[{"clue_number":1,"guesses":["DEF"]},{"clue_number":2,"guesses":["GHI"]}]}`, nil
	}}
	p, err := f.writer().Write(context.Background(), testGrid, "r")
	if err != nil || p.Problems() != 0 {
		t.Fatalf("%v\n%s", err, p.Text())
	}
	if got := strings.Join(f.kinds, " "); got != "clue solve clue solve" {
		t.Errorf("calls: %s", got)
	}
	if !strings.Contains(f.prompts[2], "a solver guessed GOT") || strings.Contains(f.prompts[2], "ABC") {
		t.Errorf("second prompt:\n%s", f.prompts[2])
	}
	if p.Clues[0].Attempts != 1 || p.Clues[2].Text != "Second try" {
		t.Errorf("%+v", p.Clues)
	}
}

func TestWriteFlagsWhatNeverWorks(t *testing.T) {
	f := &fakeModel{answer: func(kind string, _ int, _ string) (string, error) {
		if kind == "clue" {
			return cluesFor(func(string) string { return "Something" }), nil
		}
		return "not json", nil
	}}
	p, err := f.writer().Write(context.Background(), testGrid, "r")
	if err != nil || p.Problems() != 6 || len(f.kinds) != 3*maxAttempts {
		t.Errorf("%v, %d problems, %d calls", err, p.Problems(), len(f.kinds))
	}
	if !strings.Contains(p.Text(), "** not checked by solving") {
		t.Error(p.Text())
	}
}

func TestWriteStopsWhenTheModelIsAway(t *testing.T) {
	f := &fakeModel{answer: func(string, int, string) (string, error) {
		return "", fmt.Errorf("%w: asleep", ai.ErrUnavailable)
	}}
	if _, err := f.writer().Write(context.Background(), testGrid, "r"); !errors.Is(err, ai.ErrUnavailable) || len(f.kinds) != 1 {
		t.Errorf("%v after %d calls", err, len(f.kinds))
	}
}

func TestMisnumberedGuessesDontCountAgainstTheClues(t *testing.T) {
	// The first solve numbers every answer 3, its number of letters.
	f := &fakeModel{answer: func(kind string, call int, _ string) (string, error) {
		if kind == "clue" {
			return cluesFor(func(string) string { return "Fine" }), nil
		}
		var l []map[string]any
		for i, a := range testAnswers {
			n := i + 1
			if call == 2 {
				n = 3
			}
			l = append(l, map[string]any{"clue_number": n, "guesses": []string{a}})
		}
		b, _ := json.Marshal(map[string]any{"answers": l})
		return string(b), nil
	}}
	p, err := f.writer().Write(context.Background(), testGrid, "r")
	if got := strings.Join(f.kinds, " "); err != nil || p.Problems() != 0 || got != "clue solve solve" {
		t.Errorf("%v, calls %s\n%s", err, got, p.Text())
	}
}
