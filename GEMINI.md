# Gemini & Antigravity Rules

Follow [`AGENTS.md`](AGENTS.md), [`docs/branching_strategy.md`](docs/branching_strategy.md), and [`docs/conventions.md`](docs/conventions.md) for all branching, naming, commit, and code maintenance work in this repository.

Key non-negotiables:
- Never commit directly to `main`; always branch from fresh `origin/main` (or from the feature's main working branch using `task/<parent-slug>/<subtask>`).
- Use only approved branch prefixes (`feature/`, `enhancement/`, `bugfix/`, `hotfix/`, `refactor/`, `docs/`, `chore/`, `task/<parent-slug>/<subtask>`, `release/vX.Y.Z`) with short, meaningful lowercase kebab-case names—never tool prefixes (`gemini/`, `claude/`, `agy/`), random slugs, or placeholders.
- Never add AI watermarks or `Co-Authored-By:` AI trailers to commits or PRs.
