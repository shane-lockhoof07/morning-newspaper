package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/store"
)

const sudokuPath = "/paper/puzzles/2026-12-21/sudoku"

func saveSudoku(t *testing.T, e *env, kind, date string) *logic.Sudoku {
	t.Helper()
	all, err := logic.Stock(kind)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(all[0].Sudoku)
	p := store.LogicPuzzle{Date: date, Slot: logic.SudokuSlot, Type: kind, Level: 7, Puzzle: string(b), Solution: all[0].Solution}
	if kind != logic.Kropki {
		p.Credit, p.Link = "Simon Tatham's Portable Puzzle Collection", logic.TathamLink
	}
	if err := e.st.SaveLogic(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return all[0].Sudoku
}

// saveGame puts the first of a kind in a slot.
func saveGame(t *testing.T, e *env, kind, slot, date string) logic.StockedGame {
	t.Helper()
	all, err := logic.Games(kind)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(logic.GameRow{Game: all[0].Game})
	if err := e.st.SaveLogic(context.Background(), store.LogicPuzzle{Date: date, Slot: slot, Type: kind, Level: 1, Puzzle: string(b), Solution: all[0].Solution}); err != nil {
		t.Fatal(err)
	}
	return all[0]
}

func TestEveryKindCanBePlayed(t *testing.T) {
	e, c, id := puzzleEnv(t)
	ctx := context.Background()
	for i, kind := range logic.Tapped {
		date := fmt.Sprintf("2026-11-%02d", i+1)
		g := saveGame(t, e, kind, logic.Easy, date)
		path := "/paper/puzzles/" + date + "/easy"
		code, page, _ := e.get(c, path)
		if code != 200 || !strings.Contains(page, logic.HelpFor(kind).Name) || !strings.Contains(page, "Show an example") || !strings.Contains(page, "How to solve it") {
			t.Fatalf("%s: %d\n%s", kind, code, page)
		}
		if strings.Contains(page, g.Solution) {
			t.Errorf("%s: the page has the solution in it", kind)
		}
		state := func() *store.LogicPuzzle {
			p, err := e.st.LogicPuzzleFor(ctx, id, date, logic.Easy)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		if kind != logic.Towers {
			for _, bad := range []string{"9", "1,1", strings.Repeat("9", len(g.Solution))} {
				if code, _, _ := e.post(c, path, url.Values{"do": {"autosave"}, "state": {bad}}); code != 400 {
					t.Errorf("%s took %.20q: %d", kind, bad, code)
				}
			}
		}
		f := url.Values{"state": {g.Solution}}
		if kind == logic.Towers {
			f = fill(g.Solution, "")
		}
		f.Set("do", "autosave")
		if code, body, _ := e.post(c, path, f); code != 200 || strings.TrimSpace(body) != `{"solved":true}` || !state().Solved || state().Revealed {
			t.Errorf("%s isn't solved by its solution: %d %s", kind, code, body)
		}
		e.post(c, path, url.Values{"do": {"clear"}})
		if code, _, h := e.post(c, path, url.Values{"do": {"check"}}); code != 303 || !strings.HasSuffix(h.Get("Location"), "check=1") || state().Solved {
			t.Errorf("%s: an empty board: %d", kind, code)
		}
		if code, page, _ := e.get(c, path+"?check=1"); code != 200 || kind == logic.Untangle != strings.Contains(page, "still cross") {
			t.Errorf("%s: checked: %d", kind, code)
		}
		e.post(c, path, url.Values{"do": {"reveal"}})
		if p := state(); !p.Solved || !p.Revealed {
			t.Errorf("%s: not revealed", kind)
		}
	}
}

func TestEreaderTapsAPicture(t *testing.T) {
	e, c, id := puzzleEnv(t)
	ctx := context.Background()
	token, err := e.st.NewReaderLink(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	anon := e.client()
	for i, kind := range logic.Tapped {
		date := fmt.Sprintf("2026-11-%02d", i+1)
		g := saveGame(t, e, kind, logic.Easy, date)
		at := "/paper/r/" + token + "/puzzles/" + date + "/easy"
		code, page, _ := e.get(anon, at+"/eink")
		if kind == logic.Untangle {
			if code != 404 {
				t.Errorf("untangle on an e-reader: %d", code)
			}
			continue
		}
		if code != 200 || strings.Contains(page, "<script") || strings.Contains(page, "<svg") || !strings.Contains(page, `action="`+at+`"`) {
			t.Fatalf("%s: %d\n%s", kind, code, page)
		}
		if kind == logic.Towers {
			if code, _, _ := e.get(anon, at+"/board.png"); code != 404 {
				t.Errorf("a picture of towers: %d", code)
			}
			continue
		}
		for _, name := range []string{"/board.png", "/example.png"} {
			if code, body, h := e.get(anon, at+name); code != 200 || h.Get("Content-Type") != "image/png" || len(body) < 500 {
				t.Errorf("%s%s: %d", kind, name, code)
			}
		}
		// Tapping the middle of a spot changes that one.
		game, err := logic.Open(kind, g.Game)
		if err != nil {
			t.Fatal(err)
		}
		s := game.Scene()
		h := s.Spots[3].Hit[0]
		k := einkWidth / s.W / 2
		tap := url.Values{"tap.x": {strconv.Itoa(int((h[0] + h[2]) * k))}, "tap.y": {strconv.Itoa(int((h[1] + h[3]) * k))}}
		if code, _, h := e.post(anon, at, tap); code != 303 || h.Get("Location") != at+"/eink#board" {
			t.Errorf("%s: tap: %d %s", kind, code, h.Get("Location"))
		}
		p, _ := e.st.LogicPuzzleFor(ctx, id, date, logic.Easy)
		if want := s.Tap(s.Blank(), 3); p.Filled != want {
			t.Errorf("%s: %s after a tap, not %s", kind, p.Filled, want)
		}
		tap.Set("from", "eink")
		if _, _, h := e.post(c, "/paper/puzzles/"+date+"/easy", tap); h.Get("Location") != "/paper/puzzles/"+date+"/easy/eink#board" {
			t.Errorf("signed in, a tap went to %s", h.Get("Location"))
		}
	}
	if code, _, _ := e.get(anon, "/paper/puzzles/2026-11-01/easy/board.png"); code != http.StatusSeeOther {
		t.Errorf("signed out: %d", code)
	}
	if code, _, _ := e.get(c, "/paper/puzzles/2026-11-01/easy/other.png"); code != 404 {
		t.Errorf("another picture: %d", code)
	}
}

// Untangle can't be printed, so its day has another kind, only on paper.
func TestSaturdaysPaper(t *testing.T) {
	e, c, id := puzzleEnv(t)
	ctx := context.Background()
	if err := logic.Make(ctx, e.st, time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC), nil); err != nil {
		t.Fatal(err)
	}
	other := "Tents"
	if p, _ := e.st.LogicPuzzleFor(ctx, id, "2026-12-26", "paper-easy"); p.Type == logic.LightUp {
		other = "Light Up"
	}
	_, list, _ := e.get(c, "/paper/puzzles/")
	if strings.Count(list, "Untangle") != 3 || strings.Contains(list, other) {
		t.Error("the list should have untangles only")
	}
	_, page, _ := e.get(c, "/paper/puzzles/2026-12-26/print")
	if strings.Contains(page, "Untangle") || !strings.Contains(page, other) || strings.Count(page, `class="sheet`) != 3 {
		t.Error("the printed page should have the other kind")
	}
}

func TestNotes(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	s := saveSudoku(t, e, logic.Kropki, "2026-12-21")
	at := strings.Index(s.Givens, ".")
	notes := strings.Repeat(",", at) + "149"
	e.post(c, sudokuPath, url.Values{"do": {"autosave"}, "notes": {notes}})
	if _, page, _ := e.get(c, sudokuPath); !strings.Contains(page, `<span class="notes">1 4 9</span>`) {
		t.Error("the notes aren't shown")
	}
	e.post(c, sudokuPath, url.Values{"do": {"save"}, "notes": {"<b>"}})
	e.post(c, sudokuPath, url.Values{"do": {"save"}}) // an e-reader sends none
	if _, page, _ := e.get(c, sudokuPath); !strings.Contains(page, `value="`+notes+`"`) {
		t.Error("the notes were lost")
	}
}

func TestSudokuPages(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	for i, kind := range logic.Types {
		date := "2026-12-2" + strconv.Itoa(i+1)
		s := saveSudoku(t, e, kind, date)
		code, page, h := e.get(c, "/paper/puzzles/"+date+"/sudoku")
		if code != 200 || strings.Count(page, `<input name="c`) != strings.Count(s.Givens, ".") ||
			!strings.Contains(page, logic.HelpFor(kind).Name) || !strings.Contains(page, "How to solve it") ||
			!strings.Contains(page, "Show an example") || !strings.Contains(page, "Hard") {
			t.Fatalf("%s: %d\n%s", kind, code, page)
		}
		for what, want := range map[string]int{`class="sum"`: len(s.Cages) + len(logic.HelpFor(kind).Example.Cages),
			`class="dot `: len(s.Dots) + len(logic.HelpFor(kind).Example.Dots)} {
			if n := strings.Count(page, what); n != want {
				t.Errorf("%s: %d of %s, not %d", kind, n, what, want)
			}
		}
		if strings.Contains(page, s.Solution) {
			t.Error("the page has the solution in it")
		}
		if !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Error("the script isn't allowed")
		}
		if strings.Contains(page, "Simon Tatham") == (kind == logic.Kropki) {
			t.Errorf("%s: the wrong credit", kind)
		}
		code, page, _ = e.get(c, "/paper/puzzles/"+date+"/print")
		if code != 200 || !strings.Contains(page, "How to solve it") || !strings.Contains(page, "Example") {
			t.Errorf("print %s: %d", kind, code)
		}
	}
	if code, _, _ := e.get(c, "/paper/puzzles/2026-12-30/sudoku"); code != 404 {
		t.Errorf("no such day: %d", code)
	}
	if code, _, _ := e.get(e.client(), sudokuPath); code != http.StatusSeeOther {
		t.Errorf("signed out: %d", code)
	}
}

func TestPlayingASudoku(t *testing.T) {
	e, c, id := puzzleEnv(t)
	s := saveSudoku(t, e, logic.Classic, "2026-12-21")
	ctx := context.Background()
	state := func(user string) *store.LogicPuzzle {
		p, err := e.st.LogicPuzzleFor(ctx, user, "2026-12-21", logic.SudokuSlot)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// One wrong number, and an attempt to change a given.
	empty, given := strings.Index(s.Givens, "."), strings.IndexAny(s.Givens, "123456789")
	other := func(i int) string { return strconv.Itoa(int(s.Solution[i]-'0')%9 + 1) }
	f := url.Values{"do": {"check"}}
	f.Set("c"+strconv.Itoa(empty), other(empty))
	f.Set("c"+strconv.Itoa(given), other(given))
	if code, _, h := e.post(c, sudokuPath, f); code != 303 || h.Get("Location") != sudokuPath+"?check=1" {
		t.Fatalf("check: %d %s", code, h.Get("Location"))
	}
	if want := s.Givens[:empty] + other(empty) + s.Givens[empty+1:]; state(id).Filled != want {
		t.Errorf("saved %s, not %s", state(id).Filled, want)
	}
	if _, page, _ := e.get(c, sudokuPath+"?check=1"); !strings.Contains(page, "1 wrong number,") || strings.Count(page, "wrong \"") != 1 {
		t.Error("the wrong number isn't marked")
	}
	if bob, _ := e.st.CreateUser(ctx, "bob", "", pw, false); state(bob).Filled != "" {
		t.Error("bob sees alice's numbers")
	}
	// Show one number, and places that aren't in the grid.
	for _, at := range []string{strconv.Itoa(empty), "99", "-1", "x"} {
		e.post(c, sudokuPath, url.Values{"do": {"number"}, "at": {at}})
		if code, _, _ := e.get(c, sudokuPath+"?at="+url.QueryEscape(at)); code != 200 {
			t.Errorf("at %s: %d", at, code)
		}
		if at == strconv.Itoa(empty) && (state(id).Filled[empty] != s.Solution[empty] || !state(id).Revealed) {
			t.Error("the number wasn't shown")
		}
	}
	e.post(c, sudokuPath, url.Values{"do": {"clear"}})
	if p := state(id); p.Filled != "" || p.Revealed {
		t.Errorf("not cleared: %+v", p)
	}
	resp, err := c.PostForm(e.ts.URL+sudokuPath, fill(s.Solution, "autosave"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.TrimSpace(string(b)) != `{"solved":true}` || !state(id).Solved || state(id).Revealed {
		t.Errorf("solved: %s", b)
	}
	if _, page, _ := e.get(c, "/paper/puzzles/"); !strings.Contains(page, `href="`+sudokuPath+`"`) || !strings.Contains(page, "solved") {
		t.Error("the list doesn't have it as solved")
	}
	if _, page, _ := e.get(c, puzzlePath); !strings.Contains(page, `href="`+sudokuPath+`"`) {
		t.Error("the crossword doesn't link to it")
	}
}

func TestEreaderPlaysTheSudoku(t *testing.T) {
	e, _, id := puzzleEnv(t)
	ctx := context.Background()
	s := saveSudoku(t, e, logic.Killer, "2026-12-21")
	if _, err := e.st.SaveEdition(ctx, id, "2026-12-21", []store.SectionInput{{Kind: "calendar", Status: "ok",
		Content: map[string]any{"days": []any{}}}}); err != nil {
		t.Fatal(err)
	}
	token, err := e.st.NewReaderLink(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	link, anon := "/paper/r/"+token+"/", e.client()
	code, page, _ := e.get(anon, link)
	if code != 200 || !strings.Contains(page, `action="`+link+`puzzles/2026-12-21/sudoku"`) || !strings.Contains(page, "Example") {
		t.Fatalf("%d\n%s", code, page)
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "<svg") || strings.Contains(page, "<details") {
		t.Error("the page has something an old browser can't show")
	}
	f := fill(s.Solution, "check")
	f.Set("c0", strconv.Itoa(int(s.Solution[0]-'0')%9+1))
	if _, _, h := e.post(anon, link+"puzzles/2026-12-21/sudoku", f); h.Get("Location") != link+"?check=sudoku#sudoku" {
		t.Fatalf("check went to %s", h.Get("Location"))
	}
	if _, page, _ := e.get(anon, link+"?check=sudoku"); !strings.Contains(page, "1 wrong number, struck") {
		t.Error("the wrong number isn't marked")
	}
}

// Checking keeps the notes, and showing a number clears it from the notes of
// the squares it sees.
func TestNotesAfterButtons(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	s := saveSudoku(t, e, logic.Classic, "2026-12-21")
	_, page, _ := e.get(c, sudokuPath)
	if strings.Contains(page, `id="notes"`) || !strings.Contains(page, `name="notes"`) {
		t.Error("a script can't find the notes field if something else is called notes")
	}
	at := strings.Index(s.Givens, ".")
	same := at + 1 + strings.Index(s.Givens[at+1:], ".") // the next empty one
	if same >= 9 {
		t.Fatal("the test needs two empty squares in the first row")
	}
	list := make([]string, 81)
	list[at], list[same], list[80] = "123456789", "123456789", "123456789"
	notes := strings.Join(list, ",")
	e.post(c, sudokuPath, url.Values{"do": {"check"}, "notes": {notes}})
	if _, page, _ := e.get(c, sudokuPath+"?check=1"); !strings.Contains(page, `value="`+notes+`"`) {
		t.Error("checking lost the notes")
	}
	e.post(c, sudokuPath, url.Values{"do": {"number"}, "notes": {notes}, "at": {strconv.Itoa(at)}})
	list[same] = strings.Replace(list[same], s.Solution[at:at+1], "", 1)
	if _, page, _ := e.get(c, sudokuPath); !strings.Contains(page, `value="`+strings.Join(list, ",")+`"`) {
		t.Error("the number that was shown is still in the notes")
	}
}
