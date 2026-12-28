package web

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/puzzle"
)

// The day's puzzles on paper. The two crosswords share a sheet: the daily's grid with the
// mini beside it, and all the clues below in narrow columns. Long clues
// carry onto the back. The grids are drawn in SVG, so their black squares
// print even when the browser leaves out background colours. Each logic
// puzzle has its rules and an example with it.

// denseClues is how many characters of clues (both puzzles) still fit on
// the sheet in the usual type. Typical days have about 2,700.
const denseClues = 3000

// printCSP lets the page's one script open the print dialog.
const printCSP = csp + "; script-src 'self'"

// gridSVG draws a blank grid with its numbers, size squares a side.
func gridSVG(v *puzzleView) template.HTML {
	const sq = 10 // a square, in the drawing's units
	n := v.Size * sq
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="grid" viewBox="-1 -1 %d %d" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="%s grid">`, n+2, n+2, v.Name)
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" fill="#fff"/>`, n, n)
	for _, row := range v.Rows {
		for _, c := range row {
			x, y := (c.Col-1)*sq, (c.Row-1)*sq
			fill := "#fff"
			if c.Black {
				fill = "#000"
			}
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s" stroke="#000" stroke-width="0.35"/>`, x, y, sq, sq, fill)
			if c.Num > 0 {
				fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="3.1" font-family="Arial, Helvetica, sans-serif">%d</text>`, float64(x)+0.7, float64(y)+3.3, c.Num)
			}
		}
	}
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" fill="none" stroke="#000" stroke-width="1"/>`, n, n)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

type printPuzzle struct {
	*puzzleView
	Grid template.HTML
}

// printPuzzles is a day's puzzles laid out for paper.
func (s *Server) printPuzzles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	date := r.PathValue("date")
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ps, err := s.Store.PuzzlesFor(ctx, userFrom(ctx).ID, date, 2)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	logics, err := s.Store.LogicFor(ctx, userFrom(ctx).ID, date, puzzlesADay)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(ps)+len(logics) == 0 {
		http.NotFound(w, r)
		return
	}
	data := map[string]any{"Base": s.Base, "Date": d.Format("Monday, January 2, 2006")}
	// A day whose clues run long gets smaller type, to stay on one sheet.
	chars := 0
	for _, p := range ps {
		for _, c := range p.Clues {
			chars += len(c)
		}
	}
	data["Dense"] = chars > denseClues
	for i := range ps {
		p := ps[i]
		p.Filled = "" // always a blank grid
		v, err := s.newPuzzleView(&p, false)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		key := "Daily"
		if p.Kind == puzzle.Mini {
			key = "Mini"
		}
		data[key] = printPuzzle{v, gridSVG(v)}
	}
	// The sudoku has a sheet, the other three constants share one, and so do
	// the three sizes of the day's own puzzle.
	var sudoku, constants, sizes []*logicView
	for i := range logics {
		p := &logics[i]
		if p.Type == logic.Untangle { // not for paper: another kind comes along for it
			continue
		}
		p.Filled, p.Notes = "", ""
		v, err := newLogicView(p, false)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		switch {
		case p.Slot == logic.SudokuSlot:
			sudoku = append(sudoku, v)
		case logic.Rotating(p.Slot):
			sizes = append(sizes, v)
		default:
			constants = append(constants, v)
		}
	}
	data["Sudoku"], data["Constants"], data["Sizes"] = sudoku, constants, sizes
	w.Header().Set("Content-Security-Policy", printCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages["print"].ExecuteTemplate(w, "print", data); err != nil {
		s.Log.Error("render print", "err", err)
	}
}
