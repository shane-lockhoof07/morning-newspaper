package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

const testCells = "#MESHMILLEALIENGAZESSNAP#"

func puzzleEnv(t *testing.T) (*env, *http.Client, string) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.CreateUser(ctx, "alice", "", pw, true)
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	e.post(c, "/paper/login", url.Values{"username": {"alice"}, "password": {pw}})
	e.st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true})
	clues := make([]string, 10)
	for i := range clues {
		clues[i] = "Clue <" + strconv.Itoa(i) + ">"
	}
	if err := e.st.SavePuzzle(ctx, store.Puzzle{Date: "2026-12-21", Kind: "mini", Level: 1, Cells: testCells, Clues: clues, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	return e, c, id
}

func fill(cells, do string) url.Values {
	f := url.Values{"do": {do}}
	for i, l := range cells {
		f.Set("c"+strconv.Itoa(i), strings.Trim(string(l), ".#"))
	}
	return f
}

const puzzlePath = "/paper/puzzles/2026-12-21/mini"

func TestPuzzlePage(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	code, page, h := e.get(c, puzzlePath)
	if code != 200 || !strings.Contains(page, "The Mini") || !strings.Contains(page, "Clue &lt;9&gt;") || strings.Count(page, "<input name=\"c") != 23 {
		t.Fatalf("%d\n%s", code, page)
	}
	if strings.Contains(page, "ALIEN") || strings.Contains(page, testCells) {
		t.Error("the page has the answers in it")
	}
	if !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("the puzzle's script isn't allowed")
	}
	if _, _, h = e.get(c, "/paper/puzzles/"); strings.Contains(h.Get("Content-Security-Policy"), "script-src") {
		t.Error("scripts are allowed on another page")
	}
	for _, p := range []string{"/paper/puzzles/2026-12-21/daily", "/paper/puzzles/x/mini"} {
		if code, _, _ := e.get(c, p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _, _ := e.get(e.client(), puzzlePath); code != http.StatusSeeOther {
		t.Errorf("signed out: %d", code)
	}
}

func TestACrossharePuzzleCreditsItsAuthor(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	ctx := context.Background()
	p, _ := e.st.PuzzleFor(ctx, "", "2026-12-21", "mini")
	if err := e.st.SavePuzzle(ctx, store.Puzzle{Date: "2026-12-21", Kind: "daily", Level: 1, Cells: p.Cells, Clues: p.Clues,
		Source: "abc123", Title: "Starters", Author: "A. Constructor"}); err != nil {
		t.Fatal(err)
	}
	_, page, _ := e.get(c, "/paper/puzzles/2026-12-21/daily")
	for _, want := range []string{"<cite>Starters</cite>, by A. Constructor", `href="https://crosshare.org/crosswords/abc123"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in\n%s", want, page)
		}
	}
	if _, page, _ = e.get(c, puzzlePath); strings.Contains(page, "crosshare.org") || !strings.Contains(page, "Clues by m.") {
		t.Errorf("the AI's puzzle: %s", page)
	}
}

func TestPlayingAPuzzle(t *testing.T) {
	e, c, id := puzzleEnv(t)
	ctx := context.Background()
	state := func() *store.Puzzle {
		p, err := e.st.PuzzleFor(ctx, id, "2026-12-21", "mini")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Wrong in two places, lower case, with gaps.
	if code, _, h := e.post(c, puzzlePath, fill("#mexh.....AL.XN..........", "check")); code != 303 || !strings.HasSuffix(h.Get("Location"), "?check=1") {
		t.Fatalf("check: %d %s", code, h.Get("Location"))
	}
	if got := state().Filled; got != "#MEXH.....AL.XN.........#" {
		t.Errorf("saved %s", got)
	}
	if _, page, _ := e.get(c, puzzlePath+"?check=1"); strings.Count(page, `class="wrong"`) != 2 || !strings.Contains(page, "2 wrong letters") {
		t.Errorf("wrong letters not marked")
	}
	// Another reader sees none of it.
	other, _ := e.st.CreateUser(ctx, "bob", "", pw, false)
	if p, _ := e.st.PuzzleFor(ctx, other, "2026-12-21", "mini"); p.Filled != "" {
		t.Error("bob sees alice's letters")
	}
	// The script's save answers in JSON, and says when it's solved.
	resp, err := c.PostForm(e.ts.URL+puzzlePath, fill(testCells, "autosave"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.TrimSpace(string(b)) != `{"solved":true}` {
		t.Errorf("autosave: %d %s", resp.StatusCode, b)
	}
	if p := state(); !p.Solved || p.Revealed {
		t.Errorf("not solved: %+v", p)
	}
	e.post(c, puzzlePath, url.Values{"do": {"clear"}})
	if p := state(); p.Solved || p.Filled != "" {
		t.Errorf("not cleared: %+v", p)
	}
	// Show one word; squares out of range are ignored.
	word := fill("", "word")
	word.Set("word", "1 2 3 4 99 -1 x")
	e.post(c, puzzlePath, word)
	if p := state(); p.Filled != "#MESH...................#" || !p.Revealed || p.Solved {
		t.Errorf("word: %+v", p)
	}
	e.post(c, puzzlePath, url.Values{"do": {"reveal"}})
	if p := state(); p.Filled != testCells || !p.Revealed {
		t.Errorf("reveal: %+v", p)
	}
}

func TestCheckingAWordAndShowingALetter(t *testing.T) {
	e, c, id := puzzleEnv(t)
	at := func(cells, do, square, clue string) (string, string) {
		t.Helper()
		f := fill(cells, do)
		f.Set("at", square)
		f.Set("clue", clue)
		code, _, h := e.post(c, puzzlePath, f)
		if code != 303 {
			t.Fatalf("%s: %d", do, code)
		}
		loc := h.Get("Location")
		_, page, _ := e.get(c, loc)
		return loc, page
	}
	// 1 Across has one wrong letter, and so does the row below: only the
	// word's is marked, and the cursor's place comes back.
	loc, page := at("#MEXHMIXLE..............#", "check-word", "3", "1A")
	if !strings.HasSuffix(loc, "?at=3&check=word&word=1A") {
		t.Errorf("went to %s", loc)
	}
	if strings.Count(page, `class="wrong"`) != 1 || !strings.Contains(page, "1 wrong letter in 1 Across, marked") ||
		!strings.Contains(page, `data-at="3" data-word="1A"`) {
		t.Errorf("wrong word:\n%s", page)
	}
	if _, page = at("#MESH...................#", "check-word", "1", "1A"); !strings.Contains(page, "1 Across is right.") {
		t.Error("a right word")
	}
	if _, page = at("#ME.H...................#", "check-word", "1", "1A"); !strings.Contains(page, "Nothing wrong in 1 Across so far.") {
		t.Error("a word with a gap")
	}
	// Only the one letter is shown.
	at("#M......................#", "letter", "2", "1A")
	if p, _ := e.st.PuzzleFor(context.Background(), id, "2026-12-21", "mini"); p.Filled != "#ME.....................#" || !p.Revealed {
		t.Errorf("letter: %+v", p)
	}
	// Places that aren't in the puzzle are ignored.
	for _, bad := range [][2]string{{"99", "1A"}, {"x", "1A"}, {"3", "77D"}, {"24", "1A"}} {
		if _, page = at("#MESH...................#", "check-word", bad[0], bad[1]); strings.Contains(page, "data-at") {
			t.Errorf("%v: put back there", bad)
		}
	}
}

func TestPuzzlesOfADayLinkToEachOther(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	ctx := context.Background()
	const daily = "/paper/puzzles/2026-12-21/daily"
	if _, page, _ := e.get(c, puzzlePath); strings.Contains(page, "puzzle-other") {
		t.Error("a link to a puzzle that isn't there")
	}
	p, _ := e.st.PuzzleFor(ctx, "", "2026-12-21", "mini")
	for _, date := range []string{"2026-12-21", "2026-12-22"} {
		if err := e.st.SavePuzzle(ctx, store.Puzzle{Date: date, Kind: "daily", Level: 1, Cells: p.Cells, Clues: p.Clues, Model: "m"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, page, _ := e.get(c, puzzlePath); !strings.Contains(page, `href="`+daily+`"`) {
		t.Error("the mini doesn't link to the daily")
	}
	if _, page, _ := e.get(c, daily); !strings.Contains(page, `href="`+puzzlePath+`"`) {
		t.Error("the daily doesn't link to the mini")
	}
}

type fakePuzzles struct{ made chan time.Time }

func (f fakePuzzles) Make(_ context.Context, d time.Time) error { f.made <- d; return nil }

func TestMakePuzzlesNowIsForAdmins(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	f := fakePuzzles{make(chan time.Time, 1)}
	e.srv.Puzzles = f
	if _, page, _ := e.get(c, "/paper/puzzles/"); !strings.Contains(page, "Make today") || !strings.Contains(page, "Monday, December 21") {
		t.Error("no button or no puzzle in the list")
	}
	e.st.CreateUser(context.Background(), "bob", "", pw, false)
	bob := e.client()
	e.post(bob, "/paper/login", url.Values{"username": {"bob"}, "password": {pw}})
	if code, _, _ := e.post(bob, "/paper/puzzles/make", nil); code != http.StatusForbidden {
		t.Errorf("bob: %d", code)
	}
	if code, _, _ := e.post(c, "/paper/puzzles/make", nil); code != 303 {
		t.Errorf("alice: %d", code)
	}
	e.srv.WaitForJobs()
	if len(f.made) != 1 {
		t.Error("not made")
	}
	if code, _, _ := e.post(c, "/paper/settings/puzzles", url.Values{"puzzle_model": {"big"}}); code != 303 {
		t.Errorf("settings: %d", code)
	}
	if s, _ := e.st.PuzzleSettings(context.Background()); s.Enabled || s.Model != "big" {
		t.Errorf("settings %+v", s)
	}
}
