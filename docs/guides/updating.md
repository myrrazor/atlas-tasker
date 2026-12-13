# Updating Atlas Tasker

`tracker update` checks GitHub Releases for a newer Atlas binary. Applying an update downloads the
archive for the current operating system and architecture, verifies its checksum, verifies its GitHub
build attestation by default, and replaces the executable that ran the command.

## Check Before Replacing Anything

```bash
tracker update --check
tracker update --check --json
tracker update --dry-run
```

`--check` reports whether a newer release is available. `--dry-run` also resolves the target archive
but does not download it or replace the executable. Stable JSON statuses are `up_to_date`,
`update_available`, `would_update`, and `updated`.

## Apply The Latest Release

```bash
tracker update --yes
tracker version --json
```

Atlas requires `--yes` before it replaces the current executable. The install directory must be
writable by the current user. Replacement is staged next to the existing binary, preserves its file
mode, and uses a single atomic rename. If that fails, the old executable stays in place.
For a script install with a matching receipt, the updater records the new version and hash
so `tracker uninstall` can verify it. A receipt write failure produces a warning.

Attestation verification uses `gh attestation verify`, so GitHub CLI **2.102.0 or newer** must be
installed unless you explicitly skip attestations (`--skip-attestations` or `VERIFY_ATTESTATIONS=0`,
see below). That is the same floor as the install
script: 2.97.0 and 2.102.0 fixed `gh attestation verify` signer-policy bypasses
([GHSA-mm27-mwq9-fr5g](https://github.com/cli/cli/security/advisories/GHSA-mm27-mwq9-fr5g),
[GHSA-4mq3-hpgx-9cx8](https://github.com/cli/cli/security/advisories/GHSA-4mq3-hpgx-9cx8)). With an
older `gh`, `tracker update` stops before verifying with:

```text
Atlas Tasker needs GitHub CLI (gh) 2.102.0 or newer. Upgrade it from https://cli.github.com/ (distro packages are often older) and re-run.
```

Skipping attestations still verifies `checksums.txt`, but it gives up the additional
build-provenance check.

## Pin Or Reinstall A Version

```bash
tracker update --version v1.11.0 --dry-run
tracker update --version v1.11.0 --yes
```

A same-version target reports `up_to_date` and leaves the binary unchanged. A downgrade
fails unless it is explicitly allowed. Add `--force` for an intentional reinstall or downgrade:

```bash
tracker update --version v1.11.0 --force --yes
```

An unstamped source build can report a module tag from a tagged checkout or Go install, otherwise `dev+<commit>` with VCS metadata or `dev`. That version string does not establish hosted release provenance; the updater still verifies downloaded release assets.
The examples above pin a historical release. The [latest release page](https://github.com/myrrazor/atlas-tasker/releases/latest)
identifies the current stable version and records its hosted verification.

## What Update Does Not Change

The command updates the binary and any matching script receipt. It does not edit workspaces, refresh
agent-integration files, register MCP clients, or change agent/provider configuration. Skills do
not refresh automatically. After a binary replace, re-run `tracker init` **inside each
workspace**, or the documented scoped setup / explicit install:

```bash
tracker init
# or one target:
tracker integrations install codex
```

See [coding-agent integrations](agent-integrations.md) for all six targets and
[release verification](release-verification.md) for the difference between a local build and a
published release.

## How The Attestation Is Verified

`tracker update` checks a release the same way the install script does. Next to the archive and
`checksums.txt` it downloads the release's `attestation-bundle.jsonl`, then runs:

```bash
gh attestation verify tracker_<version>_<os>_<arch>.tar.gz \
  --repo myrrazor/atlas-tasker \
  --bundle attestation-bundle.jsonl \
  --signer-workflow myrrazor/atlas-tasker/.github/workflows/release.yml \
  --source-ref refs/tags/<tag being installed>
```

The bundle is checked locally, so no GitHub login or `GH_TOKEN` is needed. The attestation has to
come from the release workflow and from the exact tag you are installing; an attestation from another
workflow or another tag fails. If the release has no `attestation-bundle.jsonl` (or it is empty),
the update stops with "refusing to update" and leaves the binary unchanged. It never falls back to a
weaker check.

Two explicit opt-outs skip provenance, and both still verify `checksums.txt`:

- `tracker update --skip-attestations`.
- The environment variable `VERIFY_ATTESTATIONS=0` (exactly `0`). `tracker update` treats it the
  same as `--skip-attestations`: no `gh` version check and no `gh attestation verify`. The install
  script reads the same variable and then neither requires `gh` nor verifies the attestation.

Both are meant for local, unattested test fixtures. Don't set `VERIFY_ATTESTATIONS=0` in a shell
profile or CI environment where real updates run.
