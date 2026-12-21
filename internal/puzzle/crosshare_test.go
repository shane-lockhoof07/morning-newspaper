package puzzle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/store"
)

// ipuzFor writes a grid as Crosshare's .ipuz download does, with made-up
// clues: "Clue for ANSWER".
func ipuzFor(g Grid, title string) map[string]any {
	var puzzle, solution [][]any
	nums := map[int]int{}
	clues := map[string][]any{"Across": {}, "Down": {}}
	for _, e := range g.Entries() {
		nums[e.Row*g.Size+e.Col] = e.Num
		dir := "Across"
		if e.Down {
			dir = "Down"
		}
		clues[dir] = append(clues[dir], map[string]any{"number": e.Num, "clue": "Clue for " + e.Answer})
	}
	for r := range g.Size {
		var p, s []any
		for c := range g.Size {
			ch := g.Cells[r*g.Size+c]
			if ch == '#' {
				p, s = append(p, "#"), append(s, "#")
				continue
			}
			p, s = append(p, nums[r*g.Size+c]), append(s, string(ch))
		}
		puzzle, solution = append(puzzle, p), append(solution, s)
	}
	return map[string]any{"version": "http://ipuz.org/v2", "kind": []string{"http://ipuz.org/crossword#1"},
		"title": title, "author": "A. Constructor", "dimensions": map[string]int{"width": g.Size, "height": g.Size},
		"puzzle": puzzle, "solution": solution, "clues": clues}
}

func stockGrid(t *testing.T, kind string, i int) Grid {
	t.Helper()
	lines, err := Stock(kind, 1)
	if err != nil {
		t.Fatal(err)
	}
	g, err := ParseGrid(lines[i])
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestReadIpuz(t *testing.T) {
	g := stockGrid(t, Mini, 0)
	es := g.Entries()
	read := func(change func(d map[string]any)) (Fetched, error) {
		d := ipuzFor(g, "Test")
		change(d)
		b, _ := json.Marshal(d)
		return ReadIpuz(b, 5)
	}
	f, err := read(func(d map[string]any) {
		// ipuz also allows [number, clue], and Crosshare marks up its clues.
		clues := d["clues"].(map[string][]any)
		clues["Across"][0] = []any{es[0].Num, "!@ An *italic* and **bold** clue"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.Grid.Cells != g.Cells || f.Title != "Test" || f.Author != "A. Constructor" || len(f.Clues) != len(es) {
		t.Fatalf("%+v", f)
	}
	if f.Clues[0] != "An italic and bold clue" || f.Clues[1] != "Clue for "+es[1].Answer {
		t.Errorf("clues %q", f.Clues[:2])
	}
	open := func(d map[string]any) []any {
		for r, row := range d["solution"].([][]any) {
			for c, v := range row {
				if v != "#" {
					return []any{d, r, c}
				}
			}
		}
		return nil
	}
	for name, change := range map[string]func(d map[string]any){
		"a rebus square": func(d map[string]any) {
			at := open(d)
			d["solution"].([][]any)[at[1].(int)][at[2].(int)] = "STAR"
		},
		"two answers in a square": func(d map[string]any) {
			at := open(d)
			d["solution"].([][]any)[at[1].(int)][at[2].(int)] = []string{"A", "B"}
		},
		"a circled square": func(d map[string]any) {
			at := open(d)
			d["puzzle"].([][]any)[at[1].(int)][at[2].(int)] = map[string]any{"cell": 1, "style": map[string]any{"shapebg": "circle"}}
		},
		"the wrong size": func(d map[string]any) { d["dimensions"] = map[string]int{"width": 7, "height": 7} },
		"a missing clue": func(d map[string]any) {
			clues := d["clues"].(map[string][]any)
			clues["Down"] = clues["Down"][:len(clues["Down"])-1]
		},
		"not a crossword": func(d map[string]any) { d["kind"] = []string{"http://ipuz.org/sudoku#1"} },
	} {
		if _, err := read(change); err == nil {
			t.Errorf("%s: read without an error", name)
		}
	}
}

// fakeCrosshare serves tag pages and .ipuz downloads.
type fakeCrosshare struct {
	mu    sync.Mutex
	lists map[string][]listed // by "tag,tag"
	files map[string][]byte   // by id
	asked []string
}

func (f *fakeCrosshare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.URL.Path)
	if id, ok := strings.CutPrefix(r.URL.Path, "/api/ipuz/"); ok {
		b, ok := f.files[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/tags/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	tags, page, _ := strings.Cut(rest, "/page/")
	n, _ := strconv.Atoi(page)
	all := f.lists[tags]
	ls := all[min(len(all), n*20):min(len(all), n*20+20)]
	props := map[string]any{"puzzles": ls, "nextPage": nil}
	if len(all) > n*20+20 {
		props["nextPage"] = n + 1
	}
	b, _ := json.Marshal(map[string]any{"props": map[string]any{"pageProps": props}})
	fmt.Fprintf(w, `<html><body><script id="__NEXT_DATA__" type="application/json">%s</script></body></html>`, b)
}

// add lists a good puzzle of the kind under the tags, with a rating.
func (f *fakeCrosshare) add(t *testing.T, tags, id, kind string, rating float64, grid int) {
	t.Helper()
	l := listed{ID: id, Title: "Puzzle " + id, AutoTags: strings.Split(tags, ",")}
	l.Rating = &struct {
		R float64 `json:"r"`
	}{rating}
	l.Size.Rows, l.Size.Cols = Size(kind), Size(kind)
	f.lists[tags] = append(f.lists[tags], l)
	b, _ := json.Marshal(ipuzFor(stockGrid(t, kind, grid), "Puzzle "+id))
	f.files[id] = b
}

func newFake(t *testing.T) (*fakeCrosshare, *Crosshare) {
	f := &fakeCrosshare{lists: map[string][]listed{}, files: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &Crosshare{Client: srv.Client(), Base: srv.URL}
}

func TestCrosshareFollowsTheWeek(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	for i := range 10 {
		f.add(t, "dailymini,"+band0, fmt.Sprintf("easy%d", i), Mini, 1000+float64(i)*10, i)
	}
	// What can't be printed: the wrong size, unrated, a meta, already used.
	f.lists["dailymini,"+band0] = append(f.lists["dailymini,"+band0],
		listed{ID: "big", Rating: f.lists["dailymini,"+band0][0].Rating}, listed{ID: "unrated"})
	f.lists["dailymini,"+band0][10].Size.Rows, f.lists["dailymini,"+band0][10].Size.Cols = 7, 7
	f.add(t, "dailymini,"+band0, "meta", Mini, 1000, 0)
	f.lists["dailymini,"+band0][12].AutoTags = []string{"mini", "meta"}
	used := map[string]bool{"easy0": true}

	seen := map[string]bool{}
	for range 30 {
		p, err := c.Find(ctx, Mini, 1, used)
		if err != nil {
			t.Fatal(err)
		}
		seen[p.ID] = true
	}
	// Ten usable, the easier half of them, and not the used one.
	for id := range seen {
		if !slices.Contains([]string{"easy1", "easy2", "easy3", "easy4"}, id) {
			t.Errorf("Monday's mini was %s", id)
		}
	}
	for range 30 {
		p, err := c.Find(ctx, Mini, 2, used)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := strconv.Atoi(strings.TrimPrefix(p.ID, "easy")); n < 5 {
			t.Fatalf("Tuesday's mini was %s, from the easier half", p.ID)
		}
	}

	// No featured daily: any full-size one will do. Monday's looks in two bands.
	f.add(t, "full,"+band1200, "daily1", Daily, 1300, 0)
	f.asked = nil
	p, err := c.Find(ctx, Daily, 1, nil)
	if err != nil || p.ID != "daily1" || len(p.Clues) != len(p.Grid.Entries()) {
		t.Fatalf("%v %+v", err, p)
	}
	for _, want := range []string{"/tags/full,featured," + band0, "/tags/full,featured," + band1200, "/tags/full," + band0} {
		if !slices.Contains(f.asked, want) {
			t.Errorf("didn't look at %s: %q", want, f.asked)
		}
	}

	// A file it can't print is passed over.
	f.add(t, "full,featured,"+band1800, "rebus", Daily, 1900, 1)
	f.files["rebus"] = []byte(strings.Replace(string(f.files["rebus"]), `"solution":[[`, `"solution":[["STAR",`, 1))
	f.add(t, "full,featured,"+band1800, "fine", Daily, 1950, 2)
	f.add(t, "full,featured,"+band1800, "gone", Daily, 1990, 3)
	delete(f.files, "gone")
	for range 10 {
		p, err := c.Find(ctx, Daily, 6, nil)
		if err != nil || p.ID != "fine" {
			t.Fatalf("%v %s", err, p.ID)
		}
	}
	if _, err := c.Find(ctx, Daily, 4, nil); err == nil {
		t.Error("nothing in the band: want an error")
	}
}

func TestMakerFetchesFromCrosshare(t *testing.T) {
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
	f, c := newFake(t)
	calls := 0
	m := &Maker{Store: st, Crosshare: c, Log: slog.New(slog.DiscardHandler), Model: func(kind, _ string) ai.Model {
		return fakeCall{&fakeModel{answer: func(string, int, string) (string, error) {
			calls++
			return "", ai.ErrUnavailable
		}}, kind}
	}}
	f.add(t, "dailymini,"+band0, "m1", Mini, 1000, 0)
	monday := "2026-12-21"
	day, _ := time.Parse("2006-01-02", monday)

	// Only Crosshare: the mini, and no daily, with the AI left alone.
	st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true, Source: "crosshare-only"})
	if err := m.Make(ctx, day); err == nil {
		t.Error("no daily: want an error")
	}
	if calls != 0 {
		t.Errorf("%d calls to the AI", calls)
	}
	p, err := st.PuzzleFor(ctx, "u", monday, Mini)
	if err != nil || p.Source != "m1" || p.Title != "Puzzle m1" || p.Author != "A. Constructor" || p.Level != 1 || p.Model != "" {
		t.Fatalf("%v %+v", err, p)
	}
	if g, _ := ParseGrid(p.Cells); len(g.Entries()) != len(p.Clues) {
		t.Errorf("%d clues", len(p.Clues))
	}

	// Crosshare first: the AI makes the daily Crosshare hasn't got.
	st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true})
	if err := m.Make(ctx, day); !errors.Is(err, ai.ErrUnavailable) || calls == 0 {
		t.Errorf("%v, %d calls: want the AI asked", err, calls)
	}

	// The mini isn't fetched twice, even on another day.
	tuesday := day.AddDate(0, 0, 1)
	f.add(t, "dailymini,"+band0, "m2", Mini, 1100, 1)
	st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true, Source: "crosshare-only"})
	m.Make(ctx, tuesday)
	if p, err := st.PuzzleFor(ctx, "u", tuesday.Format("2006-01-02"), Mini); err != nil || p.Source != "m2" {
		t.Fatalf("%v %+v", err, p)
	}

	// Always the AI: Crosshare isn't asked.
	f.asked = nil
	st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true, Source: "ai"})
	m.Make(ctx, day.AddDate(0, 0, 2))
	if len(f.asked) != 0 {
		t.Errorf("asked Crosshare %q", f.asked)
	}
}
