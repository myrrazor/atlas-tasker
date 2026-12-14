# Atlas Tasker Release Guide

The [latest stable release](https://github.com/myrrazor/atlas-tasker/releases/latest) lists the current published version and its hosted verification. This guide explains the release workflow and its proof gates.

The v1.17.1 cycle uses [public release gates](release/public-release-gates.md) as the release process. [Local and hosted v1.17.1 evidence](release/v1.17.1-release-evidence.md) records the checks and source commits. Publication results also belong on the [v1.17.1 GitHub release](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.17.1) so tags remain immutable. Historical [v1.17.0 evidence](release/v1.17.0-release-evidence.md) remains unchanged; v1.16 evidence stays in [v1.16.0-release-evidence.md](release/v1.16.0-release-evidence.md).

## Release States

- Source build: proves the local checkout can compile.
- Local rehearsal: proves packaging, install script behavior, and smoke flows against locally built artifacts.
- Hosted release proof: proves published GitHub assets, checksums, attestations, install, and packaged smoke.

A source build or local rehearsal is not enough to call the release ship-ready.

## Artifacts

Each hosted release tag should publish:

- `tracker_<version>_darwin_amd64.tar.gz`
- `tracker_<version>_darwin_arm64.tar.gz`
- `tracker_<version>_linux_amd64.tar.gz`
- `tracker_<version>_linux_arm64.tar.gz`
- `checksums.txt`
- `sbom-<tag>.cdx.json` (CycloneDX)
- `install.sh`
- `attestation-bundle.jsonl`

Each archive contains a single `tracker` binary. The release workflow attests the four archives, SBOM, and checksums file. The published installer is also checked against the tagged source during hosted verification.

## Local Rehearsal

```bash
VERSION=v1.17.1-rc1 sh scripts/preflight-release.sh
VERSION=v1.17.1-rc1 sh scripts/validate-rc.sh
VERSION=v1.17.1-rc1 ./scripts/release-rehearsal.sh
sh scripts/stability-smoke.sh
```

The preflight checks release script syntax and verifies the stamped `tracker version --json` contract. The RC validator checks public docs, examples, terminal output, CLI/slash-shell read parity, MCP read-profile tool presence, leakage, stale release strings, quickstart smoke, and local performance budgets without network access. The rehearsal builds the current binary, packages archives, generates checksums, verifies a local archive, serves local artifacts, installs through `scripts/install.sh`, checks the installed version metadata, and runs the packaged smoke flow.

For an isolated packaged rehearsal, configure its private `XDG_STATE_HOME/atlas-tasker/settings.json` with `default_project=false`, `agents.auto_install=false`, and `service.enabled=false`. The rehearsal creates APP explicitly and needs empty receiving replicas; separate RC validation covers ordinary init defaults. This keeps client configuration and Home services out of the packaging fixture (DEC-113).

Local vulnerability and SBOM proof is generated explicitly:

```bash
VERSION=v1.17.1-rc1 RUN_GOVULNCHECK=1 RUN_SBOM=1 sh scripts/preflight-release.sh
```

## Hosted Release Gate

Before public sign-off, a release actor must:

1. run `VERSION=v1.17.1-rc1 sh scripts/preflight-release.sh --hosted`
2. create a prerelease tag such as `v1.17.1-rc1`
3. let GitHub publish all four archives, the SBOM, `checksums.txt`, and `install.sh`
4. download at least one published archive
5. run `scripts/verify-release.sh` against that archive with attestation verification enabled
6. install from published assets through `scripts/install.sh`; the installer verifies checksums and attestations before copying the binary
7. run `tracker version --json` from the installed binary and compare it to the hosted tag, commit, build date, and platform
8. run the packaged smoke flow from the installed binary
9. record checksum, attestation, install, smoke, SBOM, vulnerability scan, and ship/no-ship evidence

Every tag, including release candidates such as `v1.19.0-rc1`, needs `docs/release/<tag>-github-release-notes.md` on the tagged commit. The release job publishes that file as the GitHub release body and fails if the file is missing, empty, or only whitespace.

Read [public release gates](release/public-release-gates.md) for the source of truth.

## Install

The one-line installer is for published releases after hosted proof is green:

```bash
curl -fsSL https://raw.githubusercontent.com/myrrazor/atlas-tasker/main/scripts/install.sh | sh
```

Prefer explicit verification for release candidates:

```bash
VERSION=v1.17.1-rc1 ./scripts/verify-release.sh ./tracker_1.17.1-rc1_darwin_arm64.tar.gz
VERSION=v1.17.1-rc1 BIN_DIR="$HOME/.local/bin" sh ./scripts/install.sh
```

`scripts/verify-release.sh` verifies checksums and GitHub artifact attestations by default:

```bash
gh attestation verify ./tracker_1.17.1-rc1_darwin_arm64.tar.gz --repo myrrazor/atlas-tasker
```

Set `VERIFY_ATTESTATIONS=0` only for local rehearsals or intentionally unattested artifacts.

`RELEASE_BASE_URL` must use `https://`; loopback `http://` is accepted only for local rehearsals with `ALLOW_INSECURE_RELEASE_BASE_URL=1`.

## Packaged Smoke Coverage

The packaged smoke flow should cover:

- workspace init
- project and ticket creation
- agent registration
- run dispatch
- checkpoint, evidence, and handoff
- gate/approval visibility
- doctor and repair
- release install path

The release evidence records the final proof transcript for the active train.
