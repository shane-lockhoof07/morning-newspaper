// paper: a personal morning newspaper, put together overnight by your own AI.
//
//	paper [serve]              run the web app (applies migrations first)
//	paper migrate              apply migrations and exit
//	paper nightly              gather every source, then write everyone's paper with AI
//	                           (what the server does on its schedule, run once now)
//	paper collect              fetch every enabled source now
//	paper edition              make today's paper for every user from what was collected,
//	                           with AI when it's available
//	paper create-user --username alice [--display-name Alice] [--admin]
//	                           add a user from the terminal (the browser setup page
//	                           creates the first one on a new server)
//	paper snapshot --dir /backup
//	                           copy the database there while the app runs (what the
//	                           nightly backup does)
//	paper puzzles              make today's puzzles now, if they're turned on
//	paper puzzle-samples [--day monday] [--minis 5] [--dailies 0] [--model gemma4:26b]
//	                           write sample crosswords as hard as that day's through
//	                           model-hub's queue and print them (no database)
//	paper new-master-key       print a key for PAPER_MASTER_KEYS
//	paper version              print the version
//
// Settings (environment):
//
//	PAPER_ADDR            listen address (":8080")
//	PAPER_DB              SQLite file ("/var/lib/paper/paper.db")
//	PAPER_BASE_PATH       URL prefix the app is served under ("/paper"; "" for the root)
//	PAPER_MASTER_KEYS     "1:<base64>" key(s) that encrypt saved tokens and API keys
//	PAPER_SECURE_COOKIES  "false" only for plain-http local use ("true")
//	FORWARDED_HOPS        trusted reverse proxies in front (0)
//	PAPER_DEMO            "true" seeds a demo account and never calls out
//	OUTBOUND_ALLOW_HOSTS  private hosts the server may call (e.g. your Ollama PC)
//	PAPER_MODELHUB_URL    optional model-hub server that AI jobs are reported to, and
//	                      whose GPU queue runs every local model call (paper,
//	                      learned note, embeddings, crossword clues)
//	PAPER_MODELHUB_TOKEN  its app token (model-hub client-add <app> --role app)
//	PAPER_UPDATER_URL     optional app-updater server: the Update button in Settings
//	PAPER_UPDATER_TOKEN   this app's token for it
//	PAPER_UPDATE_COMMAND  shown when an update has to be done by hand; {version} is
//	                      filled in
//	PAPER_SUDOKU_FILE     optional file of your own sudoku, used before the shipped ones
//	BACKUP_TAG            names a snapshot made before an update ("pre-v1.2.0")
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // time zones work on minimal images and Windows

	"golang.org/x/term"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/backup"
	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/nightly"
	"ai-newspaper/internal/notify"
	"ai-newspaper/internal/puzzle"
	"ai-newspaper/internal/store"
	"ai-newspaper/internal/updater"
	"ai-newspaper/internal/web"
)

// version is set when a release is built (-ldflags "-X main.version=v1.2.3").
var version = "dev"

// hub is the model-hub server AI jobs are reported to; nil when not set up.
func hub(log *slog.Logger) *modelhub.Hub {
	return modelhub.New(os.Getenv("PAPER_MODELHUB_URL"), os.Getenv("PAPER_MODELHUB_TOKEN"), log)
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cmd, args := "serve", os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(log)
	case "migrate":
		_, err = openDB(log)
	case "collect":
		err = collectAll(log)
	case "edition":
		err = buildEditions(log)
	case "nightly":
		err = nightlyOnce(log)
	case "create-user":
		err = createUser(log, args)
	case "snapshot":
		err = snapshot(log, args)
	case "puzzles":
		err = makePuzzles(log)
	case "puzzle-samples":
		err = puzzleSamples(log, args)
	case "version":
		fmt.Println(version)
	case "new-master-key":
		fmt.Println("1:" + crypto.NewKey())
	default:
		err = fmt.Errorf("unknown command %q (serve, migrate, create-user, snapshot, puzzles, puzzle-samples, new-master-key, version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func openDB(log *slog.Logger) (*store.Store, error) {
	path := env("PAPER_DB", "/var/lib/paper/paper.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	conn, err := db.Open(path)
	if err != nil {
		return nil, err
	}
	applied, err := db.Migrate(context.Background(), conn)
	for _, m := range applied {
		log.Info("migration applied", "migration", m)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	if newer, err := db.Newer(context.Background(), conn); err != nil {
		conn.Close()
		return nil, err
	} else if newer {
		log.Warn("a newer version has changed this database; running on it as it is", "version", version)
	}
	keys, err := crypto.Parse(os.Getenv("PAPER_MASTER_KEYS"))
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("PAPER_MASTER_KEYS: %w", err)
	}
	return &store.Store{DB: conn, Keys: keys}, nil
}

// snapshot copies the database into a directory. It never migrates: before an
// update it must save what is there.
func snapshot(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory to write to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("--dir is required")
	}
	path, err := backup.Take(context.Background(), env("PAPER_DB", "/var/lib/paper/paper.db"), *dir, os.Getenv("BACKUP_TAG"), time.Now())
	if err != nil {
		return err
	}
	log.Info("snapshot written", "path", path)
	return nil
}

func basePath() (string, error) {
	b := strings.TrimRight(env("PAPER_BASE_PATH", "/paper"), "/")
	if b != "" && (!strings.HasPrefix(b, "/") || strings.ContainsAny(b, " ?#{}")) {
		return "", fmt.Errorf("PAPER_BASE_PATH must look like /paper (or be empty)")
	}
	return b, nil
}

func serve(log *slog.Logger) error {
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	if !st.Keys.Configured() {
		log.Warn("PAPER_MASTER_KEYS is not set: tokens and API keys can't be saved in the app")
	}
	base, err := basePath()
	if err != nil {
		return err
	}
	hops, _ := strconv.Atoi(env("FORWARDED_HOPS", "0"))
	demo := env("PAPER_DEMO", "false") == "true"
	builder := &edition.Builder{Store: st, Log: log, Hub: hub(log)}
	runner := collect.NewRunner(st, log, demo)
	if err := st.ResetPending(context.Background()); err != nil {
		return err
	}
	if demo {
		if err := seedDemo(st, runner, builder); err != nil {
			return fmt.Errorf("demo seed: %w", err)
		}
	}
	findPlaces := func(ctx context.Context, name string) ([]collect.Place, error) {
		return (&collect.Weather{Client: collect.NewClient(15 * time.Second)}).FindPlaces(ctx, name, "")
	}
	if demo {
		findPlaces = func(context.Context, string) ([]collect.Place, error) {
			return []collect.Place{{Name: "Denver", Region: "Colorado", Country: "United States", Latitude: 39.74, Longitude: -104.98}}, nil
		}
	}
	var notifier *notify.Sender
	if !demo {
		notifier = &notify.Sender{Client: collect.NewClient(20 * time.Second)}
	}
	var findFeed func(context.Context, string) (string, error)
	if !demo {
		feedClient := collect.NewClient(20 * time.Second)
		findFeed = func(ctx context.Context, u string) (string, error) { return collect.FindFeed(ctx, feedClient, u) }
	}
	var imageClient *http.Client
	if !demo {
		imageClient = collect.NewClient(20 * time.Second)
	}
	srv := &web.Server{
		Store: st, Log: log, Base: base, Demo: demo, Hops: hops, Collect: runner, Editions: builder, FindPlaces: findPlaces,
		FindFeed: findFeed, Notifier: notifier, ImageClient: imageClient,
		Sessions: &auth.Sessions{DB: st.DB, IdleTTL: 30 * 24 * time.Hour, AbsoluteTTL: 90 * 24 * time.Hour,
			Secure: env("PAPER_SECURE_COOKIES", "true") != "false", Path: base + "/"},
	}
	puzzles := puzzleMaker(st, log)
	if !demo {
		srv.Puzzles = puzzles
	}
	srv.Version, srv.UpdateCommand = version, os.Getenv("PAPER_UPDATE_COMMAND")
	if u, t := os.Getenv("PAPER_UPDATER_URL"), os.Getenv("PAPER_UPDATER_TOKEN"); u != "" && t != "" && !demo {
		srv.Updater = updater.New(u, t)
	}
	h, err := srv.Handler()
	if err != nil {
		return err
	}
	hs := &http.Server{Addr: env("PAPER_ADDR", ":8080"), Handler: h,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !demo {
		job := &nightly.Job{Store: st, Collect: runner, Build: builder, Log: log, Puzzles: puzzles,
			Notify: func(ctx context.Context, userID, _ string) {
				if err := notifier.ForUser(ctx, st, userID); err != nil {
					log.Warn("notify", "user", userID, "err", err)
				}
			}}
		sched := &nightly.Scheduler{Job: job}
		go sched.Loop(ctx)
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("listening", "version", version, "addr", hs.Addr, "base", base+"/", "demo", demo)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(shut); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// collectAll is the nightly collect: every enabled source of every user,
// then old items are pruned. A failing source is recorded on that source
// and doesn't fail the run.
func collectAll(log *slog.Logger) error {
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx := context.Background()
	sources, err := st.EnabledSources(ctx)
	if err != nil {
		return err
	}
	runner := collect.NewRunner(st, log, env("PAPER_DEMO", "false") == "true")
	failed, added := 0, 0
	for _, r := range runner.RunAll(ctx, sources, 4) {
		added += r.New
		if r.Err != nil {
			failed++
		}
	}
	pruned, err := st.PruneItems(ctx, time.Now().AddDate(0, 0, -30))
	if err != nil {
		return err
	}
	log.Info("collect finished", "sources", len(sources), "failed", failed, "new_items", added, "pruned", pruned)
	return nil
}

func createUser(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("create-user", flag.ContinueOnError)
	username := fs.String("username", "", "login name")
	display := fs.String("display-name", "", "name shown in the app")
	admin := fs.Bool("admin", false, "can change AI settings and add people")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" {
		return errors.New("--username is required")
	}
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	pw, err := readPassword()
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(context.Background(), *username, *display, pw, *admin); err != nil {
		return err
	}
	fmt.Println("created", *username)
	return nil
}

// readPassword prompts on a terminal, or reads one line from stdin.
func readPassword() (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Password: ")
		a, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		fmt.Fprint(os.Stderr, "Again: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		if string(a) != string(b) {
			return "", errors.New("the passwords don't match")
		}
		return string(a), nil
	}
	var line string
	_, err := fmt.Fscanln(os.Stdin, &line)
	return line, err
}

// seedDemo creates the demo account on an empty server, with a few sources
// and a first paper made from canned items.
func seedDemo(st *store.Store, runner *collect.Runner, builder *edition.Builder) error {
	ctx := context.Background()
	if n, err := st.CountUsers(ctx); err != nil || n > 0 {
		return err
	}
	id, err := st.CreateUser(ctx, "demo", "Demo Reader", "demo-password", true)
	if err != nil {
		return err
	}
	for _, in := range []store.SourceInput{
		{Kind: "weather", Name: "Home", Config: map[string]string{"latitude": "39.74", "longitude": "-104.99", "units": "imperial"}},
		{Kind: "workout", Config: map[string]string{"url": "https://workouts.example"}},
		{Kind: "rss", Name: "Example Tech News", Config: map[string]string{"url": "https://example.com/tech/feed", "topic": "Technology"}},
		{Kind: "rss", Name: "Example Science", Config: map[string]string{"url": "https://example.com/science/feed", "topic": "Science"}},
	} {
		if _, err := st.AddSource(ctx, id, in); err != nil {
			return err
		}
	}
	for name, w := range map[string]float64{"Technology": 2, "Science": 1, "Celebrities": 0} {
		if err := st.AddTopic(ctx, id, name, w); err != nil {
			return err
		}
	}
	if err := st.SavePrefs(ctx, id, store.Prefs{CloudMode: "off", Timezone: "America/Denver",
		Profile: "I like technology and science news, short and to the point. Skip celebrity gossip."}); err != nil {
		return err
	}
	sources, err := st.Sources(ctx, id)
	if err != nil {
		return err
	}
	runner.RunAll(ctx, sources, 2)
	date, err := builder.BuildToday(ctx, id)
	if err != nil {
		return err
	}
	if err := st.SavePuzzleSettings(ctx, store.PuzzleSettings{Enabled: true}); err != nil {
		return err
	}
	day, err := time.Parse("2006-01-02", date)
	if err != nil {
		return err
	}
	if err := logic.MakeSame(ctx, st, day); err != nil {
		return err
	}
	return st.SavePuzzle(ctx, store.Puzzle{Date: date, Kind: puzzle.Mini, Level: 1, Model: "a person",
		Cells: "#MESHMILLEALIENGAZESSNAP#", Clues: []string{
			"Fabric of a screen door", "Thousand, in French", "Visitor from another planet", "Looks long and steadily", "Break, as a twig",
			"Fashion capital of Italy", "___ Doolittle, \"My Fair Lady\" flower seller", "Eight hours a night, ideally", "Egg layers", "Newsstand buys, for short"}})
}

// buildEditions makes today's paper for every active user from what has
// been collected, with AI when it's available.
func buildEditions(log *slog.Logger) error {
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx := context.Background()
	users, err := st.ActiveUserIDs(ctx)
	if err != nil {
		return err
	}
	sc, err := st.Schedule(ctx)
	if err != nil {
		return err
	}
	b := &edition.Builder{Store: st, Log: log, Hub: hub(log)}
	wait, run := time.Duration(sc.WaitMinutes)*time.Minute, &edition.Run{}
	failed := 0
	for _, u := range users {
		date, err := b.Build(ctx, u, edition.WriteOptions{Provider: edition.Auto, Wait: wait, QueueWait: wait, Run: run})
		if err != nil {
			failed++
			log.Error("edition failed", "user", u, "err", err)
			continue
		}
		log.Info("edition made", "user", u, "date", date)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d editions failed", failed, len(users))
	}
	return nil
}

// nightlyOnce runs the scheduled job once, now.
func nightlyOnce(log *slog.Logger) error {
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx := context.Background()
	sc, err := st.Schedule(ctx)
	if err != nil {
		return err
	}
	job := &nightly.Job{Store: st, Collect: collect.NewRunner(st, log, env("PAPER_DEMO", "false") == "true"),
		Build: &edition.Builder{Store: st, Log: log, Hub: hub(log)}, Log: log,
		Puzzles: puzzleMaker(st, log)}
	return job.Run(ctx, time.Duration(sc.WaitMinutes)*time.Minute)
}

// puzzleMaker makes the night's crosswords: from Crosshare, through the same
// guarded client as the news, or with the AI through model-hub.
func puzzleMaker(st *store.Store, log *slog.Logger) *puzzle.Maker {
	var own []logic.Own
	if path := os.Getenv("PAPER_SUDOKU_FILE"); path != "" {
		var err error
		if own, err = logic.ReadOwn(path); err != nil { // there are still the shipped ones
			log.Warn("can't use PAPER_SUDOKU_FILE", "err", err)
		} else {
			log.Info("own sudoku", "puzzles", len(own))
		}
	}
	return &puzzle.Maker{Store: st, Hub: hub(log), Log: log, Sudoku: own,
		Crosshare: &puzzle.Crosshare{Client: collect.NewClient(time.Minute)}}
}

// makePuzzles makes today's crosswords, those there aren't any of yet.
func makePuzzles(log *slog.Logger) error {
	st, err := openDB(log)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), puzzle.TimeLimit)
	defer cancel()
	sc, err := st.Schedule(ctx)
	if err != nil {
		return err
	}
	return puzzleMaker(st, log).Make(ctx, time.Now().In(sc.Location()))
}

// puzzleSamples writes crosswords from the stock and prints them with their
// answers, so a person can judge the clues. Each is printed as soon as it's
// done.
func puzzleSamples(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("puzzle-samples", flag.ContinueOnError)
	day := fs.String("day", "monday", "the weekday whose difficulty to use")
	minis := fs.Int("minis", 5, "how many 5x5 puzzles")
	dailies := fs.Int("dailies", 0, "how many 15x15 puzzles")
	modelName := fs.String("model", "gemma4:26b", "the model, as model-hub names it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	h := hub(log)
	if h == nil {
		return errors.New("set PAPER_MODELHUB_URL and PAPER_MODELHUB_TOKEN: the clues are written through model-hub's queue")
	}
	level := puzzle.Level(0)
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(d.String(), *day) {
			level = puzzle.LevelFor(d)
		}
	}
	if level == 0 {
		return errors.New("--day is a weekday, such as monday")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	model := func(kind, ref string) ai.Model { return &ai.Queued{Hub: h, Model: *modelName, Kind: kind, Ref: ref} }
	m := &puzzle.Maker{Hub: h, Log: log}
	made, failed, start := 0, 0, time.Now()
	for _, k := range []struct {
		kind string
		n    int
	}{{puzzle.Mini, *minis}, {puzzle.Daily, *dailies}} {
		stock, err := puzzle.Stock(k.kind, level)
		if err != nil {
			return err
		}
		for i := range k.n {
			rand.Shuffle(len(stock), func(a, b int) { stock[a], stock[b] = stock[b], stock[a] })
			name, t := fmt.Sprintf("%s-%s-%d", *day, k.kind, i+1), time.Now()
			// As the nightly run does it: the same number of grids to try.
			p, err := m.Build(ctx, model, stock[:min(len(stock), puzzle.GridTries(k.kind))], level, "puzzle-sample:"+name)
			if errors.Is(err, ai.ErrUnavailable) || ctx.Err() != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if err != nil {
				failed++
				fmt.Printf("=== %s FAILED after %s: %v\n\n", name, time.Since(t).Round(time.Second), err)
				continue
			}
			made++
			fmt.Printf("=== %s (%s)\n%s\n", name, time.Since(t).Round(time.Second), p.Text())
		}
	}
	fmt.Printf("%d puzzles made and %d not, in %s with %s\n", made, failed, time.Since(start).Round(time.Second), *modelName)
	return nil
}
