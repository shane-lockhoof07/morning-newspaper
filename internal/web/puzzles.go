package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/puzzle"
	"ai-newspaper/internal/store"
)

// PuzzleMaker makes a date's puzzles, those it doesn't have yet.
type PuzzleMaker interface {
	Make(ctx context.Context, date time.Time) error
}

// puzzleCSP also allows the puzzle page's own script, which moves the cursor
// and saves while you type. Without it the page is a plain form that works.
const puzzleCSP = csp + "; script-src 'self'; connect-src 'self'"

const puzzleJob = "puzzles" // in jobs, next to the readers' ids

func puzzleName(kind string) string {
	if kind == puzzle.Mini {
		return "The Mini"
	}
	return "The Daily"
}

type puzzleCell struct {
	Black, Wrong bool
	Index, Num   int
	Row, Col     int
	Letter       string
}

type puzzleClue struct {
	Num   int
	ID    string // "12A"
	Text  string
	Cells string // the squares' indexes, for the script
}

type puzzleView struct {
	*store.Puzzle
	Name, Level, DateLabel string
	Link                   string // the puzzle's page on Crosshare
	Rows                   [][]puzzleCell
	Across, Down           []puzzleClue
	Size                   int
	Others                 []puzzleLink // the same day's other puzzles
	CheckedWord            string       // "12 Across" when only that word was checked
	WordFull               bool         // and every square of it has a letter
	At, Word               string       // where the cursor was: a square and a clue's ID
	Checked                bool         // wrong letters are marked
	Wrong                  int
	Full                   bool // every square has a letter
}

func (s *Server) newPuzzleView(p *store.Puzzle, checked bool) (*puzzleView, error) {
	g, err := puzzle.ParseGrid(p.Cells)
	if err != nil {
		return nil, err
	}
	es := g.Entries()
	if len(es) != len(p.Clues) {
		return nil, errors.New("the puzzle's clues don't fit its grid")
	}
	v := &puzzleView{Puzzle: p, Name: puzzleName(p.Kind), Level: puzzle.Level(p.Level).Label(), Size: g.Size, Checked: checked, Full: true}
	if d, err := time.Parse("2006-01-02", p.Date); err == nil {
		v.DateLabel = d.Format("Monday, January 2")
	}
	if p.Source != "" {
		v.Link = puzzle.CrosshareLink(p.Source)
	}
	nums := map[int]int{}
	for i, e := range es {
		c := puzzleClue{Num: e.Num, ID: strconv.Itoa(e.Num) + "A", Text: p.Clues[i]}
		step := 1
		if e.Down {
			c.ID, step = strconv.Itoa(e.Num)+"D", g.Size
		}
		first := e.Row*g.Size + e.Col
		nums[first] = e.Num
		var cells []string
		for k := range len(e.Answer) {
			cells = append(cells, strconv.Itoa(first+k*step))
		}
		c.Cells = strings.Join(cells, " ")
		if e.Down {
			v.Down = append(v.Down, c)
		} else {
			v.Across = append(v.Across, c)
		}
	}
	for r := range g.Size {
		var row []puzzleCell
		for c := range g.Size {
			i := r*g.Size + c
			cell := puzzleCell{Index: i, Num: nums[i], Row: r + 1, Col: c + 1, Black: p.Cells[i] == '#'}
			if !cell.Black {
				if len(p.Filled) == len(p.Cells) && p.Filled[i] != '.' {
					cell.Letter = p.Filled[i : i+1]
					cell.Wrong = checked && p.Filled[i] != p.Cells[i]
				} else {
					v.Full = false
				}
				if cell.Wrong {
					v.Wrong++
				}
			}
			row = append(row, cell)
		}
		v.Rows = append(v.Rows, row)
	}
	return v, nil
}

// checkWord marks the wrong letters of one word, and no others.
func (v *puzzleView) checkWord(id string) {
	c := v.clue(id)
	if c == nil {
		return
	}
	v.Checked, v.WordFull, v.CheckedWord = true, true, strconv.Itoa(c.Num)+" Across"
	if strings.HasSuffix(id, "D") {
		v.CheckedWord = strconv.Itoa(c.Num) + " Down"
	}
	for _, f := range strings.Fields(c.Cells) {
		i, _ := strconv.Atoi(f)
		cell := &v.Rows[i/v.Size][i%v.Size]
		switch {
		case cell.Letter == "":
			v.WordFull = false
		case cell.Letter != v.Cells[i:i+1]:
			cell.Wrong = true
			v.Wrong++
		}
	}
}

func (v *puzzleView) clue(id string) *puzzleClue {
	for _, list := range [][]puzzleClue{v.Across, v.Down} {
		for i := range list {
			if list[i].ID == id {
				return &list[i]
			}
		}
	}
	return nil
}

// puzzleList shows the latest puzzles.
func (s *Server) puzzleList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	links, err := s.puzzleLinks(ctx, userFrom(ctx).ID, "", 60)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set, err := s.Store.PuzzleSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type day struct {
		Label, Date string
		Puzzles     []puzzleLink
	}
	var days []day
	for _, l := range links {
		d, _ := time.Parse("2006-01-02", l[0].Date)
		days = append(days, day{d.Format("Monday, January 2"), l[0].Date, l})
	}
	today, err := s.puzzleDay(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	missing := 0
	for _, kind := range []string{puzzle.Mini, puzzle.Daily} {
		if has, err := s.Store.HasPuzzle(ctx, today.Format("2006-01-02"), kind); err == nil && !has {
			missing++
		}
	}
	if n, err := logic.Missing(ctx, s.Store, today); err == nil {
		missing += n
	}
	busy, refresh := s.jobs.busy(puzzleJob), 0
	if busy {
		refresh = 20
	}
	s.render(w, r, "puzzles", http.StatusOK, view{Title: "Puzzles", Refresh: refresh, Notice: notices[r.URL.Query().Get("saved")],
		Data: map[string]any{"Days": days, "Enabled": set.Enabled, "Busy": busy, "CanMake": set.Enabled && !busy && missing > 0 && s.Puzzles != nil}})
}

// puzzleLink is a puzzle in a list.
type puzzleLink struct {
	Date, Kind, Name, Level, State string
	Sized                          bool // one of three sizes, told apart by level
}

func linkTo(p store.Puzzle) puzzleLink {
	l := puzzleLink{Date: p.Date, Kind: p.Kind, Name: puzzleName(p.Kind), Level: puzzle.Level(p.Level).Label()}
	switch {
	case p.Solved && p.Revealed:
		l.State = "finished"
	case p.Solved:
		l.State = "solved"
	case strings.Trim(p.Filled, ".#") != "":
		l.State = "started"
	}
	return l
}

// puzzleDay is today where the overnight schedule runs.
func (s *Server) puzzleDay(ctx context.Context) (time.Time, error) {
	sc, err := s.Store.Schedule(ctx)
	if err != nil {
		return time.Time{}, err
	}
	return time.Now().In(sc.Location()), nil
}

// makePuzzles makes today's puzzles now, in the background.
func (s *Server) makePuzzles(w http.ResponseWriter, r *http.Request) {
	day, err := s.puzzleDay(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.Puzzles == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	s.jobs.start(puzzleJob, puzzle.TimeLimit, func(ctx context.Context) {
		if err := s.Puzzles.Make(ctx, day); err != nil {
			s.Log.Error("make puzzles", "err", err)
		}
	})
	http.Redirect(w, r, s.Base+"/puzzles/", http.StatusSeeOther)
}

// puzzleFrom finds the puzzle in the address, or answers the request.
func (s *Server) puzzleFrom(w http.ResponseWriter, r *http.Request) *store.Puzzle {
	p, err := s.Store.PuzzleFor(r.Context(), userFrom(r.Context()).ID, r.PathValue("date"), r.PathValue("kind"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return nil
	} else if err != nil {
		s.fail(w, r, err)
		return nil
	}
	return p
}

func (s *Server) puzzlePage(w http.ResponseWriter, r *http.Request) {
	if logic.IsSlot(r.PathValue("kind")) {
		s.logicPage(w, r)
		return
	}
	p := s.puzzleFrom(w, r)
	if p == nil {
		return
	}
	q := r.URL.Query()
	v, err := s.newPuzzleView(p, q.Get("check") == "1")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The script picks up where the reader was before the button.
	if c := v.clue(q.Get("word")); c != nil && slices.Contains(strings.Fields(c.Cells), q.Get("at")) {
		v.Word, v.At = c.ID, q.Get("at")
	}
	if q.Get("check") == "word" {
		v.checkWord(q.Get("word"))
	}
	if v.Others, err = s.otherPuzzles(r.Context(), userFrom(r.Context()).ID, p.Date, p.Kind); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Security-Policy", puzzleCSP)
	s.render(w, r, "puzzle", http.StatusOK, view{Title: v.Name + ", " + v.DateLabel, Data: v})
}

// playPuzzle saves what's filled in, and checks it or one word, shows a letter,
// a word or the whole solution, or clears it. The script saves with do=autosave and gets JSON.
func (s *Server) playPuzzle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if logic.IsSlot(r.PathValue("kind")) {
		s.playLogic(w, r)
		return
	}
	p := s.puzzleFrom(w, r)
	if p == nil {
		return
	}
	ctx, u := r.Context(), userFrom(r.Context())
	do, query := r.PostForm.Get("do"), url.Values{}
	page, check, anchor := s.Base+"/puzzles/"+p.Date+"/"+p.Kind, "1", ""
	eink := false
	// Played on the e-reader page, it goes back there, to the same puzzle.
	if back := s.einkPageFor(r); back != "" {
		page, check, anchor, eink = back, p.Kind, "#"+p.Kind, true
	}
	if do == "clear" {
		if err := s.Store.ClearPuzzleProgress(ctx, u.ID, p.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		http.Redirect(w, r, page+anchor, http.StatusSeeOther)
		return
	}
	filled := []byte(p.Cells)
	for i := range filled {
		if filled[i] == '#' {
			continue
		}
		filled[i] = '.'
		if l := strings.ToUpper(r.PostForm.Get("c" + strconv.Itoa(i))); len(l) == 1 && l[0] >= 'A' && l[0] <= 'Z' {
			filled[i] = l[0]
		}
	}
	// Where the reader was, from the script, to put them back there.
	if at, clue := r.PostForm.Get("at"), r.PostForm.Get("clue"); at != "" && clue != "" && !eink {
		query.Set("at", at)
		query.Set("word", clue)
	}
	revealed, show := false, ""
	switch do {
	case "check":
		query.Set("check", check)
	case "check-word":
		if !eink {
			query.Set("check", "word")
		}
	case "reveal":
		filled, revealed = []byte(p.Cells), true
	case "letter":
		show = r.PostForm.Get("at")
	case "word":
		show = r.PostForm.Get("word")
	}
	for _, f := range strings.Fields(show) {
		if i, err := strconv.Atoi(f); err == nil && i >= 0 && i < len(filled) {
			filled[i], revealed = p.Cells[i], true
		}
	}
	solved := string(filled) == p.Cells
	if err := s.Store.SavePuzzleProgress(ctx, u.ID, p.ID, string(filled), revealed, solved); err != nil {
		s.fail(w, r, err)
		return
	}
	if do == "autosave" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"solved": solved})
		return
	}
	if len(query) > 0 {
		page += "?" + query.Encode()
	}
	http.Redirect(w, r, page+anchor, http.StatusSeeOther)
}

// einkPageFor is the e-reader page a puzzle was played on, or "" if it was
// played on its own page. Through an e-reader link it is always that link's
// page; signed in, the form says which edition's page it came from.
func (s *Server) einkPageFor(r *http.Request) string {
	if token, ok := r.Context().Value(readerTokenKey{}).(string); ok {
		return s.Base + "/r/" + token + "/"
	}
	if r.PostForm.Get("from") != "eink" {
		return ""
	}
	if d := r.PostForm.Get("edition"); d != "" {
		if _, err := time.Parse("2006-01-02", d); err == nil {
			return s.Base + "/editions/" + d + "/eink"
		}
	}
	return s.Base + "/eink/"
}

func (s *Server) savePuzzleSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	err := s.Store.SavePuzzleSettings(r.Context(), store.PuzzleSettings{Enabled: r.PostForm.Get("puzzles") == "1",
		Source: r.PostForm.Get("puzzle_source"), Model: r.PostForm.Get("puzzle_model")})
	s.afterPost(w, r, "ai", "saved", err)
}
