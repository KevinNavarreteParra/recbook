# recbook

Finds audiobooks I can borrow from my library that are like books I already
liked. It reads my reading history (what I finished, own, borrowed or gave
up on), crawls the library's OverDrive audiobook catalog, and matches the
two. The design is in [docs/spec.md](docs/spec.md); this repo builds it in
Go and DuckDB rather than the spec's Python and SQLite.

## How it fits together

```
exports (ReadingList, Libby, ...) ─► internal/sources/* ─┐
OverDrive Thunder API ─► internal/sources/overdrive ─────┴─► contract ─► DuckDB
                                                                           │
                       recbook build:  resolve (records → works)  ◄────────┘
                                       signals (dates, labels, tiers)
                                                   │
                       queries:        search, similar, backlog
```

- **The contract** ([internal/contract](internal/contract)) is the canonical
  data the app runs on. Every source is an adapter that produces it, and
  nothing downstream reads a raw export. Start reading here.
- **`build`** rebuilds every derived table from the contract tables. SQL does
  the data work. Each package keeps its `.sql` beside the Go that runs it,
  and Go does I/O and algorithms (union-find now; graph ranking and
  diversification later).

## Usage

Needs Go 1.27+ and a C compiler (the DuckDB driver uses cgo).

```sh
go run ./cmd/recbook demo                            # made-up data in data/demo.duckdb
go run ./cmd/recbook --db data/demo.duckdb backlog

go run ./cmd/recbook ingest readinglist  data/exports/readinglist.csv
go run ./cmd/recbook ingest libby        data/exports/libby-timeline.json
go run ./cmd/recbook ingest librarything data/exports/librarything.json
go run ./cmd/recbook crawl --library lasvegas        # the key in libbyapp.com/library/<key>; re-crawls fetch only new titles in full
go run ./cmd/recbook enrich                          # describe finished books no source describes
go run ./cmd/recbook build
go run ./cmd/recbook embed                           # on the GPU; the nightly job keeps it current
go run ./cmd/recbook neighbours                      # each book's nearest books, for the graph (minutes)
go run ./cmd/recbook tone                            # tag each book's tone with a hosted model (paid; see below)
go run ./cmd/recbook wiki                            # match books to Wikipedia and fetch their plots (see below)

go run ./cmd/recbook search cold war berlin --available-now
go run ./cmd/recbook similar --seed "tinker tailor" --seed "smiley's people" --max-wait 14
go run ./cmd/recbook similar --seed "tinker tailor" --view genre   # or content; default blend
go run ./cmd/recbook similar --seed "tinker tailor" --diversity 0.3 # range wider (MMR)
go run ./cmd/recbook backlog --available-now
go run ./cmd/recbook similar --seed "tinker tailor" --tone light,funny   # only books tagged both
go run ./cmd/recbook similar --classics --seed "brothers karamazov" --before 1900   # classics mode
go run ./cmd/recbook author le carre                 # more by them, and authors like them
go run ./cmd/recbook foryou --available-now          # from everything I've finished
go run ./cmd/recbook map --books                      # the neighbourhoods of what I've finished

go run ./cmd/recbook eval                            # how well it ranks books I finished
go run ./cmd/recbook suite                           # rerun the saved queries; what changed
```

Personal data lives in `data/` (gitignored). Hand corrections to matching go
in `data/match_overrides.csv`, and `build` lists matches worth checking in
`data/review/matches.csv`. There is no CI workflow: run `make check` before
pushing.

A book with no description can't be a seed. `enrich` looks up the ones I've
finished, own or want (finished first) in Google Books, then Open Library,
and saves what it finds as the shelf `enrich`; every answer is cached, so
each book is asked about once. Google Books usually refuses requests without
an API key, which can be given in `RECBOOK_GOOGLE_BOOKS_KEY`. Keep it as a
`pass://` reference in `.env` (see `.env.example`) and run through `prun`.
The nightly unit does that through `deploy/prun-or-run`, which runs the job
keyless if `.env` is missing or won't resolve.

Results are in the languages I listen in: English, unless `--lang` (or
`RECBOOK_LANGUAGES`) says `en,es`, say, or `any`. `build` offers each book
in the first of them the library has it in, and describes it in one of them
where any source does, so a book the library has only in Spanish still
finds English books like it. `search`, `similar`, `author` and the web app
show only recordings in those languages. The backlog shows every language,
since I chose its books myself.

## Measuring it

`recbook eval` holds out each finished book the library lends, as if I
hadn't read it, and asks where recommendations would rank it. It asks in
two ways: with every other finished book as a seed at once (*history*, a
"for you" list), and with the best single one of them (*one seed*, query
by example). Neither lets a similarity view choose the seeds, so views can
be compared fairly. Each view (content, genre, and their blend, weighted by
`--genre-weight`) is scored against books by authors I've finished, books
on the shelves I read most from, and chance, and every book's ranks go to
`data/review/loo.csv` for comparing runs. Run it before and after a change
to the ranking.

It then asks whether resemblance predicts finishing: each book I borrowed
is scored by how much it resembles the other books I finished, and an AUC
says how well that tells the borrows I finished from those I didn't. On my
history it hardly does (the graph's 0.53 is the best; content scores 0.47),
because a Libby loan that ran out is mostly a long book, not a dislike:
length alone scores 0.66.

`recbook suite` reruns a hand-kept list of queries (`data/queries.txt`),
checks each against what it should return ("top 20 has 14 subject
espionage"), and lists the books that entered or left its results since
the last run. The file's format is in [internal/suite](internal/suite).
`--file` runs another suite, such as `data/classics-queries.txt` for
classics mode, and compares it with its own last run.

The views are content (embedded descriptions) and genre (the library's
subjects, IDF-weighted). `similar` fuses one ranking per seed per view by
reciprocal rank, so their scores needn't share a scale; the default blend,
genre at 0.75 of content, is the weight `eval` liked best. `--diversity`
then reorders the top 100 by maximal marginal relevance, trading closeness
to the seeds for distance from what's already listed; `eval --diversity`
measures what that costs.

`author` ranks similar authors in the same two views: the mean of their
books' content vectors, and their subject profile, their books' genre
vectors summed. The two rankings are fused by reciprocal rank, subjects at
0.5 of content (`--subject-weight`). Of the ten authors nearest each author
I've read three or more described books by, 17.8% are others I've read,
against 14.2% by content alone and 1.7% by chance. It keeps Robert
Harris's nearest to novelists, where content alone mixes in historians of
Rome.

The graph view ([internal/graph](internal/graph)) joins works to their
authors, series, subjects and narrators, and to each book's 15 nearest
books in the content view, and ranks books by personalized PageRank: a
walk from the seed that keeps restarting there. Asked with one seed, it
ranks held-out books best of the views (hit@10 45% against the blend's
38%), and without the nearest-book edges it fell to 36% when last measured. But much of that
is more by the seed's author and series, and on the query suite it strays
(from The Trial to courtroom thrillers), so `similar` keeps the blend and
takes the graph only with `--view graph`. Finding the nearest-book edges
compares every book with every other, several minutes on every core, so
only the nightly job (or `recbook neighbours`) does it.

Tone tags ([internal/tone](internal/tone)) say how a book feels to listen
to: its pace (slow, fast), weight (light, heavy), demand (easy, demanding),
style (commercial, literary), humor (funny) and violence (nonviolent,
violent), and one to three moods (cozy, dark, eerie, ...). `recbook tone`
asks a language model, Qwen4-35B-A3B on Hugging Face's inference router,
about each work's title, author, subjects, length and description. Each
axis has three levels, and its score, from -1 to 1, is the probability of
the top level less that of the bottom one, from the alternatives the model
weighed as it wrote its answer. Asked for a label, a model leans on the
middle level; where its probability leans still tells a slow book from a
steady one. A score at least 0.5 from 0 earns the axis's term. Every result
shows its terms and moods (leaving out "commercial" and "nonviolent", which
most books are), and `--tone` on `search`, `similar`, `foryou` and
`backlog`, or the tone and mood choices in the web app, keep only books
tagged with them. Tags are cached by text like embeddings, so only new
descriptions are asked about. Tagging the whole catalog costs about $7,
paid with the Hugging Face token in `RECBOOK_HF_TOKEN` (see
`.env.example`), and took two hours at 16 requests at a time
(`--workers 16`). The tone view (`--view tone`) ranks books by how near
their scores are to the seed's. Asked with one seed, it puts 40% of
held-out books in the top 50, against the blend's 62%, and adding it to
the blend (`eval --tone-weight`, from 0.25 to 1) moved the top 10 by at
most five of 307 books while the median rank slipped from 20 to 24, so
it stays out of the default blend: tone is for filtering, not ranking.

Classics mode (`similar --classics`, or the classics box in the web app)
recommends only books with a Wikipedia article, and compares them by
their articles as well. `recbook wiki` ([internal/wiki](internal/wiki))
asks Wikidata, through the QLever SPARQL service, for every book with an
article on English Wikipedia (about 91,000), with their authors, other
titles and first publication year, and matches works to them by title
and author. It fetches each matched article (12,200 of them, fifty to a
request, about twelve minutes) and keeps its plot section, or failing
that a summary or contents section, or failing that its introduction:
7,600 works have a plot, 1,500 an overview and 2,200 only an
introduction. Those texts are embedded like descriptions and make the
plot view (`--view plot`), compared only with other plots. Classics
mode's universe is the 11,065 borrowable works with a text, and its
blend adds the plot view at 0.5 of content to the default blend.
`--before 1900` keeps books first published before then (Wikidata's
earliest publication date; the Republic is -379).

On a hand-made literature set (18 queries, such as Notes from
Underground and The Brothers Karamazov as seeds, with 149 books a
reader would expect, written down before any results were seen and
cut to the unread ones the library lends), classics mode puts 50 in the
top 20, against 21 for the content view over the whole catalog and 28
for the default blend. Most of that is the universe: content alone
among books with a text gets 37 and the default blend 44, and the plot
view adds the rest. Alone it gets 38: a plot summary says what happens,
so Animal Farm's nearest plots are Charlotte's Web and other farm
animals. `eval --classics` holds out the 203 finished books with a text;
asked with one seed, the blend puts 64.5% of them in the top 10 and the
blend with plots 66.0% (65.5% at weight 1). Added to the default blend
over the whole catalog, plots lift that from 38% to 47%, but all of the
gain is books with an article overtaking books without: none of the 104
held-out books without one rose and 29 fell. Two thirds of what I've
finished has an article, against a tenth of the catalog, so the plot
view stays out of the default blend.

`foryou` recommends from every book I've finished at once. Fusing four
hundred seeds by reciprocal rank rewards breadth: the top fills with
surveys that every seed lists somewhere, and forty-odd philosophy seeds
vote as one block (0.4% of held-out books in the top 50). Grouping the
seeds by taste and giving each group its share of places got 6.7%; one
walk of the graph from every finished book at once gets 10.1%, and its top
30 still spans two dozen shelves, so that's the list. `build` makes it,
and `foryou` and the web app read it with current availability.

## Web app

`recbook serve` runs a private web app on 127.0.0.1:8484. Its home page,
**Tonight**, is a sentence I can change ("Books I can borrow *now*, *any
length*, *any tone*"), then books like the one I finished last (or any
recent finish), then my backlog, each a short list with a link to the rest.
**Explore** maps the books I've finished into neighbourhoods of books that
read alike (`internal/atlas`), with each neighbourhood's finishes by year
and the nearest books I haven't read; a neighbourhood shows what's in it,
and a book shows its 15 nearest drawn round it, each a step on to the next.
Every book opens a panel: whether I can borrow it, Libby's link, the
tracker (listening, and finished / gave up / want under ⋯), why it might
suit me in its own facts (my tier, other books by its author I've
finished, the finished books it reads most like), its blurb, and its
nearest books, with a trail of the books I followed to get there. The
header searches the library; "more like this" with several seeds, "for
you", the whole backlog, author pages and my history of what I've started,
finished and given up on are pages of their own. It reads the copy of the database that `build`, `embed` and the nightly job
publish, and writes only `data/tracker.jsonl` and uploaded exports (below),
which the next build loads like any other source. `make web-install` runs
it as a sandboxed systemd user service. To reach it over Tailscale, run
`tailscale serve --bg --http=8484 http://127.0.0.1:8484` as the Tailscale
operator.

It also takes exports: `POST /inbox/<source>`, with the export as the body
and a `Recbook-Upload` header (any value; other sites' pages can't send
one). It checks the file, saves it to `data/inbox/<source>`, and the next
build loads it in place of that source's last export. My iPhone sends
Reading List's each night:

1. A shortcut with two actions: Reading List's **Export Data** (CSV), then
   **Get Contents of URL** to `http://<machine>.<tailnet>.ts.net:8484/inbox/readinglist`,
   method POST, header `Recbook-Upload: shortcut`, request body **File**:
   the export.
2. An automation that runs it daily at 01:30 (Automation → Time of Day →
   Run Immediately), so the 02:00 job loads it.
3. Tailscale on the phone with VPN On Demand, so it's connected then.

## Nightly job

`recbook nightly` re-crawls the catalog once a week, fetching every record
in full once a quarter (`--full-every`) so changed descriptions and series
reach titles already stored. On the other nights it refreshes availability
for the backlog alone (`refresh`: every recording of a book I own or want,
two requests for ~175 titles). It then
looks up descriptions for new books on my shelves (`enrich`), rebuilds,
matches new books to Wikipedia and fetches their articles (`wiki`, asking
Wikidata for the list of books once a quarter), embeds any new
descriptions and plots on the GPU, and, if `RECBOOK_HF_TOKEN` is set,
tags their tone (`tone`). A systemd user timer starts it at 02:00
(`make nightly-install`; units in `deploy/systemd`). It does nothing outside
02:00-06:00 and stops when the window closes. It won't start while the GPU
is busy and backs off if a game starts. Ollama runs only for the length of
the job, and whatever a night doesn't finish, the next night continues.
Logs: `journalctl --user -u recbook-nightly`.

By day, `recbook embed --cpu` embeds what a build left new, on the CPU at
the lowest priority. Ollama ignores `CUDA_VISIBLE_DEVICES`, so its server
runs in a bubblewrap sandbox with no GPU device files to open, on port
11435 rather than the usual 11434.

## Adding a source

Add a package under `internal/sources/` whose reader turns the export into
a `contract.Shelf`, and list it in `internal/sources/sources.go`. To skip
writing Go, have any script emit the JSONL form of the contract
(`internal/sources/jsonl`) and run `recbook ingest jsonl --as goodreads
file.jsonl`. Either way, the store rejects a shelf that breaks the contract
and lists every problem.

## Layout

| Package | Does |
|---|---|
| `contract` | canonical records and their validation |
| `sources/*` | adapters: `readinglist`, `libby`, `librarything`, `overdrive`, and `jsonl` |
| `store` | DuckDB schema, migrations, writes |
| `textkey` | title and author matching keys |
| `resolve` | matches records into works |
| `signals` | trusted dates, labels, provenance, signal tiers |
| `library` | the one recording of each work to offer, and its availability |
| `search` | keyword (BM25) search, and finding works by name |
| `recommend` | books like a set of seeds, from the content, genre, graph, tone and plot views; classics mode; the "for you" list |
| `authors` | who wrote what, each author's mean vector and subject profile, and author queries |
| `eval` | leave-one-out over finished books, against baselines; finish/give-up AUC |
| `suite` | the saved query suite: its file, checks and run-to-run changes |
| `backlog` | owned or wanted books the library can lend |
| `enrich` | descriptions from Google Books and Open Library for finished books |
| `polite` | the rate-limited, retrying HTTP client every online service is called through |
| `blurb`, `embed`, `ollama` | clean descriptions, embed them, run the local model |
| `tone`, `hf` | tone tags from a language model, and the Hugging Face router it runs on |
| `wiki` | books from Wikidata, matched to works, and the plots of their Wikipedia articles |
| `graph` | the graph view: works, authors, series, subjects, narrators and nearest books, walked by personalized PageRank |
| `nightly` | the night window and GPU guard |
| `atlas` | the map of what I've finished: neighbourhoods, their names and a layout to draw |
| `web` | the web app, its tracker and uploads |
| `demo` | synthetic data for tests and `recbook demo` |
| `cli` | one file per command |
