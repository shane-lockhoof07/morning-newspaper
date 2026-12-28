package logic

import (
	"math"
	"strings"
)

// Scene is a board to draw and tap, in units of its own. It is drawn as SVG
// on the web and on paper, and as a plain picture for old e-readers (draw.go).
type Scene struct {
	W, H  float64
	Base  []Shape // under everything
	Spots []Spot  // what the reader changes
	Top   []Shape // over it all
	Drag  float64 // how near a spot a drag has to come to change it
}

// Spot is a place to tap. Each tap takes it to its next state: 0, which is
// empty, then one for each look.
type Spot struct {
	Hit    [][4]float64 // line pieces (or points): a tap goes to the nearest spot
	Looks  [][]Shape    // for state 1 and up
	Halo   []Shape      // under it when Check finds it wrong
	Glow   []Shape      // under it when a lamp lights it
	Lights []int        // the spots its state 1 lights
}

// Shape is a line, rectangle, circle or text.
type Shape struct {
	Kind         byte    // 'l', 'r', 'c' or 't'
	X, Y         float64 // a line's start, a rectangle's corner, else the middle
	X2, Y2       float64 // a line's end, or a rectangle's width and height
	R            float64 // a circle's radius, or the text's size
	Fill, Stroke string  // "#rrggbb", or "" for none
	Width        float64
	Text         string
}

const (
	ink   = "#1b1b1b"
	faint = "#b5b0a5"
	blue  = "#24457f"
	unit  = 10.0 // a square's side
)

func line(x, y, x2, y2, width float64, colour string) Shape {
	return Shape{Kind: 'l', X: x, Y: y, X2: x2, Y2: y2, Width: width, Stroke: colour}
}
func rect(x, y, w, h float64, fill string) Shape {
	return Shape{Kind: 'r', X: x, Y: y, X2: w, Y2: h, Fill: fill}
}
func circle(x, y, r float64, fill, stroke string, width float64) Shape {
	return Shape{Kind: 'c', X: x, Y: y, R: r, Fill: fill, Stroke: stroke, Width: width}
}
func text(x, y, size float64, s, colour string) Shape {
	return Shape{Kind: 't', X: x, Y: y, R: size, Text: s, Fill: colour}
}

// cross is the small mark for "nothing goes here".
func cross(x, y float64) []Shape {
	return []Shape{line(x-1.5, y-1.5, x+1.5, y+1.5, 0.6, "#8d887d"), line(x-1.5, y+1.5, x+1.5, y-1.5, 0.6, "#8d887d")}
}

// frame draws a grid of w by h squares with a corner at x, y.
func frame(x, y float64, w, h int, colour string) []Shape {
	out := []Shape{rect(x, y, float64(w)*unit, float64(h)*unit, "#ffffff")}
	for i := 1; i < w; i++ {
		out = append(out, line(x+float64(i)*unit, y, x+float64(i)*unit, y+float64(h)*unit, 0.3, colour))
	}
	for i := 1; i < h; i++ {
		out = append(out, line(x, y+float64(i)*unit, x+float64(w)*unit, y+float64(i)*unit, 0.3, colour))
	}
	return out
}

// border is the thick line round it.
func border(x, y float64, w, h int) []Shape {
	r, b := x+float64(w)*unit, y+float64(h)*unit
	return []Shape{line(x-0.5, y, r+0.5, y, 1, ink), line(x-0.5, b, r+0.5, b, 1, ink), line(x, y, x, b, 1, ink), line(r, y, r, b, 1, ink)}
}

const pink = "#f3b6b0"

// Nearest is the spot for a tap, or -1 if there is none.
func (s *Scene) Nearest(x, y float64) int {
	best, at := math.Inf(1), -1
	for i, p := range s.Spots {
		for _, h := range p.Hit {
			if d := distance(x, y, h); d < best {
				best, at = d, i
			}
		}
	}
	return at
}

func distance(x, y float64, h [4]float64) float64 {
	dx, dy := h[2]-h[0], h[3]-h[1]
	t := 0.0
	if l := dx*dx + dy*dy; l > 0 {
		t = min(max(((x-h[0])*dx+(y-h[1])*dy)/l, 0), 1)
	}
	return math.Hypot(x-h[0]-t*dx, y-h[1]-t*dy)
}

// Blank is the state of an untouched board: a digit for each spot.
func (s *Scene) Blank() string { return strings.Repeat("0", len(s.Spots)) }

// Valid says whether a state fits the board.
func (s *Scene) Valid(state string) bool {
	if len(state) != len(s.Spots) {
		return false
	}
	for i, p := range s.Spots {
		if state[i] < '0' || int(state[i]-'0') > len(p.Looks) {
			return false
		}
	}
	return true
}

// Tap moves a spot to its next state.
func (s *Scene) Tap(state string, i int) string {
	b := []byte(state)
	if b[i]++; int(b[i]-'0') > len(s.Spots[i].Looks) {
		b[i] = '0'
	}
	return string(b)
}

// lit says which spots a lamp lights.
func (s *Scene) lit(state string) map[int]bool {
	out := map[int]bool{}
	for i, p := range s.Spots {
		if state[i] == '1' {
			for _, l := range p.Lights {
				out[l] = true
			}
		}
	}
	return out
}
