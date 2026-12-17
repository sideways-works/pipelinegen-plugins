# locale-sbom

locale-sbom, from
[pipelinegen-plugins](../..) (`sbom/locale`),
tells [pipelinegen](https://github.com/sideways-works/pipelinegen)
what the message catalogs of a repository hold: the JSON files an i18next
app or a Go lookup takes its texts from. It lists each key of each
namespace in each language as a unit whose digest is the key's meaning.
With [locale-correlator](../../correlator/locale),
which records the keys each test looked up, a change to one key runs the
tests that rendered that key. Without them, every test whose Bazel target
names a catalog runs.

It only reads files and answers in JSON: it starts no process and opens no
connection.

```mermaid
flowchart LR
  tree["catalog files"] -- "detect, units" --> sbom["locale-sbom"]
  sbom -- "locale:&lt;catalog&gt;#&lt;lang&gt;/&lt;ns&gt;:&lt;key&gt;" --> core["pipelinegen planning"]
  run["tests with a recorder"] -- "the keys they looked up" --> lc["locale-correlator"]
  lc -- "touched: locale:..." --> core
  core -- "a changed key runs the tests that rendered it" --> ci["the pipeline"]
```

## What a catalog is

A directory with one file per language (`<catalog>/<lang>.json`) or one
directory per language with one file per namespace
(`<catalog>/<lang>/<ns>.json`). `<lang>` is a language tag whose language
is a two-letter ISO 639-1 code (`de`, `pt-BR`, `zh_Hant`, `es-419`) or one
of a short list of three-letter ones (`fil`, `yue`, ...). The catalog, or a
directory above it, is named `locales`, `locale`, `i18n`, `lang`, `langs`
or `translations`. Those names are the candidates; a plugin entry's
`include` adds others, and `exclude` takes some out.

A candidate is claimed when its content is a JSON object whose values are
strings, objects and arrays of them. JSON of another shape (a number, a
boolean, `null`, a list at the top) is not a catalog and stays unclaimed.
A file laid out like a catalog that isn't JSON at all is still claimed,
and its units can't tell (see below).

Never claimed: a path outside the tree, under `.git`, `node_modules`,
`dist` or `bazel-*`; anything that looks like a secret (`.env*`, keys and
certificates, names holding "secret", "token" or "password", anything in a
directory named `secret`, `secrets`, `credentials`, `.ssh`, `.aws` and
their kin); a symlink. Each claim has the role `catalog`,
`by_units: locale-keys` and the anchor `locale:<catalog>`, the catalog's
own unit.

With the anchor, pipelinegen can narrow a catalog that a test reaches
inside a filegroup or another rule (an app's files, its shell), as well as
one reached through a label naming the file. locale-correlator puts the
catalog's unit in a slice's list whenever its recorder ran for that
catalog. For a slice whose list holds it, the core replaces every path to
a changed file of the catalog with the keys the slice looked up there. A
slice without it keeps every path, because nothing recorded what it read.

## The ids

| Id | What it is | Its digest changes |
|---|---|---|
| `locale:<catalog>` | the catalog itself; a recording that holds it says a recorder ran for this catalog | never (it goes when the catalog does) |
| `locale:<catalog>#*` | with `units: any-only` only: the catalog's anchor, which a recorder naming lookups in every language adds | never |
| `locale:<catalog>#<lang>` | the language being there | never (it comes and goes with the language) |
| `locale:<catalog>#<lang>/<ns>` | the namespace file being there | never (it comes and goes with the file) |
| `locale:<catalog>#<lang>/<ns>:<key>` | one key in one language, with its plural and context forms | when the decoded value of the key or of any of its forms changes, or a form comes or goes |
| `locale:<catalog>#*/<ns>:<key>` | one key in every language at once, with its forms | when the key or a form changes in any language, or comes or goes in one |

`<ns>` is `-` for the one-file-per-language layout. `<key>` is the key's
path joined by dots, as i18next spells a key (`cart.items_one`,
`booking.lines.0`). A key that holds an object or an array is a unit too,
and its digest covers everything below it. A lookup with `returnObjects`,
or a Go lookup that takes a whole template, binds it. The empty key
(`...#de/home:`) is the whole namespace. A flat key `"a.b"` and a nested
`a.b` are one unit, since i18next finds either for `a.b`.

A key's forms are the keys beside it that add an underscore and more to
its last part, as i18next names plural and context forms:
`card.inMinutes_one` and `card.inMinutes_other` are forms of
`card.inMinutes`, and `friend_male_one` is a form of `friend_male` and of
`friend`. A base is a unit even when only its forms hold values, since a
lookup names the base and the count or the context picks the form when the
test runs: a recording at one count must still see a change to the form
another count would show. A key whose own name holds an underscore
(`in_store`) is also taken as a form of the part before it (`in`), which
only makes that part's unit change more often.

The unit in every language (`#*`) is for a correlator that binds a lookup
to the key wherever it is translated, whatever language the test ran in.
It exists while any language has the key or a form of it.

A digest is the key's meaning: the decoded values, written one way. Key
order, indentation, a trailing newline, an escape instead of the literal
character it stands for (`é` and `é`) and moving a key within the file
change no digest. Any change to a value does, even a space, since a test
may compare it.

## What each change does

| Change | Units | Which tests can observe it (with locale-correlator) |
|---|---|---|
| layout, key order, escapes | none | none |
| a value changed | that key, the base it is a form of, its parents, the whole namespace, each also in every language | the tests that looked up the key or its base in that language, a fallback included; with `languages: any`, in any language |
| a key added that nothing looks up | the new key, its parents | none; and every test whose recorded probe missed that key, since a miss that now hits changes what it renders |
| a key removed | the key goes | the tests that looked it up |
| a plural or context form added or removed (`_one`, `_male`) | the form comes or goes, and its base changes | the tests that looked up the base |
| a whole language added or removed | the language, its namespaces and keys; every key it has in every language | the tests that ran in it or fell back through it; with `languages: any`, every test that looked up one of its keys |

Each row has a test: `TestWhatEachChangeDoesToTheUnits` here for the
units, `TestWhichTestsSeeAChange` in locale-correlator for the tests.

## What it can't tell

When a claimed file isn't JSON, `units` exits 3 for the call and names the
file on stderr, and every file asked about binds as a whole to the slices
that could reach it.

Nothing records the following, so the units can't carry it:

- text a test reads from a catalog other than through a recorded lookup:
  a test that parses the file (`os.ReadFile`, `readFileSync`) or ranges over
  the map the catalog was loaded into. Such a reader needs a declaration
  that keeps its path to the file (see the correlator's README);
- a catalog loaded by a process without a recorder: it holds no catalog
  unit, so its paths to the file stay as they are, which is wide and safe.

## Scale

Measured on a repository with three catalogs (12 languages of 4 web
namespaces, 2 console languages, 12 mail languages), 52 files, 6.8 MB:
170,101 units (150,865 in one language each and 19,236 in every
language), a 39.4 MB answer, in under a second. A digest is 128 bits and
key units carry no label. The core's cache keys each file's set by its
blob, and a namespace's units in every language by the blobs of its files
in each language, so a plan asks again only about the files that changed
and the namespaces they hold.

Sets that read the same files are answered as one set: a namespace that
only one language has, or a catalog with one file per language, whose
namespace in every language reads the same files as the catalog's own
set. The core keys a set by its inputs alone, so two sets with the same
inputs would take one place in its cache.

The measurements below are from before the units in every language and the
forms, at 130,682 units; that is about six times the 20,000 units the core
assumes. In
pipelinegen's planner on that tree, beside go-sbom and go-correlator for
one Go package, a warm plan took 26.6 to 35 s, against 19.6 to 21 s
without this pair. The planner's peak memory rose from 31 to 125 MB to
486 to 701 MB (on a loaded machine; see locale-correlator's README). The
answers take 39 MB uncompressed in the core's answer cache. A commit that
changes a catalog file adds that file's answer anew, about 2 MB for a web
namespace of one language, so the weekly cache ref grows by that much per
changed file until the core compresses its entries.

## Keys in every language only

With `units: any-only` in the plugin's config, a key is a unit in every
language only (`locale:<catalog>#*/<ns>:<key>`); the units of a key in one
language are left out. That suits locale-correlator with `languages: any`,
which names every lookup in every language and never a key in one
language, and it takes most of the units away: on the repository measured
below, 150,865 of 170,101.

The pair has to agree. A recorder that names lookups per language would
name units that don't exist, which bind nothing, and its slices would miss
every change. So with `units: any-only` the catalog's files are anchored on
`locale:<catalog>#*`, a unit that only locale-correlator with
`languages: any` puts in a recording. A slice recorded any other way holds
no anchor and keeps every path to the files whole. Any other value of
`units` fails the call.

## Setting it up

```yaml
plugins:
  - repository: https://github.com/sideways-works/pipelinegen-plugins
    with:
      - name: locale
        kind: sbom
        path: sbom/locale
        release: {version: v0.4.0, sums: …}
      - name: locale-uses
        kind: correlator
        path: correlator/locale
        release: {version: v0.4.0, sums: …}
```

## Narrowing

`locale-keys`, off from level 3. A slice that depends on a catalog file
depends instead on the keys it was seen to look up in each language,
misses included. The narrowing misses text a test takes from the file
other than through a recorded lookup.

## Calls

`detect` claims as above, per file. `units` answers per set. There is one
set per catalog file (the namespace being there and every key), and one
per catalog whose inputs are all its files (the catalog and its
languages), so adding or removing a file asks again about the catalog's
set. An answer of more than 2,000 units goes into `sets.jsonl` in the work
directory.

## Developing

`bazel run //sbom/locale:test` runs the tests and `bazel run
//sbom/locale:lint` the lint, with the Go, golangci-lint and Node the
repository pins in `MODULE.bazel`
([CONTRIBUTING](../../CONTRIBUTING.md)). The tests use the catalogs in
`testdata` and no network. They cover every rule above: layouts and
language tags, ids and groups, digests by meaning (layout, order,
escapes), a changed value changing only its key and its parents, flat
and nested keys, the shapes that are no catalog, paths outside the tree,
secrets and symlinks. A golden test checks the `units` answer and a
determinism test its bytes. `TestWhatEachChangeDoesToTheUnits` takes one
kind of change at a time, and other tests check that an answer about one
path agrees with the whole tree's, that a deleted file answers an empty
set, that an unreadable catalog exits 3 and that a large answer goes
into a file. The plugin was also tried on a copy of an adopter's tree,
as measured under Scale.

pipelinegen's conformance kit calls the locale-sbom you built the way
pipelinegen does, on the fixture tree in `testdata/kit`, cache checks
included. `PIPELINEGEN=<pipelinegen> go test ./cmd/locale-sbom -run
TestKit` runs the same kit from the tests, which skip it when
`PIPELINEGEN` names no binary. The commands below run it from this
directory with the pipelinegen that `tools/go.mod` pins. The go on your
`PATH` must be at least as new as `go.mod` asks.

```sh
go build -trimpath -o locale-sbom ./cmd/locale-sbom
go -C ../../tools tool pipelinegen plugin test "$PWD/locale-sbom" --tree "$PWD/testdata/kit"
```

locale-correlator names the units locale-sbom lists, so a change to an
id's form is a change to both plugins.

`bazel run //sbom/locale:release` releases it from a tag
`sbom/locale/vX.Y.Z` on `main`, as
[CONTRIBUTING](../../CONTRIBUTING.md#releases) describes: static
`locale-sbom-linux-amd64`, `-linux-arm64`, `-darwin-amd64` and
`-darwin-arm64`, `plugin.json` (its own `describe` answer), `LICENSE`,
`NOTICE` and `SHA256SUMS`. Its first release here is `v0.4.0`
([RELEASING](../../RELEASING.md)), and a published release never
changes.

A change to what locale-sbom lists comes with its docs, so this README
describes locale-sbom as it is on `main`.
