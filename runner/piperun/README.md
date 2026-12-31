# piperun-runner

piperun-runner is the runner plugin for
[pipelinegen](https://github.com/sideways-works/pipelinegen), which runs
only the test slices a change can break. It turns the runs and suites of a
repository's `pipelinegen.yaml` into that repository's `piperun.yaml`
(format 2), one pipeline per run. `pipelinegen pipeline` calls it.

The file is static: the slices a run selects never appear in it. Each
build plans its commit with pipelinegen, which deals each suite's selected
slices into batches; a matrix of each suite's batches runs them through
the repository's CI program, and pipelinegen writes the records and the
commit statuses, under its own contexts, as it does on Concourse.

```mermaid
flowchart LR
  config["pipelinegen.yaml<br/>runs, suites, the runner's config"] --> core[pipelinegen]
  core -- "spec" --> runner[piperun-runner]
  include["the include fragment"] --> runner
  runner -- "piperun.yaml" --> ci[piperun]
  ci -- "plan, deal, tested, report batch-end, report suite" --> core
  ci -- "ci batch &lt;suite&gt; /ci" --> program["the CI program"]
  program -- "slice setup-end, list, start, end" --> core
```

## What it writes

For each run, a pipeline with one trigger and these jobs, each starting
`on` the trigger:

| Job | What it runs |
|---|---|
| `plan` | `pipelinegen plan` for the commit, in one step as the Concourse runner plans a branch's; for a branch or continuous run with `--gate`, so the commit is handed on only when this build wrote its plan, and a commit planned before starts no suite. Then, per suite, a pinned step, `pipelinegen deal`, that deals it as the Concourse runner's `start` task: it writes the suite's gate, and when it is open records the start and deals the selected slices, once for every batch, with the config and the tested commit beside them. Each suite's dealing is an output named after the suite. A plan job that failed or was stopped (its `hooks.failed` and `hooks.stopped`) ends each suite of the run with `pipelinegen report suite`, as the Concourse runner's `report-error` ends a suite job that broke or was aborted, so no status the plan posted stays pending. |
| `ci-build` | The CI program's Bazel target, built with the pinned Bazelisk in a cache of its own (`ci-bazel`), and handed on as the output `ci` (the directory `ci-bin`) |
| `<suite>-batches` | After `plan` and `ci-build`, and only when the suite's gate is open (`if: values.plan.gate_<suite>.length > 0`): a `matrix` of the suite's batches, `batch: ["0", ..., "N-1"]` for the config's `batches` N for the suite, else its `parallel` N (4 unless set; no matrix for one), numbered as pipelinegen numbers them. Its step runs pipelinegen's batch `PIPERUN_MATRIX_BATCH` through the CI program, `./ci-bin/ci batch <suite> /ci`; a batch past those pipelinegen dealt ends at once. An `always` hook runs `pipelinegen report batch-end` for the batch, however the step ended. |
| `<suite>` | After `plan` and the suite's batches however they ended (`when: ended`): `pipelinegen report suite`, which writes the suite's end and status, and fails when the suite didn't pass. A branch or continuous run ends a suite only when the plan handed the commit on. |

A build a person stopped, or one a newer head of its change superseded,
starts no job that waits, so no suite's last job ends its suite. The
pipeline's stopped hook (`hooks.stopped`), which piperun runs once the
build's other work ended, in a task of its own on a trusted worker, ends
the build's run with `pipelinegen end --trigger`: the statuses the run
posted end with the reason, and a continuous run's next build no longer
waits for the round. It is a pinned tool with the run's tokens; a branch's
build takes the commit from the checkout piperun makes again, and a pull
request's fetches the change from the run's remote, as `deal` does, never
reading its code. A build stopped before it recorded anything has nothing
to end.

A pull request's run builds each open pull request against its base with
piperun's `change` trigger, named `change`: the run's base, `draft`,
`labels`, `labels_without` and `head`, `forks: false`, as a fork's build
gets no secret to plan with, and `rebuild_on_base: true`, so every open
change is built again when its base moves, as the Concourse runner's sweep
hands a stalled head on. Its planning takes two jobs, as the Concourse
runner's takes two tasks, so the change's code never runs where a secret
that writes is:

| Job | What it runs |
|---|---|
| `plan` | `pipelinegen plan --out`: the change planned in its checkout, the head merged into the base's tip `PIPERUN_CHANGE_BASE_SHA`, which runs the change's code (Bazel reads its build files) and so holds only secrets that read: the read purpose's token and ssh key and a store plugin's reading key. It writes no record and no status, and hands the plan and the config on as the output `plan`. A plan job that failed or was stopped ends each suite of the run, as a branch's does. |
| `write` | A pinned job (`trust: pinned`), the only kind that holds a secret that writes in a change's build: no checkout, no shell, no cache. `pipelinegen plan --from plan --gate` writes the plan job's plan, as the Concourse runner's write task does, and `pipelinegen deal` deals each suite. Both take the change from piperun (`PIPERUN_COMMIT`, `PIPERUN_CHANGE_*`) and fetch its commits from the run's remote (`--fetch`), never from the plan job, which ran its code; the write fails unless the plan is of that change. A write that failed or was stopped ends each suite, with the config the plan job handed on. |

`ci-build` and each suite's batches run `pipelinegen tested` first, which
puts their checkout at the commit the run tests, the head merged into the
base's tip, from the checkout alone; a batch fails unless that is the
commit `deal` dealt the suite for. The batches follow `write`'s gates and
take its dealing. Each suite's end is a pinned job too: `report suite`
with the config `deal` copied and the run from `deal`'s run file, which
the pinned `write` wrote.

A pull request's plan reads with the read purpose's token alone, so the
config must give `github.tokens.read` a token that only reads: piperun
gives no secret that writes to a step that runs a change's code, and the
runner refuses a run whose plan would hold one.

A train run is two pipelines. Its train's, `<run>-train`, starts on a
`cron` trigger every `sweep_every` (every minute when unset) with
`always: true`, on the tip of the branch the train lands on: a `source` job
hands the tree on as an artifact, and the pinned `train` job runs
`pipelinegen train --propose $PIPERUN_EMIT/propose.json` with the land
token, which pushes each candidate's branch and proposes it to the run's
own pipeline (`proposes: [<run>]`) with its hand-off as the proposal's
files. The run's own pipeline builds each candidate as a pull request's
run builds a head, on a `change` trigger of the landing branch, the heads
`pipelinegen/train-*` and the label `pipelinegen-train`: its pipelinegen
steps take the hand-off as the input `candidate` (`proposal/files`) and
read it as their trigger, a pinned one checking the candidate out from the
remote the hand-off names. A candidate is on its branch already, so
nothing runs `pipelinegen tested`. A train needs pipelinegen
v0.13.0-rc.43 and a piperun with `proposes`. The build's own stopped hook
takes no input, so a stopped candidate's build ends nothing: the train
counts it lost once its beat goes silent.

A suite's last job is named after the suite, so a job of the include file
waits for a suite as `after: [<suite>]`, and starts only once the suite
passed.

### A batch's step

Each piperun step is a container of its own, with only the work directory
and the caches kept between steps, so a batch prepares and runs its slices
in one step, through the CI program. The step lays out the program's task
directory `/ci` as a Concourse task file's batch has it:

- `/ci/cache`: the cache of the suite's image, `ci-<image>`;
- `/ci/tools/pipelinegen`: a copy of the pinned pipelinegen, the only tool
  the step mounts, which makes the program run pipelinegen's batch;
- `/ci/batches`: the suite's dealt batches, from the `plan` job;
- `/ci/result` and `/ci/coverage`: links to `.pipelinegen/batch/result`
  and `.pipelinegen/batch/coverage` in the work directory, the step's
  outputs `result` and `coverage`, where the batch's end reads them;
- `/ci/source` is left to the program, which links it to the checkout.

Its environment is the run's params for the suite (`{cache}` in one is
`/ci/cache`), the suite's prepare and batch secrets, and pipelinegen's
`PIPELINEGEN_RUN`, `PIPELINEGEN_SUITE`, `PIPELINEGEN_BATCH`,
`PIPELINEGEN_RECORD` and `PIPELINEGEN_RUN_FILE`. It runs the commit's code,
so it holds none of the run's tokens unless the suite's secrets name one. A suite that is `privileged` in `pipelinegen.yaml`
runs containers of its own, so its step is `nested: true`, never
privileged; a suite the config's `devices` names opens those devices, such
as `/dev/kvm`.

### A batch's end on a recording run

A recording run's batch end observes, with the suite's correlators, each
slice the batch left unobserved; a batch of task files observes none
itself. So on a branch's, a continuous, a timer's or a manual run that
records the suite, the end runs in `planner.image`, which holds what the
correlators need (Node for an `.mjs` one), with `--tools tools`: pipelinegen
fetches the suite's correlators into `tools/plugins` by their pins, from
pipelinegen v0.13.0-rc.42 on; the runner refuses such a run on an older pin. In an
image of the registry it runs unpinned, as a trusted build allows. A run
that doesn't record, a pull request's among them, keeps its end a pinned
step in `planner.pinned`.

### Tokens

pipelinegen's own steps (the plan, the dealing, the batches' ends and the
suites' ends) run in the planner's image and hold the run's tokens as the
Concourse runner gives them: one token for every purpose as
`GITHUB_TOKEN`, or each purpose's own as `PIPELINEGEN_<PURPOSE>_TOKEN`,
with each purpose's ssh key, a store plugin's writing key, and, for the
plan alone, the plans bucket's key. Every one but the read purpose's is
declared `writes: true`, so only a trusted build on a trusted worker opens
it. A step that runs the commit's code holds one only when the run gives
the suite's prepare or batches a secret that writes (a cache's writer, a
sandbox's key): a branch's, a continuous, a timer's or a manual run may,
as each of its builds is trusted and piperun opens the secret on a trusted
worker alone, and only the batches of the suites the run names hold it. A
run that may build a proposed change, a pull request's, gives none, and
the runner refuses a suite secret there that writes. A job one of whose steps or hooks holds a secret
that writes runs only on a trusted worker, whatever its `needs`: every job
the runner writes but `ci-build` does, the suites' batches too, as their
end is a hook of theirs.

The batch's end holds the tokens, so piperun runs it as a task of its own
on a trusted worker, with a fresh checkout of the commit, the job's input
`pipelinegen` (the dealt batches) and the step's outputs, each where the
step had it. It is a pinned tool, `/piperun/tools/pipelinegen report
batch-end`, with no shell, as piperun requires of a hook that holds a
writing token in a pull request's build: pipelinegen takes the batch from
the variable `PIPELINEGEN_BATCH_FROM` names, `PIPERUN_MATRIX_BATCH`
(`PIPELINEGEN_BATCH=0` without a matrix), and `--source .` names the
checkout as the tree the slices ran on, where the batch's journal names
`/ci/source`. A batch pipelinegen didn't deal has nothing to end.

The pipeline's steps call `pipelinegen deal`, `tested` and `end
--trigger`, so the runner refuses a pin of pipelinegen before
v0.13.0-rc.30, and piperun must know a pipeline's `hooks.stopped`
(v0.1.0-rc.18).

Triggers follow the run's: a branch is a `git` trigger named `push`, and a
continuous run adds `mode: continuous`; a timer is a `cron` trigger named
after the run, at its start with its stop as the window (piperun builds a
commit only once, so an unchanged commit isn't run again); a manual run is
`manual`. Every job has a time limit: `plan` the plan's limit and the
steps' (`limits.plan` and `limits.steps`), `ci-build` `program.minutes`
(else the plan's limit), a suite's batches its minutes in the run and the
steps' limit, a suite's end the steps' limit.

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
        e2e: {ref: ghcr.io/example/shop-e2e:1f2e3d, digest: sha256:..., credential: registry_read}
        ci: {name: "shop/shop-ci:sha256-<hex digest>"}
      program:
        target: //ci
        image: golang
        bazelisk: {version: v1.30.0, sha256: <sha256 of bazelisk-linux-amd64>}
      planner: {image: golang, needs: "w.labels.includes('trusted')"}
      needs: {default: "w.memory.total >= 8 * GiB", e2e: "w.memory.total >= 16 * GiB"}
      devices: {sandboxes: [/dev/kvm]}
      batches: {e2e: 32}
      secrets: {from: sealed}
      include: ci/piperun-include.yaml
```

| Key | What it is |
|---|---|
| `resource` | The repository's `git` resource: its `name` (default `source`), `remote`, and the `credential` secret piperun clones with |
| `images` | The images steps run in, by the names the suites' `image`, the program and the planner give, each with its `ref` and `digest`, and for a private registry's the `credential` secret piperun pulls it with, which must only read. An image in piperun's `registry` service gives its `name` there instead, `<repository>/<image>:<tag>` such as `shop/shop-ci:sha256-<hex digest>` (a `digest` beside it must be the tag's): see [Images in piperun's registry](#images-in-piperuns-registry) |
| `registry` | The `registry` service's instance those images are pulled through; `registry` when left out |
| `program.target` | The CI program's Bazel label, such as `//ci`. Required |
| `program.image` | The image `ci-build` runs in, one of `images`. Required |
| `program.needs` | `ci-build`'s `needs` rule |
| `program.minutes` | `ci-build`'s time limit; the plan's limit when left out |
| `program.bazelisk` | The Bazelisk release `ci-build` and the plan run, `version` and the sha256 of its `bazelisk-linux-amd64`; without it, the spec's Bazelisk pin, which must then give the binary's sha256 |
| `planner` | The `image` and `needs` rule of pipelinegen's own steps; the program's when left out. `planner.pinned` names the image, pinned by its ref and digest, that pipelinegen's pinned steps run in (the dealing, a pull request's write, the batches' and suites' ends, the stopped hook); `planner.image` when left out. A recording run's batch end runs in `planner.image` instead (see [A batch's end](#a-batchs-end-on-a-recording-run)) |
| `needs` | piperun's `needs` rule per suite's batches, `default` for the rest |
| `devices` | Per suite, the devices its batches' step opens without privilege: `/dev/kvm`, `/dev/fuse` or `/dev/net/tun` |
| `batches` | Per suite, how many batches its matrix runs, 1 to 64, where not its `parallel`: for a suite whose `batches`, `batch_minutes` or `batch_limit` in `pipelinegen.yaml` deals it more. `deal --most` takes the same number, so a dealing past it fails, saying so, and a batch pipelinegen didn't deal ends at once after its checkout |
| `secrets.from` | Where piperun finds the secrets: `sealed` (the default), `env` or `file`; each secret's key is its var's name in `pipelinegen.yaml` |
| `secrets.declare` | Per var, piperun's declaration of that secret, written into `secrets:` as given in place of the `secrets.from` one: for a secret no such backend holds, such as `{from: github-app, permissions: {contents: read}, repositories: [...]}`, a token piperun mints per build. It writes when its `writes` says so, or, for `github-app`, when a permission is more than `read` or none is given. A batch of a run that may build a proposed change may hold only one that reads. A declaration no step holds, or one that only reads where pipelinegen's own steps write with it, is refused |
| `include` | A native `piperun.yaml` fragment of the repository's, relative to its root, merged into the file |
| `pipelines` | Per run, the pipeline it writes, where not the run's own name: runs of one `pipelinegen.yaml` share a namespace, so a repository built by Concourse and piperun side by side can name its piperun runs `piperun-main` and still write `pipelines.main`, which the include targets. Two runs can't write one pipeline, and a name for no run of this runner is refused |
| `integration` | The key of the integration that imported the repository, such as `github`. A pull request's run then starts on that integration's `pr` event (`branches: [<base>]`, `forks: false`, `rebuild_on_base: true`, `drafts: false` for `draft: false`, and one label), as piperun takes changes there, instead of on the `change` trigger. A filter the event can't say (`labels_without`, `head`, more than one label, drafts alone) is refused |

pipelinegen is the spec's pin: piperun fetches it from its GitHub release,
`pipelinegen-linux-amd64`, by the pin's `sha256`; a pin by `sums` alone, by
commit or by zip is refused. The runner reads the config strictly: a key
it doesn't know is an error.

### The CI program

The program is the repository's own: `ci-build` builds `program.target`
with Bazel, and each batch runs it as `./ci-bin/ci batch <suite> /ci` in
the suite's image, at the checkout. With pipelinegen at
`/ci/tools/pipelinegen` the program runs pipelinegen's batch as a Concourse
task file does: `slice setup-end` once its set-up is done, `slice list`,
and `slice start` and `slice end` around each slice, writing each slice's
result under `/ci/result`.

A suite of Concourse task files (`prepare` and `run_slice`) runs the same
way: its batches run `./ci-bin/ci batch <suite> /ci` in the suite's
`image`, prepare and slices in one step, and the program runs the task
files' scripts. The runner doesn't read the task files; what they say
(their scripts, inputs, param defaults and time limits) is the program's to
follow.

### Images in piperun's registry

A worker pulls an `images` entry without a credential, and piperun's
`registry` service takes no anonymous reads, so a step runs in an image of
the registry through an image node. For each image given by `name` that a
pipeline's steps run in, the pipeline declares the registry
(`services: {registry: {registry: <instance>}}`) and gets a job
`image_<image>` (its dashes as underscores), `image: {service: registry,
name: <name>}`, which a trusted worker resolves to a digest once, as the
node's decision; a `digest` given beside the name goes into the node too,
which then fails on any other. Each job with such a step waits for the node, and the
step runs in `${values.image_<image>.image}`. A pinned step runs only in
an image pinned by its digest, so `planner.pinned` can't be one of the
registry's, nor can a pinned step's of the include. The plan may: in an
image of the registry it runs unpinned, as a branch's build is trusted and
a pull request's plan already runs the change's code.

### The include

The fragment is a `piperun.yaml` of its own (`version: 2`) holding what the
repository's CI has beside its suites, such as a job after the suites'
last jobs, or a `notify` under contexts of its own. It merges into the
file: a mapping merges key by key, a key only the fragment sets is added,
and a key both set must hold the same value, or the runner refuses the
file. So the fragment may repeat an image or a secret the file declares,
and add keys to what the runner writes (an `if` or `hooks` to a suite's
job, say), but not change a key the runner set. It must be inside the
repository, and may not use YAML merge keys (`<<`).

## What can't run on piperun yet

The runner refuses these by name rather than write a pipeline that would
not do what the config says:

- a forge's run, and a pull request's run that records: its batch's end
  observes the head's checkout, not the merge the slices ran on;
- a suite with whole-suite checks, which are Concourse tasks;
- a suite with neither steps nor a `run_slice`;
- a suite whose prepare runs in another image than its slices, since a
  batch prepares and runs in one step;
- a suite whose `parallel`, or the config's `batches` for it, is above 64,
  the most a piperun matrix runs.

A suite's matrix runs the batches the spec says pipelinegen deals it (its
`batches`, else `parallel`), twice as many where a `batch_limit` may deal
more, at most 64; the config's `batches` sets it instead. A suite dealt
more than its matrix fails its dealing (`deal --most`), saying so, rather
than leave the batches past the matrix unrun.

The suites' packages and cached images are left to the CI program: the
runner doesn't report `packages`, and pipelinegen says so.

## Testing

`go test ./...` checks the file against `testdata/piperun.golden.yaml`
(`go test -update` writes it anew). With `piperun` on `PATH`, built from a
piperun that reads format 2, `nested` and job hooks, the tests also run
`piperun validate` on the file, with the include merged in and without;
without it they skip that check.
