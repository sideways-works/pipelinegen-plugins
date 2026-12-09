# Changelog

Every release of github-forge, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.6.2] - 2026-12-09

### Fixed

- GitHub refuses a status whose description is over 140 characters, so such a description is shortened before it is posted. It counts characters, not bytes, cuts after a whole word where one ends near the limit and never inside a character, and ends with an ellipsis

## [0.6.1] - 2026-12-03

### Fixed

- A pull request's ready time is its newest `ready_for_review` event across every page of its timeline, not the first page's: a pull request with more than 100 timeline events was read as last marked ready long ago, so once_per_ready refused it for any run since, however often it was marked ready again

## [0.6.0] - 2026-12-02

### Added

- The `land` capability, for a pipelinegen train: each pull request's `title` and `author`, and a `close` call that comments on a pull request and closes it

## [0.5.0]

### Changed

- The plugin is now a forge, pipelinegen's new name for the kind connector: it lives in `forge/github`, its program is `github-forge`, its module `github.com/sideways-works/pipelinegen-plugins/forge/github`, and `describe` answers kind `forge`, which pipelinegen v0.7.0 requires. Its releases are tagged `forge/github/vX.Y.Z`; the last of `connector/github` was v0.4.0, and this release continues from there
