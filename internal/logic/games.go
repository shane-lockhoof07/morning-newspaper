package logic

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The puzzles from Simon Tatham's Portable Puzzle Collection, as its game IDs
// write them: PARAMS:DESC.
const (
	Rectangles = "rectangles"
	Towers     = "towers"
	Tracks     = "tracks"
	LightUp    = "lightup"
	Tents      = "tents"
	Pattern    = "pattern"
	Map        = "map"
	Bridges    = "bridges"
	Untangle   = "untangle"
	Galaxies   = "galaxies"
)

// Game is a puzzle that is solved by tapping its board.
type Game interface {
	Scene() *Scene
	// Answer turns the collection's solving move into a state of the scene.
	Answer(move string) (string, error)
	// Verify says which rule a finished state breaks, if any.
	Verify(state string) error
}

var openers = map[string]func(size, desc string) (Game, error){
	Rectangles: openRectangles, Tracks: openTracks, LightUp: openLightUp, Tents: openTents,
	Pattern: openPattern, Map: openMap, Bridges: openBridges, Galaxies: openGalaxies,
}

// HasScene says whether a kind of puzzle is solved by tapping its board.
func HasScene(kind string) bool { return openers[kind] != nil }

// Open reads a game ID.
func Open(kind, id string) (g Game, err error) {
	open := openers[kind]
	size, desc, ok := strings.Cut(id, ":")
	if open == nil || !ok {
		return nil, fmt.Errorf("can't open a %q", kind)
	}
	defer func() { // a cut-short ID runs off the end of something
		if r := recover(); r != nil {
			g, err = nil, fmt.Errorf("bad %s %q: %v", kind, id, r)
		}
	}()
	return open(size, desc)
}

// marks is the state that only notes "nothing goes here", by kind.
var marks = map[string]byte{LightUp: '2', Tents: '2', Pattern: '2', Tracks: '2'}

// Plain is a state without the reader's notes, to compare with the solution.
func Plain(kind, state string) string {
	if m := marks[kind]; m != 0 {
		return strings.ReplaceAll(state, string(m), "0")
	}
	return state
}

// Mistakes are the spots that can't be so. What is only missing isn't one.
func Mistakes(kind, state, solution string) map[int]bool {
	out := map[int]bool{}
	for i := range state {
		v, want := state[i], solution[i]
		switch {
		case v == '0':
		case v == marks[kind]:
			out[i] = want != '0'
		case kind == Map:
			out[i] = v != want
		default:
			out[i] = v > want // one bridge of two is only unfinished
		}
		if !out[i] {
			delete(out, i)
		}
	}
	return out
}

// size reads the W and H that start most parameters: 10x8, 7x7m2, 15x12n20.
func size(s string) (w, h int, err error) {
	if n, _ := fmt.Sscanf(s, "%dx%d", &w, &h); n != 2 || w < 2 || h < 2 || w > 40 || h > 40 {
		return 0, 0, fmt.Errorf("a size of %q", s)
	}
	return w, h, nil
}

// moves calls f for each step of a solving move, S;L1,2;..., with its letters
// and its numbers.
func moves(move string, f func(what string, n []int) error) error {
	list, ok := strings.CutPrefix(move, "S")
	if !ok {
		return fmt.Errorf("an answer of %.20q", move)
	}
	for _, m := range strings.Split(list, ";") {
		if m == "" {
			continue
		}
		what := strings.TrimRight(m, "0123456789,:/")
		var n []int
		for _, p := range strings.FieldsFunc(m[len(what):], func(r rune) bool { return r < '0' || r > '9' }) {
			v, err := strconv.Atoi(p)
			if err != nil {
				return err
			}
			n = append(n, v)
		}
		if err := f(what, n); err != nil {
			return err
		}
	}
	return nil
}

func numbers(list []string) ([]int, error) {
	out := make([]int, len(list))
	for i, s := range list {
		var err error
		if out[i], err = strconv.Atoi(s); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---- puzzles of lines between squares: rectangles and galaxies ----

// walls is a grid whose inner edges the reader draws. The edges between
// columns come first, row after row, and then those between rows.
type walls struct{ w, h int }

func (g walls) edges() int { return g.h*(g.w-1) + (g.h-1)*g.w }

// sides are the squares on both sides of an edge.
func (g walls) sides(i int) (a, b int) {
	if n := g.h * (g.w - 1); i >= n {
		return i - n, i - n + g.w
	}
	a = i/(g.w-1)*g.w + i%(g.w-1)
	return a, a + 1
}

func (g walls) scene() *Scene {
	const m = 2.0
	s := &Scene{W: float64(g.w)*unit + 2*m, H: float64(g.h)*unit + 2*m, Base: frame(m, m, g.w, g.h, faint), Top: border(m, m, g.w, g.h), Drag: 2.5}
	for i := range g.edges() {
		a, b := g.sides(i)
		x, y := m+float64(b%g.w)*unit, m+float64(b/g.w)*unit // the corner the edge starts from
		dx, dy := unit, 0.0
		if b == a+1 {
			dx, dy = 0, unit
		}
		s.Spots = append(s.Spots, Spot{
			Hit:   [][4]float64{{x + dx*0.25, y + dy*0.25, x + dx*0.75, y + dy*0.75}},
			Looks: [][]Shape{{line(x-dx*0.05, y-dy*0.05, x+dx*1.05, y+dy*1.05, 1.1, ink)}},
			Halo:  []Shape{line(x, y, x+dx, y+dy, 3.5, pink)},
		})
	}
	return s
}

// regions are the parts the drawn lines divide the grid into. A line has to
// part two of them, not end in the middle of one.
func (g walls) regions(state string) (of []int, squares [][]int, err error) {
	if len(state) != g.edges() {
		return nil, nil, errors.New("not a line for each edge")
	}
	join := newGroups(g.w * g.h)
	for i := range state {
		if state[i] == '0' {
			join.union(g.sides(i))
		}
	}
	of, squares = join.list()
	for i := range state {
		if a, b := g.sides(i); state[i] == '1' && of[a] == of[b] {
			return nil, nil, errors.New("a line that parts nothing")
		}
	}
	return of, squares, nil
}

// groups joins squares up.
type groups []int

func newGroups(n int) groups {
	g := make(groups, n)
	for i := range g {
		g[i] = i
	}
	return g
}

func (g groups) find(i int) int {
	for g[i] != i {
		i = g[i]
	}
	return i
}

func (g groups) union(a, b int) {
	a, b = g.find(a), g.find(b)
	g[max(a, b)] = min(a, b)
}

// list numbers the groups by their first square.
func (g groups) list() (of []int, members [][]int) {
	of = make([]int, len(g))
	number := map[int]int{}
	for i := range g {
		r := g.find(i)
		n, ok := number[r]
		if !ok {
			n = len(members)
			number[r], members = n, append(members, nil)
		}
		of[i], members[n] = n, append(members[n], i)
	}
	return of, members
}

type rectangles struct {
	walls
	nums []int
}

func openRectangles(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	nums, err := runs(desc, w*h)
	return &rectangles{walls{w, h}, nums}, err
}

func (g *rectangles) Scene() *Scene {
	s := g.scene()
	for i, n := range g.nums {
		if n > 0 {
			s.Base = append(s.Base, text(2+(float64(i%g.w)+0.5)*unit, 2+(float64(i/g.w)+0.5)*unit, 5.4, strconv.Itoa(n), ink))
		}
	}
	return s
}

func (g *rectangles) Answer(move string) (string, error) {
	state, ok := strings.CutPrefix(move, "S")
	if !ok || len(state) != g.edges() || strings.Trim(state, "01") != "" {
		return "", errors.New("not an answer for these rectangles")
	}
	return state, nil
}

func (g *rectangles) Verify(state string) error {
	_, parts, err := g.regions(state)
	if err != nil {
		return err
	}
	for _, p := range parts {
		x1, y1, x2, y2, num, count := g.w, g.h, 0, 0, 0, 0
		for _, i := range p {
			x1, x2, y1, y2 = min(x1, i%g.w), max(x2, i%g.w), min(y1, i/g.w), max(y2, i/g.w)
			if g.nums[i] > 0 {
				num, count = g.nums[i], count+1
			}
		}
		if (x2-x1+1)*(y2-y1+1) != len(p) || count != 1 || num != len(p) {
			return errors.New("a part that isn't a rectangle with its own number")
		}
	}
	return nil
}

type galaxies struct {
	walls
	dots [][2]int // in half squares: 1,1 is the middle of the first square
}

func openGalaxies(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &galaxies{walls: walls{w, h}}
	at, across := 0, 2*w-1
	for _, c := range desc {
		if c == 'z' {
			at += 25
			continue
		}
		if c < 'a' || c > 'y' {
			return nil, fmt.Errorf("a %q among the dots", c)
		}
		at += int(c - 'a')
		if at >= across*(2*h-1) {
			return nil, errors.New("a dot off the grid")
		}
		g.dots = append(g.dots, [2]int{at%across + 1, at/across + 1})
		at++
	}
	return g, nil
}

func (g *galaxies) Scene() *Scene {
	s := g.scene()
	for _, d := range g.dots {
		s.Top = append(s.Top, circle(2+float64(d[0])*unit/2, 2+float64(d[1])*unit/2, 1.9, "#ffffff", ink, 0.7))
	}
	return s
}

func (g *galaxies) Answer(move string) (string, error) {
	b := []byte(strings.Repeat("0", g.edges()))
	err := moves(move, func(what string, n []int) error {
		if what != "E" || len(n) != 2 || (n[0]+n[1])%2 != 1 {
			return fmt.Errorf("a step of %s%v", what, n)
		}
		if x, y := n[0], n[1]; x%2 == 0 { // between two columns
			b[y/2*(g.w-1)+x/2-1] = '1'
		} else {
			b[g.h*(g.w-1)+(y/2-1)*g.w+x/2] = '1'
		}
		return nil
	})
	return string(b), err
}

func (g *galaxies) Verify(state string) error {
	of, parts, err := g.regions(state)
	if err != nil {
		return err
	}
	if len(parts) != len(g.dots) {
		return errors.New("not a galaxy for each dot")
	}
	seen := map[int]bool{}
	for _, d := range g.dots {
		n := of[d[1]/2*g.w+d[0]/2]
		if seen[n] {
			return errors.New("two dots in a galaxy")
		}
		seen[n] = true
		for _, i := range parts[n] {
			x, y := d[0]-i%g.w-1, d[1]-i/g.w-1 // the square turned half way round the dot
			if x < 0 || y < 0 || x >= g.w || y >= g.h || of[y*g.w+x] != n {
				return errors.New("a galaxy that isn't the same turned round its dot")
			}
		}
	}
	return nil
}

// runs reads a grid of numbers: a letter is that many empty squares, and _
// parts two numbers.
func runs(s string, squares int) ([]int, error) {
	var out []int
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			out = append(out, make([]int, c-'a'+1)...)
			i++
		case c == '_':
			i++
		case c >= '1' && c <= '9':
			j := i
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			n, err := strconv.Atoi(s[i:j])
			if err != nil {
				return nil, err
			}
			out, i = append(out, n), j
		default:
			return nil, fmt.Errorf("a %q in the grid", c)
		}
	}
	if len(out) != squares {
		return nil, fmt.Errorf("%d squares, not %d", len(out), squares)
	}
	return out, nil
}

// ---- puzzles of squares ----

// place is where a square is, for a grid with a corner at x, y.
type place struct {
	x, y float64
	w    int
}

func (p place) mid(i int) (x, y float64) {
	return p.x + (float64(i%p.w)+0.5)*unit, p.y + (float64(i/p.w)+0.5)*unit
}

func (p place) spot(i int, looks ...[]Shape) Spot {
	x, y := p.mid(i)
	return Spot{Hit: [][4]float64{{x, y, x, y}}, Looks: looks, Halo: []Shape{rect(x-4.6, y-4.6, 9.2, 9.2, pink)}}
}

// open lists the squares that are spots, and says which spot each one is.
func open(n int, fixed func(int) bool) (squares []int, spot []int) {
	spot = make([]int, n)
	for i := range n {
		spot[i] = -1
		if !fixed(i) {
			spot[i], squares = len(squares), append(squares, i)
		}
	}
	return
}

type lightUp struct {
	w, h    int
	black   []int // -2 for an open square, -1 for black, else its number
	squares []int
	spot    []int
}

func openLightUp(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &lightUp{w: w, h: h}
	for _, c := range desc {
		switch {
		case c >= 'a' && c <= 'z':
			for range c - 'a' + 1 {
				g.black = append(g.black, -2)
			}
		case c == 'B':
			g.black = append(g.black, -1)
		case c >= '0' && c <= '4':
			g.black = append(g.black, int(c-'0'))
		default:
			return nil, fmt.Errorf("a %q in the grid", c)
		}
	}
	if len(g.black) != w*h {
		return nil, errors.New("the wrong number of squares")
	}
	g.squares, g.spot = open(w*h, func(i int) bool { return g.black[i] != -2 })
	return g, nil
}

// near are the squares next to one.
func near(w, h, i int) []int {
	var out []int
	if i%w > 0 {
		out = append(out, i-1)
	}
	if i%w < w-1 {
		out = append(out, i+1)
	}
	if i >= w {
		out = append(out, i-w)
	}
	if i < w*(h-1) {
		out = append(out, i+w)
	}
	return out
}

// sees are the squares a light reaches, itself first.
func (g *lightUp) sees(i int) []int {
	out := []int{i}
	for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		for x, y := i%g.w+d[0], i/g.w+d[1]; x >= 0 && y >= 0 && x < g.w && y < g.h && g.black[y*g.w+x] == -2; x, y = x+d[0], y+d[1] {
			out = append(out, y*g.w+x)
		}
	}
	return out
}

func (g *lightUp) Scene() *Scene {
	const m = 1.0
	at := place{m, m, g.w}
	s := &Scene{W: float64(g.w)*unit + 2*m, H: float64(g.h)*unit + 2*m, Base: frame(m, m, g.w, g.h, faint), Top: border(m, m, g.w, g.h), Drag: 4}
	for i, b := range g.black {
		if x, y := at.mid(i); b > -2 {
			s.Top = append(s.Top, rect(x-5, y-5, unit, unit, ink))
			if b >= 0 {
				s.Top = append(s.Top, text(x, y, 6, strconv.Itoa(b), "#ffffff"))
			}
		}
	}
	for _, i := range g.squares {
		x, y := at.mid(i)
		p := at.spot(i, []Shape{circle(x, y, 3.2, "#ffffff", ink, 0.9), line(x-1.2, y, x+1.2, y, 0.6, ink), line(x, y-1.2, x, y+1.2, 0.6, ink)}, cross(x, y))
		p.Glow = []Shape{rect(x-4.85, y-4.85, 9.7, 9.7, "#fbe89a")}
		for _, l := range g.sees(i) {
			p.Lights = append(p.Lights, g.spot[l])
		}
		s.Spots = append(s.Spots, p)
	}
	return s
}

// put reads steps that each put something on one square.
func put(move, want, skip string, w int, spot []int, spots int) (string, error) {
	b := []byte(strings.Repeat("0", spots))
	err := moves(move, func(what string, n []int) error {
		if what == skip {
			return nil
		}
		if what != want || len(n) != 2 || spot[n[1]*w+n[0]] < 0 {
			return fmt.Errorf("a step of %s%v", what, n)
		}
		b[spot[n[1]*w+n[0]]] = '1'
		return nil
	})
	return string(b), err
}

func (g *lightUp) Answer(move string) (string, error) {
	return put(move, "L", "I", g.w, g.spot, len(g.squares))
}

func (g *lightUp) Verify(state string) error {
	lamp := make([]bool, g.w*g.h)
	for n, i := range g.squares {
		lamp[i] = state[n] == '1'
	}
	lit := make([]bool, g.w*g.h)
	for i := range lamp {
		if lamp[i] {
			for _, l := range g.sees(i) {
				if l != i && lamp[l] {
					return errors.New("two lights that see each other")
				}
				lit[l] = true
			}
		}
	}
	for i, b := range g.black {
		if b == -2 && !lit[i] {
			return errors.New("a dark square")
		}
		n := 0
		for _, j := range near(g.w, g.h, i) {
			if lamp[j] {
				n++
			}
		}
		if b >= 0 && n != b {
			return errors.New("the wrong number of lights round a number")
		}
	}
	return nil
}

type tents struct {
	w, h       int
	tree       []bool
	cols, rows []int
	squares    []int
	spot       []int
}

func openTents(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &tents{w: w, h: h, tree: make([]bool, w*h)}
	parts := strings.Split(desc, ",")
	nums, err := numbers(parts[1:])
	if err != nil || len(nums) != w+h {
		return nil, fmt.Errorf("%d numbers round the grid: %v", len(nums), err)
	}
	g.cols, g.rows = nums[:w], nums[w:]
	at := 0
	for _, c := range parts[0] {
		switch {
		case c == 'z':
			at += 25
			continue
		case c >= 'a' && c < 'z':
			at += int(c-'a') + 1
		case c != '_':
			return nil, fmt.Errorf("a %q among the trees", c)
		}
		if at < w*h { // the last is one past the end
			g.tree[at] = true
		}
		at++
	}
	if at != w*h+1 {
		return nil, errors.New("the wrong number of squares")
	}
	g.squares, g.spot = open(w*h, func(i int) bool { return g.tree[i] })
	return g, nil
}

func (g *tents) Scene() *Scene {
	const m = 8.0
	at := place{m, m, g.w}
	s := &Scene{W: float64(g.w)*unit + m + 1, H: float64(g.h)*unit + m + 1, Base: frame(m, m, g.w, g.h, faint), Top: border(m, m, g.w, g.h), Drag: 4}
	for i, n := range g.cols {
		s.Base = append(s.Base, text(m+(float64(i)+0.5)*unit, m/2, 5.4, strconv.Itoa(n), ink))
	}
	for i, n := range g.rows {
		s.Base = append(s.Base, text(m/2, m+(float64(i)+0.5)*unit, 5.4, strconv.Itoa(n), ink))
	}
	for i, t := range g.tree {
		if x, y := at.mid(i); t {
			s.Base = append(s.Base, rect(x-0.7, y, 1.4, 4, "#7a5230"), circle(x, y-0.8, 2.9, "#5d8a4a", "", 0))
		}
	}
	for _, i := range g.squares {
		x, y := at.mid(i)
		s.Spots = append(s.Spots, at.spot(i, []Shape{line(x, y-3.4, x-3.4, y+3, 1.1, "#a33c1e"), line(x, y-3.4, x+3.4, y+3, 1.1, "#a33c1e"),
			line(x-4, y+3, x+4, y+3, 1.1, "#a33c1e"), line(x, y-0.6, x, y+3, 0.6, "#a33c1e")}, cross(x, y)))
	}
	return s
}

func (g *tents) Answer(move string) (string, error) {
	return put(move, "T", "N", g.w, g.spot, len(g.squares))
}

func (g *tents) Verify(state string) error {
	tent := make([]bool, g.w*g.h)
	cols, rows, count, trees := make([]int, g.w), make([]int, g.h), 0, 0
	for n, i := range g.squares {
		if tent[i] = state[n] == '1'; tent[i] {
			cols[i%g.w]++
			rows[i/g.w]++
			count++
		}
	}
	for i := range cols {
		if cols[i] != g.cols[i] {
			return errors.New("the wrong number of tents in a column")
		}
	}
	for i := range rows {
		if rows[i] != g.rows[i] {
			return errors.New("the wrong number of tents in a row")
		}
	}
	for i := range tent {
		for j := range i {
			if dx, dy := i%g.w-j%g.w, i/g.w-j/g.w; tent[i] && tent[j] && dx*dx <= 1 && dy*dy <= 1 {
				return errors.New("two tents that touch")
			}
		}
	}
	// Each tree has to get a tent of its own.
	owner := map[int]int{} // tent to tree
	var give func(tree int, seen map[int]bool) bool
	give = func(tree int, seen map[int]bool) bool {
		for _, t := range near(g.w, g.h, tree) {
			if !tent[t] || seen[t] {
				continue
			}
			seen[t] = true
			if had, ok := owner[t]; !ok || give(had, seen) {
				owner[t] = tree
				return true
			}
		}
		return false
	}
	for i, t := range g.tree {
		if t {
			if trees++; !give(i, map[int]bool{}) {
				return errors.New("a tree without a tent")
			}
		}
	}
	if trees != count {
		return errors.New("a tent without a tree")
	}
	return nil
}

type pattern struct {
	w, h  int
	lines [][]int // the runs of each column, then of each row
}

func openPattern(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &pattern{w: w, h: h}
	for _, l := range strings.Split(desc, "/") {
		var list []int
		if l != "" {
			if list, err = numbers(strings.Split(l, ".")); err != nil {
				return nil, err
			}
		}
		g.lines = append(g.lines, list)
	}
	if len(g.lines) != w+h {
		return nil, fmt.Errorf("numbers for %d lines", len(g.lines))
	}
	return g, nil
}

func (g *pattern) Scene() *Scene {
	const across, down = 5.0, 5.4 // for each number of a row and of a column
	left, top := 1, 1
	for i, l := range g.lines {
		if i < g.w {
			top = max(top, len(l))
		} else {
			left = max(left, len(l))
		}
	}
	at := place{float64(left)*across + 2, float64(top)*down + 2, g.w}
	s := &Scene{W: at.x + float64(g.w)*unit + 1, H: at.y + float64(g.h)*unit + 1, Base: frame(at.x, at.y, g.w, g.h, faint), Top: border(at.x, at.y, g.w, g.h), Drag: 4.5}
	for i, l := range g.lines {
		for n, v := range l {
			back := float64(len(l)-n) - 0.5
			x, y := at.x+(float64(i)+0.5)*unit, at.y-1-back*down
			if i >= g.w {
				x, y = at.x-1-back*across, at.y+(float64(i-g.w)+0.5)*unit
			}
			s.Base = append(s.Base, text(x, y, 4.6, strconv.Itoa(v), ink))
		}
	}
	for i := range g.w * g.h {
		x, y := at.mid(i)
		s.Spots = append(s.Spots, at.spot(i, []Shape{rect(x-4.6, y-4.6, 9.2, 9.2, "#2b2b2b")}, cross(x, y)))
	}
	// Every fifth line is thicker, to count by.
	for i := 5; i < g.w; i += 5 {
		x := at.x + float64(i)*unit
		s.Top = append(s.Top, line(x, at.y, x, at.y+float64(g.h)*unit, 0.7, "#6b665c"))
	}
	for i := 5; i < g.h; i += 5 {
		y := at.y + float64(i)*unit
		s.Top = append(s.Top, line(at.x, y, at.x+float64(g.w)*unit, y, 0.7, "#6b665c"))
	}
	return s
}

func (g *pattern) Answer(move string) (string, error) {
	state, ok := strings.CutPrefix(move, "S")
	if !ok || len(state) != g.w*g.h || strings.Trim(state, "01") != "" {
		return "", errors.New("not an answer for this pattern")
	}
	return state, nil
}

func (g *pattern) Verify(state string) error {
	for i, want := range g.lines {
		start, step, n := i, g.w, g.h
		if i >= g.w {
			start, step, n = (i-g.w)*g.w, 1, g.w
		}
		var got []int
		run := 0
		for k := range n + 1 {
			if k < n && state[start+k*step] == '1' {
				run++
			} else if run > 0 {
				got, run = append(got, run), 0
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			return errors.New("a line that doesn't match its numbers")
		}
	}
	return nil
}

// ---- map ----

type fourColours struct {
	w, h   int
	region []int
	parts  [][]int
	given  []int // 0 for none, else 1 to 4
	spots  []int // the regions to colour
}

func openMap(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	edges, colours, ok := strings.Cut(desc, ",")
	if !ok {
		return nil, errors.New("no colours")
	}
	// Runs of edges that are no border, then that are one, and so on: first
	// the edges between rows, then those between columns, column after column.
	join, at, isBorder := newGroups(w*h), -1, false
	total := w*(h-1) + (w-1)*h
	for _, c := range edges {
		n := int(c-'a') + 1
		if c == 'z' {
			n = 25
		}
		for range n {
			if at >= total || c < 'a' || c > 'z' {
				return nil, errors.New("bad borders")
			}
			if at >= 0 && !isBorder {
				if at < w*(h-1) {
					join.union(at, at+w)
				} else {
					e := at - w*(h-1)
					a := e%h*w + e/h
					join.union(a, a+1)
				}
			}
			at++
		}
		if c != 'z' {
			isBorder = !isBorder
		}
	}
	if at != total {
		return nil, errors.New("too few borders")
	}
	g := &fourColours{w: w, h: h}
	g.region, g.parts = join.list()
	for _, c := range colours {
		if c >= '0' && c <= '3' {
			g.given = append(g.given, int(c-'0')+1)
		} else {
			g.given = append(g.given, make([]int, c-'a'+1)...)
		}
	}
	if len(g.given) != len(g.parts) {
		return nil, fmt.Errorf("%d colours for %d regions", len(g.given), len(g.parts))
	}
	for i, c := range g.given {
		if c == 0 {
			g.spots = append(g.spots, i)
		}
	}
	return g, nil
}

var mapColours = [5]string{1: "#f0cf73", 2: "#93bddb", 3: "#a9cb8b", 4: "#e8a490"}

func (g *fourColours) Scene() *Scene {
	const m = 1.0
	at := place{m, m, g.w}
	s := &Scene{W: float64(g.w)*unit + 2*m, H: float64(g.h)*unit + 2*m, Top: border(m, m, g.w, g.h), Drag: 0}
	s.Base = []Shape{rect(m, m, float64(g.w)*unit, float64(g.h)*unit, "#ffffff")}
	fill := func(r int, colour string) []Shape {
		var out []Shape
		for _, i := range g.parts[r] {
			if i%g.w > 0 && g.region[i-1] == r {
				out[len(out)-1].X2 += unit // one rectangle for each stretch of a row
				continue
			}
			x, y := at.mid(i)
			out = append(out, rect(x-5, y-5.05, unit, unit+0.1, colour))
		}
		return out
	}
	// The label goes on the square with the most of its region round it.
	label := func(r int) (x, y float64) {
		best := -1
		for _, i := range g.parts[r] {
			n := 0
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					if cx, cy := i%g.w+dx, i/g.w+dy; cx >= 0 && cy >= 0 && cx < g.w && cy < g.h && g.region[cy*g.w+cx] == r {
						n += 9 - dx*dx - dy*dy
					}
				}
			}
			if n > best {
				best = n
				x, y = at.mid(i)
			}
		}
		return x, y
	}
	look := func(r, c int, bold string) []Shape {
		x, y := label(r)
		return append(fill(r, mapColours[c]), text(x, y, 7, string(rune('A'+c-1)), bold))
	}
	for r, c := range g.given {
		if c > 0 {
			s.Base = append(s.Base, look(r, c, "#000000")...)
		}
	}
	for _, r := range g.spots {
		p := Spot{}
		for _, i := range g.parts[r] {
			x, y := at.mid(i)
			p.Hit = append(p.Hit, [4]float64{x, y, x, y})
		}
		for c := 1; c <= 4; c++ {
			p.Looks = append(p.Looks, look(r, c, "#5f5b53"))
		}
		s.Spots = append(s.Spots, p)
	}
	for i, r := range g.region {
		x, y := at.mid(i)
		if i%g.w > 0 && g.region[i-1] != r {
			s.Top = append(s.Top, line(x-5, y-5.4, x-5, y+5.4, 0.8, ink))
		}
		if i >= g.w && g.region[i-g.w] != r {
			s.Top = append(s.Top, line(x-5.4, y-5, x+5.4, y-5, 0.8, ink))
		}
	}
	// A wrong colour gets a ring round its letter, over the colour itself.
	for n, r := range g.spots {
		x, y := label(r)
		s.Spots[n].Halo = []Shape{circle(x, y, 4.6, "#ffffff", "#b3261e", 1.2)}
	}
	return s
}

func (g *fourColours) Answer(move string) (string, error) {
	b := []byte(strings.Repeat("0", len(g.spots)))
	err := moves(move, func(_ string, n []int) error {
		if len(n) != 2 || n[0] > 3 {
			return fmt.Errorf("a step of %v", n)
		}
		for i, r := range g.spots {
			if r == n[1] {
				b[i] = byte('1' + n[0])
			}
		}
		return nil
	})
	return string(b), err
}

func (g *fourColours) Verify(state string) error {
	colour := append([]int{}, g.given...)
	for i, r := range g.spots {
		if colour[r] = int(state[i] - '0'); colour[r] == 0 {
			return errors.New("a region without a colour")
		}
	}
	for i, r := range g.region {
		for _, j := range near(g.w, g.h, i) {
			if g.region[j] != r && colour[g.region[j]] == colour[r] {
				return errors.New("neighbours of one colour")
			}
		}
	}
	return nil
}

// ---- bridges ----

type bridges struct {
	w, h  int
	need  []int    // each square's island, 0 for none
	links [][2]int // islands that can have bridges between them
}

func openBridges(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &bridges{w: w, h: h}
	for _, c := range desc {
		switch {
		case c >= 'a' && c <= 'z':
			g.need = append(g.need, make([]int, c-'a'+1)...)
		case c >= '1' && c <= '8':
			g.need = append(g.need, int(c-'0'))
		default:
			return nil, fmt.Errorf("a %q in the grid", c)
		}
	}
	if len(g.need) != w*h {
		return nil, errors.New("the wrong number of squares")
	}
	for i, n := range g.need {
		if n == 0 {
			continue
		}
		for j := i + 1; j%w > 0; j++ {
			if g.need[j] > 0 {
				g.links = append(g.links, [2]int{i, j})
				break
			}
		}
		for j := i + w; j < w*h; j += w {
			if g.need[j] > 0 {
				g.links = append(g.links, [2]int{i, j})
				break
			}
		}
	}
	return g, nil
}

func (g *bridges) Scene() *Scene {
	at := place{0, 0, g.w}
	s := &Scene{W: float64(g.w) * unit, H: float64(g.h) * unit, Base: []Shape{rect(0, 0, float64(g.w)*unit, float64(g.h)*unit, "#ffffff")}}
	for _, l := range g.links {
		x, y := at.mid(l[0])
		x2, y2 := at.mid(l[1])
		dx, dy := 0.0, 1.3
		if x == x2 {
			dx, dy = 1.3, 0
		}
		// Taps on an island go to no bridge in particular, so stay clear of it.
		ex, ey := min(x2-x, 4), min(y2-y, 4)
		s.Base = append(s.Base, line(x, y, x2, y2, 0.25, "#d9d5cb"))
		s.Spots = append(s.Spots, Spot{
			Hit: [][4]float64{{x + ex, y + ey, x2 - ex, y2 - ey}},
			Looks: [][]Shape{{line(x, y, x2, y2, 0.9, ink)},
				{line(x-dx, y-dy, x2-dx, y2-dy, 0.9, ink), line(x+dx, y+dy, x2+dx, y2+dy, 0.9, ink)}},
			Halo: []Shape{line(x, y, x2, y2, 5, pink)},
		})
	}
	for i, n := range g.need {
		if x, y := at.mid(i); n > 0 {
			s.Top = append(s.Top, circle(x, y, 4, "#ffffff", ink, 0.7), text(x, y, 5.4, strconv.Itoa(n), ink))
		}
	}
	return s
}

func (g *bridges) Answer(move string) (string, error) {
	b := []byte(strings.Repeat("0", len(g.links)))
	err := moves(move, func(what string, n []int) error {
		if what != "L" {
			return nil // a finished island, or a pair without a bridge
		}
		if len(n) != 5 || n[4] > 2 {
			return fmt.Errorf("a bridge of %v", n)
		}
		from, to := n[1]*g.w+n[0], n[3]*g.w+n[2]
		for i, l := range g.links {
			if l == [2]int{min(from, to), max(from, to)} {
				b[i] = byte('0' + n[4])
				return nil
			}
		}
		return errors.New("a bridge between no two islands")
	})
	return string(b), err
}

func (g *bridges) Verify(state string) error {
	has, crossed, join := make([]int, g.w*g.h), map[int]bool{}, newGroups(g.w*g.h)
	for i, l := range g.links {
		n := int(state[i] - '0')
		if n == 0 {
			continue
		}
		has[l[0]] += n
		has[l[1]] += n
		join.union(l[0], l[1])
		step := 1
		if l[1]-l[0] >= g.w {
			step = g.w
		}
		for j := l[0] + step; j < l[1]; j += step {
			if crossed[j] {
				return errors.New("bridges that cross")
			}
			crossed[j] = true
		}
	}
	first := -1
	for i, n := range g.need {
		if n != has[i] {
			return errors.New("the wrong number of bridges at an island")
		}
		if n > 0 && first < 0 {
			first = join.find(i)
		}
		if n > 0 && join.find(i) != first {
			return errors.New("islands that aren't joined up")
		}
	}
	return nil
}

// ---- tracks ----

type tracks struct {
	walls             // whose edges are here the steps from square to square
	cols, rows []int  // how many squares of each have track
	in, out    int    // the row it enters on the left, the column it leaves at the bottom
	fixed      []byte // for each step: 0 the reader's, '1' given, '0' given as none
	piece      []bool // squares whose piece is given
	spots      []int  // the steps that are the reader's
}

func openTracks(params, desc string) (Game, error) {
	w, h, err := size(params)
	if err != nil {
		return nil, err
	}
	g := &tracks{walls: walls{w, h}, in: -1, out: -1, piece: make([]bool, w*h)}
	parts := strings.Split(desc, ",")
	if len(parts) != 1+w+h {
		return nil, errors.New("the wrong number of numbers")
	}
	for i, p := range parts[1:] {
		if t, ok := strings.CutPrefix(p, "S"); ok {
			if parts[i+1] = t; i < w {
				g.out = i
			} else {
				g.in = i - w
			}
		}
	}
	nums, err := numbers(parts[1:])
	if err != nil || g.in < 0 || g.out < 0 {
		return nil, fmt.Errorf("no way in or out: %v", err)
	}
	g.cols, g.rows, g.fixed = nums[:w], nums[w:], make([]byte, g.edges())
	at := 0
	for _, c := range parts[0] {
		if c >= 'a' && c <= 'z' {
			at += int(c-'a') + 1
			continue
		}
		f, err := strconv.ParseUint(string(c), 16, 8)
		if err != nil {
			return nil, err
		}
		g.piece[at] = true
		for bit, d := range [4][2]int{{1, 0}, {0, -1}, {-1, 0}, {0, 1}} { // right, up, left, down
			if s := g.step(at, d); s >= 0 {
				if f&(1<<bit) != 0 {
					g.fixed[s] = '1'
				} else if g.fixed[s] == 0 {
					g.fixed[s] = '0'
				}
			}
		}
		at++
	}
	if at != w*h {
		return nil, errors.New("the wrong number of squares")
	}
	for i, f := range g.fixed {
		if f == 0 {
			g.spots = append(g.spots, i)
		}
	}
	return g, nil
}

// step is the step from a square in a direction, or -1 if it leaves the grid.
func (g *tracks) step(i int, d [2]int) int {
	x, y := i%g.w+d[0], i/g.w+d[1]
	if x < 0 || y < 0 || x >= g.w || y >= g.h {
		return -1
	}
	a := min(i, y*g.w+x)
	if d[0] != 0 {
		return a/g.w*(g.w-1) + a%g.w
	}
	return g.h*(g.w-1) + a
}

func (g *tracks) Scene() *Scene {
	const m, more = 7.0, 7.0
	at := place{m, m, g.w}
	s := &Scene{W: float64(g.w)*unit + m + more, H: float64(g.h)*unit + m + more, Base: frame(m, m, g.w, g.h, faint), Drag: 2.4}
	s.Base = append(s.Base, border(m, m, g.w, g.h)...)
	right, bottom := m+float64(g.w)*unit, m+float64(g.h)*unit
	for i, n := range g.cols {
		s.Base = append(s.Base, text(m+(float64(i)+0.5)*unit, m/2, 5, strconv.Itoa(n), ink))
	}
	for i, n := range g.rows {
		s.Base = append(s.Base, text(right+more/2, m+(float64(i)+0.5)*unit, 5, strconv.Itoa(n), ink))
	}
	for i, p := range g.piece {
		if x, y := at.mid(i); p {
			s.Base = append(s.Base, rect(x-4.8, y-4.8, 9.6, 9.6, "#ebe6da"))
		}
	}
	rail := func(x, y, x2, y2 float64, colour string) []Shape {
		return []Shape{line(x, y, x2, y2, 2.2, colour), circle(x, y, 1.1, colour, "", 0), circle(x2, y2, 1.1, colour, "", 0)}
	}
	x, y := at.mid(g.in * g.w)
	s.Base = append(s.Base, rail(m-3, y, x, y, ink)...)
	s.Base = append(s.Base, text(m/2-0.6, y-4.2, 5, "A", ink))
	x, y = at.mid((g.h-1)*g.w + g.out)
	s.Base = append(s.Base, rail(x, y, x, bottom+3, ink)...)
	s.Base = append(s.Base, text(x+4.2, bottom+more/2+0.4, 5, "B", ink))
	for i, f := range g.fixed {
		a, b := g.sides(i)
		x, y := at.mid(a)
		x2, y2 := at.mid(b)
		if f == '1' {
			s.Base = append(s.Base, rail(x, y, x2, y2, ink)...)
		}
		if f != 0 {
			continue
		}
		dx, dy := (x2-x)*0.3, (y2-y)*0.3
		s.Spots = append(s.Spots, Spot{Hit: [][4]float64{{x + dx, y + dy, x2 - dx, y2 - dy}},
			Looks: [][]Shape{rail(x, y, x2, y2, blue), cross((x+x2)/2, (y+y2)/2)}, Halo: []Shape{line(x, y, x2, y2, 5, pink)}})
	}
	return s
}

func (g *tracks) Answer(move string) (string, error) {
	has := map[int]bool{}
	err := moves(move, func(what string, n []int) error {
		d, ok := map[string][2]int{"TR": {1, 0}, "TU": {0, -1}, "TL": {-1, 0}, "TD": {0, 1}}[what]
		if ok && len(n) == 2 {
			has[g.step(n[1]*g.w+n[0], d)] = true
		}
		return nil
	})
	b := make([]byte, len(g.spots))
	for i, s := range g.spots {
		if b[i] = '0'; has[s] {
			b[i] = '1'
		}
	}
	return string(b), err
}

func (g *tracks) Verify(state string) error {
	all := append([]byte{}, g.fixed...)
	for i, s := range g.spots {
		all[s] = state[i]
	}
	ends, join := make([]int, g.w*g.h), newGroups(g.w*g.h)
	start, last := g.in*g.w, (g.h-1)*g.w+g.out
	ends[start]++
	ends[last]++
	for i, v := range all {
		if a, b := g.sides(i); v == '1' {
			ends[a]++
			ends[b]++
			join.union(a, b)
		}
	}
	cols, rows := make([]int, g.w), make([]int, g.h)
	for i, n := range ends {
		if n == 0 {
			if g.piece[i] {
				return errors.New("a given piece without track")
			}
			continue
		}
		if n != 2 || join.find(i) != join.find(start) {
			return errors.New("a track that branches, stops or is in parts")
		}
		cols[i%g.w]++
		rows[i/g.w]++
	}
	if fmt.Sprint(cols, rows) != fmt.Sprint(g.cols, g.rows) {
		return errors.New("the wrong number of squares with track")
	}
	return nil
}
