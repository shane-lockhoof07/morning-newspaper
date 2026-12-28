package logic

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Tangle is an untangle puzzle: dots to move until no lines cross.
type Tangle struct {
	Dots  int
	Lines [][2]int
}

// Wide is the side of the square the dots are in.
const Wide = 1000

// Point is where a dot is, 0 to Wide each way.
type Point struct{ X, Y int }

// OpenTangle reads an untangle game ID.
func OpenTangle(id string) (*Tangle, error) {
	params, desc, _ := strings.Cut(id, ":")
	n, err := strconv.Atoi(params)
	if err != nil || n < 3 || n > 99 {
		return nil, fmt.Errorf("a size of %q", params)
	}
	t := &Tangle{Dots: n}
	for _, l := range strings.Split(desc, ",") {
		var a, b int
		if k, _ := fmt.Sscanf(l, "%d-%d", &a, &b); k != 2 || a < 0 || b <= a || b >= n {
			return nil, fmt.Errorf("a line of %q", l)
		}
		t.Lines = append(t.Lines, [2]int{a, b})
	}
	return t, nil
}

// Start has the dots in a circle, all tangled up.
func (t *Tangle) Start() []Point {
	out := make([]Point, t.Dots)
	for i := range out {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / float64(t.Dots))
		out[i] = Point{int(500 + 440*sin), int(500 - 440*cos)}
	}
	return out
}

// Crossings are the lines that cross or touch another.
func (t *Tangle) Crossings(p []Point) map[int]bool {
	out := map[int]bool{}
	for i, a := range t.Lines {
		for j, b := range t.Lines[:i] {
			if touch(p, a, b) {
				out[i], out[j] = true, true
			}
		}
	}
	return out
}

func turn(a, b, c Point) int {
	switch v := (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X); {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

// on says whether c, in line with a and b, is between them.
func on(a, b, c Point) bool {
	return turn(a, b, c) == 0 && min(a.X, b.X) <= c.X && c.X <= max(a.X, b.X) && min(a.Y, b.Y) <= c.Y && c.Y <= max(a.Y, b.Y)
}

func touch(p []Point, l, m [2]int) bool {
	for _, x := range [][4]int{{l[0], l[1], m[0], m[1]}, {l[1], l[0], m[0], m[1]}, {l[0], l[1], m[1], m[0]}, {l[1], l[0], m[1], m[0]}} {
		if x[0] == x[2] { // they share a dot: only lying along each other counts
			return on(p[x[0]], p[x[1]], p[x[3]]) || on(p[x[2]], p[x[3]], p[x[1]])
		}
	}
	a, b, c, d := p[l[0]], p[l[1]], p[m[0]], p[m[1]]
	if on(a, b, c) || on(a, b, d) || on(c, d, a) || on(c, d, b) {
		return true
	}
	return turn(a, b, c) != turn(a, b, d) && turn(c, d, a) != turn(c, d, b)
}

// Answer places the dots as the collection's solving move does.
func (t *Tangle) Answer(move string) ([]Point, error) {
	x, y := make([]float64, t.Dots), make([]float64, t.Dots)
	count, most := 0, 0.0
	err := moves(move, func(what string, n []int) error {
		if what != "P" || len(n) != 4 || n[0] >= t.Dots || n[3] == 0 {
			return fmt.Errorf("a step of %s%v", what, n)
		}
		x[n[0]], y[n[0]] = float64(n[1])/float64(n[3]), float64(n[2])/float64(n[3])
		most = max(most, x[n[0]], y[n[0]])
		count++
		return nil
	})
	if err != nil || count != t.Dots {
		return nil, fmt.Errorf("%d dots placed: %v", count, err)
	}
	out := make([]Point, t.Dots)
	for i := range out {
		out[i] = Point{int(60 + x[i]/most*880), int(60 + y[i]/most*880)}
	}
	if len(t.Crossings(out)) > 0 {
		return nil, errors.New("the answer still has lines that cross")
	}
	return out, nil
}

// WritePoints and ReadPoints keep places as "x,y x,y ...".
func WritePoints(p []Point) string {
	var out []string
	for _, q := range p {
		out = append(out, strconv.Itoa(q.X)+","+strconv.Itoa(q.Y))
	}
	return strings.Join(out, " ")
}

// ReadPoints reads the places of n dots.
func ReadPoints(s string, n int) ([]Point, error) {
	f := strings.Fields(s)
	if len(f) != n {
		return nil, fmt.Errorf("%d places for %d dots", len(f), n)
	}
	out := make([]Point, n)
	for i, p := range f {
		a, b, _ := strings.Cut(p, ",")
		x, err1 := strconv.Atoi(a)
		y, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || x < 0 || y < 0 || x > Wide || y > Wide {
			return nil, fmt.Errorf("a place of %q", p)
		}
		out[i] = Point{x, y}
	}
	return out, nil
}
