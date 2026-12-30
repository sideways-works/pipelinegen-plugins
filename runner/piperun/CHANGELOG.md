# Changelog

Every release of piperun-runner, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- A suite of Concourse task files (`prepare` and `run_slice`) runs as a suite of steps does: each batch runs `./ci-bin/ci batch <suite> /ci` in the suite's image, and the CI program runs the task files' scripts
- `batches` in the runner's config: per suite, the width of its matrix and the most `deal` deals, 1 to 64, for a suite whose `batches`, `batch_minutes` or `batch_limit` deals it more than its `parallel`
- `images.<name>.credential`: the secret piperun pulls a private registry's image with, declared as a secret that only reads; one that writes is refused
- `secrets.declare`: a secret's piperun declaration, written as given in place of the `secrets.from` default, for a backend such as `github-app` whose tokens piperun mints per build; whether it writes follows its declaration
- A stopped or superseded build ends its run: the pipeline's `hooks.stopped` runs `pipelinegen end --trigger` as a pinned tool with the run's tokens, from the checkout on a branch and fetching the change from the run's remote for a pull request, so the statuses the run posted end and a continuous run's next build no longer waits for a stopped round (requires pipelinegen v0.13.0-rc.30 and piperun v0.1.0-rc.18)
- `integration` in the runner's config: on a repository an integration imported, a pull request's run starts on the integration's `pr` event with `rebuild_on_base`, and a filter the event can't say is refused
- Pull request runs: piperun's `change` trigger with the run's filters, `forks: false` and `rebuild_on_base: true`; a `plan` job that plans the change where its code runs with only secrets that read, a pinned `write` job that writes that plan and deals the suites from the change it fetches itself, `pipelinegen tested` putting `ci-build`'s and each batch's checkout at the head merged into the base, and each suite's end a pinned job. A run whose plan would read with a secret that writes is refused, and so is one that records; `pipelinegen tested` reads the config with the trusted keys, as `deal` does (requires pipelinegen v0.13.0-rc.5 and piperun with job-level `trust: pinned` and `rebuild_on_base`)
- Each suite is dealt by one pinned step, `pipelinegen deal`, in place of a shell around `tree` and `batches`; the runner refuses a pin of pipelinegen before v0.13.0-rc.5
- The runner: one pipeline per run in `piperun.yaml` format 2, its jobs started `on` the run's trigger and ordered by `after`; branch, continuous, timer and manual runs. A `plan` job plans the commit with pipelinegen, handing a branch's commit on only when its build wrote the plan, and deals each selected suite's slices into batches once; a `ci-build` job builds the repository's CI program (`program`) once a build with the pinned Bazelisk; a `<suite>-batches` job runs the suite's dealt batches in a `matrix` of its `parallel`, each through the CI program in one step, with pipelinegen's batch end as a hook; and a job named after the suite reports its end and fails when it didn't pass. pipelinegen is fetched from its release by sha256, and its steps hold the run's tokens, a store plugin's keys (`store-keys`) and the ssh keys (`ssh_keys`) as on Concourse (requires pipelinegen v0.11.0 for a config without a `concourse` section)
- A batch's end is a pinned tool with no shell, `/piperun/tools/pipelinegen report batch-end --source .`, run however the batch's step ended, as piperun runs a hook that holds a writing token: in a task of its own, with a fresh checkout and the step's outputs `result` and `coverage` (`.pipelinegen/batch/result` and `.pipelinegen/batch/coverage`); a batch pipelinegen didn't deal passes at once and leaves both empty. The matrix numbers the batches from 0, as pipelinegen does, and the end takes its batch from `PIPELINEGEN_BATCH_FROM: PIPERUN_MATRIX_BATCH` (requires pipelinegen v0.13.0-rc.3)
- `pipelines` in the runner's config names the pipeline a run writes, where not the run's own name, so runs named for this runner beside another runner's (`piperun-main`) still write `main`
- A plan job that failed or was stopped ends each suite of its run (`report suite` in `hooks.failed` and `hooks.stopped`), so the statuses it posted end as failed with the reason instead of staying pending
- A privileged suite's step is `nested: true`, never privileged, and `devices` in the runner's config gives a suite's step devices such as `/dev/kvm`
- `include` in the runner's config merges a native `piperun.yaml` fragment of the repository's into the file; a key both set must agree
