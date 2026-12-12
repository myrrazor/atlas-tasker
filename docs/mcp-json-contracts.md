# MCP JSON Contracts

MCP tool responses use structured content with the same `format_version` convention as Atlas CLI JSON.

Success:

```json
{
  "format_version": "v1",
  "kind": "atlas.ticket.view",
  "generated_at": "2026-05-05T12:00:00Z",
  "payload": {}
}
```

Tool error:

```json
{
  "format_version": "v1",
  "ok": false,
  "error": {
    "code": "permission_denied",
    "message": "operation approval expired",
    "exit": 5
  }
}
```

Large result truncation:

```json
{
  "format_version": "v1",
  "kind": "atlas.search",
  "generated_at": "2026-05-05T12:00:00Z",
  "payload": {
    "truncated": true,
    "original_bytes": 300000,
    "max_result_bytes": 131072,
    "hint": "Use filters, cursor, limit, or a narrower Atlas MCP tool call."
  }
}
```

Paged tools accept:

```json
{
  "limit": 25,
  "cursor": "25"
}
```

Paged payloads include:

```json
{
  "items": [],
  "total": 100,
  "next_cursor": "50",
  "truncated": true
}
```

Grouped reads use independent cursors so each column or section advances separately:

```json
{
  "limit": 10,
  "cursor_by_status": {
    "ready": "10",
    "blocked": "20"
  }
}
```

Dashboard pagination uses the same shape with `cursor_by_section`.

`atlas.board` defaults to at most 10 cards per status column, bounded by the server's
`max-items`. An explicit `limit` sets the per-column maximum; Atlas may reduce it to
fit the result byte cap and records the effective limit in `board.limit` and a board
note. Pass the entire returned `next_cursor_by_status` map as `cursor_by_status`
to continue. A `"done"` cursor keeps an exhausted column empty while others continue;
an omitted cursor starts that column at its first page. Stop when the returned map
is empty. Each `pages_by_status` entry and compact board column includes `remaining`,
the number of unread cards after this page. `total` includes the whole column and
`shown` on compact columns counts only this page, so a final page can still show fewer
cards than the column total.

For project and workspace summaries, `atlas.status` accepts `limit` per column and
`cursor_by_status`. Pass back the map in `pagination.board.next_cursor_by_status`. Counts
describe the full columns, while cards and status lists show the current page. Project keys for
status, context, activity and board reads are case-insensitive.

`atlas.activity` pages ticket events newest first. An optional `project` narrows the feed before
paging. `atlas.attention` scopes its results to the explicit or inferred workspace and includes
all visible registered workspaces when unbound. Both tools support `limit` and `cursor`.
`atlas.search` accepts CLI-style ticket IDs, bare text and structured terms. Malformed queries
return `invalid_input`.

If `atlas.ticket.view` or `atlas.ticket.inspect` exceeds the byte limit, Atlas first omits history
and its comment copies. Read `history_total` and use `atlas.ticket.history` with the same
`ticket_id`. Event pages shrink to fit, with `next_cursor` advancing past just the returned events.
An individual oversized event may appear without its payload and with a hint explaining the omission.

`atlas.ticket.bulk` returns `summary.total`, `summary.succeeded`, `summary.failed` and
`summary.skipped`. When snapshots exceed the byte limit, `truncated` is true and `results` lists
only failures with ticket IDs and error codes. Error text is included when it fits. Check
`dry_run` on this compact receipt and retry only failed IDs after correcting the cause.
A batch too large to guarantee the receipt is rejected before any changes.

`atlas.board` and `atlas.status` accept an optional `format` argument.

```json
{
  "project": "APP",
  "format": "chat"
}
```

`markdown` (default) keeps the ANSI-free compact Markdown field. `chat` adds `chat`,
`presentation`, and `chat_hint`: `chat` is a fenced `ansi` block for compatible hosts.
The MCP text fallback prefers `chat` when that field is present. Each compact board card
may include `description`, `acceptance_criteria`, `blocks`, `parent`, and `review_state`
alongside the existing ID, title, status, priority, type, labels, and `blocked_by` fields.
MCP Apps hosts can present those extra fields in expandable cards.

`atlas.board` also accepts `format=html`, adding a self-contained `html` fragment
and `presentation: "html"` for hosts that render raw HTML widgets. Markdown remains
in the response. This does not establish that an ordinary chat message supports HTML.

Every tracked mutation requires:

```json
{
  "actor": "human:owner",
  "reason": "why this mutation is being made"
}
```

For example, a workflow-profile claim call uses:

```json
{
  "ticket_id": "APP-12",
  "actor": "agent:builder-1",
  "reason": "start work"
}
```

The same required pair applies to ticket, agent, team, schedule, checkpoint, evidence, and handoff
workflow tools. This includes `atlas.ticket.heartbeat`, `atlas.ticket.priority`,
`atlas.ticket.label.add`, `atlas.ticket.label.remove`, and `atlas.ticket.edit`. Read tools do not
require either field; some accept an optional `actor` as query context.

`atlas.project.create` is the project-container exception. Its complete input is:

```json
{
  "key": "APP",
  "name": "My App"
}
```

It has no actor/reason fields and creates no event. Project key/name validation and the Atlas write
lock still apply.

`atlas.ticket.edit` is a typed patch. For example:

```json
{
  "ticket_id": "APP-12",
  "description": "Use the retried response.",
  "acceptance": ["timeout is covered", "evidence is attached"],
  "labels": ["reliability"],
  "assignee": "",
  "actor": "agent:builder-1",
  "reason": "refine scope and clear assignment"
}
```

The optional edit fields are exactly `title`, `description`, `acceptance`, `priority`, `labels`,
`assignee`, and `reviewer`. Omitted fields are preserved. Explicit empty strings clear description,
assignee, or reviewer; empty arrays clear acceptance or labels. A blank title, invalid priority, or
invalid nonempty actor value is rejected. Status, policy, project, identity, timestamps, lease, and
archive fields are not accepted.

The adapter passes description input unchanged to the existing Markdown storage path. The Markdown
codec still applies its normal boundary-whitespace formatting when it persists the ticket.

Every MCP input schema is closed with `additionalProperties: false`. Unknown arguments, null where
the schema expects a value, and wrong primitive or array-item types are rejected. Tool and argument
names must match `tracker mcp schema --json` exactly; there are no silent aliases.

`atlas.ticket.create` applies the same workspace template as `tracker ticket create`. Non-empty
explicit fields take precedence. A template may fill type, labels, reviewer, description,
acceptance criteria, policy, blueprint and skill hint. Supply `type` when the template lacks one.
For compatibility, an explicit type plus a missing template records the name and returns a
`template_not_found` warning in `warnings`. An unreadable template, an invalid name, or a
missing type after applying defaults yields `invalid_input`.

Every high-impact mutation also requires:

```json
{
  "operation_approval_id": "mcp_approval_...",
  "confirm_text": "execute atlas.change.merge CHG-123"
}
```

The approval target must match the tool target exactly. High-impact tools with extra side-effecting arguments use canonical JSON targets, such as `{"remote_id":"origin","source_workspace_id":"workspace-a"}` for `atlas.sync.pull`.
