package logic

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/db"
	"ai-newspaper/internal/store"
)

// Every shipped puzzle is sound and has one solution, and there are plenty
// for each day of the week.
func TestStock(t *testing.T) {
	for _, kind := range Types {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			all, err := Stock(kind)
			if err != nil {
				t.Fatal(err)
			}
			byLevel, seen := map[int]int{}, map[string]bool{}
			for i, s := range all {
				if err := s.Check(); err != nil || s.Type != kind || seen[s.Solution] {
					t.Fatalf("puzzle %d: %v (type %s, repeated %v)", i, err, s.Type, seen[s.Solution])
				}
				byLevel[s.Level]++
				seen[s.Solution] = true
			}
			for l := 1; l <= 7; l++ {
				if byLevel[l] < 50 {
					t.Errorf("%d for level %d", byLevel[l], l)
				}
			}
		})
	}
}

func testStore(t *testing.T) *store.Store {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := db.Migrate(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	return &store.Store{DB: conn}
}

func TestThePlan(t *testing.T) {
	sudoku, rotating := map[string]bool{}, map[string]bool{}
	monday := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
	for i := range 28 {
		d := monday.AddDate(0, 0, i)
		ps := plan(d)
		for n, p := range ps {
			if n < 4 && p.level != i%7+1 {
				t.Errorf("%s: %s at level %d", d.Format("Mon"), p.slot, p.level)
			}
		}
		sudoku[ps[0].kind+d.Weekday().String()] = true
		if ps[4].kind != ps[6].kind || ps[4].level != 1 || ps[5].level != 3 || ps[6].level != 5 {
			t.Errorf("%s: %+v", d.Format("Mon"), ps[4:])
		}
		rotating[ps[4].kind] = true
		if saturday := d.Weekday() == time.Saturday; saturday != (len(ps) == 10) || saturday && (ps[4].kind != Untangle || !PaperOnly(ps[7].slot) || ps[7].kind == Untangle) {
			t.Errorf("%s: %d puzzles", d.Format("Mon"), len(ps))
		}
	}
	if len(sudoku) != 28 || len(rotating) != 7 {
		t.Errorf("%d kinds of sudoku and days, %d other kinds", len(sudoku), len(rotating))
	}
}

func TestPickAvoidsUsed(t *testing.T) {
	ctx, st := context.Background(), testStore(t)
	all, err := Games(LightUp)
	if err != nil {
		t.Fatal(err)
	}
	left := ""
	for i, g := range all {
		if g.Level != 1 {
			continue
		}
		if left == "" {
			left = g.Solution
			continue
		}
		if err := st.SaveLogic(ctx, store.LogicPuzzle{Date: fmt.Sprint(i), Slot: Easy, Type: LightUp, Level: 1, Puzzle: "{}", Solution: g.Solution}); err != nil {
			t.Fatal(err)
		}
	}
	p := planned{Easy, LightUp, 1}
	for range 5 {
		if got, err := pick(ctx, st, p, nil, rand.IntN); err != nil || got.Solution != left {
			t.Fatalf("picked a used one: %v", err)
		}
	}
	st.SaveLogic(ctx, store.LogicPuzzle{Date: "x", Slot: Easy, Type: LightUp, Puzzle: "{}", Solution: left})
	if _, err := pick(ctx, st, p, nil, rand.IntN); err != nil {
		t.Errorf("all used: %v", err)
	}
}

// Every other shipped puzzle opens, and its solution follows the rules.
func TestGames(t *testing.T) {
	for _, kind := range Tapped {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			all, err := Games(kind)
			if err != nil {
				t.Fatal(err)
			}
			levels, seen := map[int]int{}, map[string]bool{}
			for _, g := range all {
				levels[g.Level]++
				if seen[g.Solution] {
					t.Errorf("%s is there twice", g.Game)
				}
				seen[g.Solution] = true
				switch kind {
				case Towers:
					s, err := OpenTowers(g.Game)
					if err != nil || s.Verify(g.Solution) != nil {
						t.Fatalf("%s: %v", g.Game, err)
					}
				case Untangle:
					u, err := OpenTangle(g.Game)
					if err != nil {
						t.Fatal(err)
					}
					p, err := ReadPoints(g.Solution, u.Dots)
					if err != nil || len(u.Crossings(p)) != 0 || len(u.Crossings(u.Start())) == 0 {
						t.Fatalf("%s: %v", g.Game, err)
					}
				default:
					o, err := Open(kind, g.Game)
					if err != nil {
						t.Fatal(err)
					}
					s := o.Scene()
					if err := o.Verify(g.Solution); err != nil || !s.Valid(g.Solution) || len(Mistakes(kind, g.Solution, g.Solution)) != 0 {
						t.Fatalf("%s: %v", g.Game, err)
					}
					if o.Verify(s.Blank()) == nil {
						t.Fatalf("%s: an empty board is fine", g.Game)
					}
				}
			}
			want := []int{1, 3, 5}
			if kind == Rectangles || kind == Towers || kind == Tracks {
				want = []int{1, 2, 3, 4, 5, 6, 7}
			}
			for _, l := range want {
				if levels[l] < 100 {
					t.Errorf("%d at level %d", levels[l], l)
				}
			}
		})
	}
}

// Changing any one spot of a solution breaks a rule: the checks have teeth.
func TestVerifyRefuses(t *testing.T) {
	for _, kind := range Tapped {
		if !HasScene(kind) {
			continue
		}
		all, err := Games(kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range all[:5] {
			o, err := Open(kind, g.Game)
			if err != nil {
				t.Fatal(err)
			}
			for i := range g.Solution {
				b := []byte(g.Solution)
				if b[i]++; kind == Map && b[i] > '4' || kind == Bridges && b[i] > '2' {
					b[i] = '0'
				} else if kind != Map && kind != Bridges {
					b[i] = '0' + (g.Solution[i] - '0') ^ 1
				}
				if o.Verify(string(b)) == nil {
					t.Errorf("%s %s: spot %d can be %c too", kind, g.Game, i, b[i])
				}
			}
		}
	}
	if _, err := Open(Map, "15x12n20:zz"); err == nil {
		t.Error("opened half a map")
	}
}

func TestTapping(t *testing.T) {
	g, err := Open(Tents, HelpFor(Tents).Example.Game)
	if err != nil {
		t.Fatal(err)
	}
	s := g.Scene()
	state := s.Blank()
	i := s.Nearest(8+25, 8+5) // the third square of the top row
	for _, want := range []byte("120") {
		if state = s.Tap(state, i); state[i] != want {
			t.Errorf("%s, not %c", state, want)
		}
	}
	notes := strings.Repeat("2", len(state))
	if Plain(Tents, notes) != s.Blank() || Plain(Bridges, "012") != "012" {
		t.Error("notes aren't left out of the answer")
	}
	solution, _ := g.Answer(HelpFor(Tents).Example.Move)
	if n := len(Mistakes(Tents, notes, solution)); n != 3 {
		t.Errorf("%d wrong crosses, not the 3 where tents go", n)
	}
	if n := len(Mistakes(Bridges, "1012", "2011")); n != 1 {
		t.Errorf("%d wrong bridges", n)
	}
	if s.Valid(state+"0") || s.Valid(strings.Repeat("3", len(state))) {
		t.Error("a state that doesn't fit is fine")
	}
	if b, err := s.PNG(300, solution, map[int]bool{0: true}); err != nil || !strings.HasPrefix(string(b), "\x89PNG") {
		t.Errorf("the picture: %v", err)
	}
}

func TestCrossings(t *testing.T) {
	u, err := OpenTangle("4:0-1,1-2,2-3,0-3")
	if err != nil {
		t.Fatal(err)
	}
	for places, want := range map[string]int{
		"0,0 100,0 100,100 0,100": 0,
		"0,0 100,100 100,0 0,100": 2,
		"0,0 100,0 50,0 50,80":    3, // one line lies along another, and a third ends on it
	} {
		p, err := ReadPoints(places, 4)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(u.Crossings(p)); n != want {
			t.Errorf("%s: %d crossed lines, not %d", places, n, want)
		}
	}
	for _, bad := range []string{"", "1,1", "1,1 2,2 3,3 4,x", "1,1 2,2 3,3 4,1001"} {
		if _, err := ReadPoints(bad, 4); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestCheckRefuses(t *testing.T) {
	all, err := Stock(Killer)
	if err != nil {
		t.Fatal(err)
	}
	ok := *all[0].Sudoku
	for name, spoil := range map[string]func(*Sudoku){
		"a wrong sum":        func(s *Sudoku) { s.Cages[0].Sum++ },
		"a missing cage":     func(s *Sudoku) { s.Cages = s.Cages[1:] },
		"a wrong solution":   func(s *Sudoku) { s.Solution = s.Solution[1:] + s.Solution[:1] },
		"many solutions":     func(s *Sudoku) { s.Type, s.Cages = Classic, nil },
		"dots on the killer": func(s *Sudoku) { s.Dots = []Dot{{A: 0, B: 1}} },
	} {
		s := ok
		s.Cages = append([]Cage{}, ok.Cages...)
		spoil(&s)
		if s.Check() == nil {
			t.Errorf("%s was fine", name)
		}
	}
}

func TestFromTatham(t *testing.T) {
	const id = "3x3:a2_5a4a1g9a2e2a3a7a4b5a8c3a2b2a6a5a1e4a3g6a9f1_5a"
	if _, _, err := FromTatham(id); err == nil { // a jigsaw's numbers aren't a classic
		t.Error("solved a puzzle without one solution")
	}
	s, _, err := FromTatham("9j:a2_5f4a1g9a2e2a3a7a4b5a8c3a2b2a6a5a1e4a3g6a9f1_5a,bccbba_ac_____bbdb___adc__aeddccda_daaac_b_ab_baabaebb")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check(); err != nil || s.Type != Jigsaw || !strings.HasPrefix(s.Givens, ".25......4.1") {
		t.Errorf("%v %+v", err, s)
	}
	for _, bad := range []string{"", "9j:a", "5x5:a", "3x3:zzzd", "9j:zzzc,zz"} {
		if _, _, err := FromTatham(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestMakeKropki(t *testing.T) {
	for level := 1; level <= 7; level++ {
		if err := MakeKropki(rand.New(rand.NewPCG(1, uint64(level))), level).Check(); err != nil {
			t.Errorf("level %d: %v", level, err)
		}
	}
}

// The other examples are solved, and every kind has all its help.
func TestGameExamples(t *testing.T) {
	for _, kind := range Tapped {
		h := HelpFor(kind)
		if h.Name == "" || h.Play == "" || len(h.Rules) == 0 || len(h.Example.Text) == 0 || h.Example.Text[0] == "EXAMPLE" {
			t.Errorf("%s: %+v", kind, h)
		}
		if kind == Untangle {
			continue
		}
		if _, err := NewStocked(kind, h.Example.Game, h.Example.Move, 1); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

// The examples follow the rules they explain.
func TestExamples(t *testing.T) {
	for _, kind := range Types {
		h := HelpFor(kind)
		ex := h.Example
		if h.Name == "" || len(h.Rules) == 0 || len(ex.Text) == 0 || len(ex.Digits) != ex.Wide*ex.High {
			t.Fatalf("%s: %+v", kind, h)
		}
		at := func(i int) int { return int(ex.Digits[i] - '0') }
		groups := map[string]map[int]bool{}
		put := func(group string, i int) {
			if groups[group] == nil {
				groups[group] = map[int]bool{}
			}
			if groups[group][at(i)] {
				t.Errorf("%s: %d is twice in %s", kind, at(i), group)
			}
			groups[group][at(i)] = true
		}
		for i := range ex.Digits {
			put("row "+string(rune('1'+i/ex.Wide)), i)
			put("column "+string(rune('1'+i%ex.Wide)), i)
			if ex.Regions != "" {
				put("region "+ex.Regions[i:i+1], i)
			}
		}
		for _, c := range ex.Cages {
			sum := 0
			for _, i := range c.Cells {
				sum += at(i)
			}
			if sum != c.Sum {
				t.Errorf("%s: a cage of %d adds up to %d", kind, c.Sum, sum)
			}
		}
		if kind == Kropki {
			dots := map[int]Dot{}
			for _, d := range ex.Dots {
				dots[d.A] = d
			}
			for i := range ex.Wide - 1 {
				table := &none
				if d, ok := dots[i]; ok && d.Black {
					table = &black
				} else if ok {
					table = &white
				}
				if table[at(i)]&(1<<at(i+1)) == 0 {
					t.Errorf("the dot after square %d is wrong", i)
				}
			}
		}
	}
}

func TestMakeOnce(t *testing.T) {
	ctx, st := context.Background(), testStore(t)
	d := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC) // a Saturday
	if n, err := Missing(ctx, st, d); err != nil || n != 10 {
		t.Errorf("%d missing, %v", n, err)
	}
	for range 2 {
		if err := Make(ctx, st, d, nil); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := st.LogicFor(ctx, "u", "", 99)
	if err != nil || len(ps) != 10 {
		t.Fatalf("%v, %d puzzles", err, len(ps))
	}
	for i, p := range ps {
		if p.Slot != Slots[i] || (p.Link == "") != (p.Type == Kropki) {
			t.Errorf("%+v", p)
		}
	}
	if n, err := Missing(ctx, st, d); err != nil || n != 0 {
		t.Errorf("%d missing, %v", n, err)
	}
}

func TestOwnSudoku(t *testing.T) {
	ctx, st := context.Background(), testStore(t)
	all, err := Stock(Killer)
	if err != nil {
		t.Fatal(err)
	}
	row := Own{Stocked: all[0], Credit: "Someone", Link: "https://example.com/1"}
	write := func(o Own) string {
		b, _ := json.Marshal(o)
		path := filepath.Join(t.TempDir(), "own.jsonl")
		if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	own, err := ReadOwn(write(row))
	if err != nil || len(own) != 1 {
		t.Fatalf("%d, %v", len(own), err)
	}
	p := planned{SudokuSlot, Killer, row.Level}
	got, err := pick(ctx, st, p, own, rand.IntN)
	if err != nil || got.Solution != row.Solution || got.Credit != "Someone" || got.Link != row.Link {
		t.Errorf("%+v, %v", got, err)
	}
	got.Date = "2026-01-01"
	if err := st.SaveLogic(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, err := pick(ctx, st, p, own, rand.IntN); err != nil || got.Link != TathamLink {
		t.Errorf("once it's used: %+v, %v", got, err)
	}
	for name, spoil := range map[string]func(*Own){
		"no credit":     func(o *Own) { o.Credit = "" },
		"another link":  func(o *Own) { o.Link = "javascript:alert(1)" },
		"another level": func(o *Own) { o.Level = 8 },
		"another type":  func(o *Own) { o.Sudoku = &Sudoku{Type: "../x", Givens: o.Givens, Solution: o.Solution} },
		"a wrong cage": func(o *Own) {
			s := *o.Sudoku
			s.Cages = slices.Clone(s.Cages)
			s.Cages[0].Sum++
			o.Sudoku = &s
		},
		"a wrong solution": func(o *Own) {
			s := *o.Sudoku
			s.Solution = s.Solution[1:] + s.Solution[:1]
			o.Sudoku = &s
		},
		"no cages": func(o *Own) { o.Sudoku = &Sudoku{Type: Killer, Givens: o.Givens, Solution: o.Solution} },
	} {
		bad := row
		spoil(&bad)
		if _, err := ReadOwn(write(bad)); err == nil {
			t.Errorf("%s is fine", name)
		}
	}
}
