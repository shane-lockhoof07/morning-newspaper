package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/puzzle"
	"ai-newspaper/internal/store"
)

// The logic puzzles are of three sorts. Sudoku and towers have numbers to type:
// on screen their board is a plain table, lines and dots included, because an
// old e-reader's browser draws no SVG, and on paper it is SVG, because
// browsers leave out background colours there. The others have a scene to tap
// (internal/logic/scene.go), which is SVG on screen and on paper, and a
// picture on an e-reader. Untangle has dots to drag, and is only for a screen.

// board is a grid to draw: a puzzle's, or a small example's.
type board struct {
	Wide, High                  int
	Rows                        [][]boardCell
	Above, Under, Before, After []string // the clues round a towers, or nil
}

type boardCell struct {
	Index, Row, Col int
	Region          int // -1 if the board has none
	Digit, Notes    string
	Given, Wrong    bool
	Mark            bool   // pointed out in an example
	Top, Left       bool   // a thick line there, between two regions
	Sum             int    // a cage's, in its first square
	Cage            string // CSS classes for the cage's sides, "" if none
	Right, Below    string // "white" or "black": a dot on that side
}

// newBoard lays out digits ('.' is empty) with their regions, cages and dots.
func newBoard(wide, high int, digits string, region func(int) int, cages []logic.Cage, dots []logic.Dot) *board {
	b := &board{Wide: wide, High: high}
	cage := make([]int, wide*high) // 0 is none
	for n, c := range cages {
		for _, i := range c.Cells {
			cage[i] = n + 1
		}
	}
	for r := range high {
		var row []boardCell
		for c := range wide {
			i := r*wide + c
			cell := boardCell{Index: i, Row: r + 1, Col: c + 1, Region: region(i)}
			if digits[i] != '.' {
				cell.Digit = digits[i : i+1]
			}
			cell.Top = r > 0 && region(i) != region(i-wide)
			cell.Left = c > 0 && region(i) != region(i-1)
			if cage[i] > 0 {
				cell.Cage = "cage"
				for _, s := range []struct {
					name string
					edge bool
				}{{"ct", r == 0 || cage[i-wide] != cage[i]}, {"cr", c == wide-1 || cage[i+1] != cage[i]},
					{"cb", r == high-1 || cage[i+wide] != cage[i]}, {"cl", c == 0 || cage[i-1] != cage[i]}} {
					if s.edge {
						cell.Cage += " " + s.name
					}
				}
			}
			row = append(row, cell)
		}
		b.Rows = append(b.Rows, row)
	}
	for _, c := range cages {
		b.at(c.Cells[0]).Sum = c.Sum
	}
	for _, d := range dots {
		colour := "white"
		if d.Black {
			colour = "black"
		}
		if d.B == d.A+1 {
			b.at(d.A).Right = colour
		} else {
			b.at(d.A).Below = colour
		}
	}
	return b
}

// Numbers are the ones that go in the grid.
func (b *board) Numbers() []int {
	out := make([]int, b.Wide)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

func (b *board) at(i int) *boardCell { return &b.Rows[i/b.Wide][i%b.Wide] }

// SVG draws the board for paper.
func (b *board) SVG(label string) template.HTML {
	const sq = 20
	w, h := b.Wide*sq, b.High*sq
	x0, x1 := -1, 2 // the view's start, and what it has more than the grid
	if b.Above != nil {
		x0, x1 = -sq*3/4, sq*3/2
	}
	var o, thick, over strings.Builder
	fmt.Fprintf(&o, `<svg class="grid" viewBox="%d %d %d %d" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="%s">`, x0, x0, w+x1, h+x1, template.HTMLEscapeString(label))
	line := func(to *strings.Builder, x1, y1, x2, y2, width float64, more string) {
		fmt.Fprintf(to, `<line x1="%g" y1="%g" x2="%g" y2="%g" stroke="#000" stroke-width="%g"%s/>`, x1, y1, x2, y2, width, more)
	}
	for _, row := range b.Rows {
		for _, c := range row {
			x, y := float64((c.Col-1)*sq), float64((c.Row-1)*sq)
			fill := "#fff"
			if c.Mark {
				fill = "#ddd"
			}
			fmt.Fprintf(&o, `<rect x="%g" y="%g" width="%d" height="%d" fill="%s" stroke="#000" stroke-width="0.3"/>`, x, y, sq, sq, fill)
			if c.Top {
				line(&thick, x, y, x+sq, y, 1.2, "")
			}
			if c.Left {
				line(&thick, x, y, x, y+sq, 1.2, "")
			}
			if c.Cage != "" {
				// A side stops short of the square's corner, unless the cage goes on there.
				const in = 1.6
				has := func(s string) bool { return strings.Contains(c.Cage, " "+s) }
				l, t, r, bt := x, y, x+sq, y+sq
				if has("cl") {
					l += in
				}
				if has("ct") {
					t += in
				}
				if has("cr") {
					r -= in
				}
				if has("cb") {
					bt -= in
				}
				const dash = ` stroke-dasharray="1.3 1"`
				if has("ct") {
					line(&over, l, t, r, t, 0.45, dash)
				}
				if has("cb") {
					line(&over, l, bt, r, bt, 0.45, dash)
				}
				if has("cl") {
					line(&over, l, t, l, bt, 0.45, dash)
				}
				if has("cr") {
					line(&over, r, t, r, bt, 0.45, dash)
				}
			}
			if c.Sum > 0 {
				fmt.Fprintf(&over, `<rect x="%g" y="%g" width="%g" height="4.8" fill="#fff"/><text x="%g" y="%g" font-size="4.8" font-family="Arial, Helvetica, sans-serif">%d</text>`,
					x+1, y+0.7, float64(len(strconv.Itoa(c.Sum)))*2.7+0.8, x+1.3, y+5, c.Sum)
			}
			if c.Digit != "" {
				fmt.Fprintf(&over, `<text x="%g" y="%g" font-size="12.5" text-anchor="middle" font-family="Arial, Helvetica, sans-serif">%s</text>`, x+sq/2, y+14.8, c.Digit)
			}
			for _, d := range []struct {
				colour string
				x, y   float64
			}{{c.Right, x + sq, y + sq/2}, {c.Below, x + sq/2, y + sq}} {
				if d.colour != "" {
					fmt.Fprintf(&over, `<circle cx="%g" cy="%g" r="2.1" fill="%s" stroke="#000" stroke-width="0.5"/>`, d.x, d.y, d.colour)
				}
			}
		}
	}
	o.WriteString(thick.String())
	fmt.Fprintf(&o, `<rect x="0" y="0" width="%d" height="%d" fill="none" stroke="#000" stroke-width="1.4"/>`, w, h)
	for i := range b.Above {
		mid := i*sq + sq/2
		for _, c := range []struct {
			text string
			x, y int
		}{{b.Above[i], mid, -7}, {b.Under[i], mid, h + 7}, {b.Before[i], -7, mid}, {b.After[i], w + 7, mid}} {
			fmt.Fprintf(&over, `<text x="%d" y="%d" font-size="9" text-anchor="middle" font-family="Arial, Helvetica, sans-serif">%s</text>`, c.x, c.y+3, c.text)
		}
	}
	o.WriteString(over.String() + `</svg>`)
	return template.HTML(o.String())
}

type logicView struct {
	*store.LogicPuzzle
	logic.Help
	LevelLabel, DateLabel string
	Others                []puzzleLink
	Wrong                 int
	Verdict               string // what Check found, or that it's full but wrong
	Full                  bool   // a number in every square
	Checked               bool

	Board, Sample *board // of a puzzle with numbers
	At            string // where the cursor was
	givens        string

	Scene     *logic.Scene // of a puzzle that is tapped
	State     string
	mistakes  map[int]bool
	Tangle    *logic.Tangle // of an untangle
	exampleOf *logic.Scene
	example   string // its state
}

// CreditStart goes before whoever a puzzle is by, or what made it.
func (v *logicView) CreditStart() string {
	if v.Link == logic.TathamLink {
		return "Made with"
	}
	return "Puzzle by"
}

// Script is the page's own script.
func (v *logicView) Script() string {
	switch {
	case v.Board != nil:
		return "numbers.js"
	case v.Tangle != nil:
		return "untangle.js"
	}
	return "scene.js"
}

// ScreenSVG is the board to play on.
func (v *logicView) ScreenSVG() template.HTML {
	if v.Tangle == nil {
		return template.HTML(v.Scene.SVG(v.Name+" board", v.State, v.mistakes, true))
	}
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 1000 1000" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="Dots joined by lines">`)
	dots, err := logic.ReadPoints(v.State, v.Tangle.Dots)
	if err != nil {
		dots = v.Tangle.Start()
	}
	crossed := v.Tangle.Crossings(dots)
	for i, l := range v.Tangle.Lines {
		class := ""
		if crossed[i] {
			class = ` class="crossed"`
		}
		p, q := dots[l[0]], dots[l[1]]
		fmt.Fprintf(&b, `<line data-a="%d" data-b="%d" x1="%d" y1="%d" x2="%d" y2="%d"%s/>`, l[0], l[1], p.X, p.Y, q.X, q.Y, class)
	}
	for _, d := range dots {
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="19"/>`, d.X, d.Y)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// PaperSVG is the board to print.
func (v *logicView) PaperSVG() template.HTML {
	if v.Board != nil {
		return v.Board.SVG(v.Name + " grid")
	}
	return template.HTML(v.Scene.SVG(v.Name+" board", v.State, nil, false))
}

// SampleSVG is the example's picture.
func (v *logicView) SampleSVG() template.HTML {
	if v.Sample != nil {
		return v.Sample.SVG("Example")
	}
	return template.HTML(v.exampleOf.SVG("Example", v.example, nil, false))
}

func noRegion(int) int { return -1 }

// newLogicView reads a stored puzzle and what the reader has made of it.
func newLogicView(p *store.LogicPuzzle, checked bool) (*logicView, error) {
	help := logic.HelpFor(p.Type)
	v := &logicView{LogicPuzzle: p, Help: help, LevelLabel: puzzle.Level(p.Level).Label(), Checked: checked}
	if d, err := time.Parse("2006-01-02", p.Date); err == nil {
		v.DateLabel = d.Format("Monday, January 2")
	}
	var row logic.GameRow
	if err := json.Unmarshal([]byte(p.Puzzle), &row); err != nil {
		return nil, err
	}
	var err error
	switch {
	case help.Name == "":
		err = fmt.Errorf("don't know how to show a %q", p.Type)
	case p.Type == logic.Towers:
		err = v.towers(row.Game)
	case p.Type == logic.Untangle:
		err = v.untangle(row.Game)
	case logic.HasScene(p.Type):
		err = v.scene(row.Game)
	default:
		err = v.sudoku()
	}
	if err != nil {
		return nil, err
	}
	if v.Board == nil {
		if v.exampleOf, v.example, err = help.Example.Scene(p.Type); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (v *logicView) sudoku() error {
	var s logic.Sudoku
	if err := json.Unmarshal([]byte(v.Puzzle), &s); err != nil {
		return err
	}
	if len(s.Givens) != 81 || len(v.Solution) != 81 {
		return errors.New("a sudoku without 81 squares")
	}
	v.givens = s.Givens
	v.Board = newBoard(9, 9, v.digits(), s.Region, s.Cages, s.Dots)
	v.fillIn()
	ex := v.Example
	v.Sample = newBoard(ex.Wide, ex.High, ex.Digits, func(i int) int {
		if ex.Regions == "" {
			return 0
		}
		return int(ex.Regions[i] - 'a')
	}, ex.Cages, ex.Dots)
	for _, i := range ex.Mark {
		v.Sample.at(i).Mark = true
	}
	return nil
}

func (v *logicView) towers(game string) error {
	clued := func(t *logic.Skyline, digits string) *board {
		b := newBoard(t.Size, t.Size, digits, noRegion, nil, nil)
		b.Above, b.Under, b.Before, b.After = t.Clues[0], t.Clues[1], t.Clues[2], t.Clues[3]
		return b
	}
	t, err := logic.OpenTowers(game)
	if err != nil {
		return err
	}
	if len(v.Solution) != t.Size*t.Size {
		return errors.New("the towers' solution doesn't fit")
	}
	v.givens = t.Givens
	v.Board = clued(t, v.digits())
	v.fillIn()
	ex, err := logic.OpenTowers(v.Example.Game)
	if err != nil {
		return err
	}
	v.Sample = clued(ex, v.Example.Move[1:])
	return nil
}

// digits are the numbers in the grid now.
func (v *logicView) digits() string {
	if len(v.Filled) == len(v.givens) {
		return v.Filled
	}
	return v.givens
}

// fillIn marks which numbers were given and which are wrong, and adds notes.
func (v *logicView) fillIn() {
	digits, notes := v.digits(), strings.Split(v.Notes, ",")
	v.Full = !strings.Contains(digits, ".")
	for i := range digits {
		c := v.Board.at(i)
		c.Given = v.givens[i] != '.'
		if c.Wrong = v.Checked && c.Digit != "" && digits[i] != v.Solution[i]; c.Wrong {
			v.Wrong++
		}
		if i < len(notes) && c.Digit == "" {
			c.Notes = strings.Join(strings.Split(notes[i], ""), " ")
		}
	}
	v.judge("number")
}

// judge puts what Check found into words.
func (v *logicView) judge(what string) {
	switch {
	case v.Solved:
	case v.Checked && v.Wrong > 1:
		v.Verdict = fmt.Sprintf("%d wrong %ss, marked below.", v.Wrong, what)
	case v.Checked && v.Wrong == 1:
		v.Verdict = "1 wrong " + what + ", marked below."
	case v.Checked:
		v.Verdict = "Everything so far is right."
	case v.Full:
		v.Verdict = "Every square is filled, but something isn't right yet."
	}
}

func (v *logicView) scene(game string) error {
	g, err := logic.Open(v.Type, game)
	if err != nil {
		return err
	}
	v.Scene = g.Scene()
	if !v.Scene.Valid(v.Solution) {
		return errors.New("the solution doesn't fit the board")
	}
	if v.State = v.Filled; !v.Scene.Valid(v.State) {
		v.State = v.Scene.Blank()
	}
	if v.Checked {
		v.mistakes = logic.Mistakes(v.Type, v.State, v.Solution)
		v.Wrong = len(v.mistakes)
	}
	v.judge("place")
	return nil
}

func (v *logicView) untangle(game string) error {
	t, err := logic.OpenTangle(game)
	if err != nil {
		return err
	}
	v.Tangle = t
	dots, err := logic.ReadPoints(v.Filled, t.Dots)
	if err != nil {
		dots = t.Start()
	}
	v.State = logic.WritePoints(dots)
	if v.Checked && !v.Solved {
		v.Wrong = len(t.Crossings(dots))
		v.Verdict = fmt.Sprintf("%d lines still cross another.", v.Wrong)
	}
	return nil
}

func logicLink(p store.LogicPuzzle) puzzleLink {
	l := puzzleLink{Date: p.Date, Kind: p.Slot, Name: logic.HelpFor(p.Type).Name, Level: puzzle.Level(p.Level).Label(), Sized: logic.Rotating(p.Slot)}
	switch {
	case p.Solved && p.Revealed:
		l.State = "finished"
	case p.Solved:
		l.State = "solved"
	case p.Filled != "":
		l.State = "started"
	}
	return l
}

// puzzleLinks are a day's puzzles, or the latest days' if date is empty,
// newest first: the crosswords and then the logic puzzles of each day.
func (s *Server) puzzleLinks(ctx context.Context, userID, date string, limit int) ([][]puzzleLink, error) {
	crosswords, err := s.Store.PuzzlesFor(ctx, userID, date, limit)
	if err != nil {
		return nil, err
	}
	// Up to ten a day, to the crosswords' two.
	logics, err := s.Store.LogicFor(ctx, userID, date, 5*limit)
	if err != nil {
		return nil, err
	}
	logics = slices.DeleteFunc(logics, func(p store.LogicPuzzle) bool { return logic.PaperOnly(p.Slot) })
	var days [][]puzzleLink
	for len(crosswords)+len(logics) > 0 {
		day := ""
		if len(crosswords) > 0 {
			day = crosswords[0].Date
		}
		if len(logics) > 0 {
			day = max(day, logics[0].Date)
		}
		var links []puzzleLink
		for len(crosswords) > 0 && crosswords[0].Date == day {
			links, crosswords = append(links, linkTo(crosswords[0])), crosswords[1:]
		}
		for len(logics) > 0 && logics[0].Date == day {
			links, logics = append(links, logicLink(logics[0])), logics[1:]
		}
		days = append(days, links)
	}
	return days, nil
}

// puzzlesADay is more than a day has.
const puzzlesADay = 20

// otherPuzzles are the same day's, without this one.
func (s *Server) otherPuzzles(ctx context.Context, userID, date, kind string) ([]puzzleLink, error) {
	days, err := s.puzzleLinks(ctx, userID, date, puzzlesADay)
	var out []puzzleLink
	for _, day := range days {
		for _, l := range day {
			if l.Kind != kind {
				out = append(out, l)
			}
		}
	}
	return out, err
}

// logicFrom finds the logic puzzle in the address, or answers the request.
func (s *Server) logicFrom(w http.ResponseWriter, r *http.Request) *store.LogicPuzzle {
	p, err := s.Store.LogicPuzzleFor(r.Context(), userFrom(r.Context()).ID, r.PathValue("date"), r.PathValue("kind"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return nil
	} else if err != nil {
		s.fail(w, r, err)
		return nil
	}
	return p
}

func (s *Server) logicPage(w http.ResponseWriter, r *http.Request) {
	p := s.logicFrom(w, r)
	if p == nil {
		return
	}
	v, err := newLogicView(p, r.URL.Query().Get("check") == "1")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if i, err := strconv.Atoi(r.URL.Query().Get("at")); err == nil && v.Board != nil && i >= 0 && i < len(p.Solution) && !v.Board.at(i).Given {
		v.At = strconv.Itoa(i)
	}
	if v.Others, err = s.otherPuzzles(r.Context(), userFrom(r.Context()).ID, p.Date, p.Slot); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Security-Policy", puzzleCSP)
	s.render(w, r, "logic", http.StatusOK, view{Title: v.Name + ", " + v.DateLabel, Data: v})
}

// notesRE is what the notes of a grid look like: "12,,349".
var notesRE = regexp.MustCompile(`^[1-9,]{0,900}$`)

// playLogic saves what's filled in, and checks it, shows a number or the whole
// solution, or clears it, as playPuzzle does for a crossword.
func (s *Server) playLogic(w http.ResponseWriter, r *http.Request) {
	p := s.logicFrom(w, r)
	if p == nil {
		return
	}
	v, err := newLogicView(p, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, u := r.Context(), userFrom(r.Context())
	do, query := r.PostForm.Get("do"), url.Values{}
	page, check, anchor := s.Base+"/puzzles/"+p.Date+"/"+p.Slot, "1", ""
	eink := false
	if back := s.einkPageFor(r); back != "" {
		eink = true
		if p.Slot == logic.SudokuSlot { // on the paper's page
			page, check, anchor = back, p.Slot, "#"+p.Slot
		} else {
			page, anchor = s.puzzlesURL(r)+p.Date+"/"+p.Slot+"/eink", "#board"
		}
	}
	if do == "clear" {
		if err := s.Store.ClearLogicProgress(ctx, u.ID, p.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		http.Redirect(w, r, page+anchor, http.StatusSeeOther)
		return
	}
	filled, notes, revealed, solved := "", p.Notes, false, false
	if v.Board != nil {
		filled, revealed = v.typed(r.PostForm)
		solved = filled == p.Solution
		if n, ok := r.PostForm["notes"]; ok && notesRE.MatchString(n[0]) {
			notes = n[0]
		}
		if i, err := strconv.Atoi(r.PostForm.Get("at")); do == "number" && err == nil && revealed {
			notes = v.Board.clearNotes(notes, i, filled[i:i+1])
		}
		if at := r.PostForm.Get("at"); at != "" && !eink {
			query.Set("at", at)
		}
	} else if filled, err = v.tapped(r.PostForm); err != nil {
		http.Error(w, "that doesn't fit the board", http.StatusBadRequest)
		return
	} else if v.Tangle != nil {
		dots, _ := logic.ReadPoints(filled, v.Tangle.Dots)
		solved = len(v.Tangle.Crossings(dots)) == 0
	} else {
		solved = logic.Plain(p.Type, filled) == p.Solution
	}
	if do == "reveal" {
		filled, revealed, solved = p.Solution, true, true
	}
	if do == "check" {
		query.Set("check", check)
	}
	if err := s.Store.SaveLogicProgress(ctx, u.ID, p.ID, filled, notes, revealed, solved); err != nil {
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

// clearNotes takes a number that was placed out of the notes of the squares
// it sees, as numbers.js does when it is typed.
func (b *board) clearNotes(notes string, placed int, digit string) string {
	list, p := strings.Split(notes, ","), b.at(placed)
	for i := range min(len(list), b.Wide*b.High) {
		c := b.at(i)
		if i != placed && (c.Row == p.Row || c.Col == p.Col || c.Region >= 0 && c.Region == p.Region) {
			list[i] = strings.ReplaceAll(list[i], digit, "")
		}
	}
	return strings.Join(list, ",")
}

// typed reads the numbers sent from a grid, and shows one if asked to.
func (v *logicView) typed(f url.Values) (filled string, revealed bool) {
	b := []byte(v.givens)
	for i := range b {
		if d := strings.TrimSpace(f.Get("c" + strconv.Itoa(i))); b[i] == '.' && len(d) == 1 && d[0] >= '1' && int(d[0]-'0') <= v.Board.Wide {
			b[i] = d[0]
		}
	}
	if f.Get("do") == "number" {
		if i, err := strconv.Atoi(f.Get("at")); err == nil && i >= 0 && i < len(b) && v.givens[i] == '.' {
			b[i], revealed = v.Solution[i], true
		}
	}
	return string(b), revealed
}

// tapped reads a board's new state: the script sends all of it, and an
// e-reader where its picture was tapped.
func (v *logicView) tapped(f url.Values) (string, error) {
	if state := f.Get("state"); state != "" {
		if v.Tangle != nil {
			_, err := logic.ReadPoints(state, v.Tangle.Dots)
			return state, err
		}
		if !v.Scene.Valid(state) {
			return "", errors.New("not a state of this board")
		}
		return state, nil
	}
	x, errX := strconv.Atoi(f.Get("tap.x"))
	y, errY := strconv.Atoi(f.Get("tap.y"))
	if errX != nil || errY != nil || v.Scene == nil {
		return v.State, nil
	}
	k := v.Scene.W / einkWidth
	return v.Scene.Tap(v.State, v.Scene.Nearest(float64(x)*k, float64(y)*k)), nil
}

// einkWidth is how wide a board's picture is, for a screen of 600 pixels.
const einkWidth = 540

// puzzlesURL is where the puzzles are for this request: on their own, or
// under an e-reader link.
func (s *Server) puzzlesURL(r *http.Request) string {
	if token, ok := r.Context().Value(readerTokenKey{}).(string); ok {
		return s.Base + "/r/" + token + "/puzzles/"
	}
	return s.Base + "/puzzles/"
}

// einkLogicPage is a logic puzzle's page for an old e-reader.
func (s *Server) einkLogicPage(w http.ResponseWriter, r *http.Request) {
	if !logic.IsSlot(r.PathValue("kind")) {
		http.NotFound(w, r)
		return
	}
	p := s.logicFrom(w, r)
	if p == nil {
		return
	}
	v, err := newLogicView(p, r.URL.Query().Get("check") == "1")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if v.Tangle != nil {
		http.NotFound(w, r)
		return
	}
	_, linked := r.Context().Value(readerTokenKey{}).(string)
	at := s.puzzlesURL(r) + p.Date + "/" + p.Slot
	data := map[string]any{"Base": s.Base, "P": v, "Action": at, "Pictures": at + "/", "SignedIn": !linked,
		"Back": s.Base + "/editions/" + p.Date + "/eink#puzzles", "Width": einkWidth}
	if linked {
		data["Back"] = strings.TrimSuffix(s.puzzlesURL(r), "puzzles/") + "#puzzles"
	}
	if v.Scene != nil {
		// The state in the picture's address keeps an old one from being shown.
		q := url.Values{"s": {strconv.FormatUint(uint64(crc32.ChecksumIEEE([]byte(v.State))), 36)}}
		if v.Checked {
			q.Set("check", "1")
		}
		data["Query"] = template.URL(q.Encode())
		data["Height"] = int(math.Ceil(v.Scene.H * einkWidth / v.Scene.W))
		data["SampleWidth"] = sampleWidth(v.exampleOf)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.pages["eink-puzzle"].ExecuteTemplate(w, "eink-puzzle", data); err != nil {
		s.Log.Error("render e-reader puzzle", "err", err)
	}
}

func sampleWidth(s *logic.Scene) int { return int(s.W * 5) }

// logicPicture is a board, or its example, as a picture.
func (s *Server) logicPicture(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("picture")
	if name != "board.png" && name != "example.png" || !logic.IsSlot(r.PathValue("kind")) {
		http.NotFound(w, r)
		return
	}
	p := s.logicFrom(w, r)
	if p == nil {
		return
	}
	v, err := newLogicView(p, r.URL.Query().Get("check") == "1")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if v.Scene == nil {
		http.NotFound(w, r)
		return
	}
	var b []byte
	if name == "board.png" {
		b, err = v.Scene.PNG(einkWidth, v.State, v.mistakes)
	} else {
		b, err = v.exampleOf.PNG(sampleWidth(v.exampleOf), v.example, nil)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(b)
}
