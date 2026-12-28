package puzzle

import "time"

// Level is how hard a puzzle is, from 1 (Monday) to 6 (Saturday). It decides
// both the grid, whose words get less common and longer, and the clues, which
// get less direct.
type Level int

// LevelFor is a day's level: harder from Monday to Saturday, as American
// newspapers do it. Unlike theirs, Sunday's is as hard as Saturday's, so that
// the week ends with the hardest puzzles.
func LevelFor(d time.Weekday) Level {
	if d == time.Sunday {
		return 6
	}
	return Level(d)
}

// Label says it in a word.
func (l Level) Label() string {
	switch l.tier() {
	case "easy":
		return "Easy"
	case "medium":
		return "Medium"
	}
	return "Hard"
}

// tier names the stock of grids for the level.
func (l Level) tier() string {
	switch {
	case l <= 2:
		return "easy"
	case l <= 4:
		return "medium"
	}
	return "hard"
}

// at is the level to write a clue at on its nth attempt. An answer that keeps
// failing gets a plainer clue: one easy clue is better than no puzzle.
func (l Level) at(attempt int) Level {
	switch {
	case attempt >= 5:
		return 1
	case attempt >= 4:
		return min(l, 3)
	}
	return l
}

// shown is how much of the answer the solver sees on the nth attempt (see
// pattern). An easy clue should do with the first letter, a hard one is meant
// to need its crossings, and in the end the review has to be enough.
func (l Level) shown(attempt int) int {
	from := map[string]int{"easy": 3, "medium": 2, "hard": 1}[l.tier()]
	switch {
	case attempt >= 6:
		return 2
	case attempt >= from:
		return 1
	}
	return 0
}

// style tells the model how hard the clues should be.
func (l Level) style() string {
	switch l {
	case 1:
		return `Difficulty: Monday, the easiest. Write plain, direct clues about everyday things, which a beginner gets at once. No tricks or puns. For a name, use what the person or thing is best known for. Example: BANK -> Place to deposit money`
	case 2:
		return `Difficulty: Tuesday, easy. Write direct clues with a little personality. At most one gentle pun in the whole list. Example: BANK -> Business with tellers and vaults`
	case 3:
		return `Difficulty: Wednesday, medium. Mix direct clues with a few playful ones; prefer a specific example or a less obvious meaning to a definition. Example: BANK -> Teller's workplace`
	case 4:
		return `Difficulty: Thursday, fairly tricky. Favour a less obvious meaning of the word, and fair wordplay in some of the clues. Example: BANK -> River's edge`
	case 5:
		return `Difficulty: Friday, hard. Write short, indirect clues that make a solver think: second meanings, unexpected angles, misleading but fair wording.
Examples: BANK -> Count (on). OVEN -> It may be preheated. NOTES -> Tune components. SEAL -> Close tightly`
	}
	return `Difficulty: Saturday, the hardest. Write terse clues of one to five words that could mean several things and only make sense once solved. Prefer a second meaning of the word, or an example or use of the thing over what it is. Stay accurate.
Examples: BANK -> Tilt in flight. PITCHER -> Diamond figure. LEAD -> Pencil filler, so to speak. ORGAN -> It may be donated. STARS -> Night shift workers? TENOR -> General drift`
}
