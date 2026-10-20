# oi-version

A small version manager for the `openshift-install` binary, modeled on tools
like [bob](https://github.com/MordechaiHadad/bob) for Neovim. It downloads
releases from the OpenShift client mirror (`mirror.openshift.com` by
default, or any mirror with the same layout), verifies them against the
published `sha256sum.txt`, and lets you switch between installed versions
via a managed symlink.

## Install

```sh
go build -o ~/.local/bin/oi-version ./cmd/oi-version
```

Then either add `~/.oi-version/bin` to your `PATH`:

```sh
export PATH="$HOME/.oi-version/bin:$PATH"
```

or, if you'd rather not touch `PATH`, point an existing PATH location at it
(see `oi-version link` below) — useful if something like
`~/.local/bin/openshift-install` already exists and is shadowing the one
oi-version manages.

## Usage

```sh
# See what's available on the mirror (newest first)
oi-version list-remote
oi-version list-remote --limit 0   # no limit

# Install a version (downloads + verifies sha256 + unpacks)
oi-version install 4.22.19

# Install and immediately switch to it
oi-version install 4.22.19 --use

# Switch between already-installed versions
oi-version use 4.21.3

# See what's installed locally, and which one is active
oi-version list

# See the active version / binary path
oi-version current
oi-version which

# Remove a version (use --force if it's the active one)
oi-version uninstall 4.21.3

# Point a PATH location (default: ~/.local/bin/openshift-install) at the
# oi-version-managed binary, instead of editing PATH
oi-version link
oi-version link /usr/local/bin/openshift-install
oi-version link --force   # replace/backup whatever is currently there
```

### `link`: fixing a shadowed `openshift-install`

If `which openshift-install` doesn't match `oi-version current`/`which`,
something earlier in `PATH` (often a manually downloaded binary at
`~/.local/bin/openshift-install`) is shadowing the version oi-version
manages. Running `oi-version link` points that path at oi-version's active
symlink instead, so it stays correct across future `oi-version use` calls
without ever needing to be re-run. If a real file already exists there, you
need `--force`; the existing file is renamed to
`<path>.pre-oi-version` rather than deleted.

### `list`/`list-remote` markers

```
* 4.22.19   # active version
+ 4.21.3    # installed, not active
  4.20.0    # not installed
```

## Layout

```
~/.oi-version/
  versions/<os>-<arch>/<version>/openshift-install
  bin/openshift-install -> ../versions/<os>-<arch>/<version>/openshift-install
  cache/
```

Override the data directory with `$OI_VERSION_HOME` or `--home`.

## Disconnected / internal mirrors

If you run an internal mirror with the same directory layout as
`mirror.openshift.com`, point oi-version at it:

```sh
oi-version --mirror-url https://mirror.example.internal/openshift-v4/clients/ocp/ list-remote
```

## Platform support

Host OS/arch is auto-detected. `openshift-install` is only published for
linux and darwin on amd64/arm64 — other platforms will produce a clear
error.

## Development

Common tasks are wired up in the `Makefile`:

```sh
make build        # build bin/oi-version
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
make run ARGS="list-remote --limit 5"
make clean
```

Tests cover HTML directory-listing parsing, checksum parsing, the full
download/verify/extract/install flow (against an in-process fake mirror),
and symlink/version-store management — no network access required.
