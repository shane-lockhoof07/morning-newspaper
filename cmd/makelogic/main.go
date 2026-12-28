// makelogic writes the stock of logic puzzles other than sudoku that ships
// with the paper, in internal/logic/stock. It runs on a PC, once in a while:
//
//	cmd/makelogic/answers/answers.sh SOURCE_DIR DIR
//	go run ./cmd/makelogic --in DIR
//
// answers.sh has Simon Tatham's Portable Puzzle Collection make the puzzles
// and their answers. This checks every answer against the puzzle's rules.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ai-newspaper/internal/logic"
)

func main() {
	in := flag.String("in", "", "directory answers.sh wrote to")
	out := flag.String("out", "internal/logic/stock", "directory to write to")
	flag.Parse()
	for _, kind := range logic.Tapped {
		if err := write(kind, *in, *out); err != nil {
			fmt.Fprintln(os.Stderr, "error:", kind+":", err)
			os.Exit(1)
		}
	}
}

func write(kind, in, out string) error {
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	enc, seen := json.NewEncoder(z), map[string]bool{}
	var counts []string
	for level := 1; level <= 7; level++ {
		raw, err := os.ReadFile(filepath.Join(in, fmt.Sprintf("%s-%d.txt", kind, level)))
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		n, skipped := 0, 0
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			id, move, _ := strings.Cut(strings.TrimSpace(line), "\t")
			p, err := logic.NewStocked(kind, id, move, level)
			if err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
			if seen[p.Solution] {
				skipped++
				continue
			}
			seen[p.Solution] = true
			if err := enc.Encode(p); err != nil {
				return err
			}
			n++
		}
		counts = append(counts, fmt.Sprintf("%d (-%d)", n, skipped))
	}
	if err := z.Close(); err != nil {
		return err
	}
	fmt.Printf("%s: %s, %d KB\n", kind, strings.Join(counts, ", "), b.Len()/1024)
	return os.WriteFile(filepath.Join(out, kind+".jsonl.gz"), b.Bytes(), 0o644)
}
