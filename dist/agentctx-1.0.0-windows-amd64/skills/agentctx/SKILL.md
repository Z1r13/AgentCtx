---
name: agentctx
description: Project memory and task continuity. Use when continuing interrupted work (for example "продолжи", "continue", "where were we"), for a nontrivial multi-step task, or before handing work to another agent or session. Provides resume, inspect, checkpoint and verify.
---
# AgentCtx workflow

The AgentCtx core keeps task cards and project knowledge in the project's `.ai/` directory. The same memory is visible to every connected client.

1. For a continuation or nontrivial task, call **resume** with the user's goal (or a task ID). If it returns `state=new`, do not invent a task for a simple local edit; for real work create one with **checkpoint** `op=create` (goal, constraints, acceptance criteria, scope, refs, next step) in one call.
2. Read `constraints`, `changed_since_checkpoint`, `missing` and `unverified`. Treat constraints as binding. Do not assume uncommitted files survived a copy, branch switch or cache deletion.
3. Use **inspect** only for missing details: `query`, `path`, `symbol`, `ref` (`path#symbol`) or `cursor`. Prefer symbol/test excerpts over whole files. If a cursor returns `STALE_SOURCE`, inspect again; never edit from stale text.
4. Do the nearest verifiable step. Save meaningful progress with **checkpoint** `op=update`, passing `expected_rev` and `if_match` from the last response and a stable `request_id`. On `REVISION_CONFLICT`, resume and merge; do not overwrite a manual edit.
5. Record criterion evidence with **verify** using a configured profile from `.ai/config.toml` or honest manual/result evidence. Evidence is bound to the current code state; changing code makes it stale. Missing tests or a failed command are not success.
6. Close with **checkpoint** `op=close` only when every criterion has fresh passing evidence. If interrupted, leave a concrete next step in the card.
7. Preserve foreign user edits. Never auto-rollback, stash, switch branches or clean the working tree.
