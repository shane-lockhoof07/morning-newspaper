package puzzle

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Crosshare fetches puzzles from crosshare.org, a free site where people
// publish crosswords. It finds them on Crosshare's tag pages, which list each
// puzzle's difficulty rating, and reads them from Crosshare's .ipuz download.
// A puzzle is printed only as it was published, with its author's name and a
// link back, and only for the people on this server.
type Crosshare struct {
	Client *http.Client
	Base   string // https://crosshare.org if empty
}

// CrosshareLink is a Crosshare puzzle's own page.
func CrosshareLink(id string) string {
	return "https://crosshare.org/crosswords/" + url.PathEscape(id)
}

// Fetched is a puzzle from Crosshare.
type Fetched struct {
	ID, Title, Author string
	Grid              Grid
	Clues             []string // in the order of Grid.Entries
}

// listed is a puzzle as a tag page lists it.
type listed struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Rating *struct {
		R float64 `json:"r"`
	} `json:"rating"`
	Size struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"size"`
	AutoTags []string `json:"autoTags"`
}

// Crosshare's rating bands, as tags. A puzzle is rated, from how its solvers
// do, once enough people have solved it.
const (
	band0    = "rating-0-1200"
	band1200 = "rating-1200-1500"
	band1500 = "rating-1500-1800"
	band1800 = "rating-1800-up"
)

// pick is where a level's puzzle comes from: the rating bands to look in, and
// which part of what they list, easiest first: half 0 is the easier half,
// half 1 the harder, and -1 all of it.
type pick struct {
	bands []string
	half  int
}

// picks follow the week: easiest on Monday, hardest on Saturday. Crosshare's
// solvers are keen ones, so few full-size puzzles are rated below 1200, and
// Monday's daily is a gentle one from the next band too.
var picks = map[string]map[Level]pick{
	Mini: {
		1: {[]string{band0}, 0},
		2: {[]string{band0}, 1},
		3: {[]string{band1200}, -1},
		4: {[]string{band1500}, -1},
		5: {[]string{band1800}, 0},
		6: {[]string{band1800}, 1},
	},
	Daily: {
		1: {[]string{band0, band1200}, 0},
		2: {[]string{band1200}, 1},
		3: {[]string{band1500}, 0},
		4: {[]string{band1500}, 1},
		5: {[]string{band1800}, 0},
		6: {[]string{band1800}, 1},
	},
}

// The tags to look under, best first: the puzzles Crosshare's editors chose
// (the daily minis, the featured puzzles), then any of the right size.
var lookIn = map[string][][]string{
	Mini:  {{"dailymini"}, {"mini"}},
	Daily: {{"full", "featured"}, {"full"}},
}

const (
	pagesToRead = 3 // of 20 puzzles each, for each band
	triesToRead = 6 // downloads before giving up on a list
)

// errNoPuzzle means nothing on Crosshare fit.
var errNoPuzzle = errors.New("no puzzle on Crosshare fits")

// Find fetches a puzzle of the kind at the level, one not in used.
func (c *Crosshare) Find(ctx context.Context, kind string, level Level, used map[string]bool) (Fetched, error) {
	p, ok := picks[kind][level]
	if !ok {
		return Fetched{}, fmt.Errorf("no %s at level %d", kind, level)
	}
	var errs []error
	for _, tags := range lookIn[kind] {
		var all []listed
		for _, band := range p.bands {
			ls, err := c.list(ctx, append(slices.Clone(tags), band))
			if err != nil {
				errs = append(errs, err)
			}
			all = append(all, ls...)
		}
		f, err := c.choose(ctx, kind, all, p.half, used)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, errNoPuzzle) {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return Fetched{}, cmp.Or(errors.Join(errs...), errNoPuzzle)
}

// choose downloads the first usable puzzle from the right half of the list.
func (c *Crosshare) choose(ctx context.Context, kind string, all []listed, half int, used map[string]bool) (Fetched, error) {
	size := Size(kind)
	seen := map[string]bool{}
	var ls []listed
	for _, l := range all {
		if l.Rating == nil || l.Size.Rows != size || l.Size.Cols != size || used[l.ID] || seen[l.ID] ||
			slices.Contains(l.AutoTags, "meta") {
			continue
		}
		seen[l.ID] = true
		ls = append(ls, l)
	}
	slices.SortFunc(ls, func(a, b listed) int { return cmp.Compare(a.Rating.R, b.Rating.R) })
	// Halves of a short list would be too short to choose from.
	if half >= 0 && len(ls) >= 8 {
		if half == 0 {
			ls = ls[:len(ls)/2]
		} else {
			ls = ls[len(ls)/2:]
		}
	}
	rand.Shuffle(len(ls), func(i, j int) { ls[i], ls[j] = ls[j], ls[i] })
	var errs []error
	for _, l := range ls[:min(len(ls), triesToRead)] {
		f, err := c.get(ctx, l.ID, size)
		if err == nil {
			return f, nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	return Fetched{}, errors.Join(append(errs, errNoPuzzle)...)
}

var nextData = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__" type="application/json">(.*?)</script>`)

// list reads the first pages of a tag page.
func (c *Crosshare) list(ctx context.Context, tags []string) ([]listed, error) {
	var out []listed
	for page := 0; page < pagesToRead; page++ {
		path := "/tags/" + strings.Join(tags, ",")
		if page > 0 {
			path += fmt.Sprintf("/page/%d", page)
		}
		b, err := c.fetch(ctx, path)
		if err != nil {
			return out, err
		}
		m := nextData.FindSubmatch(b)
		if m == nil {
			return out, fmt.Errorf("crosshare %s: no puzzle list on the page", path)
		}
		var d struct {
			Props struct {
				PageProps struct {
					Puzzles  []listed `json:"puzzles"`
					NextPage *int     `json:"nextPage"`
				} `json:"pageProps"`
			} `json:"props"`
		}
		if err := json.Unmarshal(m[1], &d); err != nil {
			return out, fmt.Errorf("crosshare %s: %w", path, err)
		}
		out = append(out, d.Props.PageProps.Puzzles...)
		if d.Props.PageProps.NextPage == nil {
			break
		}
	}
	return out, nil
}

// get downloads a puzzle and reads it.
func (c *Crosshare) get(ctx context.Context, id string, size int) (Fetched, error) {
	b, err := c.fetch(ctx, "/api/ipuz/"+url.PathEscape(id))
	if err != nil {
		return Fetched{}, err
	}
	f, err := ReadIpuz(b, size)
	if err != nil {
		return Fetched{}, fmt.Errorf("crosshare puzzle %s: %w", id, err)
	}
	f.ID = id
	return f, nil
}

func (c *Crosshare) fetch(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cmp.Or(c.Base, "https://crosshare.org")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ai-newspaper (a household paper's nightly crossword)")
	client := cmp.Or(c.Client, http.DefaultClient)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("crosshare %s: %s", path, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

// ReadIpuz reads a crossword in the ipuz format, one the paper can print: a
// square grid of the size, one letter a square, with no shaded or circled
// squares (the page can't show them) and a clue for every entry.
func ReadIpuz(b []byte, size int) (Fetched, error) {
	var d struct {
		Kind       []string                     `json:"kind"`
		Title      string                       `json:"title"`
		Author     string                       `json:"author"`
		Dimensions struct{ Width, Height int }  `json:"dimensions"`
		Block      *string                      `json:"block"`
		Puzzle     [][]json.RawMessage          `json:"puzzle"`
		Solution   [][]json.RawMessage          `json:"solution"`
		Clues      map[string][]json.RawMessage `json:"clues"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return Fetched{}, err
	}
	if !slices.ContainsFunc(d.Kind, func(k string) bool { return strings.Contains(k, "ipuz.org/crossword") }) {
		return Fetched{}, errors.New("not a crossword")
	}
	if d.Dimensions.Width != size || d.Dimensions.Height != size || len(d.Solution) != size || len(d.Puzzle) != size {
		return Fetched{}, fmt.Errorf("not %d by %d", size, size)
	}
	block := "#"
	if d.Block != nil {
		block = *d.Block
	}
	var cells strings.Builder
	for r := range size {
		if len(d.Solution[r]) != size || len(d.Puzzle[r]) != size {
			return Fetched{}, fmt.Errorf("row %d is the wrong length", r+1)
		}
		for c := range size {
			// A square with a style is shaded, circled or barred.
			if p := d.Puzzle[r][c]; len(p) > 0 && p[0] == '{' {
				return Fetched{}, errors.New("it has marked squares")
			}
			var s any
			if err := json.Unmarshal(d.Solution[r][c], &s); err != nil {
				return Fetched{}, err
			}
			switch v := s.(type) {
			case nil:
				cells.WriteByte('#')
			case string:
				if v == block {
					cells.WriteByte('#')
					break
				}
				v = strings.ToUpper(v)
				if len(v) != 1 || v[0] < 'A' || v[0] > 'Z' {
					return Fetched{}, fmt.Errorf("a square holds %q", v)
				}
				cells.WriteString(v)
			default:
				return Fetched{}, errors.New("a square has more than one answer")
			}
		}
	}
	g, err := ParseGrid(cells.String())
	if err != nil {
		return Fetched{}, err
	}
	clues := map[string]string{}
	for dir, list := range d.Clues {
		dir = strings.ToLower(strings.SplitN(dir, ":", 2)[0])
		if dir != "across" && dir != "down" {
			return Fetched{}, fmt.Errorf("clues %q", dir)
		}
		for _, raw := range list {
			num, text, err := ipuzClue(raw)
			if err != nil {
				return Fetched{}, err
			}
			clues[fmt.Sprintf("%s%d", dir[:1], num)] = text
		}
	}
	f := Fetched{Title: strings.TrimSpace(d.Title), Author: strings.TrimSpace(d.Author), Grid: g}
	for _, e := range g.Entries() {
		key := fmt.Sprintf("a%d", e.Num)
		if e.Down {
			key = fmt.Sprintf("d%d", e.Num)
		}
		text := cleanClue(clues[key])
		if text == "" {
			return Fetched{}, fmt.Errorf("%s has no clue", e.Label())
		}
		f.Clues = append(f.Clues, text)
	}
	return f, nil
}

// ipuzClue reads a clue, which ipuz allows as [number, text] or an object.
func ipuzClue(raw json.RawMessage) (int, string, error) {
	var pair []any
	if json.Unmarshal(raw, &pair) == nil && len(pair) == 2 {
		n, ok1 := pair[0].(float64)
		t, ok2 := pair[1].(string)
		if ok1 && ok2 {
			return int(n), t, nil
		}
	}
	var o struct {
		Number any    `json:"number"`
		Clue   string `json:"clue"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return 0, "", fmt.Errorf("a clue: %w", err)
	}
	switch n := o.Number.(type) {
	case float64:
		return int(n), o.Clue, nil
	case string:
		var i int
		if _, err := fmt.Sscan(n, &i); err == nil {
			return i, o.Clue, nil
		}
	}
	return 0, "", fmt.Errorf("a clue numbered %v", o.Number)
}

var emphasis = regexp.MustCompile(`\*\*([^*]+)\*\*|\*([^*]+)\*|\b_([^_]+)_\b`)

// cleanClue drops Crosshare's markup: a leading !@ or !# and the asterisks
// and underscores of italics and bold.
func cleanClue(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "!@") || strings.HasPrefix(s, "!#") {
		s = strings.TrimSpace(s[2:])
	}
	return emphasis.ReplaceAllString(s, "$1$2$3")
}
