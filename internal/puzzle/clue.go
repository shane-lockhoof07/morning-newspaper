package puzzle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode"

	"ai-newspaper/internal/ai"
)

// Clue is an entry with its clue. Problem says what is wrong with the clue if
// no attempt passed the checks; it's empty for a good clue.
type Clue struct {
	Entry
	Text     string
	Attempts int
	Problem  string
}

// Puzzle is a grid with its clues, in the order of Grid.Entries.
type Puzzle struct {
	Grid  Grid
	Clues []Clue
}

// Problems counts the clues that never passed the checks.
func (p Puzzle) Problems() int {
	n := 0
	for _, c := range p.Clues {
		if c.Problem != "" {
			n++
		}
	}
	return n
}

const (
	batch       = 13 // answers per model call: more and a small model gets careless
	maxAttempts = 3  // per clue
	maxClueLen  = 90
	maxGuesses  = 3
)

// Writer writes clues. Every clue is checked by code, and then by the model
// itself, which has to solve it without seeing the answer. That catches clues
// that are wrong or hopelessly vague, but not a false fact that the model
// believes both times.
type Writer struct {
	// Model returns the model for one call. kind is "clue" or "solve"; ref
	// names the puzzle.
	Model func(kind, ref string) ai.Model
	Log   *slog.Logger
}

// Write writes the clues for a grid. Clues that still fail after the last
// attempt are returned with their Problem set. It returns an error only when
// the model can't be used at all.
func (w *Writer) Write(ctx context.Context, g Grid, ref string) (Puzzle, error) {
	p := Puzzle{Grid: g}
	for _, e := range g.Entries() {
		p.Clues = append(p.Clues, Clue{Entry: e, Problem: "no clue yet"})
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var todo []*Clue
		for i := range p.Clues {
			if p.Clues[i].Problem != "" {
				todo = append(todo, &p.Clues[i])
			}
		}
		for len(todo) > 0 {
			n := min(batch, len(todo))
			if err := w.attempt(ctx, todo[:n], ref); err != nil {
				return p, err
			}
			todo = todo[n:]
		}
	}
	return p, nil
}

// attempt writes and checks one batch.
func (w *Writer) attempt(ctx context.Context, cs []*Clue, ref string) error {
	texts, err := w.write(ctx, cs, ref)
	if err != nil {
		return w.tolerate(err, ref)
	}
	var solvable []*Clue
	for _, c := range cs {
		c.Attempts++
		text, ok := texts[c.Answer]
		if !ok {
			if c.Text == "" {
				c.Problem = "the model skipped it"
			}
			continue
		}
		c.Text, c.Problem = text, checkClue(c.Answer, text)
		if c.Problem == "" {
			c.Problem = "not checked by solving" // until it is
			solvable = append(solvable, c)
		}
	}
	if len(solvable) == 0 {
		return nil
	}
	guesses, err := w.solve(ctx, solvable, ref)
	if errors.Is(err, errBadReply) {
		guesses, err = w.solve(ctx, solvable, ref) // not the clues' fault: ask again
	}
	if err != nil {
		return w.tolerate(err, ref)
	}
	for i, c := range solvable {
		c.Problem = judge(c.Answer, guesses[i+1])
	}
	return nil
}

// tolerate lets a bad reply cost only an attempt. Anything else (model-hub or
// the model can't be reached, the token is refused, time is up) ends the job.
func (w *Writer) tolerate(err error, ref string) error {
	if !errors.Is(err, errBadReply) {
		return err
	}
	if w.Log != nil {
		w.Log.Warn("puzzle: bad reply", "ref", ref, "err", err)
	}
	return nil
}

var errBadReply = errors.New("bad reply from model")

func judge(answer string, guesses []string) string {
	var got []string
	for _, g := range guesses {
		g = letters(g)
		if g == answer {
			return ""
		}
		if g != "" {
			got = append(got, g)
		}
	}
	if len(got) == 0 {
		return "a solver had no guess"
	}
	return "a solver guessed " + strings.Join(got, ", ")
}

const writeSystem = `You write clues for a friendly American newspaper crossword.

Rules for every clue:
- It must be true, and lead a solver to exactly that answer.
- It matches the answer's part of speech, tense and number: a plural answer gets a plural clue, a past-tense answer a past-tense clue.
- It never contains the answer, part of the answer, or another form of the same word.
- If the answer is an abbreviation, the clue signals it, with "Abbr.", "for short" or an abbreviation of its own.
- If the answer is a foreign word, the clue signals the language.
- At most 10 words. No full stop at the end. Don't give the number of letters.
- Prefer a specific, lively clue to a dictionary definition. A pun or misdirection is welcome if it's fair, and then the clue ends with a question mark.
- Use only facts you are certain of. When unsure, write a plain definition.

Answers are written without spaces, so some are several words: INTWO is "in two", UHAUL is "U-Haul". First work out how the answer is normally written, then write its clue.

Examples:
OREO -> Cookie that's often twisted apart
ERAS -> Historical spans
NASA -> Moon-landing org.
ETE -> Summer, in France
INAWE -> Wonderstruck
BANK -> Place with many tellers of no tales?`

func (w *Writer) write(ctx context.Context, cs []*Clue, ref string) (map[string]string, error) {
	var b strings.Builder
	b.WriteString("Write one clue for each of these answers:\n")
	for _, c := range cs {
		b.WriteString("\n" + c.Answer)
		if c.Text != "" {
			fmt.Fprintf(&b, "  (don't use %q: %s. Write a clearer, different clue.)", c.Text, c.Problem)
		}
	}
	// Ollama writes the fields in alphabetical order (Go sorts map keys), so
	// "as_written" comes before "clue": the model reads the answer first.
	var out struct {
		Clues []struct {
			Answer string `json:"answer"`
			Clue   string `json:"clue"`
		} `json:"clues"`
	}
	err := w.ask(ctx, "clue", ref, ai.Request{System: writeSystem, Prompt: b.String(), MaxTokens: 2048,
		Schema: listOf("clues", map[string]any{"answer": str, "as_written": str, "clue": str})}, &out)
	if err != nil {
		return nil, err
	}
	texts := map[string]string{}
	for _, c := range out.Clues {
		if t := tidy(c.Clue); t != "" {
			texts[letters(c.Answer)] = t
		}
	}
	return texts, nil
}

const solveSystem = `You are an expert American crossword solver. For each clue, give your best guesses for the answer, most likely first, up to 3. A guess must have exactly the number of letters asked for and start with the letter shown. Answers of several words are written without spaces.`

// solve returns the guesses by clue number, from 1.
func (w *Writer) solve(ctx context.Context, cs []*Clue, ref string) (map[int][]string, error) {
	var b strings.Builder
	b.WriteString("Solve these clues:\n")
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%d. %s (%d letters, starts with %c)", i+1, c.Text, len(c.Answer), c.Answer[0])
	}
	// "clue_number" sorts before "guesses", so the model writes it first. When
	// it came last, gemma4:26b wrote the number of letters there instead.
	var out struct {
		Answers []struct {
			Number  int      `json:"clue_number"`
			Guesses []string `json:"guesses"`
		} `json:"answers"`
	}
	err := w.ask(ctx, "solve", ref, ai.Request{System: solveSystem, Prompt: b.String(), MaxTokens: 2048,
		Schema: listOf("answers", map[string]any{
			"clue_number": map[string]any{"type": "integer", "minimum": 1, "maximum": len(cs)},
			"guesses":     map[string]any{"type": "array", "items": str, "minItems": 1, "maxItems": maxGuesses},
		})}, &out)
	if err != nil {
		return nil, err
	}
	guesses := map[int][]string{}
	for _, a := range out.Answers {
		if _, twice := guesses[a.Number]; twice || a.Number < 1 || a.Number > len(cs) {
			return nil, fmt.Errorf("%w: clue number %d is wrong or repeated", errBadReply, a.Number)
		}
		guesses[a.Number] = a.Guesses[:min(len(a.Guesses), maxGuesses)]
	}
	if len(guesses) != len(cs) {
		return nil, fmt.Errorf("%w: %d of %d clues answered", errBadReply, len(guesses), len(cs))
	}
	return guesses, nil
}

func (w *Writer) ask(ctx context.Context, kind, ref string, r ai.Request, out any) error {
	reply, err := w.Model(kind, ref).Generate(ctx, r)
	if err != nil {
		return err
	}
	if err := ai.DecodeJSON(reply, out); err != nil {
		return fmt.Errorf("%w: %w", errBadReply, err)
	}
	return nil
}

var str = map[string]any{"type": "string"}

// listOf is the schema of an object holding one list of objects, with every
// field required.
func listOf(name string, fields map[string]any) map[string]any {
	var req []string
	for f := range fields {
		req = append(req, f)
	}
	return map[string]any{
		"type":     "object",
		"required": []string{name},
		"properties": map[string]any{name: map[string]any{"type": "array",
			"items": map[string]any{"type": "object", "required": req, "properties": fields}}},
	}
}

// letters is s as it would be written in a grid.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		r = unicode.ToUpper(r)
		if r < 'A' || r > 'Z' {
			return -1
		}
		return r
	}, s)
}

func tidy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if strings.HasSuffix(s, ".") && strings.Count(s, ".") == 1 {
		// A sentence's full stop, unless it ends an abbreviation ("org.").
		last := s[strings.LastIndexByte(s, ' ')+1:]
		if len(last) > 6 {
			s = strings.TrimSuffix(s, ".")
		}
	}
	return s
}

// checkClue says what is wrong with a clue as far as code can tell, or "".
func checkClue(answer, text string) string {
	if len([]rune(text)) > maxClueLen {
		return "too long"
	}
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' && r != '’' }) {
		if word := letters(f); gives(answer, word) {
			return "it gives away the answer with " + word
		}
	}
	// The answer spread over several words of the clue. Short answers turn up
	// that way by chance ("part of" has ART), so only longer ones count.
	if len(answer) >= 5 && strings.Contains(letters(text), answer) {
		return "it contains the answer"
	}
	return ""
}

// gives reports whether a word in the clue gives the answer away: the answer
// itself, a longer form of it, a good part of it, or the same stem.
func gives(answer, word string) bool {
	if word == answer {
		return true
	}
	if strings.HasPrefix(word, answer) && len(word)-len(answer) <= 3 {
		return true
	}
	if len(word) >= 4 && strings.Contains(answer, word) && !smallWords[word] {
		return true
	}
	n := 0
	for n < len(word) && n < len(answer) && word[n] == answer[n] {
		n++
	}
	return n >= 5
}

// Words too common to give anything away.
var smallWords = map[string]bool{"WITH": true, "THAT": true, "THIS": true, "FROM": true, "INTO": true, "WHAT": true, "YOUR": true, "HAVE": true, "SOME": true}

// Text is the puzzle for reading in a terminal: the grid, then each clue with
// its answer, and a mark on the clues that failed the checks.
func (p Puzzle) Text() string {
	var b strings.Builder
	for r := range p.Grid.Size {
		row := p.Grid.Cells[r*p.Grid.Size : (r+1)*p.Grid.Size]
		b.WriteString("  " + strings.Join(strings.Split(row, ""), " ") + "\n")
	}
	for i, c := range p.Clues {
		if i == 0 || c.Down != p.Clues[i-1].Down {
			b.WriteString(map[bool]string{false: "\nAcross\n", true: "\nDown\n"}[c.Down])
		}
		fmt.Fprintf(&b, "  %2d. %s  [%s]", c.Num, c.Text, c.Answer)
		if c.Problem != "" {
			fmt.Fprintf(&b, "  ** %s", c.Problem)
		} else if c.Attempts > 1 {
			fmt.Fprintf(&b, "  (attempt %d)", c.Attempts)
		}
		b.WriteString("\n")
	}
	return b.String()
}
