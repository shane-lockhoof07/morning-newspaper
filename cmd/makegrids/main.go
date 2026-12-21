// makegrids fills the crossword grids that ship with the paper, in
// internal/puzzle/grids. It runs on a PC, once in a while: filling a 15x15
// grid can take a Raspberry Pi minutes, and the app only has to pick one.
//
//	go run ./cmd/makegrids --words xwordlist.dict --common count_1w.txt --kind daily --tier easy --count 320
//	go run ./cmd/makegrids --words xwordlist.dict --common count_1w.txt --vocabulary
//
// --words is the Crossword Nexus Collaborative Word List ("WORD;score" lines,
// https://github.com/Crossword-Nexus/collaborative-word-list). --common lists
// words from most to least used, one per line (Peter Norvig's count_1w.txt,
// https://norvig.com/ngrams/). It decides how familiar a grid's words are, and
// so which days of the week the grid suits. --vocabulary writes the words the
// app may use to repair a grid (grids/words.txt.gz).
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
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

// shape is what a tier's 15x15 grids look like: fewer, longer words are harder.
type shape struct{ minWords, maxWords, maxLen int }

var shapes = map[string]shape{"easy": {74, 78, 11}, "medium": {72, 76, 12}, "hard": {68, 72, 13}}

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
	tier := flag.String("tier", "easy", "easy, medium or hard")
	count := flag.Int("count", 10, "how many grids")
	vocabulary := flag.Bool("vocabulary", false, "write the vocabulary for repairs instead")
	dir := flag.String("out", "internal/puzzle/grids", "directory to write to")
	limit := flag.Duration("limit", 30*time.Minute, "stop with an error after this long")
	flag.Parse()
	all, err := loadWords(*wordFile, *commonFile)
	if err != nil {
		return err
	}
	if *vocabulary {
		return writeVocabulary(all, *dir)
	}
	r, ok := puzzle.RulesFor(*kind, *tier)
	if !ok {
		return errors.New("--kind is mini or daily, --tier easy, medium or hard")
	}
	size := puzzle.Size(*kind)
	f := &puzzle.Filler{Words: puzzle.NewWords(all, r), Limit: 4 * time.Second}
	var (
		mu    sync.Mutex
		uses  = map[string]int{} // words that come up a lot wait
		wg    sync.WaitGroup
		grids []string
		start = time.Now()
		full  = func() bool { return len(grids) >= *count || time.Since(start) > *limit }
	)
	f.Penalty = func(w string) float64 {
		mu.Lock()
		defer mu.Unlock()
		return 10 * float64(min(uses[w], 12))
	}
	for range max(1, runtime.NumCPU()-2) {
		wg.Go(func() {
			for {
				mu.Lock()
				stop := full()
				mu.Unlock()
				if stop {
					return
				}
				out, ok := f.Fill(size, pattern(size, shapes[*tier]))
				if !ok {
					continue
				}
				g, err := puzzle.ParseGrid(string(out))
				if err != nil {
					continue
				}
				mu.Lock()
				if !full() && !slices.Contains(grids, g.Cells) {
					grids = append(grids, g.Cells)
					for _, e := range g.Entries() {
						uses[e.Answer]++
					}
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(grids) < *count {
		return fmt.Errorf("only %d of %d grids in %s", len(grids), *count, *limit)
	}
	name := filepath.Join(*dir, *kind+"-"+*tier+".txt")
	fmt.Printf("%s: %d grids in %s, %d different words\n", name, len(grids), time.Since(start).Round(time.Second), len(uses))
	return os.WriteFile(name, []byte(strings.Join(grids, "\n")+"\n"), 0o644)
}

func loadWords(wordFile, commonFile string) ([]puzzle.Word, error) {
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
	var out []puzzle.Word
	for line := range strings.SplitSeq(string(raw), "\n") {
		w, s, _ := strings.Cut(strings.TrimSpace(line), ";")
		score, _ := strconv.Atoi(s)
		if len(w) >= 3 && len(w) <= 15 && strings.Trim(w, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
			out = append(out, puzzle.Word{Text: w, Score: score, Rank: rank[w]})
		}
	}
	return out, nil
}

// writeVocabulary keeps the words that some tier may use.
func writeVocabulary(all []puzzle.Word, dir string) error {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	n := 0
	for _, w := range all {
		for _, kind := range []string{puzzle.Mini, puzzle.Daily} {
			r, _ := puzzle.RulesFor(kind, "hard")
			if r.Fits(w) && !puzzle.Blocked(w.Text) {
				fmt.Fprintf(z, "%s %d %d\n", w.Text, w.Score, w.Rank)
				n++
				break
			}
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	fmt.Printf("%d words, %d KB\n", n, b.Len()>>10)
	return os.WriteFile(filepath.Join(dir, "words.txt.gz"), b.Bytes(), 0o644)
}

// pattern places black squares (0 is an open square): the same upside down,
// every word at least 3 long, all in one piece, and shaped for the tier.
func pattern(size int, sh shape) []byte {
	cells := size * size
	for {
		want := 2 * rand.IntN(3)
		if size > 5 {
			want = 32 + rand.IntN(9)
		}
		g, n := make([]byte, cells), 0
		ok := func() bool {
			ws := words(g, size)
			return !slices.ContainsFunc(ws, func(l int) bool { return l < 3 })
		}
		for range 600 {
			if n >= want {
				break
			}
			c := rand.IntN(cells)
			o := cells - 1 - c
			if g[c] == '#' {
				continue
			}
			g[c], g[o] = '#', '#'
			if !ok() {
				g[c], g[o] = 0, 0
				continue
			}
			n += 2
			if c == o {
				n--
			}
		}
		ws := words(g, size)
		if n < want || !connected(g, size, cells-n) || size > 5 &&
			(len(ws) < sh.minWords || len(ws) > sh.maxWords || slices.Max(ws) > sh.maxLen) {
			continue
		}
		return g
	}
}

// words lists the lengths of a pattern's words.
func words(g []byte, size int) []int {
	var out []int
	for _, across := range []bool{true, false} {
		for a := range size {
			run := 0
			for b := range size + 1 {
				c := a*size + b
				if !across {
					c = b*size + a
				}
				if b < size && g[c] != '#' {
					run++
					continue
				}
				if run > 0 {
					out = append(out, run)
				}
				run = 0
			}
		}
	}
	return out
}

func connected(g []byte, size, open int) bool {
	seen, todo := map[int]bool{}, []int{bytes.IndexByte(g, 0)}
	for len(todo) > 0 {
		c := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if g[c] == '#' || seen[c] {
			continue
		}
		seen[c] = true
		if c%size > 0 {
			todo = append(todo, c-1)
		}
		if c%size < size-1 {
			todo = append(todo, c+1)
		}
		if c >= size {
			todo = append(todo, c-size)
		}
		if c < size*(size-1) {
			todo = append(todo, c+size)
		}
	}
	return len(seen) == open
}
