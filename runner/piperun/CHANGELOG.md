# Changelog

Every release of piperun-runner, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- The runner: one pipeline per run in `piperun.yaml` format 2, its jobs started `on` the run's trigger and ordered by `after`; branch, continuous, timer and manual runs; a `ci-build` job that builds the repository's CI program (`program`) once a build with the pinned Bazelisk, and a job per suite, named after the suite, that runs the program in a `matrix` of the suite's `parallel` batches, each preparing and running its share in one step (requires pipelinegen v0.11.0 for a config without a `concourse` section)
- A privileged suite's step is `nested: true`, never privileged, and `devices` in the runner's config gives a suite's step devices such as `/dev/kvm`
- `include` in the runner's config merges a native `piperun.yaml` fragment of the repository's into the file; a key both set must agree
