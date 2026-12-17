# locale-correlator

locale-correlator, from
[pipelinegen-plugins](../..) (`correlator/locale`),
tells [pipelinegen](https://github.com/sideways-works/pipelinegen)
which keys of the message catalogs each test looked up: every probe
i18next's resource store was asked for, misses included, in each language
it tried, and every lookup a Go program's catalog code made. It answers
them as [locale-sbom](../../sbom/locale)'s
units, so a change to one key runs the tests that rendered it.

Like every plugin, it is a pure program that reads the files the
recorders left behind and answers in JSON. The recorders themselves run
inside the tests.

```mermaid
flowchart LR
  app["app's i18next (hook behind a build flag)"] -- probes --> pw["Playwright fixture"]
  vt["test's i18next"] -- probes --> vs["vitest setup file"]
  go["Go lookups (build-tagged gorecord)"] -- lines --> dir["slice's coverage directory / stack log"]
  pw --> dir
  vs --> dir
  dir -- "collect, observe" --> lc["locale-correlator"]
  lc -- "touched: locale:..." --> core["pipelinegen"]
```

## What a recording holds

| Record | Unit it binds |
|---|---|
| a lookup of a key in a language and namespace, hit or miss | `locale:<catalog>#<lang>/<ns>:<key>`, which may not exist yet; with `languages: any`, `locale:<catalog>#*/<ns>:<key>` |
| a lookup that returned an object (`returnObjects`, a whole Go template) | the object's unit, whose digest covers everything below it |
| a check that a namespace or a language is there | `locale:<catalog>#<lang>/<ns>`, `locale:<catalog>#<lang>` |
| the recorder running for a catalog | `locale:<catalog>`, the catalog's own unit; with `languages: any` also `locale:<catalog>#*`, the anchor locale-sbom gives the catalog with `units: any-only` |
| a module of the app running (a build with `localeModules()`) | `locale:<catalog>#*/<ns>:<key>` for each key its code names, for each catalog its page loaded |

i18next asks its store for every form it tries, in order, until one holds
a value: `key_male_one`, `key_male`, `key_one`, `key_zero`, `key`, in each
language of the fallback chain and each namespace of `fallbackNS`, and
again for every `$t(...)` it nests. The recorder names each of those
probes by the key the code asked for (`key`), in the language and
namespace of the probe. The form depends on the count or the context at
run time, so a test that ran at a count of 1 can render the `_other` form
on another run. locale-sbom's unit of a key covers all its forms. A miss
is an id that a later commit may add, and adding it selects the slice,
since the miss would then hit. Keys built at run time
(`` t(`countries.${c}`) ``) are recorded as the concrete keys they were.

A recording holds only the branches a run took. A clock, a random number
or a count can pick another branch on another run, and that branch renders
other keys. So a recording build also names each module of the app as it
runs, and each key a running module names in its code binds the slice too:

- a quoted text shaped like a key that one of the page's catalogs holds, in
  each namespace that holds it, or in the namespace it names (`ns:key`);
- a key a lookup takes (`t("...")`, `exists("...")`, `i18nKey="..."`) that
  no catalog holds yet, in every namespace, so the catalog adding it
  selects the slice;
- for a key built from a fixed start (`` `status.${s}` ``, `"status." + s`),
  the object the start names (`status`), whose unit covers every key below
  it;
- for a key a lookup builds with no fixed object (`` t(`${doc}.title`) ``),
  the whole namespace.

These are always the units in every language. Text that only looks like a
key binds a unit that can't change the page, so it can only add slices.

The catalog's own unit says that a recorder ran for the catalog in this
slice, and locale-sbom names it as the anchor of each claim of the
catalog's files. pipelinegen replaces a slice's paths to a changed
catalog file (a label naming it, a filegroup or other rule holding it,
`extra_deps`, an owner's `data`) with the keys the slice recorded, but
only when the slice's list holds this unit. A slice whose processes loaded
the catalog without a recorder holds none and keeps its paths.

## Which tests see a change

| Change to a catalog | Slices that run |
|---|---|
| layout, key order, escapes, a trailing newline | none |
| a value changed | the slices that looked the key up in that language, a fallback through it included, at any count or context; with `languages: any`, in any language |
| a key added that nothing looks up | none |
| a key added where a recorded probe missed it | those slices: the miss now hits |
| a key removed | the slices that looked it up |
| a plural or context form added, removed or changed | every slice that looked up the key the form belongs to, at whatever count or context it ran |
| a whole language added or removed | the slices that ran in it or fell back through it; with `languages: any`, every slice that looked up one of its keys |
| a key that a module's code names changed | the slices that ran the module, whichever branch they took |

`TestWhichTestsSeeAChange` holds a test per row, with the probes i18next
26.4.3 makes for each (`TestRowProbesAreI18nexts` checks them against a
real run), and `TestWhichTestsSeeAChangeInAnyLanguage` the rows for
`languages: any`. The module rows are in `observe`'s
`TestTheKeysAModuleNamesBindTheSlice` and
`TestALookupsKeyBindsBeforeACatalogHasIt`. pipelinegen itself also planned the rows that a key's absence
decides, with `affected` on a small repository whose slices reach the
catalog only through their recording. A key added where a probe missed
selected that slice alone, a key added that nothing reads selected none,
a reformatted file selected none, and a changed English value selected
the slice that fell back to it.

## The recorders

### Go: gorecord

`github.com/sideways-works/pipelinegen-plugins/correlator/locale/gorecord`
is a module of its own inside this plugin's directory, with the standard
library only. It is released with the plugin, under the same version and
the tag `correlator/locale/gorecord/vX.Y.Z` on the same commit. Product
code calls it from a file that only recording builds compile, behind a
build tag, and routes every read of its catalogs through one function
per kind of read, each recording under a constant the release file sets
to false, so the compiler drops the blocks:

```go
//go:build pipelinegen_cover

package mail

import "github.com/sideways-works/pipelinegen-plugins/correlator/locale/gorecord"

const catalogDir = "backend/internal/mail/locales"
const recording = true

func init()                  { gorecord.Load(catalogDir) }
func probe(lang, key string) { gorecord.Key(catalogDir, lang, "", key) }
```

```go
//go:build !pipelinegen_cover

package mail

const recording = false

func probe(string, string) {}
```

The pair of build-tagged files leaves one file of the product package out
of every build. go-correlator up to v0.1.8-rc.3 then binds the whole
package from its group, so any change to any of its declarations selects
every slice whose binary links it. A copy of an adopter's mail package
showed this: a change to one function's body selected a test that never
ran it, through the package's group. Use the pair with a go-correlator
release that binds only a left-out file's own declarations from the
group.

The other shape puts the tagged pair inside gorecord, and the product
calls it under `if gorecord.Enabled`. That leaves no file of the product
package out, and inlining removes the calls (a release binary held no
symbol of it). The release binary's module graph then lists gorecord,
though (`go version -m`, `go list -deps`), and a check that refuses hook
modules in a release would flag that.

Call `Load` where the catalog is loaded, at start: a stack's log needs its
header before the first slice. With `PIPELINEGEN_LOCALE_KEYS_DIR` naming
a slice's coverage directory, the process writes one file of its own there,
each record once. With `PIPELINEGEN_LOCALE_KEYS_LOG` naming a file the
stack shares, each process appends every lookup, and `collect` cuts the log
per slice (the plugin's config `log`). Each record is one write of a whole
line before the call returns.

It was tested in a copy of an adopter's tree, through a `replace` to a
local copy. A release binary links none of it: `go tool nm <binary> | grep
-c gorecord` gave 0 for a binary built without the tag and 13 with it, and
`go version -m` lists the module only for the latter.

### JavaScript

`locale-correlator recorder <dir>` writes four files the binary carries,
so a release stays one file: `core.mjs` (wraps a resource store and a
translator), `vitest-setup.mjs`, `playwright.mjs` and `vite-plugin.mjs`.
The JavaScript recorders write records of version 2, which name a key
without its forms; this release reads no older browser or vitest
recording (it can't tell). They import nothing but Node's own
modules and, for vitest, the `i18next` and `vitest` the tests use.

The app names its catalog in one line, which production builds compile
out:

```ts
if (import.meta.env.VITE_PIPELINEGEN_LOCALES)
  (globalThis as { __pipelinegenLocales?: (i: typeof i18n, catalog: string) => void })
    .__pipelinegenLocales?.(i18n, "apps/web/src/locales");
```

Put it before `init`: the hook wraps the store `init` assigns. It assumes
the app adds each file `<catalog>/<lang>/<ns>.json` as its language and
namespace, as an app that loads the files by their names does. A file
transformed before it is added (a language's prefixes marked) still keeps
its keys, and the keys are what count.

A production build must hold neither the function's name nor the flag's.
This check fails a build that does; run it over each app's built assets:

```sh
found=$(grep -rlE '__pipelinegenLocales|VITE_PIPELINEGEN_LOCALES' apps/*/dist || true)
[ -z "$found" ] || { echo "a production build holds the locale recorder's hook: $found" >&2; exit 1; }
```

Tested with Vite 8.3.4 on `testdata/vite` (`check-build.sh`): the build
without the flag passed, and the one with `VITE_PIPELINEGEN_LOCALES=1`
failed, naming its chunk.

The recording build also takes `localeModules()` from `vite-plugin.mjs`,
which names each module of the tree as it runs. It adds one line after the
module's code, so no position moves and the build's source maps, which
other correlators read, stay as they are (`check-map.mjs` checks that a
lookup still maps to its line):

```ts
import { localeModules } from "./recorder/vite-plugin.mjs";

plugins: [react(), ...(process.env.VITE_PIPELINEGEN_LOCALES ? [localeModules({ root: repoRoot })] : [])],
```

A build without it records lookups alone, and its slices miss the keys of
branches they didn't take.

Playwright: wrap the repository's `test` and give the fixture the apps'
origins:

```ts
const test = withLocaleKeys(base, { out: process.env.E2E_LOCALE_OUT, root: process.cwd(), expect: ["^http://127\\.0\\.0\\.1:7151/"] });
```

The init script defines the hook in every page before the app's code runs,
and sends each new record to the test process as it happens, so a
navigation loses nothing. The fixture records every context of the
browser, the test's own and those a test opens itself with
`browser.newContext()`. After each test, whether it used the test's own
context or not, it makes a round trip through each open page of every such
context, so the records those pages sent arrive before it writes one file
into `<out>/<spec file>/`, and none count to the next test. When a top-level document or frame whose address
matches `expect` hasn't called the hook by its load event, the app was
built without the flag, and the spec can't tell.

vitest: `setupFiles: ["<dir>/vitest-setup.mjs"]`, recording when
`PIPELINEGEN_LOCALE_KEYS_OUT` names the coverage directory. It wraps the
store class of each copy of i18next the tests import, so a test's own
instance needs no change. A bundle is named by the catalog file whose
content it is (a test that imports `locales/en/home.json` and hands it to
i18next looks up keys of that file). A build step may change a catalog's
values as it imports it (soft hyphens put into long words). A bundle with
exactly one file's keys is that file's, and so is a bundle with the keys
of several files when its own language and namespace name one of them.
When a bundle matches no file but shares keys with one (a copy with a key
added, two files merged), the test file can't tell. A probe in a language
the test loaded no bundle for binds nothing, since no catalog file can
change what it renders.

## Can't tell (exit 3)

Each reason is said once, on stderr, and the slice binds everything until
it is recorded again:

- a slice part with no file of the recorders or of `collect`;
- a file without the recorder's header, of another version, or cut short
  (no whole last line; a JavaScript file without its end line);
- a page that loaded the app without the hook;
- a module a recording names that the tree lacks, or one outside it;
- a vitest bundle that matches no catalog file but shares keys with one;
- a record naming a catalog that holds no file the plugin claims, or one
  outside the tree;
- in locale-sbom, a catalog file that isn't JSON.

A line that isn't JSON exits 1: the slice errors and its list stays.

A slice whose processes looked nothing up answers an empty list, with
`collect`'s file as the evidence that it ended while recording. Under the
catalog-unit rule above that is safe: such a slice holds no catalog unit
and keeps every path to the catalog. The same holds for a stack whose log
holds no recorder's header at the setup's end (a build without the tag or
without the variable): `collect` says so once on stderr, and its slices
narrow nothing of what the stack looked up.

## What it never sees

- text a test takes from a catalog other than through a recorded lookup:
  a test that parses the file (`os.ReadFile`, `readFileSync`), ranges over
  the map the catalog was loaded into, or inspects an imported catalog
  object. Such a slice needs a declaration that keeps its path to the file;
- a second copy of i18next (another version under `node_modules`) in a
  vitest run: its stores aren't wrapped;
- `store.data` read directly, and `getDataByLanguage`'s bundles, which are
  recorded only as each namespace being there;
- a process of a stack built without the recorder while another process
  of it records: the catalog's unit is there, and the unrecorded process's
  lookups are not. Build every process of a stack the same way.

## Setting it up

```yaml
plugins:
  - repository: https://github.com/sideways-works/pipelinegen-plugins
    with:
      - name: locale
        kind: sbom
        path: sbom/locale
        release: {version: v0.6.0, sums: …}
        config: {units: any-only}   # with locale-uses' languages: any only
      - name: locale-uses
        kind: correlator
        path: correlator/locale
        release: {version: v0.6.0, sums: …}
        config:
          log: locale-keys.log   # a stack's shared log, if it has one
          languages: any         # a change in any language selects the slices that looked the key up
```

With `languages: any`, locale-sbom may leave out the keys in one language
(`units: any-only`). It then anchors the catalog's files on
`locale:<catalog>#*`, which only this setting records, so a locale-correlator
without it never stands for those files: its slices keep them whole.

List `locale-uses` in the `correlators` of every recorded suite whose tests
render catalog text.

## Calls

`detect` claims the same files as locale-sbom, so `observe` gets them in
`claimed` and checks the catalogs a recording names. At the setup's end
and at each slice's end, `collect` moves the recorders' files
(`locale-keys.*.jsonl`) from the slice's coverage directory into its own
and adds its own file. A slice's later parts write into the slice's one
directory as the first did, and `collect` takes from there into the
directory the core names for each part. With `log`, and only in a suite
that runs a stack, `slice-start` marks the log's end and `slice-end` cuts
what came since, whole lines only. A suite without a stack never reads
the log, so one entry serves both kinds of suite. `observe` reads the
setup's directory and the slice's parts, numbered parts included.

## Developing

`bazel run //correlator/locale:test` runs the tests and `bazel run
//correlator/locale:lint` the lint, with the Go, golangci-lint and Node
the repository pins in `MODULE.bazel`
([CONTRIBUTING](../../CONTRIBUTING.md)). `:test` and `:lint` also run in
`gorecord/`, a module of its own that a repository's Go code links in
its recording builds, so `./...` stops at it.

The JavaScript recorders' tests need a `node_modules` with i18next 26,
vitest 4 and @playwright/test 1.63, and one of them a headless Chromium.
Without `LOCALE_NODE_MODULES` those tests are skipped, and without
`LOCALE_BROWSER=1` the one that starts a browser is, so run them before
a change to the recorders:

```sh
LOCALE_NODE_MODULES=<node_modules> go test ./cmd/locale-correlator
LOCALE_BROWSER=1 LOCALE_NODE_MODULES=<node_modules> go test ./cmd/locale-correlator -run Playwright
```

pipelinegen's conformance kit calls the locale-correlator you built the
way pipelinegen does, on the fixture tree in `testdata/kit`, in both
record modes (a slice's own files, and a stack with a shared log).
`PIPELINEGEN=<pipelinegen> go test ./cmd/locale-correlator -run TestKit`
runs the same kit from the tests, which skip it when `PIPELINEGEN` names
no binary. The commands below run it from this directory with the
pipelinegen that `tools/go.mod` pins:

```sh
go build -trimpath -o locale-correlator ./cmd/locale-correlator
go -C ../../tools tool pipelinegen plugin test "$PWD/locale-correlator" --tree "$PWD/testdata/kit"
```

`bazel run //correlator/locale:release` releases it from a tag
`correlator/locale/vX.Y.Z` on `main`, as
[CONTRIBUTING](../../CONTRIBUTING.md#releases) describes: static
`locale-correlator-linux-amd64`, `-linux-arm64`, `-darwin-amd64` and
`-darwin-arm64`, `plugin.json` (its own `describe` answer), `LICENSE`,
`NOTICE` and `SHA256SUMS`. The `gorecord` module is released with it
under the same version, tagged `correlator/locale/gorecord/vX.Y.Z` on
the same commit. Its first release here is `v0.4.0`
([RELEASING](../../RELEASING.md)), and a published release never
changes.

A change to what locale-correlator records comes with its docs, so this
README describes locale-correlator as it is on `main`.

### How it was tested

- unit tests for every rule: Go records, file records, setup apart, an
  empty recording, each can't-tell path, an unreadable line, parts adding
  up, a symlinked part, a recording against a foreign tree; `collect`
  moving only its files, taking a later part's files from the slice's
  directory, cutting a stack's log per slice (a key a former slice looked
  up appears again), never cutting it for a suite without a stack, a stack
  without the recorder, whole lines only; gorecord's directory and log
  modes;
- the table above, row by row, and those probes against i18next 26.4.3;
- the vitest setup on `testdata/js` with i18next 26.4.3 and vitest 4.1.11:
  fallback, plural, context, nesting, `returnObjects`, a miss, and a test
  of its own texts recording nothing;
- the Playwright fixture with @playwright/test 1.63.0 and one headless
  Chromium, routed pages, no server: the German page's probes with English
  fallback across two navigations, and a page built without the flag,
  whose spec can't tell;
- the conformance kit on `testdata/kit` with pipelinegen built from main,
  both record modes (a slice's own files, and a stack with a shared log);
- a golden `observe` answer and a determinism test;
- the keys modules name: literal keys, a branch a clock or a random number
  picks, a key a lookup takes before a catalog has it, a fixed start, a key
  built from nothing fixed, a key with its namespace, a module the tree
  lacks;
- the Playwright fixture with a spec that opens its own context and leaves
  it open, and the spec after it, which holds none of its lookups;
- the Vite plugin on `testdata/vite`: the recording build names its module,
  and a lookup in it still maps to its line (a plugin that put the line
  first failed that check).

On a copy of an adopter's tree (its Go mail package, 24 test files once
the lookups are routed through four functions, a guard test added and the
recorder in; every rendered mail byte for byte the same before and after,
with and without the tag, 27,874 renders compared), all through
pipelinegen built from main:

- `record` and `affected`, with go-sbom v0.1.3-rc.2 and go-correlator
  v0.1.8-rc.3 beside this pair: the lists hold each slice's keys (112 for
  the booking mails, only the catalog's unit for a test that renders
  none). Three real catalog commits still select 24 of 24 mail slices,
  with and without this pair: today's core reaches every slice through the
  embedding variable's digest, and `why` shows that path
  (`mail.catalogs ... which changed`) for a slice whose keys didn't change,
  and the changed keys for one whose did;
- with the catalog-unit rule applied by hand to the same recordings, the
  last 40 mail catalog commits select 8 to 15 of 24 (12 for 29 of them).
  The 12 are test files that read whole languages (catalog lint tests),
  which can observe any change in them. This part needs the core rule;
- the cost in the planner, the adopter's three catalogs (130,682 units)
  in the tree: a warm plan took 26.6 to 35 s against 19.6 to 21 s without
  the pair, on a machine at a load of about 50, and the planner's peak
  memory rose from 31 to 125 MB to 486 to 701 MB. The local store of the
  29 slices' lists grew from 332 KB to 668 KB (one slice that renders
  every preview holds 19,216 keys). The plugin's answers are 39 MB of the
  core's 40 MB answer cache, uncompressed; each commit that changes a
  catalog file adds that file's answer anew (about 2 MB for a web
  namespace of one language);
- the web app's vitest files and browser specs were not run there: the
  install needs a registry credential.
