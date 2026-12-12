# Approval Gates

Kinds:
- `review`
- `owner`
- `qa`
- `release`
- `design`

States:
- `open`
- `approved`
- `rejected`
- `waived`

Rules:
- every gate belongs to a ticket
- run-scoped gates also carry `run_id`
- rejected and waived gates remain historical
- reopening creates a new gate linked by `replaces_gate_id`
- gates may block dispatch, stage promotion, run completion, and ticket completion
- gates do not block evidence, comments, or handoff generation

Operator flow in v1.4:
- `tracker run handoff` opens any required runbook gates for the run and can also open an explicit `--next-gate`
- `tracker gate approve|reject|waive` resolves the gate and updates the linked run state
- rejected gates send the run back to `active`
- approved or waived run-scoped gates relax the run back to `handoff_ready` once no other gates remain open for that run
- `tracker approvals` shows open gate work only
- `tracker inbox` is derived from open gates plus handoff-ready runs

## Ticket review

`ticket move <ID> in_review` and `ticket request-review <ID>` release the worker's lease and open or reuse a review gate. While review is pending, the reviewer or `human:owner` can run `ticket reject <ID> --actor <ACTOR> --reason <TEXT>` to return it to `in_progress`. This closes the review gate and releases the review lease.

An agent named on a review gate receives one local wakeup per gate and reviewer. A reviewer change updates the gate, releases the previous reviewer's lease and notifies the new reviewer. Check `tracker agent wakeups list <agent-id> --json` for `source=review` and `metadata.gate_id`. These notices use `notify` mode even when the agent has a command configured.

In `review_gate` mode approval also completes the ticket. Resolve other open gates, such as QA, before approval. Otherwise the approval fails and the ticket and review gate stay unchanged. In other modes the approved ticket waits for explicit completion.
