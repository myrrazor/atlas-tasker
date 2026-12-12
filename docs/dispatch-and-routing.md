# Dispatch and Routing

Eligibility filters:
- ticket status
- blockers/dependencies
- allowed workers/policy
- open gates
- existing active runs
- required capabilities
- enabled agent state
- concurrency limit
- source repo cleanliness
- runbook stage requirements

When the worktree policy requires a clean source tree, staged and unstaged edits to Atlas ticket files, project metadata and `.tracker/` do not block dispatch. Commit or stash source changes and exclude local build outputs such as `tracker`. Dispatch checks eligibility again under the workspace write lock before creating a run or worktree.

`--agent` accepts either a bare agent ID such as `builder-1` or a qualified actor form such as `agent:builder-1`. An agent may dispatch itself to its own eligible work without project membership. Dispatching another agent still goes through the normal membership, permission-profile, and policy checks.

Agent creation defaults to enabled. Use `--enabled=false` to create a disabled profile. Creating an existing agent returns a conflict. Use `tracker agent edit` to change the profile.

Dispatch modes:
- manual assignment
- auto-suggest
- auto-route if exactly one eligible agent remains
- bulk dispatch from saved view

Stable rejection reason codes:
- `blocked_dependency`
- `missing_capability`
- `disallowed_worker`
- `active_run_exists`
- `parallel_runs_disabled`
- `dirty_repo`
- `runbook_requirement_unsatisfied`
- `open_gate_prevents_dispatch`
- `agent_disabled`
- `agent_at_capacity`
- `ticket_status_ineligible`
