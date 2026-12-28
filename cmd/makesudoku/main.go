// makesudoku writes the stock of sudoku that ships with the paper, in
// internal/logic/stock. It runs on a PC, once in a while.
//
//	go run ./cmd/makesudoku --type kropki
//	go run ./cmd/makesudoku --type killer --ids ids
//
// Kropkis are made here. The others come from Solo, in Simon Tatham's Portable
// Puzzle Collection (https://www.chiark.greenend.org.uk/~sgtatham/puzzles/),
// whose Unix version prints game IDs. --ids is a directory of them, a file for
// each type and grade, such as killer-a.txt, from:
//
//	sgt-solo --generate 200 3x3kda > killer-a.txt
//
// The parameters are 3x3d? (classic), 3x3kd? (killer) and 9jd? (jigsaw), with
// the grade for ?: t, b, i, a or e. Killers stop at a: at e it never finishes.
// Grade u isn't used, as those puzzles can need guessing.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"ai-newspaper/internal/logic"
)

// part is a slice of a grade's puzzles, sorted from easiest to hardest.
type part struct {
	grade  string
	nth, n int // the nth of n equal parts
}

// week says which puzzles are for which day, Monday to Sunday.
var week = []part{{"t", 0, 1}, {"b", 0, 1}, {"i", 0, 1}, {"a", 0, 2}, {"a", 1, 2}, {"e", 0, 2}, {"e", 1, 2}}

var killerWeek = []part{{"t", 0, 1}, {"b", 0, 1}, {"i", 0, 1}, {"a", 0, 4}, {"a", 1, 4}, {"a", 2, 4}, {"a", 3, 4}}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	kind := flag.String("type", "", strings.Join(logic.Types, ", "))
	ids := flag.String("ids", "", "directory of Solo game IDs")
	count := flag.Int("count", 60, "how many for each day of the week")
	dir := flag.String("out", "internal/logic/stock", "directory to write to")
	flag.Parse()
	if !slices.Contains(logic.Types, *kind) {
		return errors.New("--type: which sudoku?")
	}
	days := make([][]*logic.Sudoku, 7)
	var err error
	if *kind == logic.Kropki {
		each(7**count, func(i int) {
			s := logic.MakeKropki(rand.New(rand.NewPCG(rand.Uint64(), uint64(i))), i%7+1)
			mu.Lock()
			days[i%7] = append(days[i%7], s)
			mu.Unlock()
		})
	} else if days, err = fromSolo(*kind, *ids, *count); err != nil {
		return err
	}
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	enc := json.NewEncoder(z)
	for d, list := range days {
		givens := 0
		for _, s := range list {
			if err := s.Check(); err != nil {
				return fmt.Errorf("%s, day %d: %w", *kind, d+1, err)
			}
			givens += cells - strings.Count(s.Givens, ".")
			if err := enc.Encode(logic.Stocked{Level: d + 1, Sudoku: s}); err != nil {
				return err
			}
		}
		fmt.Printf("%s day %d: %d puzzles, %d numbers given on average\n", *kind, d+1, len(list), givens/max(len(list), 1))
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*dir, *kind+".jsonl.gz"), out.Bytes(), 0o644)
}

const cells = 81

var mu sync.Mutex

// each calls f for 0 to n-1, on most of the processors.
func each(n int, f func(int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(runtime.NumCPU()/2, 1) {
		wg.Go(func() {
			for i := range next {
				f(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func fromSolo(kind, dir string, count int) ([][]*logic.Sudoku, error) {
	plan := week
	if kind == logic.Killer {
		plan = killerWeek
	}
	type rated struct {
		s     *logic.Sudoku
		tries int
	}
	grades := map[string][]rated{}
	for _, p := range plan {
		if grades[p.grade] != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, kind+"-"+p.grade+".txt"))
		if err != nil {
			return nil, err
		}
		lines := strings.Fields(string(b))
		var list []rated
		skipped := 0
		each(len(lines), func(i int) {
			s, tries, err := logic.FromTatham(lines[i])
			mu.Lock()
			defer mu.Unlock()
			if err != nil || s.Type != kind {
				if skipped++; skipped == 1 {
					fmt.Printf("%s %s: %v\n", kind, lines[i], err)
				}
				return
			}
			list = append(list, rated{s, tries})
		})
		slices.SortFunc(list, func(a, b rated) int { return a.tries - b.tries })
		fmt.Printf("%s grade %s: %d read, %d skipped\n", kind, p.grade, len(list), skipped)
		grades[p.grade] = list
	}
	var days [][]*logic.Sudoku
	for _, p := range plan {
		all := grades[p.grade]
		size := len(all) / p.n
		if size < count {
			return nil, fmt.Errorf("grade %s has %d puzzles, too few", p.grade, len(all))
		}
		var day []*logic.Sudoku
		for _, r := range all[p.nth*size:][:count] {
			day = append(day, r.s)
		}
		days = append(days, day)
	}
	return days, nil
}
