# Scheduled Work

Atlas schedules a ticket once at an exact RFC3339 instant. Scheduling assigns the ticket to the runner. Reassigning pending work changes who receives it. An unassigned ticket stays pending until someone assigns it. Once a schedule fires, its history keeps the runner recorded at that time.

## Human reminders

Set `FUTURE_AT` to an RFC3339 instant strictly after the current time, then run:

```bash
tracker schedule set APP-12 \
  --at "$FUTURE_AT" \
  --runner human:owner \
  --actor human:owner \
  --reason "Monday follow-up"
```

Atlas rejects a past or current instant before changing the schedule or ticket assignee.

Before the due time, `tracker schedule list` reports the ticket as `scheduled`. Once it is past due but has not been ticked, it is `overdue`. A tick records `ticket.schedule_triggered`, which goes through the same terminal, file, webhook, and subscription notification paths as other Atlas alerts.

A human reminder is `notified` when the delivery log confirms success at one or more configured destinations. This confirms delivery to a destination, without tracking whether the person read it. If every attempt failed, the reminder shows `failed`. Inspect `tracker notify dead-letter` for individual failures. With no destination or no retained delivery record, Atlas can only confirm `triggered`.

## Agent work

The runner may be an enabled agent profile:

```bash
tracker schedule set APP-12 \
  --at "$FUTURE_AT" \
  --runner agent:builder-1 \
  --actor human:owner \
  --reason "run release checks"
```

When due, Atlas creates the same inspectable wakeup used by dependency-driven agent work. The default `notify` mode leaves it pending for the agent to pick up. To launch an executable automatically, the owner must opt that agent into command mode:

```bash
tracker agent auto set builder-1 --mode command \
  --argv codex --argv "work ticket {ticket_id}" \
  --actor human:owner --reason "allow scheduled pickup"
```

Scheduled and dependency commands start in the ticket's workspace root. Arguments are passed directly without a shell. Existing placeholders still work, plus `{scheduled_at}` for the ticket's UTC schedule time. Shell interpreters remain rejected. Atlas checks the profile again at trigger time. A disabled or missing agent, or an unsuccessful launch, produces a durable failure. Reschedule after correcting the problem.

Agent schedules are owner-only because they can start a local process. The agent profile determines the provider/model family and keeps the rest of Atlas's capability, policy, lease, and review behavior intact once the worker picks up the ticket.

## Ticking and history

Atlas deliberately does not run a hidden scheduler. Call this from the scheduler already trusted on the machine:

```bash
tracker schedule tick --actor human:owner --reason "scheduled tick"
```

`tick` handles every due, untriggered schedule and is safe to run again. `--now` exists for deterministic operations and tests. Use `tracker schedule clear` to remove a schedule or `schedule set` to replace it and reset its outcome.

If Atlas cannot acquire the workspace lock, unticked reminders stay pending for a later attempt. When a non-owner ticks a mix of human and agent schedules, Atlas handles the human reminders and reports each `skipped` agent ticket. An owner can tick the remaining work. If every due ticket requires the owner, the command returns a permission error.

```bash
tracker schedule list --project APP --from 2026-08-10T00:00:00-04:00 --to 2026-08-11T00:00:00-04:00
tracker schedule history --project APP --json
```

Completion history is derived from ticket transitions to `done` in the append-only event log. There is no parallel history database to drift from ticket truth.

## Browser schedule

`tracker web serve --open` exposes the same operations at `/schedule`: a seven-day strip, a local-time hourly rail, and completion history for the visible week. Schedule forms use the server's displayed local timezone and preserve submitted values when validation fails. Read-only mode leaves the timeline and history available while disabling every write.

The ticket drawer on `/board` can set or clear the selected ticket's schedule directly. Both browser paths use the same action service, event metadata, CSRF checks, and owner-only rule for agent runners as the CLI.
