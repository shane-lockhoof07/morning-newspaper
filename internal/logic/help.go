package logic

import "fmt"

// Example is a small worked puzzle. A sudoku's is part of a grid, filled in;
// the others are a whole small game with the move that solves it.
type Example struct {
	Wide, High int
	Digits     string // '.' for an empty square
	Regions    string // a letter for each square; "" for none
	Cages      []Cage
	Dots       []Dot // B is A+1 or A+Wide
	Mark       []int // squares to point out

	Game, Move string

	Text []string
}

// Help is what a reader needs to know to solve a kind of puzzle.
type Help struct {
	Name    string
	Rules   []string
	Play    string // how to fill it in on a screen
	Drags   bool   // a mouse can also draw over several places at once
	OnPaper string // and with a pencil, if that isn't plain
	Example Example
}

// HelpFor gives a kind's rules, with an example.
func HelpFor(kind string) Help { return help[kind] }

// Scene draws the example, for a kind that is tapped.
func (e Example) Scene(kind string) (*Scene, string, error) {
	if kind == Untangle {
		return untangled(), "", nil
	}
	g, err := Open(kind, e.Game)
	if err != nil {
		return nil, "", err
	}
	state, err := g.Answer(e.Move)
	if err == nil && len(state) == 0 {
		err = fmt.Errorf("the %s example is empty", kind)
	}
	return g.Scene(), state, err
}

// untangled shows four lines before and after.
func untangled() *Scene {
	s := &Scene{W: 100, H: 44, Base: []Shape{rect(0, 0, 100, 44, "#ffffff"), line(50, 4, 50, 40, 0.3, faint)}}
	for n, dots := range [][4][2]float64{{{8, 8}, {40, 36}, {40, 8}, {8, 36}}, {{60, 8}, {92, 8}, {92, 36}, {60, 36}}} {
		colour := []string{"#b3261e", ink}[n]
		for i, a := range dots {
			b, c := dots[(i+1)%4], ink
			if i%2 == 0 {
				c = colour
			}
			s.Base = append(s.Base, line(a[0], a[1], b[0], b[1], 0.8, c))
		}
		for _, d := range dots {
			s.Base = append(s.Base, circle(d[0], d[1], 2.6, "#93bddb", ink, 0.6))
		}
	}
	return s
}

const (
	basicRule = "Fill the grid so that every row, every column and every outlined 3 by 3 box has each number from 1 to 9 once."
	typing    = "Pick a square and type a number. Turn on Notes to jot down small numbers it could be."
)

var help = map[string]Help{
	Classic: {
		Name: "Sudoku", Play: typing,
		Rules: []string{basicRule},
		Example: Example{Wide: 3, High: 3, Digits: "534672198", Mark: []int{5},
			Text: []string{"This is one 3 by 3 box. The other eight squares already hold every number but 2, so the shaded square has to be 2."}},
	},
	Killer: {
		Name: "Killer Sudoku", Play: typing,
		Rules: []string{basicRule,
			"The dashed lines mark cages. The numbers in a cage add up to the small number in its corner.",
			"A number can't be in the same cage twice."},
		Example: Example{Wide: 3, High: 2, Digits: "139428",
			Cages: []Cage{{4, []int{0, 1}}, {17, []int{2, 5}}, {6, []int{3, 4}}},
			Text: []string{"The cage of 4 has to be 1 and 3: 2 and 2 would repeat a number.",
				"The cage of 17 has to be 8 and 9, the only two numbers that reach it.",
				"The cage of 6 is 4 and 2 here. It could also be 1 and 5, but the box already has a 1 above.",
				"The sums don't say which way round the numbers go. The rows, columns and boxes do."}},
	},
	Kropki: {
		Name: "Kropki Sudoku", Play: typing,
		Rules: []string{basicRule,
			"A white dot joins two numbers that are one apart, such as 3 and 4.",
			"A black dot joins two numbers where one is double the other, such as 4 and 8.",
			"Every dot is shown. Two neighbours without a dot are neither one apart nor double.",
			"1 and 2 are both, so they can have either dot."},
		Example: Example{Wide: 4, High: 1, Digits: "3485", Dots: []Dot{{0, 1, false}, {1, 2, true}},
			Text: []string{"3 and 4 are one apart: a white dot.", "4 and 8: 8 is double 4, so a black dot.",
				"8 and 5 have no dot, as they are three apart and neither is double the other. A 7, 9 or 4 couldn't be next to the 8 here."}},
	},
	Jigsaw: {
		Name: "Jigsaw Sudoku", Play: typing,
		Rules: []string{"Fill the grid so that every row, every column and every outlined region has each number from 1 to 9 once.",
			"The regions take the place of the usual 3 by 3 boxes. Each has nine squares, in any shape."},
		Example: Example{Wide: 4, High: 4, Digits: "1234341221434321", Regions: "aaabcabbccdbcddd", Mark: []int{0, 1, 2, 5},
			Text: []string{"This is a small one, with the numbers 1 to 4.",
				"The shaded region bends, but it still has 1, 2, 3 and 4 once each. So does every row, column and other region."}},
	},
	Rectangles: {
		Name: "Rectangles", Play: "Tap between two squares to draw a line, and again to remove it.", Drags: true,
		Rules: []string{"Divide the grid into rectangles along its lines. Squares count as rectangles.",
			"Each rectangle has exactly one number in it, which says how many squares it covers."},
		Example: Example{Game: "4x4:a2c2_2b2a3_2_3b", Move: "S011011101100110011100111",
			Text: []string{"The 3 on the right stands on end: three squares high and one wide.", "The 3 in the bottom row lies flat.",
				"No rectangle has two numbers, and no square is left over."}},
	},
	Towers: {
		Name: "Towers", Play: "Pick a square and type a height. Turn on Notes to jot down small numbers it could be.",
		Rules: []string{"Each square holds a tower. Write its height so that every row and every column has each height once, from 1 up to the width of the grid.",
			"A number outside the grid says how many towers you see from there, looking along that row or column. A tower hides every shorter one behind it."},
		Example: Example{Game: "4:2/2/3/1/2/1/2/3/3/1/2/2/1/3/2/2", Move: "S1324423121433412",
			Text: []string{"Look along the top row from the left: 1, 3, 2, 4. You see the 1, the 3 and the 4, but the 3 hides the 2. That's three towers, so the clue is 3.",
				"From the right you see only the 4, which hides all the others, so the clue there is 1."}},
	},
	Tracks: {
		Name: "Tracks", Play: "Tap between two squares to lay track from one to the other. Tap again for a cross, which only notes that there's none.", Drags: true,
		Rules: []string{"Lay one railway track from A to B. It goes straight on or turns, but never branches, crosses itself or stops.",
			"The numbers say how many squares of each column and row have track in them.", "The shaded squares show pieces that are already there."},
		Example: Example{Game: "4x4:l6aAa,4,1,S4,2,3,3,3,S2",
			Move: "S;TR0,0;TD0,0;TL2,0;TD2,0;TD0,1;TR2,1;TD3,1;TD0,2;TR2,2;TD2,2",
			Text: []string{"The track comes in at A and leaves at B. The two shaded pieces were given.",
				"The 1 over the second column says that only one of its squares has track. It's the top one, so the track has to go over the top."}},
	},
	LightUp: {
		Name: "Light Up", Play: "Tap a square for a light, again for a cross, which only notes that there's none, and again to empty it.",
		OnPaper: "Draw a circle for a light.",
		Rules: []string{"Put lights in white squares until every white square is lit.",
			"A light shines along its row and column, as far as the first black square.", "Two lights can't shine on each other.",
			"A number says how many lights are right next to that black square: beside, above or below it."},
		Example: Example{Game: "4x4:a2eB0e1a", Move: "S;L0,0;L1,3;L2,0;L3,2",
			Text: []string{"The 2 has a light on both sides, the 1 has one next to it and the 0 has none.",
				"A black square without a number can have any number of lights next to it.",
				"The two lights in the top row don't shine on each other, because the 2 is between them."}},
	},
	Tents: {
		Name: "Tents", Play: "Tap a square for a tent, again for a cross, which only notes that there's none, and again to empty it.",
		OnPaper: "Draw a triangle for a tent.",
		Rules: []string{"Every tree gets a tent of its own, right next to it: beside, above or below.", "Tents never touch each other, not even at a corner.",
			"The numbers say how many tents are in each column and row."},
		Example: Example{Game: "4x4:ccdc,0,1,1,1,1,0,1,1", Move: "S;T2,0;T3,2;T1,3",
			Text: []string{"Three trees, and three tents next to them.", "The tree in the bottom left corner can't have its tent above it, because the first column has none. So the tent goes to its right.",
				"No two tents touch, even at a corner."}},
	},
	Pattern: {
		Name: "Pattern", Play: "Tap a square to black it out, again for a cross, which only notes that it's white, and again to empty it.", Drags: true,
		Rules: []string{"Black out squares to match the numbers.", "The numbers for a row or column are the lengths of its black stretches, in order.",
			"Between two stretches there's at least one white square."},
		Example: Example{Game: "5x5:2.2/2/1/2/1.3/2.1/2/1/1.2/1.3", Move: "S1100111000000011001110111",
			Text: []string{"The top row says 2 1: two black squares together, a gap, and then one.",
				"The last column says 1 3: one black square, a gap, and then three."}},
	},
	Map: {
		Name: "Map", Play: "Tap a region to go through the four colours.",
		OnPaper: "Write A, B, C or D in each region.",
		Rules: []string{"Give every region one of four colours, so that no two neighbours have the same.",
			"Regions that only meet at a corner aren't neighbours.", "Some regions have their colour already."},
		Example: Example{Game: "7x5n6:acfbcbbacahbbbabeaebe,013b2", Move: "S;0:0;1:1;3:2;0:3;1:4;2:5",
			Text: []string{"The black letters were there from the start, and the grey ones were filled in.",
				"The big region at the bottom touches B, C and D, so it has to be A.", "The small one on the left touches D, C and now A, so it has to be B."}},
	},
	Bridges: {
		Name: "Bridges", Play: "Tap between two islands for a bridge, again for two, and again for none.",
		Rules: []string{"Join the islands with bridges. Each island's number says how many bridges end there.",
			"Bridges run straight across or down, and never cross each other or an island.", "Two islands can have one or two bridges between them.",
			"In the end you can walk from any island to every other."},
		Example: Example{Game: "5x5m2:3c4c2f3b4b1b3", Move: "S;L0,0,4,0,2;L0,0,0,3,1;L4,0,4,4,2;L3,1,3,3,2;L0,3,3,3,2;L1,4,4,4,1",
			Text: []string{"The 4 in the top corner has two bridges to the left and two going down: four in all.", "The 1 at the bottom has a single bridge.",
				"No bridges cross, and all the islands are joined up."}},
	},
	Untangle: {
		Name: "Untangle", Play: "Drag the dots. Lines that cross another are red.",
		Rules: []string{"Move the dots until no two lines cross.", "The lines stay joined to their dots and stretch as far as they need to."},
		Example: Example{Text: []string{"On the left, the two red lines cross.",
			"On the right, the two right-hand dots have changed places. The same dots are joined, and nothing crosses."}},
	},
	Galaxies: {
		Name: "Galaxies", Play: "Tap between two squares to draw a line, and again to remove it.", Drags: true,
		Rules: []string{"Divide the grid along its lines into galaxies, each with one dot at its centre.",
			"A galaxy looks the same when you turn it half way round its dot, so it's upside down.", "Every square belongs to a galaxy."},
		Example: Example{Game: "4x4:ajwcl", Move: "S;E1,2;E1,4;E2,1;E3,4;E4,5;E4,7;E5,4;E6,3;E6,7;E7,2;E7,6",
			Text: []string{"The dots in two of the corners each have a galaxy of one square.",
				"The dot near the top sits where four squares meet. Its galaxy has one square more on the right in the top row, and one more on the left in the row below: turned half way round, it looks the same."}},
	},
}
