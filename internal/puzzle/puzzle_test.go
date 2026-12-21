package puzzle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/store"
)

// minStock is the least the stock should hold of each kind and tier.
var minStock = 10 // TODO: 300 once the full stock is in

func TestStock(t *testing.T) {
	for _, kind := range []string{Mini, Daily} {
		for level := Level(1); level <= 6; level += 2 {
			seen := map[string]bool{} // two levels may share one
			lines, err := Stock(kind, level)
			if err != nil || len(lines) < minStock {
				t.Fatalf("%s %d: %d grids, %v", kind, level, len(lines), err)
			}
			for _, l := range lines {
				g, err := ParseGrid(l)
				if err != nil || g.Size != Size(kind) || seen[l] {
					t.Fatalf("%s %d: %s: %v (repeated: %v)", kind, level, l, err, seen[l])
				}
				seen[l] = true
			}
		}
	}
}

func TestTheWeekGetsHarder(t *testing.T) {
	for d := time.Tuesday; d <= time.Saturday; d++ {
		if LevelFor(d) <= LevelFor(d-1) {
			t.Errorf("%s isn't harder than the day before", d)
		}
	}
	if l := LevelFor(time.Sunday); l != LevelFor(time.Thursday) || l.style() == "" {
		t.Errorf("Sunday is %d", l)
	}
	if pattern("BANKS", 0) != "B____" || pattern("BANKS", 1) != "B_N_S" || pattern("BANKS", 2) != "B_NK_" {
		t.Error("patterns")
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
	faults  string // the review finds fault with this answer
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
	if f.kind == "review" {
		m := map[string]any{}
		for i, line := range strings.Split(r.Prompt, "\n")[2:] {
			v := "good"
			if f.faults != "" && strings.Contains(line, " "+f.faults+":") {
				v = "bad"
			}
			m[fmt.Sprintf("%02d", i+1)] = map[string]string{"reason": "Wrong tense.", "verdict": v}
		}
		b, _ := json.Marshal(m)
		return string(b), nil
	}
	f.kinds, f.prompts = append(f.kinds, f.kind), append(f.prompts, r.Prompt)
	return f.answer(f.kind, len(f.kinds), r.Prompt)
}

func (f *fakeModel) writer() *Writer {
	return &Writer{Model: func(kind, _ string) ai.Model { return fakeCall{f, kind} }}
}

var testGrid = Grid{Size: 3, Cells: "ABCDEFGHI"} // ABC DEF GHI, ADG BEH CFI
var testAnswers = []string{"ABC", "DEF", "GHI", "ADG", "BEH", "CFI"}

func cluesFor(clue func(string) string) string {
	m := map[string]any{}
	for _, a := range testAnswers {
		m[a] = map[string]string{"as_written": strings.ToLower(a), "clue": clue(a)}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// guess is a solver's reply: one guess for each clue, in order.
func guess(guesses ...string) string {
	m := map[string]any{}
	for i, n := range numbers(len(guesses)) {
		m[n] = map[string]any{"guesses": []string{guesses[i]}}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestWriteRetriesOnlyWhatFailed(t *testing.T) {
	f := &fakeModel{answer: func(kind string, call int, prompt string) (string, error) {
		if kind == "clue" {
			if call > 1 {
				return `{"GHI":{"clue":"Second try"},"DEF":{"clue":"Second go"}}`, nil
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
			return guess("a.b.c.", "GOT", "ADG", "BEH", "CFI"), nil
		}
		return guess("DEF", "GHI"), nil
	}}
	p, err := f.writer().Write(context.Background(), testGrid, 1, "r")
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
	p, err := f.writer().Write(context.Background(), testGrid, 1, "r")
	if err != nil || p.Problems() != 6 || len(f.kinds) != 3*maxAttempts {
		t.Errorf("%v, %d problems, %d calls", err, p.Problems(), len(f.kinds))
	}
	if !strings.Contains(p.Text(), "** not checked") {
		t.Error(p.Text())
	}
}

func TestWriteStopsWhenTheModelIsAway(t *testing.T) {
	f := &fakeModel{answer: func(string, int, string) (string, error) {
		return "", fmt.Errorf("%w: asleep", ai.ErrUnavailable)
	}}
	if _, err := f.writer().Write(context.Background(), testGrid, 1, "r"); !errors.Is(err, ai.ErrUnavailable) || len(f.kinds) != 1 {
		t.Errorf("%v after %d calls", err, len(f.kinds))
	}
}

func TestAnUnusableReplyIsAskedForAgain(t *testing.T) {
	f := &fakeModel{answer: func(kind string, call int, _ string) (string, error) {
		switch {
		case call == 1:
			return "", &ai.StatusError{Who: "model-hub", Msg: "timed out"}
		case kind == "clue":
			return cluesFor(func(string) string { return "Fine" }), nil
		case call == 3:
			return guess("ABC"), nil // the others are missing
		}
		return guess(testAnswers...), nil
	}}
	p, err := f.writer().Write(context.Background(), testGrid, 1, "r")
	if got := strings.Join(f.kinds, " "); err != nil || p.Problems() != 0 || got != "clue clue solve solve" || p.Clues[0].Attempts != 1 {
		t.Errorf("%v, calls %s\n%s", err, got, p.Text())
	}
}

func TestTheEditorCanRejectAClue(t *testing.T) {
	f := &fakeModel{faults: "ABC"}
	f.answer = func(kind string, call int, _ string) (string, error) {
		if kind == "clue" {
			return cluesFor(func(string) string { return "Fine" }), nil
		}
		if call == 2 {
			return guess(testAnswers...), nil
		}
		return guess("ABC"), nil // only the rejected clue comes back
	}
	p, err := f.writer().Write(context.Background(), testGrid, 6, "r")
	if err != nil || p.Problems() != 1 || p.Clues[0].Problem != "the editor says: Wrong tense" {
		t.Errorf("%v\n%s", err, p.Text())
	}
}

// TestMaker runs a whole night against a model that solves everything it
// wrote: one mini and one daily, once, and never a puzzle with a bad clue.
func TestMaker(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := db.Migrate(ctx, conn); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: conn}
	var answers []string
	calls, honest := 0, false
	m := &Maker{Store: st, Log: slog.New(slog.DiscardHandler), RepairTime: 50 * time.Millisecond}
	m.Model = func(kind, _ string) ai.Model {
		f := &fakeModel{answer: func(kind string, _ int, prompt string) (string, error) {
			calls++
			if kind == "clue" {
				m := map[string]any{}
				answers = nil
				_, list, _ := strings.Cut(prompt, "answers:\n\n")
				for _, line := range strings.Split(list, "\n") {
					a, _, _ := strings.Cut(line, " ")
					answers = append(answers, a)
					m[a] = map[string]string{"clue": "Hm"}
				}
				b, _ := json.Marshal(m)
				return string(b), nil
			}
			if !honest {
				return guess(make([]string, len(answers))...), nil
			}
			return guess(answers...), nil
		}}
		return fakeCall{f, kind}
	}
	monday := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	if err := m.Make(ctx, monday); !errors.Is(err, ErrOff) {
		t.Fatalf("off: %v", err)
	}
	st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true})
	if err := m.Make(ctx, monday); err == nil {
		t.Fatal("nothing solvable: want an error")
	}
	if ps, _ := st.PuzzlesFor(ctx, "u", "", 9); len(ps) != 0 {
		t.Fatalf("printed puzzles with bad clues: %v", ps)
	}
	honest = true
	if err := m.Make(ctx, monday); err != nil {
		t.Fatal(err)
	}
	ps, err := st.PuzzlesFor(ctx, "u", "", 9)
	if err != nil || len(ps) != 2 || ps[0].Kind != Mini || ps[1].Kind != Daily || ps[0].Level != 1 || ps[0].Date != "2026-12-21" {
		t.Fatalf("%v %+v", err, ps)
	}
	for _, p := range ps {
		g, _ := ParseGrid(p.Cells)
		if len(p.Clues) != len(g.Entries()) {
			t.Errorf("%s: %d clues", p.Kind, len(p.Clues))
		}
	}
	calls = 0
	if err := m.Make(ctx, monday); err != nil || calls != 0 {
		t.Errorf("made them again: %v, %d calls", err, calls)
	}
}

func TestRepairSwapsOnlyAroundTheBadWord(t *testing.T) {
	all, err := ShippedWords()
	if err != nil || len(all) < 50000 {
		t.Fatalf("%d words, %v", len(all), err)
	}
	r, _ := RulesFor(Mini, "easy")
	f := &Filler{Words: NewWords(all, r), Limit: 10 * time.Second}
	lines, _ := Stock(Mini, 1) // a daily can take a minute, and fail
	for _, line := range lines[:3] {
		g, _ := ParseGrid(line)
		es := g.Entries()
		bad := es[len(es)/3].Answer
		fixed, ok := Repair(g, []string{bad}, f)
		if !ok {
			t.Errorf("no repair for %s in\n%s", bad, line)
			continue
		}
		fg, err := ParseGrid(fixed.Cells)
		if err != nil {
			t.Fatal(err)
		}
		changed := 0
		for i, e := range fg.Entries() {
			if e.Answer == bad {
				t.Errorf("%s is still there", bad)
			}
			if e.Answer != es[i].Answer {
				changed++
			}
		}
		if changed == 0 {
			t.Errorf("%d words changed", changed)
		}
		for i := range fixed.Cells {
			if (fixed.Cells[i] == '#') != (g.Cells[i] == '#') {
				t.Fatal("the pattern changed")
			}
		}
	}
}

func TestRebuildKeepsTheGoodClues(t *testing.T) {
	old := Rebuild(Puzzle{}, testGrid)
	for i := range old.Clues {
		old.Clues[i].Text, old.Clues[i].Problem = "clue "+old.Clues[i].Answer, ""
	}
	old.Clues[0].Problem = "bad"
	p := Rebuild(old, Grid{Size: 3, Cells: "XBCDEFGHI"}) // ABC and ADG are gone
	for _, c := range p.Clues {
		keep := c.Answer != "XBC" && c.Answer != "XDG"
		if keep != (c.Problem == "") || keep && c.Text != "clue "+c.Answer {
			t.Errorf("%+v", c)
		}
	}
}
