# Changelog

## Unreleased

## v1.18.5 - Workflow consistency and Go toolchain security fix (2026-12-12)

[Download v1.18.5 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.5).

- Go toolchain moved to 1.26.12 ([#200](https://github.com/myrrazor/atlas-tasker/pull/200)). Fixes GO-2026-7052 (CVE-2026-97047), GO-2026-7051 (CVE-2026-97044), GO-2026-7049 (CVE-2026-97053), and GO-2026-7037 (CVE-2026-97048) in the standard library. CI, the release workflow, and the scheduled govulncheck workflow use this version.
- [#199](https://github.com/myrrazor/atlas-tasker/pull/199) addresses 44 P0–P2 findings against v1.18.4, plus two follow-up fixes. A project restore merges the selected project's history and keeps other projects and tickets created since the backup. Regenerate a restore plan made before this release. In the browser, **Run due now** handles due schedules in the displayed project, or the whole workspace when the schedule view is unfiltered. A non-owner tick runs human reminders and reports each skipped agent schedule.
- Imports and other mutations check duplicate IDs, invalid rows, missing relationship targets, and cyclic relationships before writing. Atlas bundle import keeps the destination workspace configuration. Jira CSV uses separate `Blocks` and `Blocked By` columns. Preview a pending CSV again after upgrading from a release that combined those columns.
- Review, dispatch, and saved views match across the CLI, TUI, browser, and MCP. `ticket move` to `in_review` and `ticket request-review` release the worker lease and send one local review wakeup per gate and named agent reviewer. Named and automatic dispatch recheck blockers and agent eligibility under the write lock. `bulk --view` uses the same filters and order as running the saved view.
- MCP `atlas.ticket.create` applies the same workspace template as `tracker ticket create`, including type, labels, reviewer, description, acceptance criteria, and policy when those fields are blank. Supply `type` unless the template defines it. With an explicit type and a missing template, Atlas keeps the name and adds a `template_not_found` warning.
- `tracker agent pending` reports `assigned_to_other` when the ticket is assigned to a different actor.
- `tracker init --integrations` asks in a terminal before creating the workspace or writing agent files. Selecting `none` skips client writes and still creates the board. A conflicting custom client entry is preserved and reported. `tracker uninstall` removes a default Grok CLI `atlas-tasker` entry in `~/.grok/config.toml` when the only extra field is `enabled = true`, and keeps entries with a real customization such as `enabled = false`, `env`, `cwd`, or `url`.
- A dependency cycle is a `conflict`: the CLI exits 4, MCP returns `conflict`, and the web board returns HTTP 409.
- Docs, site and plugin pins moved to v1.18.5. The `tracker version --json` samples on the CLI page and the JSON and exit codes page match a linux/amd64 binary built with the release workflow's flags on Go 1.26.12 (`go1.26.12`, platform `linux/amd64`, keys in the binary's alphabetical order, version stamped `v1.18.5`).

## v1.18.4 - Go toolchain security fix (2026-12-03)

[Download v1.18.4 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.4).

- Go toolchain moved to 1.26.11 to fix GO-2026-6859.
- golang.org/x/net moved to v0.62.0 to fix GO-2026-6866 and GO-2026-6860. That module release also moves golang.org/x/sync, golang.org/x/sys, golang.org/x/term, and golang.org/x/text to the versions it requires.
- Docs, site and plugin pins moved to v1.18.4. The `tracker version --json` samples on the CLI page and the JSON and exit codes page match a linux/amd64 binary built with the release workflow's flags on Go 1.26.11 (`go1.26.11`, platform `linux/amd64`, keys in the binary's alphabetical order, version stamped `v1.18.4`).

## v1.18.3 - TUI live-board and release rehearsal fixes (2026-10-31)

[Download v1.18.3 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.3).

- Release rehearsal commits the workspace files `tracker init` creates before it dispatches, so the smoke no longer stops with `dirty_repo`. The extra sync workspaces use separate directory names so their default projects do not clash. When `VERSION` is not set, it uses the latest `vMAJOR.MINOR.PATCH` git tag instead of a hardcoded version.
- The TUI watch loop follows SQLite `data_version` instead of index file mtimes. A commit that lands before the next tick is still loaded when a WAL spill moves the file stamp first and the commit itself does not move it again. If that generation cannot be read, the next tick still reloads instead of leaving the board on the last snapshot.
- Docs, site and plugin pins moved to v1.18.3.

## v1.18.2 - Quarantine, checksum and installer fixes (2026-10-31)

[Download v1.18.2 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.2).

- Install docs, README, Grok plugin manifest and reviewer steps, and atlastasker.com now pin v1.18.2 (`go install …@v1.18.2`, release binary `tracker_1.18.2_*`, Option A `VERSION=1.18.2`). The Option A checksum line matches both the bare names written from v1.18.2 on and the `dist/` names of older releases.
- Installer: `VERSION=1.18.1` and `VERSION=v1.18.1` both download release tag `v1.18.1`. A missing tag or asset prints `atlas-tasker: release <tag> not found at <url>` and exits non-zero. Leaving `VERSION` unset still installs the latest release.
- Docs: building from source requires Go 1.26.10 or newer.
- atlastasker.com hero install note shows the full published release version, matching the pinned `go install` and the rest of the site. The site contract test requires that note to use the same `vMAJOR.MINOR.PATCH` pin, so a minor-only label cannot drift again.
- Site docs: the `tracker version --json` samples on the CLI page and the JSON and exit codes page match a v1.18.2 linux/amd64 binary built with the release workflow's flags (`go1.26.10`, platform `linux/amd64`, keys in the binary's alphabetical order).
- Release `checksums.txt` lines are `<sha256>  <asset filename>` with no `dist/` directory. `sha256sum -c checksums.txt` now succeeds in the folder where the release assets were downloaded. `scripts/install.sh`, `scripts/verify-release.sh`, and `tracker update` still accept the `dist/<filename>` lines published through v1.18.1.
- `.tracker/quarantine/` is excluded from Git, the same way `.tracker/web-session.json` is. `tracker init` writes the rule for new shared and private workspaces. Existing workspaces, including ones created before this release, get it when `tracker doctor --repair` refreshes ignore rules, and a second repair does not add the rule again. Shared mode updates the managed block in the root `.gitignore` (`/.tracker/quarantine/`), private mode updates `.git/info/exclude`, and unmanaged mode ignores `/quarantine/` from `.tracker/.gitignore`. Ticket files stay tracked. Documented in the README, `docs/guides/doctor-and-repair.md`, `docs/troubleshooting.md`, `docs/command-reference.md`, the site FAQ and changelog, and the v1.18.1 known-issues note.

## v1.18.1 - Install, update and MCP approval fixes (2026-10-30)

[Download v1.18.1 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.1).

- Install docs, README, Grok plugin manifest and reviewer steps, and atlastasker.com now pin v1.18.1 (`go install …@v1.18.1`, release binary `tracker_1.18.1_*`, Option A `VERSION=1.18.1`). The site's Option A notes the macOS `shasum -a 256 -c -` substitute.
- Upgrading from v1.18.0 or older: those updaters call `gh attestation verify` without the release bundle, so `tracker update` fails without a GitHub token. Reinstall v1.18.1 with the installer or the no-script steps; from then on `tracker update` works without a token.
- `tracker backup remote restore-apply <PLAN-ID>`: applying the plan ID that `backup remote restore-plan` printed no longer fails with `remote checkpoint not found` (exit 3). Remote plans now record the target and checkpoint commit they came from (`source_remote_target`, `source_remote_commit`), and apply fetches that checkpoint again and applies exactly that plan. Passing a checkpoint ID still works; a local plan ID gets a clear exit-2 message pointing at `backup restore-apply`. `docs/command-reference.md`, `docs/backup-disaster-recovery.md` and the site's backup page show the plan-ID flow.
- `tracker backup restore-apply` and `backup remote restore-apply` (by plan ID or checkpoint ID): restoring a backup or checkpoint whose event log already reaches the restore event's id (for example one taken after an earlier restore) no longer stops with exit 7 `event append failed after canonical write` and a stuck `.tracker/mutations/_workspace-….json`. The restore event's id and logical clock are now assigned after the event log is swapped in, above both the restored log and every id the workspace has ever issued. Before a restore replaces the log, Atlas records the highest event id per project and the highest logical clock in `.tracker/event-watermark.json` (never part of a backup or sync bundle), and new events are numbered above it, so a local or remote restore never reuses the id of a discarded event that a sync peer may already hold. `tracker doctor` now reports issue code `event_id_reused` and lists `issues.event_id_reuse` (project, id, origin workspace, uids) when one workspace issued the same event id for two different events; `--repair` reports it but does not rewrite ids that peers already hold. `tracker doctor --repair` clears a workspace already stuck this way: it copies the journal entry to `.tracker/quarantine/<time>/mutations/`, appends the same event above the current max id and logs `renumbered _workspace #1 to #N and replayed it (journal backup: …)`. A pending journal whose id is taken by a different event is no longer treated as already applied. Documented in `docs/backup-disaster-recovery.md` and `docs/guides/doctor-and-repair.md`.
- `tracker init`: when another Atlas instance (or another application) already holds the Home port, such as `127.0.0.1:7432`, init no longer prints that URL as this workspace's Atlas Home with "service unverified". It still creates and registers the workspace and exits 0, and instead says the port belongs to another Atlas instance (naming its instance ID), not this one, and to set `service.port` in the machine `settings.json` to a free port or stop that instance. `--json` reports `service.url: ""`, `port_owner` (`other_atlas_instance` or `other_application`), `owner_instance_id`, `owner_url`, and service step status `conflict`. Documented in README, `docs/troubleshooting.md`, `docs/guides/home-and-workspaces.md` and the site Home page.
- `doctor`, `reindex`, `doctor --repair`: a truncated or unparseable ticket file no longer stops them with a bare `missing frontmatter end` (exit 1). `doctor` exits 7 and names the file; `reindex` indexes every other ticket and then exits 7 naming it; `doctor --repair` copies the damaged file to `.tracker/quarantine/<time>/` first and restores the ticket from its newest snapshot in the event log. A ticket the event log has never seen is backed up and left in place, and repair exits 7 naming it and its backup. `tracker board` and `tracker search` still exit 0 while a ticket file is damaged; they read the projection and do not scan ticket markdown. Documented in `docs/guides/doctor-and-repair.md`, README, and the site FAQ and exit-code table.
- Web: `tracker web open` now opens the same `?token=` session URL that `tracker web serve` prints, read from the workspace's private session file without rotating it, so a browser with no session cookie signs in instead of getting HTTP 401 "Atlas web session required". The token goes only to the browser, the printed line still shows the bare board URL, and non-loopback recorded URLs are refused. (rough edge 23)
- An interrupt (Ctrl-C/SIGINT or SIGTERM) now shuts `tracker serve` / `tracker web serve` down, including during startup ([#184](https://github.com/myrrazor/atlas-tasker/pull/184)).
- Installer: requires GitHub CLI 2.102.0 or newer (2.96.0 added no-login `gh release download`; 2.97.0 and 2.102.0 fixed `gh attestation verify` `--signer-workflow` and `--source-ref` matching bypasses) and checks `gh --version` before downloading, stopping with an upgrade message that names the minimum. Older `gh` (Ubuntu 24.04's 2.45.0, Debian 13's 2.46.0) can't download public release assets without a login and has no `gh attestation`. README, `docs/install-without-script.md`, `docs/guides/updating.md` and atlastasker.com name the same minimum and message.
- `tracker update`: checks `gh --version` up front for `--check`, `--dry-run` and `--yes` alike (before any network request) and stops with the same message, exit 2, when `gh` is older than 2.102.0. `--skip-attestations` or the `VERIFY_ATTESTATIONS=0` environment variable skips the check (and attestation verification; checksums are still verified). The Option A install steps in README, `docs/install-without-script.md` and atlastasker.com start with a real `gh` check (numeric, so unreadable output fails) that prints the installer's message plus the found version, or "gh not found". On atlastasker.com, Option A is now one copyable block identical to `docs/install-without-script.md`: a `set -e` subshell that stops after the check, before any download or verify, without closing the terminal, and removes its temporary folder on success.
- Installer: when the default `/usr/local/bin` isn't writable and `BIN_DIR` isn't set, the one-liner installs to `~/.local/bin` (creating it) and prints a `PATH` hint instead of failing. `USE_SUDO=1` opts in to `sudo` for `/usr/local/bin`; an explicit `BIN_DIR` is never redirected. Checksum verification stays mandatory.
- MCP: `tracker mcp approvals revoke --json` now reports `scope` (`workspace` or `machine`, as in `approvals list`) and `found`, so you can tell which store held the revoked approval.
- `tracker update`: verifies the release attestation with the installer's exact policy (`--bundle attestation-bundle.jsonl`, `--repo myrrazor/atlas-tasker`, `--signer-workflow myrrazor/atlas-tasker/.github/workflows/release.yml`, `--source-ref refs/tags/<tag>`), so an update without a GitHub token passes. A missing or empty bundle stops the update; there is no weaker fallback.
- MCP: `tracker mcp approve-operation` now stores approvals for machine-scoped tools such as `atlas.settings.grant_discovery` in the machine state dir, where the global MCP server looks for them, instead of the current workspace. Before, those calls failed with "operation approval not found". Machine-scoped approvals no longer need a workspace, and `tracker mcp approvals list`/`revoke` cover both stores and show each approval's `scope`.

## v1.18.0 - Grok plugin and install without curl | sh (2026-10-29)

[Download v1.18.0 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.18.0).

- Install docs, README, Grok plugin reviewer steps and atlastasker.com now pin v1.18.0 (`go install …@v1.18.0`, release binary `tracker_1.18.0_*`), and the README toolchain note matches `go 1.26.10`.
- README Grok plugin section and install fixes (pinned `go install`, accurate `GOTOOLCHAIN=auto` wording, PATH setup, Atlas Home note); atlastasker.com install section adds the Grok plugin, the verified release binary and pinned `go install`, labeled v1.18. Every footer credits "Built by myrrazor".
- Grok plugin reviewer steps (`docs/grok-plugin-review.md`) and `scripts/grok-plugin-smoke.py`, a standard-library MCP stdio smoke test that lists tools and calls `atlas_status`.
- Grok plugin manifest: `.grok-plugin/plugin.json` (version 1.18.0, MIT, logo `assets/brand/atlas-tasker-at-icon.png`) and a root `.mcp.json` that launches the installed `tracker mcp serve --global --tool-profile workflow --tool-name-style portable` over stdio, so Atlas Tasker can be listed in the Grok plugin marketplace as a local plugin.
- README documents every network endpoint Atlas Tasker can call and every credential or environment variable it reads, from a source audit, for Grok plugin marketplace review.
- `docs/install-without-script.md`: install without `curl | sh`, via a checksum- and attestation-verified release binary or a pinned `go install`, linked from the README Install section.

## v1.17.1 - Home and live-board stability (2026-10-02)

[Download v1.17.1 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.17.1).

- Atlas Home and browser boards retain private sessions across restarts, rotate tokens, reject expired cookies, and recover through a fresh local sign-in. Workspace session files stay excluded from Git.
- Live boards preserve saved-view filters, refresh reindexed ticket details and activity, and keep revision checks on unreconciled forms. Schedule and project forms show validation errors without losing typed input. The TUI detects writes made before its first refresh tick.
- Live polling retains SQLite connections and recovers after index replacement. Queries safely acquire connections during index replacement, sleeping tabs resync after their snapshot expires, and TUI polling coalesces slow reloads. Browser updates preserve active drags, keyboard focus, saved-view scope, and revision guards on stale drafts; drawer notes and acceptance criteria refresh. Cross-platform regression tests retain Linux file-descriptor/lock probes and verify replacement and cross-process writes on macOS.
- MCP board pagination keeps completed columns finished and reports unread counts. Flexible search still rejects malformed structured filters.
- Valid first-ticket creation can initialize an empty directory; invalid input leaves it untouched. Source and Go-installed uninstall previews and results identify the executable that remains installed.

## v1.17.0 - Chat-native boards and security hardening (2026-09-24)

[Download v1.17.0 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.17.0).

- `tracker board --style html` emits one self-contained, theme-aware board fragment for Meta Muse and other chats that render inline HTML. Cards show priority, labels, blockers, and expandable description, acceptance, relation, and review details. The MCP App shares the presentation. Both open with horizontally scrolling lanes and offer a keyboard-accessible switch to wrapping columns.
- `tracker board --style markdown` gives Grok Bot and other text-based chats a readable board when raw HTML is displayed as text. The generated agent guide and workspace instructions explain how to choose the host-supported format. `tracker init` also installs the generic guide when no detected client supplies one.
- Chat presentation for board and status: `tracker board --style chat` and MCP
  `atlas.board` / `atlas.status` `format=chat` (Grok: `atlas_board` /
  `atlas_status`) return a paste-ready Discord/Grokbot `ansi` code block with
  status colors. Default compact Markdown stays ANSI-free. Agents paste the
  `chat` field verbatim in chat streams and keep the Markdown table for Slack,
  Teams, and coding-agent transcripts.
- Scheduled wakeups survive request cancellation. MCP evidence and import paths stay within the workspace; sync identifiers and bundle filenames are validated. Bundle import rejects VCS and secret paths, including mixed-case and symlink variants. Collaborative authorization fails closed for unknown Atlas actors while preserving the owner and registered local agents.

Muse must render the HTML fragment and load the agent guidance for the new presentation to appear. Live Muse display of the Atlas renderer has not yet been verified. Grok Bot's ordinary chat showed raw HTML as text in a user test; its message font is controlled by the host.

## v1.16.0 - First-use and browser management (2026-09-15)

[Download v1.16.0 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.16.0).

- Provenance-verified install stays anonymous: GitHub CLI (`gh`) is required; local
  bundle verification does not need a GitHub login. Checksum or attestation failure
  still refuses the install. No checksum-only fallback.
- Ordinary path is install → `tracker init` → restart the client → ask for status or
  create a ticket. Init configures detected agents without a picker. The TTY picker
  is `tracker init --integrations` or bare `tracker integrations install`.
- Native skill roots: Grok `.grok/skills/atlas-worker/` (needs Grok project trust
  before inspect lists it), Codex `.agents/skills/atlas-worker/` (`.codex/skills`
  still lists on Codex CLI 0.144.5; migration removes byte-identical known generated duplicates, it
  is not a repair of unsupported Codex), Cursor detection accepts `cursor-agent`,
  OpenClaw shares `.agents/skills` with Codex.
- User-scoped MCP server name is `atlas-tasker` with `--global --tool-profile workflow`.
  Pinned `--workspace` serve remains the advanced alternative. A written file is
  configured or `pending_client_restart`, never connected. Atlas does not start
  agents or grant client trust.
- Atlas Home can create or attach a board (Atlas boards, discovery roots, or an
  existing directory after exact-path/purpose confirmation) and Kanban covers
  everyday tickets including **Delete ticket**, which retains the files and audit history (no restore).
  Home init does not write client MCP files.
- `tracker update` still replaces only the binary. Re-run `tracker init` or the
  documented scoped setup inside each workspace to refresh managed skills.
- Compatibility matrix and operator checks:
  [v1.16 client compatibility](docs/v1.16-client-compatibility.md). Browser
  contract: [v1.16 browser management](docs/v1.16-browser-management.md). Native discovery, MCP connection and actual model workflows are recorded separately for each tested client.

PR #158 multi-agent demo assets and the v1.15 Grok recording provenance are
unchanged.

## v1.15.0 - Atlas Home And Agent Setup (2026-09-14)

[Download v1.15.0 and read its verification results](https://github.com/myrrazor/atlas-tasker/releases/tag/v1.15.0).

Atlas Home, simpler first use, and a polished terminal table. This release includes the compatible v1.14 implementation.

- `tracker init` creates the first project, registers the workspace, configures supported coding agents, enables local checkpoints, and makes Home available. Repeating setup preserves identities and explicit opt-outs. Bare `tracker` starts or reuses one local Home service from any directory.
- Home brings workspace discovery, project Kanban boards, attention, search, activity, backup health, and settings together. Registry repairs change pointers; workspace files remain authoritative.
- Terminal and TUI boards default to aligned, colored ticket tables. Long lists remain navigable; `--style kanban` selects cards and terminal `--style legacy` retains the old grid. JSON and Markdown remain available.
- Global workflow MCP registration exposes workspace-aware tools, resources, notifications, native Markdown, and a read-only MCP App board for compatible hosts. High-impact operations retain explicit approvals. Actor and reason rules are unchanged.
- Checkpoints stay outside source Git. Existing macOS backup histories remain attached to their original state directory; conflicting histories require repair. Remote verification and restore apply remain bound to the exact checkpoint and stored plan.
- `tracker uninstall` previews verified Atlas software and managed integration entries; `--yes` applies removal while preserving boards, events, registry pointers, and backups. Provider guidance also supports `/uninstall`.
- Grok Build registrations use portable underscore tool names (`atlas_status`) via `--tool-name-style portable`. Other clients retain canonical dotted names. Init resolves detected clients from PATH; Home shows user and project registrations with their actual command and restart status. Project commands use bare `tracker` when PATH resolves to the intended executable.
- `mcp serve`, `mcp tools`, and `mcp schema` default to the workflow profile; explicit `--tool-profile read` / `--read-only` remain available. The MCP library still treats empty profile as `read`. Opt-in MCP bootstrap creates a default project and registers it with Home, including hollow `.tracker` trees. Long directory names use a readable project key, and nested help such as `tracker ticket help` works outside a workspace.
- Personal queues and `next` include assigned backlog as pending work without claiming or promoting it. Executable ready and unblocked work stays ahead of that category.
- Source and Go installs can record a verified receipt during init/setup, making software-only uninstall available while preserving other installations and all tracker data.
- README and website show fresh dark product captures and a real Grok Build MCP status-and-ticket session. That recording used synthetic tickets on a v1.15 source build (Grok Build 4.6 xhigh). The favicon uses the A from the Atlas wordmark.
- README, migration and command guides, marketing pages, and website documentation describe this release. The one-line installer is the normal install path; each workspace still needs `tracker init` and an agent restart. Static site essentials include a favicon, sitemap, robots.txt, social metadata, and a custom 404, with no cookie banner or nonessential tracking.

See [the v1.15 implementation contract](docs/v1.15-implementation.md). The GitHub release page records hosted verification.

## v1.14.0 (release candidate)

Seamless agent setup and automatic verified backup. This is an implementation candidate, not a published release.

- `tracker setup` is one cohesive pass: detect agents, refresh the existing atlas-worker skill, register MCP, map team identities, write managed mode, and optionally enable an already-added backup target. After enable it runs one first checkpoint and remote verify. `--yes` is still not backup consent. Setup never installs the user scheduler and never infers origin.
- Six provider adapters (Codex, Claude Code, Cursor, OpenClaw, Grok, Generic) stay transactional. Unmanaged `atlas` MCP entries and custom text outside instruction markers are not rewritten. `tracker update` replaces only the binary.
- Automatic local checkpoints stay in an isolated bare Git repository. Off-device publication is fast-forward only onto `refs/atlas/backups/<workspace>/<replica>`. Push success is not `verified` until ls-remote plus a fetch into an empty temporary repo shows the commit, tree, and manifest. Verification is remembered per target; a blocked or switched target is not reported as verified. Mutations stay available when backup is offline or diverged. Local destructive operations can still proceed after a local checkpoint if only the remote publish failed.
- Read-only MCP tools `atlas.context`, `atlas.status`, and `atlas.backup.status` never return backup URLs or credentials. High-impact tools stay hidden from ordinary setup.
- Recovery uses the existing restore-plan/apply boundary with `backup_restore` governance. Disposable `file://` remotes require `--allow-local-file` on add and edit (DEC-088) and are not an off-device claim. Leading or trailing whitespace on a target URL cannot skip that flag.

Remaining before a published v1.14.0: real-client sessions for the five named hosts, real user-level scheduler enablement, macOS installer matrix, the 10k/100k/10k soak, and an owner-authorized private remote disaster drill. Procedural SHA/attestation ceremony is waived as a gate.

## v1.13.0 - Workflow Consistency

- Canceled work has a separate board column across CLI, JSON, TUI, and web, and the web move control includes canceled. Board and ticket views show assignment directly.
- CLI mutations consistently resolve explicit, environment, or configured actors, with no silent owner fallback. Non-review claims on another assignee's ticket conflict, and new schedules require future times.
- Pair/crossfire/swarm presets set an effective workspace reviewer, new projects inherit completion policy, and applying review presets clears project open overrides. Approval checks separation-of-duties permissions and review-gated completion requires the review lifecycle.
- MCP adds project creation, heartbeat, priority, label add/remove, and ordinary ticket editing. Explicit `--init-if-missing` can bootstrap a named existing workspace at server startup. Read defaults, strict schemas, separate client registration, and external high-impact approvals remain.
- Generated goal and integration guidance uses resolved identities and portable paths; Generic and Grok skills no longer share a destination. Setup defaults, reason requirements, same-status no-ops, and OpenClaw global writes are documented accurately. Empty unmanaged project directories no longer break doctor, and ticket help names the `show` alias.

## v1.12.0 - Agent Setup And Documentation

- The verified shell installer offers optional coding-agent setup in the current directory through the controlling terminal, including `curl | sh`. It defaults to No and supports `SKIP_INTEGRATIONS=1`; unattended installs never wait for input.
- Integration setup preserves buffered answers and treats `none`, cancellation, and EOF as a successful skip. Invalid or canceled integration installation no longer bootstraps a workspace.
- `web.lang` accepts every shipped catalog: English, Spanish, Indonesian, Chinese, Japanese, and Korean. The schedule workspace remains English-only.
- README and public Docs/Connect Your Agent now cover `tracker update`, all six guidance targets, MCP client registration, both stdio formats, exact tool profiles, and the complete ticket/review/wake-up workflow.
- Public web screenshots use a reproducible synthetic workspace with owner name `User`. README, website, and social preview reuse the current side-by-side web UI wordmark; personal contact and author metadata are removed from current public files.
- CI adds real terminal installer scenarios and an MCP stdio workflow/profile harness on macOS and Linux. [v1.12 release evidence](docs/release/v1.12.0-release-evidence.md) tracks source validation and approval; hosted verification is recorded on the release pages.
- Public site metadata uses the production `atlastasker.com` domain, and its security contact uses GitHub private vulnerability reporting.

## v1.11.0 - MCP Loop, Self-Update, And Local Hardening (2026-09-09)

Merged release train: [#131](https://github.com/myrrazor/atlas-tasker/pull/131), [#132](https://github.com/myrrazor/atlas-tasker/pull/132), [#133](https://github.com/myrrazor/atlas-tasker/pull/133), [#134](https://github.com/myrrazor/atlas-tasker/pull/134). Hosted RC checks, attestations, clean install, packaged smoke, and the owner stable decision are recorded in [v1.11 release evidence](docs/release/v1.11.0-release-evidence.md).

- Local security hardening: archive/compact path containment and symlink fail-closed checks; OpenClaw `--global` install validates home destinations; init uses `0700` for sensitive `.tracker` paths and seeds a managed `.gitignore` local-ignore block; `config.toml` and MCP approval/audit dirs use private modes; ticket create/comment emit soft secret-like content warnings; security docs refreshed for the current local-first posture.
- `tracker integrations detect` and interactive `tracker integrations install` discover local coding agents and let you checkbox-select which integrations to write; `tracker init --integrations` / `--skip-integrations` control the post-init prompt.
- Added `tracker update` for production self-updates: check/dry-run/apply against GitHub releases with checksum verification, optional `gh attestation verify`, and atomic binary replace.
- MCP workflow profile covers the real agent loop: ticket create/assign/link/unlink/approve/reject/complete, agent create/edit/enable/disable, team apply, goal brief, and wake-up list/view/ack. `atlas.ticket.complete` is a normal workflow write (no operation-approval token); provider merge/sync/archive tools stay high-impact.
- MCP stdio accepts both newline-delimited JSON-RPC and LSP-style `Content-Length` frames.
- Same-status `ticket move` is a no-op across CLI, MCP, and bulk (matching the web board). Bulk operations with per-ticket failures exit non-zero (conflict → 4) while still printing the result envelope on stdout.
- `tracker init` refuses nested workspaces under an existing root, and a plain re-init prints `already bootstrapped`.
- `ticket show` aliases `ticket view`; unknown ticket/agent/bulk/integrations/mcp subcommands exit 2. `--type` is required on create unless a template supplies it. `ticket create` and `ticket move` resolve `--actor` the same way claim does (no silent `human:owner` flag default).
- Open completion mode can `ticket complete` from `in_progress` without the three-step request-review → approve → complete path.
- `integrations install` gains `cursor` and `grok` targets, writes generic/cursor/grok blocks into root `AGENTS.md`, and supports `openclaw --global` for `~/.openclaw/skills`.
- Docs honesty: KNOWN_LIMITATIONS #100, installation/getting-started RC wording, AGENTS.md actor/same-column notes, and MCP one-liner framing warnings.

## v1.10.0 - Local Web UI And Agent-Ready CLI (2026-09-08)

Hosted RC checks, artifact attestations, clean installation, packaged smoke, and the owner stable decision are recorded in [v1.10 release evidence](docs/release/v1.10.0-release-evidence.md).

- Transactional index recovery, consistent workspace guards, webhook JSON redaction, installer symlink rejection, loopback listener validation, and assignment-aware promotion recommendations.

- The SQLite index now rebuilds itself when it is missing or stale. Every workspace open compares a fingerprint stamped into the index (event-log lines, ticket files) with the sources on disk and, on a mismatch, rebuilds under the write lock before answering — `board`, `ticket view`, the TUI, `web serve`, and `mcp serve` alike. A deleted `index.sqlite` used to print an empty board with exit 0, looking exactly like data loss. The rebuild announces itself once on stderr (`[tracker] index.sqlite was missing or stale; rebuilt it from markdown and events (events=13 tickets=5)`); the next command is quiet, an empty workspace stays silent, and a workspace upgraded from a release without the stamp rebuilds exactly once.
- `tracker doctor` stops blessing a stale index. It compares the stamped fingerprint with the sources and reports drift as `repair_needed` (exit 7) with both fingerprints in the message, instead of `doctor ok` computed from the markdown alone. `doctor --json` (with or without `--repair`) gains an `index` object (`stale_before_repair`, `rebuilt`, `stored_fingerprint`, `current_fingerprint`). A byte-corrupt index still stops every command with exit 7, but `tracker reindex` now recovers it instead of failing with the same exit 7 it was meant to fix, and `mcp serve` maps that case to `repair_needed` rather than leaking the raw sqlite error.
- Atlas has a local browser UI. `tracker web serve` starts a loopback-only server with a welcome dashboard at `/`, the Kanban board at `/board`, a schedule workspace at `/schedule`, and a read-only settings page at `/settings`. `tracker web open` reopens the last recorded URL and fails fast when that server is down, `tracker web status` reports it, `--read-only` disables every web mutation, and the runtime state file is removed on shutdown. Everything is server-rendered through the same `QueryService`/`ActionService` paths as the CLI — no hosted mode, no login system, no second database, no external requests.
- The web UI is restyled to the atlas.pen visual system: same layout — topbar, filter row, six workflow columns, right-hand ticket drawer — with a new skin. Deep-navy surface tokens from the pen spec (#0B0F14 background, #68A9FF accent, semantic status hues), vendored Geist and Geist Mono variable fonts (Inter dropped), mono ticket keys and counts, column accent bars, and tinted status, priority, and schedule-state pills. Semantic color stays on compact indicators, so the colored left card borders are gone. Drag-and-drop, drawer motion, reduced-motion behaviour, and the responsive breakpoints are untouched, and board and drawer controls keep 44px touch targets on phones.
- The welcome page gives cross-project orientation before card-level work: a borderless project ledger with real counts, a recent-change rail, and guarded project creation behind the same origin/CSRF/read-only gates as everything else. Web identity falls back from `web.owner_name` to `actor.default` to the OS username.
- Web sessions are deliberately boring: a random per-process token in a strict same-site cookie scoped to the server's port (so two workspaces can be served at once), origin and CSRF checks on every mutation, a strict CSP, and no CORS.
- BREAKING: `--unsafe-host` is gone. `tracker web serve` now rejects any non-loopback host outright — the board has no remote identity, authorization, or TLS story, and a warning does not contain exposure on an untrusted network.
- The board and welcome chrome speak six languages: English, Spanish, Indonesian, Chinese, Japanese, and Korean. Resolution is `?lang=`, then `web.lang`, then `Accept-Language`, then English; ticket titles, comments, labels, actors, and audit reasons stay exactly as stored. Two honest gaps: `tracker config set web.lang` still validates only `en`, `es`, and `id` — reach `zh`/`ja`/`ko` through the in-page language switcher or `Accept-Language` for now — and the schedule workspace is English-only.
- Tickets can carry a one-time schedule. `tracker schedule set <ID> --at <RFC3339> --runner <actor>` makes the runner the assignee so scheduling and workflow ownership cannot drift; `schedule list` and `schedule history` report what is pending and what completed; `schedule clear` removes the schedule without touching the assignee. `schedule tick` triggers everything due: a human runner gets a reminder through the existing notification sinks, an agent runner gets an Atlas wakeup, and command-mode agents launch their configured worker. Tick is a deliberate one-shot so cron, launchd, or whatever already owns cadence on your machine controls it — Atlas does not grow a daemon. Terminal tickets cannot be scheduled, and agent schedules are `human:owner`-only because they can start a local process.
- The `/schedule` workspace shows the same schedules as a week strip and day timeline, with set, clear, and run-due-now available as native forms.
- MCP gains `atlas.schedule.list`, `atlas.schedule.history`, `atlas.schedule.set`, and `atlas.schedule.clear`. Tick stays CLI-only on purpose: execution cadence belongs to the owner's scheduler, not to a connected agent.
- `--json` now works on every command the agent skill tells agents to run. `ticket create/edit/archive/assign/priority/label add/label remove/link/unlink/comment/claim/release/heartbeat` all printed through the versioned envelope already but never registered the flag, so `--json` came back as an unknown flag. `project create`, both `policy set` commands, `reindex`, and `config get/set` picked it up too, and a test walks the command tree so the next command that forgets it fails the build. Five surfaces stay out by design: `mcp serve` (owns stdout for JSON-RPC), `shell`, `tui`, `web serve`, and `web open`.
- `tracker init --json` reports the canonical workspace root and the scaffolding it laid down. Re-running reports an empty `created` list, which is how a script tells "already bootstrapped" from "just bootstrapped".
- BREAKING: `tracker board --json` returns `columns`, not `Columns` — the only PascalCase key left in the JSON contract.
- Forbidden workflow transitions are conflicts now: exit code 4 in the CLI (previously 1) and HTTP 409 on the web, for single and bulk operations alike. Dropping a card on its current column is a no-op instead of a "forbidden transition: ready -> ready" error.
- Behavior change: running tracker in a directory that never went through `tracker init` is exit 2 now, instead of silently scaffolding a stray `.tracker` and reporting an empty-but-"healthy" board. From a subdirectory of a real workspace the error names the root to run from, and a refused read leaves nothing behind. `doctor` gets the same guard — it used to bless the stray directory it had just created. Only `init` and `integrations install` create a workspace.
- `invalid status` errors finally say what the legal values are — `(valid: backlog, ready, in_progress, in_review, blocked, done, canceled)` — everywhere a status is typed: `ticket create`/`ticket move`, `bulk move`, the TUI dialogs and slash commands, and the web board. The `--status` flag help on `ticket create` and `ticket list` enumerates them too, matching what invalid ticket types already did.
- `tracker --help` teaches the happy path instead of opening on an alphabetical wall of ~70 commands: the root help now explains what Atlas is and walks `init` → `project create` → `ticket create` → `board`.
- When the last blocker of an agent-assigned ticket reaches `done`, Atlas now moves the dependent from `backlog` to `ready` itself before waking the agent. The move is an ordinary `ticket.moved` by the system actor `agent:atlas` with the reason `unblocked: APP-1 completed by human:owner`, chained to the completion by correlation and causation ids. Before this the wakeup fired — `agent.work_available` event, notifier line and all — but `tracker next`, `agent available`, and `queue` came back empty for the woken agent, because the ticket the wakeup pointed at was still in `backlog` and no query showed it. Promotion is best-effort: if it fails, the completion still succeeds and the wakeup lands with `promoted: "false"` and a `promotion_error` in its metadata (a move that died after its canonical write leaves the wakeup `failed` and pointing at `tracker doctor --repair`, which replays it). A ticket someone set to `blocked` by hand is woken but not moved.
- Queues show unblocked backlog. `tracker queue` and `tracker next` gain an `unblocked_for_me` category — backlog tickets whose blockers are all `done`, ordered right after `ready_for_me` — and `agent available` lists the ones an agent may act on (its own, or unassigned and claimable) with action `promote` and the `ticket move <ID> ready` as the first suggested command (`backlog -> in_progress` is not an edge). This is how human-assigned and unassigned dependents surface, since only agent-assigned ones are promoted automatically; a human-assigned one shows only in that human's `queue`/`next`. Backlog that never had blockers is untouched and still reports `not_ready_status`.
- A write that dies between its canonical file and the event log no longer loses its mutation journal to the next write. The event never landed, so the next write draws the same event id and used to overwrite the journal entry, leaving canonical, event log, and projection disagreeing while `doctor` reported nothing pending. `journal.Begin` now refuses a pending entry with `repair_needed` and `run 'tracker doctor --repair'`, which replays the stranded event.
- `tracker mcp serve --workspace <path>` pins the server to a repo. User-scoped registrations (`claude mcp add --scope user`, a global Codex `mcp_servers` entry) start the server wherever the client happens to be, which showed up as `not_found` for tickets sitting right there in the terminal. The path is checked before serving: missing is `not_found`, present but un-initialized says to run `tracker init` there.
- Added `tracker integrations install openclaw`. The `atlas-worker` skill lands in `.agents/skills/`, OpenClaw's repo-local skill root, and `AGENTS.md` gets its own marker pair so the codex and openclaw blocks stop overwriting each other. The shared `~/.openclaw/skills` copy stays a manual step; the generated guide has the one-liner. The skill gates itself on the `tracker` binary through OpenClaw's `requires.bins` metadata.
- Fixed skill frontmatter that never parsed: the generated `description` contained a bare `": "`, which is not a legal plain YAML scalar, so the `atlas-worker` skill's frontmatter was unreadable for every target. Descriptions now lead with the phrases that should activate them, and a test parses what we generate.
- Rewrote the root `AGENTS.md` for agents *using* Atlas instead of building it — don'ts first (writes need `--actor` and `--reason`, `project create` takes neither, a forbidden transition is a deliberate exit 4, the browser board is human-only), then the loop with real `--json` output, the status-edge table, and exit codes 0..7. `CLAUDE.md` imports it. The old v1 contributor guide moved to `docs/v1-agents-archive.md`.
- Exports, backups, audit artifacts, and goal artifacts now fail closed on symlinked inputs. Following a link could copy files from outside the workspace into a shareable artifact, and silently skipping it would produce an incomplete artifact without saying so, so the operation errors before anything is written.
- The build supply chain is pinned: every third-party GitHub Action in the CI and release workflows references a reviewed commit, those workflows run with `contents: read` and only the publish job elevates the three permissions it needs, an executable policy check keeps both true, and `govulncheck` now runs weekly in CI.
- Go moved to 1.26.6 and the reachable vulnerable modules (the Markdown and text renderers) to their first fixed versions; CI and release jobs are required to use the same runtime as `go.mod`.
- Added a static marketing site under `site/`: landing page, a first-board walkthrough, CLI and MCP reference pages, a docs section, a changelog page, privacy and terms, `llms.txt`, `robots.txt`, a sitemap, `security.txt` — and intentionally no analytics.
- README: added the `go install` line, a web board section with screenshots, and pointed the agents section at `AGENTS.md`. Fresh web screenshots (board and schedule at desktop and phone widths, plus the welcome dashboard) live in `docs/assets/`.
- Smaller web fixes along the way: rejected form posts re-render the board in place with the real error and everything the user typed echoed back, saved views respect the project/assignee/type filters, and `--open` works on Windows.

## v1.9.1 - Agent Loop README And Table Polish (2026-06-16)

- README now shows how to hand tickets to Claude Code, Codex, or OpenClaw-style agents through an Atlas-tracked agentic loop.
- List output across the CLI and TUI moved to real terminal tables: rounded muted borders (ASCII under `NO_COLOR`), bold accent headers, and content-hugged columns that only clamp when the terminal is narrower than the data. Cells keep their semantic badge colors, the board groups each workflow column once and omits empty ones, and the TUI highlights the selected row.
- No storage, schema, or command behavior changes.

## v1.9.0 - First Stable Release (2026-06-10)

Everything from both release candidates, finalized. The hosted proof for `v1.9.0-rc2` (checksum + attestation verification, clean-directory install from published assets, version metadata match, packaged smoke) is recorded in `docs/release/v1.9.0-release-evidence.md` along with the owner ship decision.

- The TUI opens with a branded splash (chrome-blue ATLAS TASKER art, any key skips, degrades cleanly on narrow and NO_COLOR terminals).
- All terminal colors now come from one brand palette (`internal/theme`): electric-blue primary, adaptive light/dark pairs, semantic status hues, and a real priority scale (critical/high/low) instead of uniform gray badges.
- Brand assets are committed under `assets/brand/` and the README wordmark is served from the repo.
- New `tracker gh` command family wraps the GitHub CLI: `status`, `prs`, `view`, `checks`, `create-pr`, `request-review`, and `import-url`. `create-pr` opens the pull request and links it as a ticket change in one audited mutation; everything degrades to a clear "install GitHub CLI" repair message when `gh` is missing.
- CLI color output now reaches the terminal intact: the display sanitizer preserves the SGR styling Atlas emits itself while still stripping every other escape sequence, so `tracker board` no longer prints `[90m` residue in color-capable terminals. Truncation drops styling cleanly instead of slicing escapes in half.
- README rewritten around the published release candidate: one-line verified install, terminal screenshots, demo GIF, and the agent workflow story.
- `tracker team` applies ready-made agent team presets (solo, pair, swarm, crossfire): agent profiles, the standard-build runbook, separation-of-duties permissions, and the matching completion gate in one idempotent command with `--dry-run` preview.
- Agent skill packs teach the full autonomous loop: bootstrap via team presets, wake-up acknowledgement, blocker reason codes, and the claim-build-review-handoff cycle. The Claude pack now installs to `.claude/skills/atlas-worker/` (modern Claude Code layout).
- The TUI gained an in-app help guide.
- Five superseded long-lived branches were retired with documented receipts (`docs/release/branch-cleanup-receipts.md`).

## v1.9.0-rc1 - First Public Release Candidate (2026-06-10)

- Published GitHub prerelease with archives for darwin/linux on amd64/arm64, `checksums.txt`, a CycloneDX SBOM, build attestations, and the installer script.
- Hosted release proof is green: checksum + attestation verification, clean-directory install from published assets, version metadata match, and packaged smoke.
- Go toolchain moved to 1.26.4 to clear stdlib govulncheck findings (GO-2026-5037, GO-2026-5039).
- Agent wake-ups now fire for `backlog` and `blocked` tickets when their last dependency completes; failed wake-up recording leaves a visible `failed` record instead of disappearing.
- A corrupted projection index now exits `repair_needed` with `tracker doctor --repair` guidance instead of leaking the raw sqlite error, and read-only `doctor` diagnoses it.
- Local planning docs and variant scratch trees are gitignored so they cannot ride along in a public push.
- v1.9 release-readiness work adds agent work queues, skill packs, wake-ups, workflow fixes, and this public cleanup pass.
- MIT license is committed.
- Public docs now point at the current v1.9 readiness state while historical v1.8 evidence remains available.
- Search now supports multi-word `text~` queries and reports invalid structured search input as `invalid_input`.
- v1.8 release-candidate polish is implementation-complete on the stacked PR train.
- Local RC proof for `v1.8.0-rc1` is green: tests, vet, RC validation, stability smoke, release rehearsal, `govulncheck`, SBOM generation, proof-log leakage scan, and CSO closeout.
- Hosted release assets, checksums, attestations, install smoke from published assets, and packaged smoke from a hosted binary remain blocked until a release actor creates and verifies the GitHub prerelease.
- PR-811 fixes installer verification, HTTPS-only release downloads by default, CI security gates, release SBOM publication, terminal control-byte sanitization, README/tutorial copy-paste issues, and release evidence for v1.7 carry-forward findings.
- Stable public release remains blocked by hosted proof, human docs/aesthetic review, and unresolved/deferred v1.7 governance-security carry-forward verdicts.

## v1.8.0-rc1 - Local RC Proof Complete

- Rewrote the public README and OSS metadata for first-time GitHub readers.
- Added public docs for installation, quickstart, tutorials, concepts, command references, troubleshooting, doctor/repair, release verification, and agent workflows.
- Polished terminal, Markdown, and TUI output with width-aware layouts, render tokens, `NO_COLOR`, plain output, ASCII fallback, and better empty states.
- Added Codex, Codex `/goal`, Claude Code, generic agent, and MCP workflow guides.
- Added demo workspace scripts, prompt packs, terminal transcripts, and screenshot-friendly examples.
- Added release preflight, `tracker version`, packaged rehearsal, SBOM/vulnerability proof hooks, and offline RC validation.
- Added final release evidence, launch checklist, release notes, and no-ship decision for missing hosted proof.

## Pre-Public Work

The v1.0 through v1.7.1 tracks were internal release-candidate implementation trains. They built the local tracker, agent orchestration, collaboration, release tooling, MCP RC adapter, and v1.7 trust/governance/security surfaces.
