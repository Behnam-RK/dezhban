# Changelog

All notable changes to **this fork of dezhban** are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Releases are cut with the manually-dispatched `release` workflow, which rewrites
the `## [Unreleased]` section below into a versioned entry — see
[docs/contribute/releasing.md](docs/contribute/releasing.md). Keep `## [Unreleased]`
current as you land changes.

This fork starts from upstream [dezhban](https://github.com/Behnam-RK/dezhban) `main`
at commit `602ae5d1f30ac34b83445df2f2500f3a662bb71a` (upstream v0.15.1). Changes
before that point are in
[upstream's changelog at the fork point](https://github.com/Behnam-RK/dezhban/blob/602ae5d1f30ac34b83445df2f2500f3a662bb71a/CHANGELOG.md).

## [Unreleased]

### Changed

- **This is now a fork of dezhban**, maintained separately from upstream. It keeps
  upstream's license (Hippocratic License 3.0 (Core) with the Dezhban named-entity
  restriction); `LICENSE` and the README say the code has been modified and by whom.
- **Self-upgrade is off until the fork has its own release signing key.**
  `dezhban upgrade check`, `upgrade download` and `upgrade apply` refuse with
  "self-upgrade is disabled in this build" before making any network request, and
  the macOS app's background update check reports nothing. The build no longer
  trusts upstream's release key, so it can never install upstream's releases over
  the fork. `upgrade can-activate` is unchanged. See
  [docs/usage/upgrade.md](docs/usage/upgrade.md).
