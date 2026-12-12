# Driving Atlas Tasker

Atlas Tasker (`tracker`) is a local-first issue tracker that lives in the repo: tickets are
markdown files at `projects/<KEY>/tickets/<ID>.md`, every tracked mutation is an append-only event under
`.tracker/`, and the SQLite file next to them is a rebuildable index, never the source of
truth.

This file is for agents **using** the tracker. If you are contributing to Atlas itself, read
[CONTRIBUTING.md](CONTRIBUTING.md); the archived v1 contributor guide is at
[docs/v1-agents-archive.md](docs/v1-agents-archive.md).

## Read this part first

- **Pass `--actor` and `--reason` on every tracked write.** The CLI always requires an actor;
  omitting `--actor` resolves through `TRACKER_ACTOR` or `actor.default`, and if neither is set the
  command fails with `actor is required` (exit 2). A reason is recommended for ordinary CLI writes
  and required for security-sensitive, protected, scheduling, and other guarded actions.
  Do not rely on a silent `human:owner` default. `--actor` is `human:<name>` or
  `agent:<agent-id>`; a bare `agent:` is exit 2. MCP tracked-write tools require `actor` and
  `reason` in the call; they do not use the CLI actor fallback.
- **`tracker project create` takes neither.** Projects are containers, not tracked
  mutations. Passing `--actor` there is an unknown-flag error. The matching
  `atlas.project.create` MCP tool likewise accepts only `key` and `name` and records no event.
- **Exit 4 on a status change is the workflow working, not a crash.** Only some status edges
  exist. `backlog -> in_progress` is a forbidden transition and always will be; go through
  `ready`. Moving a ticket to the status it already has is a no-op (CLI, MCP, bulk, and web).
  A real forbidden edge still exits 4.
- **Do not edit `.tracker/` or the ticket markdown by hand.** Writes go through the CLI or MCP so
  the event log, the index, and the lease state stay in agreement. The SQLite index rebuilds
  itself when it is missing or stale (one `[tracker] ...rebuilt it...` line on stderr), and
  `tracker doctor` reports drift as exit 7 instead of `ok`. If you already hand-edited
  something, `tracker doctor --repair` rebuilds the index from markdown and events.
- **Workspace commands find the board containing the current directory.** Ticket commands and
  the TUI walk up from a subdirectory to the nearest initialized workspace. Outside every
  workspace, `tracker board` opens the most recently used available registered board and names
  its path on stderr; `--project` limits that choice to boards containing the project. Other
  workspace commands still fail unless they explicitly create a workspace. A valid
  `tracker ticket create` can initialize an empty directory (or one containing only `.git`),
  create its requested project, and then create the ticket. Invalid ticket input is rejected
  before initialization. Bare `tracker` starts or reuses Atlas Home without requiring an
  initialized CWD. `tracker init` remains the ordinary workspace creator, and explicit
  `integrations install` can also create one. Advanced `tracker setup` plans and applies agent
  guidance in an already-initialized workspace; it does not initialize the current directory.
  MCP `--workspace-from-cwd` also never
  initializes. `--yes` is not consent for remote backup or for unnamed machine-wide scopes such
  as OpenClaw. `--team` may apply a named preset and never overwrites existing agent roles.
- **Claim before you edit code.** A lease is how two agents avoid the same ticket. Claiming a
  ticket someone else holds is exit 4, not a queue.
- **The browser board is for humans.** `tracker` opens Atlas Home; `tracker web serve` remains
  the single-workspace board. Home clears a one-time URL fragment and exchanges it through
  `POST /session/claim` for an HttpOnly cookie. Pending claims are held in private local state
  until consumed or expired. Legacy `tracker web serve` still uses `?token=`. There is no API
  key or headless browser mode. Agents use the CLI or MCP. Do not scrape the board.
- **`--json` goes to stdout and is the whole of stdout.** Notifications, warnings and errors
  go to stderr. Parse stdout, never the pretty or markdown output.

## The loop

```bash
# what can I work on right now
tracker agent available builder-1 --json

# take it
tracker ticket claim APP-12 --actor agent:builder-1 --reason "start work"
tracker ticket move APP-12 in_progress --actor agent:builder-1 --reason "start work"

# leave a durable trace as you go
tracker ticket comment APP-12 --body "swapped the retry to exponential backoff" \
  --actor agent:builder-1 --reason "progress note"

# hand it over
tracker ticket request-review APP-12 --actor agent:builder-1 --reason "ready for review"

# and as the reviewer
tracker ticket approve APP-12 --actor agent:reviewer-1 --reason "review passed"
tracker ticket view APP-12 --json
```

In `review_gate` mode, approval also moves the ticket to `done`; stop there. In `open`,
`owner_gate`, or `dual_gate` mode, follow the active policy and run `ticket complete` only if the
approved ticket remains `in_review`.

Every one of those takes `--json`. `tracker agent available` already hands you the exact next
commands:

```console
$ tracker agent available builder-1 --json
{
  "format_version": "v1",
  "kind": "agent_work",
  "payload": {
    "actor": "agent:builder-1",
    "available": [
      {
        "action": "start",
        "reason": "ready for this agent",
        "suggested_commands": [
          "tracker ticket claim APP-12 --actor agent:builder-1 --reason \"start work\"",
          "tracker ticket move APP-12 in_progress --actor agent:builder-1 --reason \"start work\""
        ],
        "ticket": { "id": "APP-12", "status": "ready", "...": "..." }
      }
    ]
  }
}
```

Nothing available? `tracker agent pending builder-1 --json` says why, with stable reason codes:
`dependency_blocked`, `waiting_for_review`, `waiting_for_owner`, `not_ready_status`,
`claimed_by_other`, `assigned_to_other`, `policy_blocked`, `agent_disabled`, `agent_at_capacity`,
`missing_capability`, `active_run_exists`, `open_gate`. Only a
dependency reaching `done` clears `dependency_blocked` — `canceled` does not.

When the last blocker of a ticket assigned to an agent reaches `done`, Atlas moves that ticket
from `backlog` to `ready` itself (actor `agent:atlas`, reason
`unblocked: APP-1 completed by human:owner`) and wakes the agent, so `agent available`,
`next`, and `queue` show it straight away. Nothing else is promoted for you: an unassigned
dependent shows up in `agent available` with `"action": "promote"` (it is claimable) and in
`queue`/`next` under `unblocked_for_me`, with `ticket move <ID> ready` as the first suggested
command; a dependent assigned to a human surfaces only in that human's `queue`/`next` under
`unblocked_for_me`. Your own ticket can show as `promote` too, when the automatic move failed
(the wake-up's `metadata.promoted` is `"false"`) or the blocker was already `done` when the
ticket was linked or assigned. `not_ready_status` usually means backlog that never had
blockers. An assignment to someone else, a lease or other policy check can still prevent promotion.

Moving to `in_review` requests review and releases the worker's lease.
Reviewers receive local `source=review` wakeups. These never launch commands.
To return pending work, the reviewer or `human:owner` runs
`tracker ticket reject <ID> --actor <ACTOR> --reason "changes requested"`.

### Reading state

```bash
tracker board --json                       # {"columns": {"ready": [...], ...}}
tracker board                              # default human board: polished table
tracker board --style kanban               # optional side-by-side cards
tracker board --style chat                 # ANSI code block for hosts that render ANSI
tracker board --style html                 # self-contained inline HTML fragment
tracker board --style markdown             # formatted board for Markdown chats
tracker queue --actor agent:builder-1 --json
tracker ticket view APP-12 --json
tracker inspect APP-12 --actor agent:builder-1 --json   # policy + lease + queue + history
tracker ticket history APP-12 --json
tracker search 'project=APP status=ready text~retry' --json
```

`tracker inspect` is the one to reach for when the queue and the ticket disagree. It answers
"why can't I move this" in a single call.

### Board display in chat

When asked to show the board, read live Atlas state. In a chat client that supports MCP Apps, call `atlas.board` and use its inline board widget. Its cards expand to show description, acceptance criteria, relations, and review state. In Grok Build the portable tool name is `atlas_board`.

For Meta Muse's HTML widget or any chat host that renders raw HTML in assistant messages, run `tracker board --style html` from the workspace root, adding `--project`, `--assignee`, `--type`, or `--view` when requested. Put the complete stdout fragment directly in the message body or widget, without a code fence or a temporary file reference. The fragment includes its CSS and data; file-backed previews do not survive chat replay.

If the host shows HTML as source text, use the `markdown` field from `atlas.board` or `tracker board --style markdown`. Grok Bot's public docs do not establish raw HTML rendering or custom message fonts, and an observed Grok Bot chat displayed raw HTML as text, so use Markdown there. The app controls its message font. Use `format=chat` or `--style chat` only after confirming that destination renders ANSI code blocks. For paged board results, disclose shown/total and fetch the remaining pages rather than implying the board is complete.

### Status edges

```
backlog     -> ready, blocked, canceled
ready       -> in_progress, blocked, canceled
in_progress -> in_review, ready, blocked, canceled
in_review   -> done, in_progress, blocked
blocked     -> ready, in_progress, canceled
done        -> (terminal)
canceled    -> (terminal)
```

`in_review` and `done` are reached through `request-review` / `approve` / `complete` rather
than `move`, because those commands also run the completion policy and any gates.

## Exit codes

| Code | Meaning | What it usually is |
|---|---|---|
| 0 | ok | |
| 1 | internal | a real bug, or a missing required flag |
| 2 | invalid_input | bad status/type/priority/actor, malformed query |
| 3 | not_found | no such ticket, project, agent, or view |
| 4 | conflict | forbidden transition, ticket already claimed, already exists |
| 5 | permission_denied | policy, separation of duties, or the wrong reviewer |
| 6 | busy | another writer holds the workspace lock — a read can hit this too while another process rebuilds a stale index; retry, or run `tracker reindex` |
| 7 | repair_needed | index is unreadable, or `doctor` found it stale; run `tracker doctor --repair` or `tracker reindex` |

Under `--json` the error is machine-readable too — on **stderr**, with stdout left empty:

```json
{
  "format_version": "v1",
  "ok": false,
  "error": { "code": "not_found", "message": "ticket APP-99 not found", "exit": 3 }
}
```

Branch on `error.code` or the exit status, not on the message text.

## Interactive setup and scripted use

Normal tracker commands are non-interactive. Two setup paths can prompt only when both stdin and
stdout are terminals:

- `tracker init` initializes the workspace, writes Atlas-managed MCP entries named
  `atlas-tasker` (`mcp serve --global --tool-profile workflow`) for detected
  agents unless `--no-agents` / `--skip-integrations`, and starts local checkpoints unless
  `--no-backup`. Detected agents are configured without a picker. `--integrations` still
  opens the older TTY picker. JSON and non-TTY runs
  still perform machine agent setup unless those flags or `settings.agents.auto_install=false`
  opt out. There is no `--agents` opt-in flag. A written file is not a live connection;
  Grok also needs the user to trust the project before local skills appear.
- `tracker integrations install` with no target opens the six-target picker. Use an explicit target
  or `--targets claude,codex,cursor,openclaw,grok,generic` in scripts.

JSON mode and non-TTY input never prompt. Missing targets or required flags fail immediately instead
of waiting on stdin. Entering `none` skips integration installation and `q` cancels it without
installing files. If another command appears to pause, it may be waiting on the workspace write lock;
that wait ends in exit 6.

## MCP

For clients without a shell. The tools call the same services as the CLI, so nothing here is a
second source of truth.

`tracker init` writes this registration for detected clients:

```bash
<absolute-tracker> mcp serve --global --tool-profile workflow
```

Grok's Atlas-managed entry also includes `--tool-name-style portable`, so `tools/list` names are
`atlas_status` rather than `atlas.status`. Other clients keep canonical dotted names. Payloads
keep public `atlas.status` terminology.

Do not report the client as connected until it has restarted and MCP initialize succeeds. Exact
command + args must match; drifted files are `unverified`.

CLI `mcp serve`, `mcp tools`, and `mcp schema` default to `--tool-profile workflow` for both
`--global` and pinned serve. Pass `--tool-profile read` or `--read-only` for inspection only.
The MCP library still treats empty `Options.Profile` as `read`.

Ordinary init writes the user-scoped server **`atlas-tasker`**. Pinned
per-workspace serve is still supported for clients you configure by hand
(advanced; setup uses `atlas-<workspace-id>`):

```bash
# Claude Code, user scope, pinned workspace
claude mcp add --transport stdio --scope user atlas -- /usr/local/bin/tracker mcp serve --workspace /path/to/workspace --tool-profile workflow

# Codex
codex mcp add atlas -- /usr/local/bin/tracker mcp serve --workspace /path/to/workspace --tool-profile workflow

# OpenClaw (--cwd is its own way of pinning the directory)
openclaw mcp add atlas --command /usr/local/bin/tracker --arg mcp --arg serve --cwd /path/to/workspace
```

Global serve lists workspaces and infers the current CWD when it is an unambiguous Atlas root.
Cross-workspace writes always need explicit `workspace_id`. `tracker mcp tools|schema` (and
`--global`) must match `tools/list` on that server.

An uninitialized directory remains an error unless the user explicitly opts into the noninteractive
bootstrap form:

```bash
tracker mcp serve --workspace /absolute/existing/repo --init-if-missing --tool-profile workflow
```

Bootstrap requires that explicit absolute existing directory and a write-capable profile. It
refuses nested workspaces, `--read-only`, and redirected initialization outputs. It does not register
the MCP server in any client or install agent integrations.

Stdio speaks newline-delimited JSON-RPC by default and also accepts LSP-style
`Content-Length` frames. Prefer the MCP stdio dialect when you control the client.

`--workspace` is what stops the server from answering against whatever directory the client
happened to start in. Profiles go `read` -> `workflow` (CLI default) -> `delivery` -> `admin`.
Use `--tool-profile read` or `--read-only` for inspection; use `workflow` for the real agent
loop (create/claim/move/review/complete). Do not copy a profile count from an older page — run
`tracker mcp tools --json --tool-profile <profile>` (add `--global` for the machine server).
Workflow includes `atlas.project.create`, `atlas.ticket.heartbeat`, `atlas.ticket.priority`,
`atlas.ticket.label.add`, `atlas.ticket.label.remove`, and `atlas.ticket.edit`; the five ticket
tools require actor and reason. High-impact tools stay hidden unless the server was started with
`--dangerously-allow-high-impact-tools`, and executing one still needs a one-time approval a
human created with `tracker mcp approve-operation`.

Use exact tool and argument names from `tracker mcp schema --json`. Schemas reject unknown fields;
there are no silent aliases. `atlas.ticket.edit` preserves omitted fields, accepts explicit empty
values to clear supported description/acceptance/labels/assignee/reviewer fields, and cannot change
status or policy. Description input passes unchanged from the adapter to the existing Markdown
storage path, whose normal boundary-whitespace formatting still applies. Use `template` in
`atlas.ticket.create` to fill missing fields, including type, reviewer and policy. Provide `type`
unless the template supplies it. Check `warnings` for `template_not_found`, which means Atlas
stored only the name and applied no template defaults.

`tracker mcp tools --json --tool-profile read` lists what a profile actually exposes.
Full detail: [docs/mcp.md](docs/mcp.md).

## Installing the skill

`tracker integrations install <claude|codex|cursor|openclaw|grok|generic>` writes agent-specific
project instructions, a generated guide under `.tracker/integrations/`, and the supported skill or
command files. Canonical skill dirs: Claude `.claude/skills/atlas-worker/`, Codex and OpenClaw
`.agents/skills/atlas-worker/` (Codex 0.144.5 still lists leftover `.codex/skills`), Cursor
`.cursor/skills/atlas-worker/`, Grok `.grok/skills/atlas-worker/` (needs project trust before
inspect lists it). All six targets are documented in
[docs/guides/agent-integrations.md](docs/guides/agent-integrations.md). It writes only inside the
workspace by default; `tracker integrations install openclaw --global` is the one explicit option
that also copies the OpenClaw skill into `~/.openclaw/skills`.

Re-running refreshes Atlas-generated files and only the managed block between the `atlas-tasker`
markers in the instruction file; custom instruction content outside the markers is preserved.
`--force` is the explicit whole-file replacement option.

`tracker init` writes Atlas-managed MCP entries unless you opt out.
`tracker integrations install` still writes skills and instruction blocks only. Advanced
`tracker setup` can still plan/apply provider files in an existing workspace. Restart the
client after any registration change.

## More

- [README](README.md) — what Atlas is, install, the tour
- [docs/command-reference.md](docs/command-reference.md) — every command and flag
- [docs/reference/json-output.md](docs/reference/json-output.md) — envelope shapes
- [docs/first-agent-workflow.md](docs/first-agent-workflow.md) — init, ask, then the advanced dispatch loop
- [docs/guides/agent-integrations.md](docs/guides/agent-integrations.md) — all six setup targets
- [docs/v1.16-client-compatibility.md](docs/v1.16-client-compatibility.md) — skill roots vs live connection
- [docs/guides/claude-code.md](docs/guides/claude-code.md), [docs/guides/codex.md](docs/guides/codex.md), [docs/guides/generic-agent.md](docs/guides/generic-agent.md)
