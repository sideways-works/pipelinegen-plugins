# Changelog

Every release of concourse-runner, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.14.0] - 2026-12-23

### Added

- A suite job runs `pipelinegen beat` beside its work, where the pinned pipelinegen has it (v0.13.0-rc.39 and later, or a build of a commit): the build beats every two minutes while its work runs, so a build that is gone, its worker lost with the steps that would have ended the suite, counts as lost within the suite's `heartbeat_minutes` instead of twice its time limit. The beat ends once every slice dealt to the build has a result, or at the suite's limit; work that fails stops it, so the job's end isn't kept waiting, and the beat never fails the build

## [0.13.0] - 2026-12-09

### Added

- `pull_requests_base` names a base resource type the workers carry for pull requests: the pipeline then declares no pull request type of its own, and its pull request resources take the base type. Concourse pins a declared type's image by tag only, so a base type is how the code that runs with the repository's token stays exactly what the workers hold. Setting it and `pull_requests` together is refused

## [0.12.3] - 2026-12-04

### Added

- A suite job's start gives `pipelinegen tree` the batches directory its end reads (`--batches`), where the pinned pipelinegen takes it (v0.13.0-rc.13 and later, or a build of a commit): a build that starts while another build of the suite of the same head holds it runs nothing, says whose the suite is and until when, and its end ends nothing of the other build's. Two builds of one suite of a head, such as from a second version of its hand-off, ran every slice twice, and the first to end ended the suite under the other

## [0.12.2] - 2026-12-04

### Fixed

- A pull request run's hand-off resource (`planned-<run>`) carries a label no pull request has, so a check started by hand lists nothing; it listed every open head as a new version, and each planned head's suites ran again beside the builds already running. Only the planning job's and the sweep's hand-offs give it versions, as before. Set the pipeline while no hand-off waits for its suite jobs: a changed source starts its versions afresh

## [0.12.1] - 2026-12-03

### Fixed

- A train run's suite jobs take the candidates its train job hands on (`planned-<run>`), as a forge's run's do; they were written as a branch run's, getting a branch with no name after a planning job the train run doesn't have, so `fly validate-pipeline` refused the pipeline

## [0.12.0] - 2026-12-02

### Added

- `batches_in_flight: {<suite>: <n>}` in the runner's config: a build of a suite it names runs at most n batches at once, the rest as those end; every other suite still runs all of a build's batches at once

## [0.11.0] - 2026-12-02

### Added

- Train runs (capability `trains`, pipelinegen v0.13.0-rc.6 and later): a job `sweep-<run>` every `train.every` moves the train a step with `pipelinegen train`, the only task given the token that pushes, and hands each candidate on as a forge's change; the suites' tasks hold the read token alone

## [0.10.2] - 2026-12-01

### Fixed

- A pull request run's sweep no longer hands a head on again from a judgment it made long before: its write step, which may wait long for a worker, has pipelinegen judge each head again first (`unplanned --still`, pipelinegen 0.13.0-rc.4 and later) and hands on only those still to hand on, so a suite build that began meanwhile gets no second full run beside it. With an older pipelinegen it hands them on as listed, and says so

## [0.10.1] - 2026-12-01

### Fixed

- A branch run's suite jobs no longer stall for good after a planning build of a commit planned before, a rerun by hand say: the planning job hands each commit it planned on through `planned-<run>`, as a continuous run's does, and hands nothing on for a commit planned before. Its suite jobs took the branch's versions through the planning job's successful builds, every one, and such a build passed the commit a second time, which they had run already

## [0.10.0] - 2026-11-26

### Added

- `caches: {without: [<suite>, ...]}` in the runner's config: the prepare and batch tasks of the suites it names get no job cache, so a worker with overlay volumes no longer copies their build caches in full at each task's end

## [0.9.0] - 2026-11-25

### Added

- With a store plugin keeping the records (`store.backend: plugin`), its writing key goes as `PIPELINEGEN_STORE_ACCESS_KEY_ID` and `PIPELINEGEN_STORE_SECRET_ACCESS_KEY` to every step of pipelinegen's own that holds the store token, its reading key to the steps that plan a proposed change's tree, and neither to a task of the repository's; the runner reports `store-keys` (requires pipelinegen v0.11.0)

## [0.8.0] - 2026-11-23

### Added

- With `plans.s3` in the config, the key of the plans' bucket goes as `PIPELINEGEN_PLANS_ACCESS_KEY_ID` and `PIPELINEGEN_PLANS_SECRET_ACCESS_KEY` to the steps that write a run's plan alone: a branch run's `plan` task and the `write` tasks of a pull request run's planning and sweep (requires pipelinegen v0.8.0)

## [0.7.0] - 2026-11-22

### Changed

- Every step's `timeout` has the wait for a worker on top of its own limit, `worker_wait_minutes` in the runner's config (480 by default, 0 for none). Concourse counts a step's wait for a worker inside its timeout, so with every worker at its limit of active tasks a batch failed without having started; pipelinegen's own steps and a driven suite's batches still end within their minutes, counted from their start

## [0.6.1] - 2026-11-21

### Fixed

- Fetching a plugin no longer hangs on a machine short of pipe space: git archive's padding after the tar is read to its end, so git exits (plugkit v0.7.1)

## [0.6.0] - 2026-11-20

### Changed

- Breaking: requires pipelinegen v0.7.0, whose plugin kind connector is now forge. A run whose changes come from a forge is read from the spec's `forge`, the capability is `forge_changes`, and the step that hands on such a run's change is `sweep-write --forge`. A pipelinegen before v0.7.0, which names the kind, the run's field and the capability connector, still gets its pipeline: the runner reads those names too

## [0.5.0] - 2026-11-20

### Added

- A plugin pinned by a zip (`zip: {url, sha256}`, pipelinegen v0.5.0 on) is fetched into `tools/plugins/<name>`: downloaded over https, checked against its sha256 before it is opened, and unpacked by pipelinegen's own store (plugkit's) into the job's cache under `plugins/<sha256>`, once per worker; its `linux/amd64` program is the one placed. A zip no pin names any more leaves the cache as a release does. The plugin lines carry a zip's url and sha256 after the other fields

### Changed

- With pipelinegen pinned by a release from v0.5.0 on, a plugin pinned by a commit, the runner included, is refused when the pipeline is written: pipelinegen builds such a plugin from its `manifest.yaml` in a container, which a task could run only privileged with a container runtime in its image, handing a pull request's code root on the worker. Build it into a zip with `pipelinegen plugin build` and pin the zip. With pipelinegen pinned by a commit, or by a release before v0.5.0, a commit's plugin is built with `go build` as before
- A runner pinned by a zip is refused when the pipeline is written: the bootstrap fetches the runner before anything that unpacks a zip runs. A zip pin with a pipelinegen release before v0.5.0, which can't read it, is refused too
- Requires pipelinegen v0.5.0 and plugkit v0.4.0

## [0.4.2] - 2026-11-20

### Changed

- A batch's end takes the bookkeeping files instead of the tree under test when the pinned pipelinegen writes them (a release from v0.4.2 on, or a build of a commit): the suite job's start task writes them with `pipelinegen slice bookkeeping-files --root source --out bookkeeping`, its new output `bookkeeping`, and the end's root and input are `bookkeeping`. An end placed on a worker of its own (a `bookkeeping` placement) then streams the config instead of the whole checkout. A recording run of a suite whose batch is its own task file keeps `source` at its ends, as they observe its slices in the tree; with an older pipelinegen every end keeps `source`
- With a pipelinegen that writes the bookkeeping files, a batch's end and the suite job's end fetch the tools they call themselves, pipelinegen, the correlators, the connectors and the runner, never a driver or bazelisk, and keep them as their task's cache `tools` on the worker, instead of taking the `start` task's `tools`. A bookkeeping placement then streams no tools: a task fetches them once per worker and job, checked against their pins every build. An end that can't fetch them fails (exit 4) rather than leave its suite without an end
- A batch task that errors (a container or volume that couldn't be set up, a worker lost) runs once more, the same task with the same inputs, outputs and params, in its `on_error`, and the batch's `batch-end` reads the second attempt's outputs. A batch whose tests failed, that hit its timeout, or that was aborted, runs once. The batch sits in a `try` whose `ensure` is `batch-end`, which fails the step when a slice didn't pass: a failed test stays red, a second error leaves its slices errored and fails the step, and a retry that passed passes it, where an errored step would have stayed errored under its `on_error` alone
- Requires pipelinegen v0.4.2, whose conformance kit knows `slice bookkeeping-files`

## [0.4.1] - 2026-11-19

The first release from the plugins repository. Its tag `runner/concourse/v0.4.0` exists without a release.

### Added

- The batch and prepare tasks of a suite run by drivers pass `--tools tools` to `slice run` and `slice prepare`, so the tools directory, with pipelinegen and bazelisk, comes first on the `PATH` of the drivers and their tests whatever the pinned pipelinegen's default
- A plugin pinned with a `path`, in a repository that holds several, is fetched from the release tagged `<path>/vX.Y.Z` and named by its path (`driver/go` holds `go-driver`); pinned by a commit it is built in that directory. The runner itself may be pinned so, and the bootstrap fetches it from that tag
- A plugin's `repository` may be a git URL (`https://github.com/owner/name`, `git@host:owner/name.git`) as well as `owner/name`. GitHub's releases are read through the API with the read token as before, GitLab's downloaded from their links with no token; a release on another git server is refused. Checksums are checked as before
- Several runners: with a spec that names this runner (`runner`), the `pipeline` job and the stale check write the pipeline with `--for <runner>`, the bootstrap and the steps fetch no other runner, a placement rule naming a run another runner owns (`other_runs`), or a suite none of this runner's runs has, is accepted and places nothing, and a spec with no runs writes the `pipeline` job alone, its rules for planning, suites and bookkeeping not refused for placing nothing

- Pins by `sums`: the bootstrap and the steps check a release pinned by the checksum of its `SHA256SUMS` (pipelinegen's `release: {version, sums}`, as `pipelinegen plugin add` writes it), the runner's own pin and `concourse.planner.bootstrap.release` included. The list is checked against the pin, then the file against its line; the list is kept beside each plugin as `<name>.SHA256SUMS`, where pipelinegen reads it. A pin by `sha256` is checked as before

### Changed

- A build of a plugin, or of the runner, from a commit runs with `GOWORK=off`, as its release is built: a `go.work` at the repository's root no longer takes part
- The pipeline is refused when the runner's `repository` is not on github.com, where alone the bootstrap fetches it
