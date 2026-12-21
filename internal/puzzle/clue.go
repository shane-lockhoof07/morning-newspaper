package puzzle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"unicode"

	"ai-newspaper/internal/ai"
)

// Clue is an entry with its clue. Problem says what is wrong with the clue if
// no attempt passed the checks; it's empty for a good clue.
type Clue struct {
	Entry
	Text     string
	Written  string // the answer as it's normally written, such as "in two"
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
	maxAttempts = 8  // per clue; the later ones are few, and easier
	maxClueLen  = 90
	maxGuesses  = 3
)

// Writer writes clues. Every clue is checked three ways: by code (it mustn't
// give the answer away), by the model solving it without seeing the answer,
// and by the model reviewing its facts and grammar. That catches most bad
// clues, but not a false fact that the model believes every time.
type Writer struct {
	// Model returns the model for one call. kind is "clue", "solve" or
	// "review"; ref names the puzzle.
	Model func(kind, ref string) ai.Model
	Log   *slog.Logger
}

// Write writes the clues for a grid, as hard as level says. Clues that still
// fail after the last attempt are returned with their Problem set. It returns
// an error only when the model can't be used at all.
func (w *Writer) Write(ctx context.Context, g Grid, level Level, ref string) (Puzzle, error) {
	p := Rebuild(Puzzle{}, g)
	return p, w.Finish(ctx, &p, level, ref)
}

// Rebuild is the puzzle for a changed grid, keeping the clues that passed
// for the entries that are still there.
func Rebuild(old Puzzle, g Grid) Puzzle {
	good := map[string]Clue{}
	for _, c := range old.Clues {
		if c.Problem == "" {
			good[c.Label()+" "+c.Answer] = c
		}
	}
	p := Puzzle{Grid: g}
	for _, e := range g.Entries() {
		c, ok := good[e.Label()+" "+e.Answer]
		if !ok {
			c = Clue{Entry: e, Problem: "no clue yet"}
		}
		c.Entry = e
		p.Clues = append(p.Clues, c)
	}
	return p
}

// Finish writes the clues that are missing or failed, until each passes or
// has had its attempts.
func (w *Writer) Finish(ctx context.Context, p *Puzzle, level Level, ref string) error {
	for i := range p.Clues {
		if p.Clues[i].Problem != "" {
			p.Clues[i].Attempts = 0
		}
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
			if err := w.attempt(ctx, todo[:n], level, attempt, ref); err != nil {
				return err
			}
			todo = todo[n:]
		}
	}
	return nil
}

// attempt writes and checks one batch.
func (w *Writer) attempt(ctx context.Context, cs []*Clue, level Level, attempt int, ref string) error {
	texts, err := again(func() (map[string]written, error) { return w.write(ctx, cs, level.at(attempt), ref) })
	if err != nil {
		return w.tolerate(err, ref)
	}
	var solvable []*Clue
	for _, c := range cs {
		c.Attempts++
		t, ok := texts[c.Answer]
		if !ok {
			if c.Text == "" {
				c.Problem = "the model skipped it"
			}
			continue
		}
		c.Text, c.Written, c.Problem = t.clue, t.written, checkClue(c.Answer, t.clue)
		if c.Problem == "" {
			c.Problem = notChecked // until it is
			solvable = append(solvable, c)
		}
	}
	if len(solvable) == 0 {
		return nil
	}
	shown := level.shown(attempt)
	guesses, err := again(func() (map[int][]string, error) { return w.solve(ctx, solvable, shown, ref) })
	if err != nil {
		return w.tolerate(err, ref)
	}
	var solved []*Clue
	for i, c := range solvable {
		if p := judge(c.Answer, guesses[i+1]); p != "" {
			c.Problem = p
		} else {
			solved = append(solved, c)
		}
	}
	if len(solved) == 0 {
		return nil
	}
	faults, err := again(func() (map[int]string, error) { return w.review(ctx, solved, ref) })
	if err != nil {
		return w.tolerate(err, ref)
	}
	for i, c := range solved {
		c.Problem = faults[i+1]
	}
	return nil
}

const notChecked = "not checked"

// again asks once more after an unusable reply, or a call that failed on the
// model's side: neither is the clues' fault.
func again[T any](ask func() (T, error)) (T, error) {
	v, err := ask()
	var se *ai.StatusError
	if errors.Is(err, errBadReply) || errors.As(err, &se) && (se.Code == 0 || se.Code >= 500) {
		v, err = ask()
	}
	return v, err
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
- If the answer is an abbreviation, the clue signals it: end with ", for short" or ": Abbr.", or use an abbreviation in the clue. Never start with "Abbr.", and never do this for a full word or name.
- If the answer is a foreign word, the clue signals the language.
- If the answer is mostly seen as part of a longer name or phrase, use a fill-in-the-blank: ABABA is "Addis ___".
- If the answer is a phrase, the clue means the same as the whole phrase.
- At most 10 words. No full stop at the end. Don't give the number of letters.
- Prefer a specific, lively clue to a dictionary definition.
- Only a clue with a pun or a trick ends with a question mark.
- Use only facts you are certain of. When unsure, write a plain definition.

Answers are written without spaces, so some are several words: INTWO is "in two", UHAUL is "U-Haul". First work out how the answer is normally written, then write its clue.

Examples:
OREO -> Cookie that's often twisted apart
FLA -> Miami's state: Abbr.
ERAS -> Historical spans
NASA -> Moon-landing org.
ETE -> Summer, in France
INAWE -> Wonderstruck
BANK -> Place with many tellers of no tales?`

type written struct{ written, clue string }

func (w *Writer) write(ctx context.Context, cs []*Clue, level Level, ref string) (map[string]written, error) {
	var b strings.Builder
	b.WriteString(level.style() + "\n\nWrite one clue for each of these answers:\n")
	for _, c := range cs {
		b.WriteString("\n" + c.Answer)
		if c.Text != "" {
			fmt.Fprintf(&b, "  (don't use %q: %s. Write a clearer, different clue.)", c.Text, c.Problem)
		}
	}
	// The model has to fill in one field per answer, so it can't skip or
	// misname one. Fields come in alphabetical order (Go sorts map keys):
	// "as_written" makes the model read the answer before it writes, and
	// "boring_clue" gets the obvious clue out of the way.
	fields := map[string]any{"as_written": str(40), "clue": str(120)}
	if level >= 4 {
		fields["boring_clue"] = str(120)
		b.WriteString("\n\nFor each answer, first write the obvious clue as boring_clue. The real clue must not resemble it: use another meaning, or come at the answer from another side.")
	}
	var keys []string
	for _, c := range cs {
		keys = append(keys, c.Answer)
	}
	var out map[string]struct {
		Written string `json:"as_written"`
		Clue    string `json:"clue"`
	}
	err := w.ask(ctx, "clue", ref, ai.Request{System: writeSystem, Prompt: b.String(), MaxTokens: 3072, Schema: oneEach(keys, fields)}, &out)
	if err != nil {
		return nil, err
	}
	texts := map[string]written{}
	for answer, c := range out {
		t := written{c.Written, tidy(c.Clue)}
		if letters(t.written) != letters(answer) {
			t.written = ""
		}
		if t.clue != "" {
			texts[letters(answer)] = t
		}
	}
	return texts, nil
}

const solveSystem = `You are an expert American crossword solver. For each clue, give your best guesses for the answer, most likely first, up to 3. Each clue is followed by the answer's letters, with _ for the ones you don't know yet: a guess must fit them exactly. Answers of several words are written without spaces.`

// pattern is what the solver sees of an answer: its first letter (shown 0),
// every other letter (1) or two in three (2), as if that many crossing words
// were in.
func pattern(answer string, shown int) string {
	p := []byte(answer)
	for i := range p {
		if shown == 0 && i > 0 || shown == 1 && i%2 == 1 || shown == 2 && i%3 == 1 {
			p[i] = '_'
		}
	}
	return string(p)
}

// solve returns the guesses by clue number, from 1.
func (w *Writer) solve(ctx context.Context, cs []*Clue, shown int, ref string) (map[int][]string, error) {
	var b strings.Builder
	b.WriteString("Solve these clues:\n")
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%02d. %s [%s]", i+1, c.Text, pattern(c.Answer, shown))
	}
	var out map[string]struct {
		Guesses []string `json:"guesses"`
	}
	err := w.ask(ctx, "solve", ref, ai.Request{System: solveSystem, Prompt: b.String(), MaxTokens: 2048,
		Schema: oneEach(numbers(len(cs)), map[string]any{
			"guesses": map[string]any{"type": "array", "items": str(20), "minItems": 1, "maxItems": maxGuesses}})}, &out)
	if err != nil {
		return nil, err
	}
	guesses := map[int][]string{}
	for i, n := range numbers(len(cs)) {
		a, ok := out[n]
		if !ok {
			return nil, fmt.Errorf("%w: clue %s not answered", errBadReply, n)
		}
		guesses[i+1] = a.Guesses[:min(len(a.Guesses), maxGuesses)]
	}
	return guesses, nil
}

const reviewSystem = `You are the editor of an American newspaper crossword. You check each clue against its answer before it's printed.

Say "bad" only for a real fault:
- it states something false, or describes something other than the answer;
- its grammar doesn't fit: the clue and the answer must match in part of speech, tense and number ("Perform in a play" is bad for ACTS, "Performs in a play" is good);
- the answer is an abbreviation or a foreign word and nothing in the clue hints at it;
- it makes no sense as a clue.

Never fault the spelling, capitals or spaces of the answer: answers are always printed in capitals without spaces. A noun phrase can clue a name or a pair ("Original pair" is good for ADAMANDEVE).

Hard, indirect, punning or very short clues are good if they're fair. Several possible answers are no fault: the crossing words decide. Give a reason of at most 15 words, then the verdict.`

// review returns what is wrong with the clues, by number; good ones are left
// out.
func (w *Writer) review(ctx context.Context, cs []*Clue, ref string) (map[int]string, error) {
	var b strings.Builder
	b.WriteString("Check these clues:\n")
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%02d. %s: %s", i+1, c.Answer, c.Text)
		if c.Written != "" && c.Written != c.Answer {
			fmt.Fprintf(&b, " (the answer is %q)", c.Written)
		}
	}
	var out map[string]struct {
		Reason  string `json:"reason"`
		Verdict string `json:"verdict"`
	}
	err := w.ask(ctx, "review", ref, ai.Request{System: reviewSystem, Prompt: b.String(), MaxTokens: 2048,
		Schema: oneEach(numbers(len(cs)), map[string]any{
			"reason":  str(160),
			"verdict": map[string]any{"type": "string", "enum": []string{"good", "bad"}}})}, &out)
	if err != nil {
		return nil, err
	}
	faults := map[int]string{}
	for i, n := range numbers(len(cs)) {
		v, ok := out[n]
		if !ok {
			return nil, fmt.Errorf("%w: clue %s not reviewed", errBadReply, n)
		}
		if v.Verdict != "good" {
			faults[i+1] = "the editor says: " + strings.TrimSuffix(tidy(v.Reason), ".")
		}
	}
	return faults, nil
}

func (w *Writer) ask(ctx context.Context, kind, ref string, r ai.Request, out any) error {
	reply, err := w.Model(kind, ref).Generate(ctx, r)
	if err != nil {
		return err
	}
	if err := ai.DecodeJSON(reply, out); err != nil {
		// Nothing of the reader's is in here, so the end of it can be logged.
		return fmt.Errorf("%w: %s reply of %d bytes, ending %q: %w", errBadReply, kind, len(reply), reply[max(0, len(reply)-80):], err)
	}
	return nil
}

func str(most int) map[string]any { return map[string]any{"type": "string", "maxLength": most} }

// oneEach is the schema of an object with one entry for each key, all with the
// same fields and all required. Ollama holds the model to it, where a list
// let gemma4:26b number its answers wrongly or go on until it was cut off.
func oneEach(keys []string, fields map[string]any) map[string]any {
	entry := map[string]any{"type": "object", "required": slices.Sorted(maps.Keys(fields)), "properties": fields}
	props := map[string]any{}
	for _, k := range keys {
		props[k] = entry
	}
	return map[string]any{"type": "object", "required": slices.Sorted(maps.Keys(props)), "properties": props}
}

// numbers are the keys "01" to n: two digits, so that they sort in order.
func numbers(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%02d", i+1))
	}
	return out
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
