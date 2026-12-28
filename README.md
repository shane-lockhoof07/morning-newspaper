# The Morning Edition

A personal morning newspaper, put together overnight by **your own AI model**.

Every night it gathers the day's material: news feeds, the subjects you care about, weather,
and (optionally) your calendar and mail. A model running on a computer you own reads the
stories and turns them into a short, calm paper that's ready when you wake up. It has a
front page, one section per subject, your day and your inbox. When you're done reading,
there's nothing more to scroll.

- **Private by default.** Calendar and mail are only ever read by your own model. A cloud
  model is optional, off by default, and limited to what you allow.
- **Set up in the browser.** Sources, interests, preferences, the AI model, the schedule,
  phone notifications and Google are all configured in the app, with step-by-step help. No
  config files.
- **It learns what you like.** It learns from "More like this" and "Less like this" on each
  story, and once a week it writes down what it has learned. You can read and edit that note.
- **Read it anywhere.** It works in a phone browser or on a desktop. It also has an
  e-reader version and an EPUB download for Kobo, Kindle and e-book apps. It works without
  JavaScript. Both carry the whole text of every story the paper could read, linked from its
  summary, so you can read them where the publisher's site won't open (an old e-reader's
  browser, or no internet). The e-reader page is set like a printed paper, with a picture in
  grey for each news section. In *Settings › Preferences* you can give it your own header and
  cover picture; the cover is the e-book's cover too.

## What goes into the paper

| Source | How you add it |
|---|---|
| **Interests** | Describe a subject ("Archaeology: digs and discoveries, not politics"). Every night the paper searches the news for it, from any publisher, and shows who wrote each story. An interest in listings and events ("Date nights: things to do this week") can look back a week instead of a day, and each listing is printed once. |
| **Sites and feeds** | Paste a site's address. The paper finds its news feed, or follows the site through news search if it has none. |
| **Weather** | Search for your town. |
| **Workout Tracker** | Optional. The sessions planned for you today, from [Workout Tracker](https://github.com/shane-lockhoof07/workout-tracker), with a read-only token. See [Workout Tracker](#workout-tracker-optional). |
| **Google Calendar and Gmail** | Optional, read-only. See [Google](#google-optional). |

For each new story, the paper reads the article on the publisher's site, so the AI
summarises the story itself and not just its headline. Pictures are fetched by your server
and served from it, so your browser never contacts the publishers.

## Try it

macOS / Linux:

```sh
PAPER_DEMO=true PAPER_SECURE_COOKIES=false PAPER_DB=./data/paper.db PAPER_ADDR=127.0.0.1:8080 go run ./cmd/paper
```

Windows (PowerShell):

```powershell
$env:PAPER_DEMO = "true"; $env:PAPER_SECURE_COOKIES = "false"; $env:PAPER_DB = "./data/paper.db"; $env:PAPER_ADDR = "127.0.0.1:8080"
go run ./cmd/paper
```

Open http://127.0.0.1:8080/paper/ and sign in as `demo` / `demo-password`. Demo mode uses
sample data and never calls out.

Without `PAPER_DEMO`, the first visit asks you to create the administrator account.

## Setting it up for real

1. **Run the server** somewhere that's always on, such as a Raspberry Pi, a home server or
   an old laptop: see [Run it](#run-it).
2. **Set up your AI model** in *Settings › AI*. Use [Ollama](https://ollama.com) on any
   computer with a decent GPU; a 4B model such as `qwen3.5:4b` writes a paper in under a
   minute on an 8 GB card. The page shows whether the model is connected.
   - On a Windows PC, [`pc/setup-ollama.ps1`](pc/setup-ollama.ps1) opens Ollama to your
     server and nothing else.
   - [`pc/ollama-at-boot.ps1`](pc/ollama-at-boot.ps1) starts Ollama when the PC boots, so
     the paper still gets written after Windows Update restarts the PC.
   - Optionally, an **embedding model** (for example `nomic-embed-text`) lets ranking compare
     each story with the ones you liked.
   - With a [model-hub](https://github.com/shane-lockhoof07/model-hub) set up
     (`PAPER_MODELHUB_URL` and `PAPER_MODELHUB_TOKEN`), every call to your own models (the
     paper, the learned note, embeddings and the crosswords) goes through its GPU queue at bulk
     priority, and model-hub wakes the AI computer when needed. Both models must be ones the
     queue serves. The cloud model, if allowed, is still the fallback: once a call has been
     queued for as long as the schedule's "Wait for the AI" (20 minutes for a paper you start
     yourself, or less if the run is short of time), the rest of that paper goes to the cloud.
3. **Set the schedule** in *Settings › AI*: when the paper is made, in your time zone, and
   how long to wait for the AI computer.
4. **Add your interests** in *Settings › Interests*: the paper searches the news for each one.
   Add weather and particular sites in *Settings › Sources*, and say how the front page
   should read in *Settings › Preferences*.
5. **Phone notifications** (optional): install the free [ntfy](https://ntfy.sh) app,
   subscribe to a long random topic and paste its address in *Preferences*. You get "Your
   paper has been delivered!" at the time you choose, and tapping it opens the paper.
6. Press **Make today's paper now** to see it straight away.

If the AI isn't available overnight, you still get a plain paper with headlines and
summaries as published, and a banner explaining why. One button rewrites it with your model,
or with the cloud model if you allow that.

## Run it

Each [release](https://github.com/shane-lockhoof07/morning-newspaper/releases) comes as an
image for PCs and ARM boards: `ghcr.io/shane-lockhoof07/morning-newspaper`.

### Docker

```sh
docker run --rm ghcr.io/shane-lockhoof07/morning-newspaper new-master-key   # once; keep it safe
docker run -d --name paper --restart unless-stopped -p 127.0.0.1:8080:8080 \
  -v paper-db:/var/lib/paper -e TZ=America/Denver \
  -e PAPER_MASTER_KEYS='1:...' \
  ghcr.io/shane-lockhoof07/morning-newspaper:v1.0.0
```

Open http://localhost:8080/paper/. To reach it from other devices, put an HTTPS proxy in
front and set `FORWARDED_HOPS=1`.

### Kubernetes

Built for a single-node k3s. [`deploy/k8s/base`](deploy/k8s/base) has a placeholder hostname;
point a kustomize overlay at it for your own.

```sh
git clone https://github.com/shane-lockhoof07/morning-newspaper.git && cd morning-newspaper
git checkout v1.0.0
kubectl apply -f deploy/k8s/base/namespace.yaml
cp deploy/k8s/secrets.example.yaml /tmp/secrets.yaml   # fill in, apply, delete
deploy/k8s-update.sh --version v1.0.0                  # or also --overlay <your overlay>
```

### Update

*Settings › Updates* (administrators) shows the version that runs. With an
[app-updater](https://github.com/shane-lockhoof07/updater) set up, it also shows whether there
is a newer one, with a button to install it: it copies the database first and puts the old
version back if the new one isn't healthy. The button needs `PAPER_UPDATER_URL` and
`PAPER_UPDATER_TOKEN` (on Kubernetes: Secret `paper-updater`).

By hand, back up first, then:

- **Docker:** `docker rm -f paper`, and run the command above with the new version.
- **Kubernetes:** `git fetch --tags && git checkout v1.1.0`, then
  `deploy/k8s-update.sh --version v1.1.0`. Without `--version` the script applies the
  manifests and keeps the version that runs.

The version before also runs on a database the new one has changed, so you can go back one
release.

### Back up

```sh
mkdir -p backups && sudo chown 65532 backups   # once; the user the paper runs as
docker run --rm -v paper-db:/var/lib/paper -v "$PWD/backups:/backup" \
  ghcr.io/shane-lockhoof07/morning-newspaper:v1.0.0 snapshot --dir /backup
```

Keep the master key too. On Kubernetes a nightly job copies the database to the
`paper-backups` volume; for one now:
`kubectl -n paper create job --from=cronjob/db-backup before-update`.

## Google (optional)

Google needs a sign-in that belongs to your server. *Settings › Google* walks the
administrator through it step by step, in about 10 minutes, and shows the exact address to
register. Two things matter:

- Open the page through an **https address on a real domain name**, for example your
  Tailscale name ending in `.ts.net`. Google refuses bare names such as `myserver`, and
  addresses on your network such as `192.168.x.x`.
- **Publish** the app in Google's console. While it's in "Testing", Google ends access after
  7 days.

Then each reader presses **Connect Google**. Access is read-only, and **Disconnect** deletes
everything the paper collected from it.

## Puzzles (optional)

*Settings › AI › Puzzles* turns on the day's puzzles, every night: a mini (5 by 5) and a daily (15 by
15) crossword, a sudoku, Rectangles, Towers and Tracks. Monday's are the easiest and they get harder
through the week to Sunday (Saturday's and Sunday's crosswords are equally hard). The sudoku takes
turns between normal, killer, kropki and jigsaw.

There's also another puzzle each day, in an easy, a medium and a hard size: Light Up on Monday, then
Tents, Pattern, Map, Bridges, Untangle and Galaxies. Untangle is all dragging, so on Saturdays the
printed page and the e-reader have Light Up or Tents instead.

Every logic puzzle comes with its rules and an example. They ship with the app in
[`internal/logic/stock`](internal/logic/stock), and each has been checked against its rules. The
kropkis are the paper's own, made by [`cmd/makesudoku`](cmd/makesudoku); a weekend one can take some
"if this were a 4, that couldn't work". All the others were made with
[Simon Tatham's Portable Puzzle Collection](https://www.chiark.greenend.org.uk/~sgtatham/puzzles/);
see [`cmd/makelogic`](cmd/makelogic) and `cmd/makesudoku` to make more.

To print sudoku of your own first, put them in a file, a JSON object on each line, and set
`PAPER_SUDOKU_FILE` to its path (`.jsonl` or `.jsonl.gz`). Each has a `type` (`classic`, `killer`,
`kropki` or `jigsaw`), a `level` from 1 (Monday) to 7 (Sunday), `givens` and `solution` (81
characters, `.` for an empty square), a jigsaw's `regions` or a killer's `cages`, and the `credit`
and `link` shown with it. The paper checks at the
start that every solution follows the rules, but not that it's the only one. Ask first before using
someone else's puzzles.

The crosswords come from [Crosshare](https://crosshare.org/), a free site where people publish
crosswords. Crosshare rates each puzzle by how its solvers did, and the paper picks one from the
day's rating band: first the puzzles Crosshare's editors chose (its daily minis and featured
puzzles), then any other. It never prints one twice, and only puzzles it can show as they were
made: no rebus, circled or shaded squares. Each puzzle names its author and links to its page on
Crosshare. Crosshare's [terms](https://crosshare.org/tos) are for personal viewing, so keep the
puzzles to the people on your own server.

Your own AI model can also make them, on a night Crosshare has none or every night. The filled
grids ship with the app in [`internal/puzzle/grids`](internal/puzzle/grids);
[`cmd/makegrids`](cmd/makegrids) makes more. The model only writes the clues. Each clue is then
checked: the model has to solve it without seeing the answer, and review its facts and grammar. A
puzzle with a clue that fails isn't printed. Use the biggest model you can run for it, such as
`gemma4:26b`; it all happens after the papers are written, and a daily can take an hour. With a
[model-hub](https://github.com/shane-lockhoof07/model-hub) set up, the calls go through its queue.

Each reader solves them on their own. They can play in the browser, where the grid saves as you
type and buttons check it or show some of it, or on the e-reader page, which has them just before the full stories as plain forms (tap a
square, type, then Save or Check) that work on an old e-reader through its link. *Print them* on
the Puzzles page takes four sheets of Letter paper: the two crosswords, where long clues carry onto
the back; the sudoku; Rectangles, Towers and Tracks; and the day's three sizes. On an e-reader, the
logic puzzles other than the sudoku have pages of their own, where you tap a picture of the board.

## Workout Tracker (optional)

1. In Workout Tracker, open *Account › Connected apps* and create a token.
2. In *Settings › Sources › Workout Tracker*, enter the address of its feed port (8081) and the
   token. In the same Kubernetes cluster that is
   `http://api.workout-tracker.svc.cluster.local:8081`.

The server needs permission to call a private address: name the host in `OUTBOUND_ALLOW_HOSTS`,
and on Kubernetes add a NetworkPolicy on each side for port 8081. Today's sessions are printed as
planned; no AI model sees them.

## Inviting people

Nobody can sign up on their own, so the paper can be reached from the internet. An
administrator makes an invitation in *Settings › Users*: a link, shown once, that lets one
person choose their own username and password. It works once and for a week, and can be
withdrawn before it's used. Each person gets their own paper, sources and puzzle progress;
the AI settings, schedule and crosswords are shared.

## Old e-readers (optional)

An old e-reader's browser (a Nook or early Kobo, say) usually can't sign in here or use today's
HTTPS. For one, *Settings › Account › E-reader link* makes a private link that opens the
e-reader page and its EPUB, and nothing else. Anyone who has it can read the whole paper,
calendar and inbox included, so it is shown once; making a new one or turning it off stops the
old one at once.

The e-reader reaches it over plain HTTP, so your proxy has to pass `http://<server>/paper/r/`
through without redirecting to HTTPS, with `/paper/static/` for its style sheet, and nothing
else. Keep that address off the internet: serve
it on your home network only. On Kubernetes with Traefik, an Ingress like this one does it
(the address has no hostname, so the e-reader can use the server's IP address):

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: paper-reader-link
  namespace: paper
  annotations:
    traefik.ingress.kubernetes.io/router.entrypoints: web
spec:
  ingressClassName: traefik
  rules:
    - http:
        paths:
          - path: /paper/r/
            pathType: Prefix
            backend: { service: { name: paper, port: { name: http } } }
          - path: /paper/static/
            pathType: Prefix
            backend: { service: { name: paper, port: { name: http } } }
```

## Commands

```
paper [serve]          run the web app (and the nightly schedule)
paper nightly          gather everything and write everyone's paper now
paper collect          fetch every enabled source now
paper edition          make today's paper from what was collected
paper create-user      add a user from the terminal
paper snapshot         copy the database while the app runs (--dir DIRECTORY)
paper puzzles          make today's puzzles now, if they're turned on
paper puzzle-samples   write sample crosswords through model-hub and print them
paper new-master-key   print a key for PAPER_MASTER_KEYS
paper migrate          apply database migrations and exit
paper version          print the version
```

The few settings that can't be made in the browser are environment variables, listed at the
top of [`cmd/paper/main.go`](cmd/paper/main.go).

## Credits

The crosswords come from the constructors who publish them free on
[Crosshare](https://crosshare.org/). The AI's crossword grids are made from the
[Crossword Nexus Collaborative Word List](https://github.com/Crossword-Nexus/collaborative-word-list)
(MIT).

Inspired by [kobo-morning-paper](https://github.com/jstriblet/kobo-morning-paper), a morning
paper for e-ink built the same way: a home server that reads the news for you overnight.
