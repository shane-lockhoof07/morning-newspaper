// makegrids fills the crossword grids that ship with the paper, in
// internal/puzzle/grids. It runs on a PC, once in a while: filling a 15x15
// grid can take a Raspberry Pi minutes, and the app only has to pick one.
//
//	go run ./cmd/makegrids --words xwordlist.dict --common count_1w.txt --kind daily --tier easy --count 320
//
// --words is the Crossword Nexus Collaborative Word List ("WORD;score" lines,
// https://github.com/Crossword-Nexus/collaborative-word-list). --common lists
// words from most to least used, one per line (Peter Norvig's count_1w.txt,
// https://norvig.com/ngrams/). It decides how familiar a grid's words are, and
// so which days of the week the grid suits.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-newspaper/internal/puzzle"
)

// tier is how hard a grid's words are.
type tier struct {
	common         int // a short word must be among this many most-used ones
	minScore       int // and have this score in the word list
	phraseScore    int // a long entry that isn't a common word needs this one
	minWords, maxW int // words in a 15x15 grid: fewer makes it harder
	maxLen         int // in a 15x15 grid
}

var tiers = map[string]map[string]tier{
	puzzle.Mini: {
		"easy":   {12000, 50, 101, 0, 10, 5},
		"medium": {25000, 50, 101, 0, 10, 5},
		"hard":   {40000, 50, 101, 0, 10, 5},
	},
	puzzle.Daily: {
		"easy":   {30000, 50, 80, 74, 78, 11},
		"medium": {40000, 50, 78, 72, 76, 12},
		"hard":   {60000, 50, 75, 68, 72, 13},
	},
}

// Not for the breakfast table, or not fair to clue.
var blocked = words(`ANAL ANUS ARSE ASS ASSES BDSM BOOB BOOBS BUTT BUTTS BITCH BITCHES CLIT COCK COCKS COON CRAP
	CUM CUNT DAGO DAMN DICK DICKS DILDO DYKE ENEMA ENEMAS EROTIC EROTICA FAG FAGS FAGGOT FART FARTS FETISH FUCK
	GANGBANG GENITAL GENITALS GOOK HENTAI HITLER HOMO HOOKER HOOKERS HORNY INCEST JIZZ KIKE KINKY KKK LOLITA
	MILF MOLEST NAZI NAZIS NEGRO NIGGER NIPPLE NIPPLES NUDE NUDES NUDIST ORGASM ORGY ORGIES PEE PENIS PIMP PISS
	PISSED POOP POO PORN PORNO PORNSTAR PUBIC PUSSY RAPE RAPED RAPES RAPIST RECTAL RECTUM RETARD SCROTUM SEMEN
	SEX SEXED SEXES SEXY SHIT SHITS SLAVE SLAVES SLUT SLUTS SNUFF SPERM SPIC SUICIDE TAMPON TAMPONS TESTES THONG
	TIT TITS TRANNY TURD TWAT URINE VAGINA VAGINAL VIAGRA VULVA WHORE WHORES XXX`)

// blockedPart is refused anywhere in an entry.
var blockedPart = []string{"FUCK", "SHIT", "CUNT", "NAZI", "PORN", "WHORE", "HITLER", "PENIS", "VAGINA", "EBOLA", "ORGASM",
	"RAPIST", "SUICID", "MOLEST", "NIGG", "FAGGOT", "SLUT", "BITCH", "ASSHOLE", "BONER", "UNCHASTE", "HOLOCAUST", "GENOCID", "SEXUAL", "SLAVE", "TERRORIS", "LYNCH"}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	wordFile := flag.String("words", "", "scored word list")
	commonFile := flag.String("common", "", "words, most used first")
	kind := flag.String("kind", puzzle.Mini, "mini or daily")
	tierName := flag.String("tier", "easy", "easy, medium or hard")
	count := flag.Int("count", 10, "how many grids")
	dir := flag.String("out", "internal/puzzle/grids", "directory to write to")
	limit := flag.Duration("limit", 30*time.Minute, "stop with an error after this long")
	flag.Parse()
	t, ok := tiers[*kind][*tierName]
	if !ok {
		return errors.New("--kind is mini or daily, --tier easy, medium or hard")
	}
	d, err := loadWords(*wordFile, *commonFile, t)
	if err != nil {
		return err
	}
	m := &maker{dict: d, tier: t, size: puzzle.Size(*kind), uses: map[string]int{}}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		grids []string
		start = time.Now()
		full  = func() bool { return len(grids) >= *count || time.Since(start) > *limit }
	)
	for range max(1, runtime.NumCPU()-2) {
		wg.Go(func() {
			for {
				mu.Lock()
				stop := full()
				mu.Unlock()
				if stop {
					return
				}
				g, answers := m.try()
				if g == "" {
					continue
				}
				mu.Lock()
				if !full() && !slices.Contains(grids, g) {
					grids = append(grids, g)
					m.used(answers)
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(grids) < *count {
		return fmt.Errorf("only %d of %d grids in %s", len(grids), *count, *limit)
	}
	for _, g := range grids {
		if _, err := puzzle.ParseGrid(g); err != nil {
			return err
		}
	}
	name := filepath.Join(*dir, *kind+"-"+*tierName+".txt")
	fmt.Printf("%s: %d grids in %s, %d different words\n", name, len(grids), time.Since(start).Round(time.Second), len(m.uses))
	return os.WriteFile(name, []byte(strings.Join(grids, "\n")+"\n"), 0o644)
}

// dict holds the usable words by length, with a bitmap of the words that have
// a given letter at a given place.
type dict struct {
	words map[int][]string
	has   map[int][][]uint64 // by length: place*26+letter
	score map[string]int
}

func loadWords(wordFile, commonFile string, t tier) (*dict, error) {
	raw, err := os.ReadFile(commonFile)
	if err != nil {
		return nil, err
	}
	rank := map[string]int{}
	for sc := bufio.NewScanner(bytes.NewReader(raw)); sc.Scan(); {
		if f := strings.Fields(sc.Text()); len(f) > 0 {
			rank[strings.ToUpper(f[0])] = len(rank) + 1
		}
	}
	if raw, err = os.ReadFile(wordFile); err != nil {
		return nil, err
	}
	d := &dict{map[int][]string{}, map[int][][]uint64{}, map[string]int{}}
	for line := range strings.SplitSeq(string(raw), "\n") {
		w, s, _ := strings.Cut(strings.TrimSpace(line), ";")
		score, _ := strconv.Atoi(s)
		if len(w) < 3 || len(w) > 15 || blocked[w] || d.score[w] > 0 || strings.Trim(w, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			continue
		}
		if slices.ContainsFunc(blockedPart, func(b string) bool { return strings.Contains(w, b) }) {
			continue
		}
		r := rank[w]
		common := r > 0 && r <= t.common && score >= t.minScore
		// Short entries that aren't common words are mostly scraps of a
		// phrase (IMHOT, OHOK): hard to clue and dull to solve.
		if !common && (len(w) < 8 || score < t.phraseScore) {
			continue
		}
		d.words[len(w)] = append(d.words[len(w)], w)
		d.score[w] = score
	}
	for n, ws := range d.words {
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
	return d, nil
}

type maker struct {
	dict *dict
	tier tier
	size int
	mu   sync.RWMutex
	uses map[string]int // in the grids so far: words that come up a lot wait
}

func (m *maker) used(answers []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range answers {
		m.uses[a]++
	}
}

// try makes one pattern and fills it, or gives up ("").
func (m *maker) try() (string, []string) {
	black, slots := m.pattern()
	f := &filler{m: m, slots: slots, at: make([][][2]int, m.size*m.size),
		out: make([]string, len(slots)), weight: make([]int, len(slots)), end: time.Now().Add(4 * time.Second)}
	for i, s := range slots {
		for p, c := range s {
			f.at[c] = append(f.at[c], [2]int{i, p})
		}
		ws := m.dict.words[len(s)]
		if len(ws) == 0 {
			return "", nil
		}
		all := make([]uint64, (len(ws)+63)/64)
		for j := range ws {
			all[j/64] |= 1 << (j % 64)
		}
		f.dom, f.n, f.weight[i] = append(f.dom, all), append(f.n, len(ws)), 1
	}
	if !f.fill() {
		return "", nil
	}
	cells := bytes.Repeat([]byte{'#'}, len(black))
	for i, s := range slots {
		for p, c := range s {
			cells[c] = f.out[i][p]
		}
	}
	return string(cells), f.out
}

// runs lists the words of a pattern as lists of cells.
func (m *maker) runs(black []bool) [][]int {
	var out [][]int
	for _, across := range []bool{true, false} {
		for a := range m.size {
			var run []int
			for b := range m.size {
				c := a*m.size + b
				if !across {
					c = b*m.size + a
				}
				if !black[c] {
					run = append(run, c)
					continue
				}
				if len(run) > 0 {
					out = append(out, run)
				}
				run = nil
			}
			if len(run) > 0 {
				out = append(out, run)
			}
		}
	}
	return out
}

// pattern places black squares: the same upside down, every word at least 3
// long, and all in one piece.
func (m *maker) pattern() ([]bool, [][]int) {
	cells := m.size * m.size
	for {
		want := 2 * rand.IntN(3)
		if m.size > 5 {
			want = 32 + rand.IntN(9)
		}
		black, n := make([]bool, cells), 0
		for range 600 {
			if n >= want {
				break
			}
			c := rand.IntN(cells)
			o := cells - 1 - c
			if black[c] {
				continue
			}
			black[c], black[o] = true, true
			if slices.ContainsFunc(m.runs(black), func(r []int) bool { return len(r) < 3 }) {
				black[c], black[o] = false, false
				continue
			}
			n += 2
			if c == o {
				n--
			}
		}
		slots := m.runs(black)
		if n >= want && len(slots) >= m.tier.minWords && len(slots) <= m.tier.maxW && m.connected(black, cells-n) &&
			!slices.ContainsFunc(slots, func(r []int) bool { return len(r) > m.tier.maxLen }) {
			return black, slots
		}
	}
}

func (m *maker) connected(black []bool, white int) bool {
	seen, todo := map[int]bool{}, []int{slices.Index(black, false)}
	for len(todo) > 0 {
		c := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if black[c] || seen[c] {
			continue
		}
		seen[c] = true
		if c%m.size > 0 {
			todo = append(todo, c-1)
		}
		if c%m.size < m.size-1 {
			todo = append(todo, c+1)
		}
		if c >= m.size {
			todo = append(todo, c-m.size)
		}
		if c < m.size*(m.size-1) {
			todo = append(todo, c+m.size)
		}
	}
	return len(seen) == white
}

// filler fills one pattern: always the word with the fewest candidates left
// next, and back when a crossing word has none.
type filler struct {
	m      *maker
	slots  [][]int
	at     [][][2]int // cell: the (slot, place) pairs through it
	dom    [][]uint64 // slot: the words that still fit
	n      []int
	out    []string
	weight []int // slots that keep failing are filled earlier
	end    time.Time
	gaveUp bool
}

func (f *filler) fill() bool {
	if time.Now().After(f.end) {
		f.gaveUp = true
		return false
	}
	best := -1
	for i := range f.slots {
		if f.out[i] == "" && (best < 0 || f.n[i]*f.weight[best] < f.n[best]*f.weight[i]) {
			best = i
		}
	}
	if best < 0 {
		return true
	}
	for _, w := range f.candidates(best) {
		if f.clashes(w) {
			continue
		}
		type saved struct {
			slot, n int
			dom     []uint64
		}
		var undo []saved
		ok := true
		f.out[best] = w
	place:
		for p, c := range f.slots[best] {
			for _, x := range f.at[c] {
				j, q := x[0], x[1]
				if j == best || f.out[j] != "" {
					continue
				}
				has := f.m.dict.has[len(f.slots[j])][q*26+int(w[p]-'A')]
				dom, n := make([]uint64, len(has)), 0
				for k := range has {
					dom[k] = f.dom[j][k] & has[k]
					n += bits.OnesCount64(dom[k])
				}
				undo = append(undo, saved{j, f.n[j], f.dom[j]})
				f.dom[j], f.n[j] = dom, n
				if n == 0 {
					f.weight[j]++
					ok = false
					break place
				}
			}
		}
		if ok && f.fill() {
			return true
		}
		for _, u := range slices.Backward(undo) {
			f.dom[u.slot], f.n[u.slot] = u.dom, u.n
		}
		f.out[best] = ""
		if f.gaveUp {
			return false
		}
	}
	return false
}

// clashes reports whether the grid already has w, or an entry that contains
// it or is contained in it (STORM and STORMS).
func (f *filler) clashes(w string) bool {
	for _, o := range f.out {
		if o == w || len(o) >= 4 && strings.Contains(w, o) || len(w) >= 4 && strings.Contains(o, w) {
			return true
		}
	}
	return false
}

func (f *filler) candidates(slot int) []string {
	ws := f.m.dict.words[len(f.slots[slot])]
	type cand struct {
		w   string
		key float64
	}
	var cs []cand
	f.m.mu.RLock()
	for k, set := range f.dom[slot] {
		for ; set != 0; set &= set - 1 {
			w := ws[k*64+bits.TrailingZeros64(set)]
			cs = append(cs, cand{w, float64(f.m.dict.score[w]) + 40*rand.Float64() - 10*float64(min(f.m.uses[w], 12))})
		}
	}
	f.m.mu.RUnlock()
	slices.SortFunc(cs, func(a, b cand) int { return cmp.Compare(b.key, a.key) })
	out := make([]string, 0, 60)
	for _, c := range cs[:min(len(cs), 60)] {
		out = append(out, c.w)
	}
	return out
}
