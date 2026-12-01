# piperun-runner

piperun-runner is the runner plugin for
[pipelinegen](https://github.com/sideways-works/pipelinegen), which runs
only the test slices a change can break. It turns the runs and suites of a
repository's `pipelinegen.yaml` into that repository's `piperun.yaml`
(format 2), one pipeline per run. `pipelinegen pipeline` calls it.

Each pipeline builds the repository's CI program once and runs every suite
through it, in as many batches as the suite's `parallel`. The program
deals the suite's slices into the batches and runs each batch's share, so
the file never names a slice.

```mermaid
flowchart LR
  config["pipelinegen.yaml<br/>runs, suites, the runner's config"] --> core[pipelinegen]
  core -- "spec" --> runner[piperun-runner]
  include["the include fragment"] --> runner
  runner -- "piperun.yaml" --> ci[piperun]
  ci -- "ci batch &lt;suite&gt; --of N --index I" --> program["the CI program"]
```

## What it writes

For each run, a pipeline with one trigger and these jobs, each starting
`on` the trigger:

| Job | What it runs |
|---|---|
| `ci-build` | The CI program's Bazel target, built with the pinned Bazelisk in a cache of its own (`ci-bazel`), and handed on as the output `ci` (the directory `ci-bin`) |
| `<suite>` | `after: [ci-build]`, with `ci-build/ci` as its input `ci-bin`: a `matrix` of the suite's batches, `batch: ["1", ..., "N"]` for its `parallel` N (4 unless set; no matrix for one). Each batch's one step runs `./ci-bin/ci batch "$SUITE" /ci --of "$BATCHES" --index "${PIPERUN_MATRIX_BATCH:-1}"` |

A suite's job is named after the suite, so a job of the include file
waits for a suite as `after: [<suite>]`. Each piperun step is a container
of its own, with only the work directory and the caches kept between
steps, so a batch prepares and runs its slices in one step. Its
environment is the run's params for the suite, `SUITE` and `BATCHES`, and
its secrets are the suite's prepare and batch secrets. It mounts the cache
of its image, `ci-<image>`, at `/ci/cache`, the CI program's task
directory being `/ci`; `{cache}` in a param is that cache. Every cache
stays on the worker that filled it (`shared: false`) rather than going to
the blob store.

A suite that is `privileged` in `pipelinegen.yaml` runs containers of its
own, so its step is `nested: true`, never privileged; a suite the config's
`devices` names opens those devices, such as `/dev/kvm`.

Triggers follow the run's: a branch is a `git` trigger named `push`, and a
continuous run adds `mode: continuous`; a timer is a `cron` trigger named
after the run, at its start with its stop as the window (piperun builds a
commit only once, so an unchanged commit isn't run again); a manual run is
`manual`. Every job has a time limit: a suite's minutes in the run, and
`program.minutes` (else the plan's limit) for `ci-build`.

No step the runner writes holds a secret that writes: each runs the
commit's code. The include file may add a job that does, as a job that
moves a branch once the suites passed.

## The config

pipelinegen hands the runner its plugin entry's `config`; a config whose
runner is piperun-runner needs no `concourse` section (the runner reports
`own-settings`, from pipelinegen v0.11.0).

```yaml
plugins:
  - name: piperun
    kind: runner
    repository: sideways-works/pipelinegen-plugins
    path: runner/piperun
    release: {version: v0.1.0, sums: <sha256 of SHA256SUMS>}
    config:
      resource: {name: source, remote: https://github.com/example/shop.git, credential: github_read}
      images:
        golang: {ref: golang:1.27.4, digest: sha256:...}
      program:
        target: //ci
        image: golang
        bazelisk: {version: v1.30.0, sha256: <sha256 of bazelisk-linux-amd64>}
      needs: {default: "w.memory.total >= 8 * GiB", e2e: "w.memory.total >= 16 * GiB"}
      devices: {sandboxes: [/dev/kvm]}
      secrets: {from: sealed}
      include: ci/piperun-include.yaml
```

| Key | What it is |
|---|---|
| `resource` | The repository's `git` resource: its `name` (default `source`), `remote`, and the `credential` secret piperun clones with |
| `images` | The images steps run in, by the names the suites' `image` and the program give, each with its `ref` and `digest` |
| `program.target` | The CI program's Bazel label, such as `//ci`. Required |
| `program.image` | The image `ci-build` runs in, one of `images`. Required |
| `program.needs` | `ci-build`'s `needs` rule |
| `program.minutes` | `ci-build`'s time limit; the plan's limit (`limits.plan`) when left out |
| `program.bazelisk` | The Bazelisk release `ci-build` runs, `version` and the sha256 of its `bazelisk-linux-amd64`; without it, the spec's Bazelisk pin, which must then give the binary's sha256 |
| `needs` | piperun's `needs` rule per suite, `default` for the rest |
| `devices` | Per suite, the devices its step opens without privilege: `/dev/kvm`, `/dev/fuse` or `/dev/net/tun` |
| `secrets.from` | Where piperun finds the secrets: `sealed` (the default), `env` or `file`; each secret's key is its var's name in `pipelinegen.yaml` |
| `include` | A native `piperun.yaml` fragment of the repository's, relative to its root, merged into the file |

The runner reads the config strictly: a key it doesn't know is an error.

### The CI program

The program is the repository's own: `ci-build` builds `program.target`
with Bazel, and each batch runs it as

```console
./ci-bin/ci batch <suite> /ci --of <batches> --index <batch>
```

in the suite's image, at the checkout. The program finds the suite's
slices from `pipelinegen.yaml`, deals them into `<batches>` batches as
pipelinegen does, and prepares the suite and runs batch `<batch>`'s share,
all in the one step; a batch whose share is empty should pass, as a
suite may have fewer slices than batches.

### The include

The fragment is a `piperun.yaml` of its own (`version: 2`) holding what the
repository's CI has beside its suites. It merges into the file: a mapping
merges key by key, a key only the fragment sets is added, and a key both
set must hold the same value, or the runner refuses the file. So the
fragment may repeat an image or a secret the file declares, and add keys
to what the runner writes (an `if` or `hooks` to a suite's job, say), but
not change a key the runner set. It must be inside the repository, and may
not use YAML merge keys (`<<`).

## What can't run on piperun yet

pipelinegen's selection, its statuses and its records don't run on
piperun: every slice of each suite runs, and the runner says so in a
notice with the pipeline. The runner refuses these by name rather than
write a pipeline that would not do what the config says:

- a pull request's or a forge's run;
- a suite with whole-suite checks, which are Concourse tasks;
- a suite of task files (`run_slice`): on piperun a suite runs by its
  steps, through the CI program;
- a suite whose prepare runs in another image than its slices, since a
  batch prepares and runs in one step;
- a suite whose `parallel` is above 64, the most a piperun matrix runs.

The suites' packages and cached images are left to the CI program: the
runner doesn't report `packages`, and pipelinegen says so.

## Testing

`go test ./...` checks the file against `testdata/piperun.golden.yaml`
(`go test -update` writes it anew). With `piperun` on `PATH`, built from a
piperun that reads format 2 and `nested`, the tests also run
`piperun validate` on the file, with the include merged in and without;
without it they skip that check.
