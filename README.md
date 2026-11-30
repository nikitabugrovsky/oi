# oi

[![CI](https://github.com/nikitabugrovsky/oi/actions/workflows/ci.yml/badge.svg)](https://github.com/nikitabugrovsky/oi/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/nikitabugrovsky/oi.svg)](https://pkg.go.dev/github.com/nikitabugrovsky/oi)
[![codecov](https://codecov.io/gh/nikitabugrovsky/oi/graph/badge.svg)](https://codecov.io/gh/nikitabugrovsky/oi)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A small version manager for the `openshift-install` binary, modeled on tools
like [bob](https://github.com/MordechaiHadad/bob) for Neovim. It downloads
releases from the OpenShift client mirror (`mirror.openshift.com` by
default, or any mirror with the same layout), verifies them against the
published `sha256sum.txt`, and lets you switch between installed versions
via a managed symlink.

## Install

### Prebuilt binary (recommended)

One command — detects your OS/arch, downloads the latest release, verifies
it against the release checksums, and installs to `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/nikitabugrovsky/oi/main/scripts/install.sh | sh
```

From a checkout of this repo, the same thing via make:

```sh
make install-release
```

Both honor `INSTALL_DIR=...` to choose a different destination (e.g.
`INSTALL_DIR=/usr/local/bin`). Tarballs for Linux and macOS (amd64/arm64)
are also attached to every
[GitHub release](https://github.com/nikitabugrovsky/oi/releases) if you'd
rather download and extract one by hand.

### From source

Requires Go:

```sh
go build -o ~/.local/bin/oi ./cmd/oi
```

(or `go install github.com/nikitabugrovsky/oi/cmd/oi@latest`)

Then either add `~/.oi/bin` to your `PATH` (this is where oi points the
active version's symlink):

```sh
export PATH="$HOME/.oi/bin:$PATH"
```

or, if you'd rather not touch `PATH`, point an existing PATH location at it
(see `oi link` below) — useful if something like
`~/.local/bin/openshift-install` already exists and is shadowing the one
oi manages.

## Usage

```sh
# See what's available on the mirror (newest first)
oi list-remote
oi list-remote --limit 0   # no limit

# Install a version (downloads + verifies sha256 + unpacks)
oi install 4.22.19

# Install and immediately switch to it
oi install 4.22.19 --use

# Switch between already-installed versions
oi use 4.21.3

# See what's installed locally, and which one is active
oi list

# See the active version / binary path
oi current
oi which

# Remove a version (use --force if it's the active one)
oi uninstall 4.21.3

# Pull pre-release/engineering builds (e.g. ahead-of-GA 4.23.0-ec.1) from
# OpenShift's CI release-controller instead of the stable public mirror
oi --source ci list-remote
oi --source ci install 4.23.0-ec.1

# Point a PATH location (default: ~/.local/bin/openshift-install) at the
# oi-managed binary, instead of editing PATH
oi link
oi link /usr/local/bin/openshift-install
oi link --force   # replace/backup whatever is currently there
```

### `link`: fixing a shadowed `openshift-install`

If `which openshift-install` doesn't match `oi current`/`which`, something
earlier in `PATH` (often a manually downloaded binary at
`~/.local/bin/openshift-install`) is shadowing the version oi manages.
Running `oi link` points that path at oi's active symlink instead, so it
stays correct across future `oi use` calls without ever needing to be
re-run. If a real file already exists there, you need `--force`; the
existing file is renamed to `<path>.pre-oi` rather than deleted.

### `list`/`list-remote` markers

```
* 4.22.19   # active version
+ 4.21.3    # installed, not active
  4.20.0    # not installed
```

## Layout

```
~/.oi/
  versions/<os>-<arch>/<version>/openshift-install
  bin/openshift-install -> ../versions/<os>-<arch>/<version>/openshift-install
  cache/
```

Override the data directory with `$OI_HOME` or `--home`.

## Disconnected / internal mirrors

If you run an internal mirror with the same directory layout as
`mirror.openshift.com`, point oi at it:

```sh
oi --mirror-url https://mirror.example.internal/openshift-v4/clients/ocp/ list-remote
```

oi never falls back to public OpenShift hosts when `--mirror-url` is set:
if the mirror doesn't have an artifact, the operation fails rather than
reaching outside your network.

## Pre-release / engineering builds (`--source ci`)

`--source ci` points oi at `openshift-release-artifacts.apps.ci.l2s4.p1.openshiftapps.com`,
the host OpenShift's CI release-controller links to from its "Download the
installer" button. It carries builds that haven't reached (or never will
reach) the public mirror — engineering candidates (`-ec.N`) and other
pre-GA tags — which is how you can get `openshift-install` for a version
like `4.23.0-ec.1` before `4.23` GAs.

**These are unsupported, pre-release artifacts** (OpenShift's own site says
so), not official releases — `oi` prints a warning whenever `--source ci`
is in effect. The host happens to use the same directory layout and
`sha256sum.txt` format as the stable mirror, so checksum verification works
the same way; if a specific version ever isn't where that convention
predicts, oi transparently falls back to scraping the real download link
off the corresponding release-controller page
(`openshift-release.apps.ci.l2s4.p1.openshiftapps.com`) before giving up.

`--mirror-url` always takes precedence over `--source` if both are given.

For `list-remote`, the artifacts host's own directory listing isn't a
reliable index of releases (it's a pruned cache that can miss accepted
builds and retain stale ones), so oi instead reads the release-
controller's authoritative `X-dev-preview`/`X-stable` stream pages and
lists only `Accepted` builds. Downloads still come from the artifacts
host.

## Platform support

Host OS/arch is auto-detected. `openshift-install` is only published for
linux and darwin on amd64/arm64 — other platforms will produce a clear
error.

## Development

Common tasks are wired up in the `Makefile`:

```sh
make build        # build bin/oi
make test         # go test ./...
make test-race    # go test -race ./...
make cover        # coverage summary (make cover-html for an HTML report)
make vet          # go vet ./...
make fmt          # gofmt -w .
make fmt-check    # fail if anything isn't gofmt-formatted
make lint         # golangci-lint if installed, else vet + fmt-check
make lint-install # install golangci-lint
make tidy-check   # fail if go.mod/go.sum aren't tidy
make ci           # fmt-check + vet + lint + test-race
make all          # fmt-check + vet + lint + test + build (default target)
make install      # build and install to ~/.local/bin (override with INSTALL_DIR=...)
make install-release  # download and install the latest published release for this platform
make run ARGS="list-remote --limit 5"
make clean
```

Tests cover HTML directory-listing parsing, checksum parsing, the full
download/verify/extract/install flow (against an in-process fake mirror),
and symlink/version-store management — no network access required.

## Releasing

Releases are cut by CI: pushing a `v*` tag triggers
[GoReleaser](.goreleaser.yaml), which cross-compiles `oi` for linux/darwin
on amd64/arm64 and publishes tarballs and checksums to a GitHub Release.

```sh
git tag v0.1.0
git push origin v0.1.0
```

## License

[MIT](LICENSE)

