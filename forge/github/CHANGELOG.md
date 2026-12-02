# Changelog

Every release of github-forge, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.6.0] - 2026-12-02

### Added

- The `land` capability, for a pipelinegen train: each pull request's `title` and `author`, and a `close` call that comments on a pull request and closes it

## [0.5.0]

### Changed

- The plugin is now a forge, pipelinegen's new name for the kind connector: it lives in `forge/github`, its program is `github-forge`, its module `github.com/sideways-works/pipelinegen-plugins/forge/github`, and `describe` answers kind `forge`, which pipelinegen v0.7.0 requires. Its releases are tagged `forge/github/vX.Y.Z`; the last of `connector/github` was v0.4.0, and this release continues from there
