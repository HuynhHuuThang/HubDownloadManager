# Claude Code Rules

Read and strictly follow the shared repository rules imported below, along with [`docs/branching_strategy.md`](docs/branching_strategy.md) and [`docs/conventions.md`](docs/conventions.md).

@AGENTS.md

## Claude Code Specific Reminders

- **Never create or push auto-generated branches** such as `claude/<random-words>-<hash>` (including when using git worktrees). Always rename or create branches using the approved prefixes (`feature/`, `enhancement/`, `bugfix/`, `hotfix/`, `refactor/`, `docs/`, `chore/`, `task/<parent-slug>/<subtask>`, `release/vX.Y.Z`).
- **Never append AI attribution or `Co-Authored-By: Claude ...` trailers** to commit messages or PR descriptions.
