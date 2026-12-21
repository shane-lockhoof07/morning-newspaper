package puzzle

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Word is an entry the grids may use. Score is the word list's (60 and up
// is fine fill, 90 lively); Rank is how common it is in everyday English,
// 1 for the most common, 0 if it isn't among the most common words at all.
type Word struct {
	Text        string
	Score, Rank int
}

// Rules say which words suit a tier of difficulty.
type Rules struct {
	Common      int // a short word must be among this many most common ones
	MinScore    int // and score this well
	PhraseScore int // an entry of 8 letters or more that isn't common needs this score
}

// Fits reports whether a word suits the rules. Short entries that aren't
// common words are mostly scraps of a phrase (IMHOT, OHOK): hard to clue and
// dull to solve.
func (r Rules) Fits(w Word) bool {
	if w.Rank > 0 && w.Rank <= r.Common && w.Score >= r.MinScore {
		return true
	}
	return len(w.Text) >= 8 && w.Score >= r.PhraseScore
}

// RulesFor are a kind of puzzle's rules at a tier ("easy", "medium", "hard").
func RulesFor(kind, tier string) (Rules, bool) {
	r, ok := rules[kind][tier]
	return r, ok
}

var rules = map[string]map[string]Rules{
	Mini:  {"easy": {12000, 60, 101}, "medium": {25000, 60, 101}, "hard": {40000, 60, 101}},
	Daily: {"easy": {30000, 60, 80}, "medium": {40000, 60, 80}, "hard": {60000, 60, 72}},
}

// The vocabulary of the grids, shipped for repairs: "WORD score rank" lines,
// gzipped (cmd/makegrids writes it).
//
//go:embed grids/words.txt.gz
var wordsGz []byte

var (
	shipped     []Word
	shippedErr  error
	shippedOnce sync.Once
)

// ShippedWords reads the vocabulary that ships with the app.
func ShippedWords() ([]Word, error) {
	shippedOnce.Do(func() {
		var r io.Reader
		if r, shippedErr = gzip.NewReader(bytes.NewReader(wordsGz)); shippedErr != nil {
			return
		}
		for sc := bufio.NewScanner(r); sc.Scan(); {
			f := strings.Fields(sc.Text())
			if len(f) != 3 {
				shippedErr = fmt.Errorf("bad word line %q", sc.Text())
				return
			}
			s, _ := strconv.Atoi(f[1])
			k, _ := strconv.Atoi(f[2])
			shipped = append(shipped, Word{f[0], s, k})
		}
	})
	return shipped, shippedErr
}

// Words is a vocabulary ready for filling: by length, with a bitmap of the
// words that have a given letter at a given place.
type Words struct {
	byLen map[int][]string
	has   map[int][][]uint64 // by length: place*26+letter
	score map[string]int
}

// NewWords keeps the words that fit the rules and aren't blocked.
func NewWords(all []Word, r Rules) *Words {
	d := &Words{map[int][]string{}, map[int][][]uint64{}, map[string]int{}}
	for _, w := range all {
		if !r.Fits(w) || Blocked(w.Text) || d.score[w.Text] > 0 {
			continue
		}
		d.byLen[len(w.Text)] = append(d.byLen[len(w.Text)], w.Text)
		d.score[w.Text] = w.Score
	}
	for n, ws := range d.byLen {
		d.has[n] = make([][]uint64, n*26)
		for i := range d.has[n] {
			d.has[n][i] = make([]uint64, (len(ws)+63)/64)
		}
		for i, w := range ws {
			for p := range n {
				d.has[n][p*26+int(w[p]-'A')][i/64] |= 1 << (i % 64)
			}
		}
	}
	return d
}

// Not for the breakfast table, or not fair to clue.
var blocked = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`ANAL ANUS ARSE ASS ASSES BDSM BOOB BOOBS BUTT BUTTS CLIT COCK COCKS COON CRAP
	CUM DAGO DAMN DICK DICKS DILDO DYKE ENEMA ENEMAS EROTIC EROTICA FAG FAGS FART FARTS FETISH
	GANGBANG GENITAL GENITALS GOOK HENTAI HOMO HOOKER HOOKERS HORNY INCEST JIZZ KIKE KINKY KKK LOLITA
	MILF NEGRO NIPPLE NIPPLES NUDE NUDES NUDIST ORGY ORGIES PEE PIMP PISS PISSED POOP POO PUBIC PUSSY RAPE
	RAPED RAPES RECTAL RECTUM RETARD SCROTUM SEMEN SEX SEXED SEXES SEXY SNUFF SPERM SPIC TAMPON TAMPONS
	TESTES THONG TIT TITS TRANNY TURD TWAT URINE VIAGRA VULVA XXX`) {
		blocked[w] = true
	}
}

var blockedPart = []string{"FUCK", "SHIT", "CUNT", "NAZI", "PORN", "WHORE", "HITLER", "PENIS", "VAGINA", "EBOLA", "ORGASM",
	"RAPIST", "SUICID", "MOLEST", "NIGG", "FAGGOT", "SLUT", "BITCH", "ASSHOLE", "BONER", "UNCHASTE", "HOLOCAUST", "GENOCID",
	"SEXUAL", "SLAVE", "TERRORIS", "LYNCH"}

// Blocked reports whether an entry must never be in a grid.
func Blocked(w string) bool {
	return blocked[w] || slices.ContainsFunc(blockedPart, func(b string) bool { return strings.Contains(w, b) })
}

// Filler fills the open squares of a grid.
type Filler struct {
	Words *Words
	// Avoid keeps words out, besides those already in the grid.
	Avoid func(string) bool
	// Penalty makes a word less likely to be chosen (one that came up a lot).
	Penalty func(string) float64
	Limit   time.Duration // give up after this long
}

// Fill fills the open squares (0) of cells, a Size*Size grid also holding
// letters and '#'. It returns the filled grid, or false if it can't. Every
// word stays different, and no word is part of another (STORM and STORMS).
func (f *Filler) Fill(size int, cells []byte) ([]byte, bool) {
	g := Grid{Size: size, Cells: strings.Map(func(r rune) rune {
		if r == 0 {
			return '?'
		}
		return r
	}, string(cells))}
	s := &search{f: f, end: time.Now().Add(f.Limit), cells: slices.Clone(cells)}
	for _, e := range g.Entries() {
		slot := e.cells(size)
		if !strings.Contains(e.Answer, "?") {
			s.fixed = append(s.fixed, e.Answer)
			continue
		}
		s.slots = append(s.slots, slot)
	}
	s.at = make([][][2]int, size*size)
	for i, slot := range s.slots {
		for p, c := range slot {
			s.at[c] = append(s.at[c], [2]int{i, p})
		}
		ws := f.Words.byLen[len(slot)]
		dom := make([]uint64, (len(ws)+63)/64)
		for j := range ws {
			dom[j/64] |= 1 << (j % 64)
		}
		for p, c := range slot {
			if l := cells[c]; l >= 'A' && l <= 'Z' {
				has := f.Words.has[len(slot)][p*26+int(l-'A')]
				for k := range dom {
					dom[k] &= has[k]
				}
			}
		}
		s.dom, s.weight = append(s.dom, dom), append(s.weight, 1)
		s.n = append(s.n, count(dom))
	}
	s.out = make([]string, len(s.slots))
	if !s.fill() {
		return nil, false
	}
	for i, slot := range s.slots {
		for p, c := range slot {
			s.cells[c] = s.out[i][p]
		}
	}
	return s.cells, true
}

func count(set []uint64) int {
	n := 0
	for _, x := range set {
		n += bits.OnesCount64(x)
	}
	return n
}

// search fills one grid: always the word with the fewest candidates left next,
// and back when a crossing word has none.
type search struct {
	f      *Filler
	cells  []byte
	fixed  []string   // the words already complete
	slots  [][]int    // the words to fill, as squares
	at     [][][2]int // square: the (slot, place) pairs through it
	dom    [][]uint64 // slot: the words that still fit
	n      []int
	out    []string
	weight []int // slots that keep failing are filled earlier
	end    time.Time
	gaveUp bool
}

func (s *search) fill() bool {
	if time.Now().After(s.end) {
		s.gaveUp = true
		return false
	}
	best := -1
	for i := range s.slots {
		if s.out[i] == "" && (best < 0 || s.n[i]*s.weight[best] < s.n[best]*s.weight[i]) {
			best = i
		}
	}
	if best < 0 {
		return true
	}
	for _, w := range s.candidates(best) {
		if s.clashes(w) {
			continue
		}
		type saved struct {
			slot, n int
			dom     []uint64
		}
		var undo []saved
		ok := true
		s.out[best] = w
	place:
		for p, c := range s.slots[best] {
			for _, x := range s.at[c] {
				j, q := x[0], x[1]
				if j == best || s.out[j] != "" {
					continue
				}
				has := s.f.Words.has[len(s.slots[j])][q*26+int(w[p]-'A')]
				dom := make([]uint64, len(has))
				for k := range has {
					dom[k] = s.dom[j][k] & has[k]
				}
				undo = append(undo, saved{j, s.n[j], s.dom[j]})
				s.dom[j], s.n[j] = dom, count(dom)
				if s.n[j] == 0 {
					s.weight[j]++
					ok = false
					break place
				}
			}
		}
		if ok && s.fill() {
			return true
		}
		for _, u := range slices.Backward(undo) {
			s.dom[u.slot], s.n[u.slot] = u.dom, u.n
		}
		s.out[best] = ""
		if s.gaveUp {
			return false
		}
	}
	return false
}

func (s *search) clashes(w string) bool {
	if s.f.Avoid != nil && s.f.Avoid(w) {
		return true
	}
	for _, list := range [][]string{s.out, s.fixed} {
		for _, o := range list {
			if o == w || len(o) >= 4 && strings.Contains(w, o) || len(w) >= 4 && strings.Contains(o, w) {
				return true
			}
		}
	}
	return false
}

func (s *search) candidates(slot int) []string {
	ws := s.f.Words.byLen[len(s.slots[slot])]
	type cand struct {
		w   string
		key float64
	}
	var cs []cand
	for k, set := range s.dom[slot] {
		for ; set != 0; set &= set - 1 {
			w := ws[k*64+bits.TrailingZeros64(set)]
			key := float64(s.f.Words.score[w]) + 40*rand.Float64()
			if s.f.Penalty != nil {
				key -= s.f.Penalty(w)
			}
			cs = append(cs, cand{w, key})
		}
	}
	slices.SortFunc(cs, func(a, b cand) int { return cmp.Compare(b.key, a.key) })
	out := make([]string, 0, 60)
	for _, c := range cs[:min(len(cs), 60)] {
		out = append(out, c.w)
	}
	return out
}

// Repair replaces the given answers of a filled grid, and as few other words
// as it can: first only the words crossing them, then also the words crossing
// those, and so on for up to three rings. The new grid has none of the
// replaced or avoided words.
func Repair(g Grid, bad []string, f *Filler) (Grid, bool) {
	es := g.Entries()
	var free []Entry
	for _, e := range es {
		if slices.Contains(bad, e.Answer) {
			free = append(free, e)
		}
	}
	if len(free) == 0 {
		return g, false
	}
	avoid := f.Avoid
	f2 := *f
	f2.Avoid = func(w string) bool { return slices.Contains(bad, w) || avoid != nil && avoid(w) }
	cells := []byte(g.Cells)
	for range 4 {
		var next []Entry
		for _, e := range free {
			for _, c := range e.cells(g.Size) {
				cells[c] = 0
			}
			for _, o := range es {
				if o.Down != e.Down && crosses(e, o) {
					next = append(next, o)
				}
			}
		}
		if out, ok := f2.Fill(g.Size, cells); ok {
			return Grid{Size: g.Size, Cells: string(out)}, true
		}
		free = next
	}
	return g, false
}

// cells are the squares of an entry.
func (e Entry) cells(size int) []int {
	var out []int
	for k := range len(e.Answer) {
		if e.Down {
			out = append(out, (e.Row+k)*size+e.Col)
		} else {
			out = append(out, e.Row*size+e.Col+k)
		}
	}
	return out
}

func crosses(a, b Entry) bool {
	if a.Down {
		a, b = b, a
	}
	// a is across, b is down
	return b.Col >= a.Col && b.Col < a.Col+len(a.Answer) && a.Row >= b.Row && a.Row < b.Row+len(b.Answer)
}
