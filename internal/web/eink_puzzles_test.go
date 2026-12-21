package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"ai-newspaper/internal/store"
)

// The day's crosswords sit on the e-reader page as plain forms, played
// through the e-reader link without signing in, and back to the same page.
func TestEreaderPagePlaysThePuzzles(t *testing.T) {
	e, c, id := puzzleEnv(t)
	ctx := context.Background()
	if _, err := e.st.SaveEdition(ctx, id, "2026-12-21", []store.SectionInput{{Kind: "calendar", Status: "ok",
		Content: map[string]any{"days": []any{}}}}); err != nil {
		t.Fatal(err)
	}
	token, err := e.st.NewReaderLink(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	link, anon := "/paper/r/"+token+"/", e.client()
	action := link + "puzzles/2026-12-21/mini"

	code, page, _ := e.get(anon, link)
	if code != 200 || !strings.Contains(page, `href="#puzzles"`) || !strings.Contains(page, `id="puzzles"`) ||
		!strings.Contains(page, `action="`+action+`"`) || strings.Count(page, `<input name="c`) != 23 || strings.Contains(page, `name="from"`) {
		t.Fatalf("e-reader page %d:\n%s", code, page)
	}
	if strings.Contains(page, "ALIEN") || strings.Contains(page, "<script") {
		t.Error("the page has the answers or a script in it")
	}

	wrong := strings.Replace(testCells, "ALIEN", "ALIEX", 1)
	code, _, h := e.post(anon, action, fill(wrong, "check"))
	if code != http.StatusSeeOther || h.Get("Location") != link+"?check=mini#mini" {
		t.Fatalf("check: %d %s", code, h.Get("Location"))
	}
	if _, page, _ := e.get(anon, h.Get("Location")); !strings.Contains(page, "1 wrong letter, struck through") {
		t.Errorf("checked page:\n%s", page)
	}
	if _, _, h := e.post(anon, action, fill(testCells, "save")); h.Get("Location") != link+"#mini" {
		t.Errorf("save went to %s", h.Get("Location"))
	}
	if p, _ := e.st.PuzzleFor(ctx, id, "2026-12-21", "mini"); !p.Solved || p.Revealed {
		t.Errorf("not solved through the link: %+v", p)
	}
	if code, _, _ := e.post(anon, "/paper/r/abcd-efgh-ijkm-npqr-stuv/puzzles/2026-12-21/mini", fill(testCells, "save")); code != http.StatusNotFound {
		t.Errorf("a made-up link saved: %d", code)
	}

	// Signed in, the e-reader page plays through the normal address and
	// comes back to that edition's e-reader page.
	_, page, _ = e.get(c, "/paper/editions/2026-12-21/eink")
	if !strings.Contains(page, `action="/paper/puzzles/2026-12-21/mini"`) || !strings.Contains(page, `name="edition" value="2026-12-21"`) {
		t.Fatalf("signed-in e-reader page:\n%s", page)
	}
	f := fill(testCells, "save")
	f.Set("from", "eink")
	f.Set("edition", "2026-12-21")
	if _, _, h := e.post(c, "/paper/puzzles/2026-12-21/mini", f); h.Get("Location") != "/paper/editions/2026-12-21/eink#mini" {
		t.Errorf("signed-in e-reader save went to %s", h.Get("Location"))
	}
	f.Set("edition", "../../settings")
	if _, _, h := e.post(c, "/paper/puzzles/2026-12-21/mini", f); h.Get("Location") != "/paper/eink/#mini" {
		t.Errorf("a bad edition went to %s", h.Get("Location"))
	}
	if _, _, h := e.post(c, "/paper/puzzles/2026-12-21/mini", fill(testCells, "save")); h.Get("Location") != "/paper/puzzles/2026-12-21/mini" {
		t.Errorf("the puzzle's own page went to %s", h.Get("Location"))
	}

	// Puzzles off: not on the page.
	e.st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: false})
	if _, page, _ := e.get(anon, link); strings.Contains(page, `id="puzzles"`) || strings.Contains(page, "#puzzles") {
		t.Error("puzzles shown while they're off")
	}
}

func TestPrintPuzzles(t *testing.T) {
	e, c, _ := puzzleEnv(t)
	ctx := context.Background()
	p, _ := e.st.PuzzleFor(ctx, "", "2026-12-21", "mini")
	e.st.SavePuzzle(ctx, store.Puzzle{Date: "2026-12-21", Kind: "daily", Level: 2, Cells: p.Cells, Clues: p.Clues,
		Source: "abc123", Title: "Starters", Author: "A. Constructor"})
	e.post(c, puzzlePath, fill(testCells, "save"))

	code, page, h := e.get(c, "/paper/puzzles/2026-12-21/print")
	if code != 200 || strings.Count(page, "<svg") != 2 || !strings.Contains(page, "Clue &lt;9&gt;") ||
		!strings.Contains(page, "A. Constructor") || !strings.Contains(page, "The Daily") || !strings.Contains(page, "The Mini") {
		t.Fatalf("print page %d:\n%s", code, page)
	}
	if strings.Contains(page, "ALIEN") || strings.Contains(page, ">M<") {
		t.Error("the printed grid isn't blank")
	}
	if !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("the Print button's script isn't allowed")
	}
	if _, list, _ := e.get(c, "/paper/puzzles/"); !strings.Contains(list, `href="/paper/puzzles/2026-12-21/print"`) {
		t.Error("no print link on the list")
	}
	for _, path := range []string{"/paper/puzzles/2026-12-22/print", "/paper/puzzles/nope/print"} {
		if code, _, _ := e.get(c, path); code != http.StatusNotFound {
			t.Errorf("%s: %d", path, code)
		}
	}
	if code, _, _ := e.get(e.client(), "/paper/puzzles/2026-12-21/print"); code != http.StatusSeeOther {
		t.Errorf("signed out: %d", code)
	}
}

// The puzzles come just before the full stories, or last without them.
func TestEreaderPuzzlesSitAboveTheFullStories(t *testing.T) {
	e, _, _ := puzzleEnv(t)
	p, _ := e.st.PuzzleFor(context.Background(), "", "2026-12-21", "mini")
	v, err := e.srv.newPuzzleView(p, false)
	if err != nil {
		t.Fatal(err)
	}
	render := func(chs []chapter) string {
		var b strings.Builder
		if err := e.srv.pages["eink"].ExecuteTemplate(&b, "eink", map[string]any{"Base": "/paper", "Chapters": chs,
			"Puzzles": []*puzzleView{v}, "PuzzleURL": "/paper/puzzles/", "StoriesAt": len(chs) > 1}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	page := render([]chapter{{Title: "Science"}, {Title: "Full stories", File: storiesFile}})
	sci, puz, full := strings.Index(page, "<h1>Science</h1>"), strings.Index(page, `id="puzzles"`), strings.Index(page, "<h1>Full stories</h1>")
	if !(sci < puz && puz < full) || strings.Count(page, `id="puzzles"`) != 1 {
		t.Errorf("order: science %d, puzzles %d, full stories %d", sci, puz, full)
	}
	page = render([]chapter{{Title: "Science"}})
	if strings.Count(page, `id="puzzles"`) != 1 || strings.Index(page, `id="puzzles"`) < strings.Index(page, "<h1>Science</h1>") {
		t.Error("without full stories, the puzzles aren't last")
	}
}
