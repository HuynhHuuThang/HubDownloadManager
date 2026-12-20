# HubDownload Branching Strategy & Code Maintenance Rules

Standard Git workflow, branch naming conventions, and repository maintenance rules for human developers and AI coding agents (**Antigravity**, **Gemini**, and **Claude Code**).

---

## 1. Core Principles

1. **`main` is the single source of truth.** It must always hold the latest tested, integrated code across all sections of the codebase. Never commit directly to `main`.
2. **Always branch from fresh code.** Run `git fetch origin` before creating any branch so work starts from the latest `origin/main` (or the latest integration branch for sub-tasks).
3. **Resolve conflicts before touching `main`.** Merge or rebase `origin/main` into your working branch and resolve every conflict there—never directly on `main`.
4. **Keep branch history clean.** Delete local and remote working branches immediately after they are merged.
5. **No AI watermarks or random names.** Branch names must describe the change clearly, and commit messages must contain no AI attribution or `Co-Authored-By:` trailers.

---

## 2. Branch Types & Naming Rules

### Allowed Prefixes

| Prefix | Role | Cut From | Merges Into | Examples |
|---|---|---|---|---|
| `feature/<slug>` | Main working branch for a new user-facing capability or subsystem | `origin/main` | `main` | `feature/all-downloads-table`, `feature/batch-csv-export` |
| `enhancement/<slug>` | Main working branch for improving an existing feature (UX, speed, settings) | `origin/main` | `main` | `enhancement/tray-speed-tooltip`, `enhancement/column-auto-fit` |
| `bugfix/<slug>` | Non-urgent defect fix (standalone or main working branch if complex) | `origin/main` | `main` | `bugfix/hls-resume-gap`, `bugfix/spaces-in-file-path` |
| `hotfix/<slug>` | Urgent production fix requiring an immediate patch release | `origin/main` | `main` | `hotfix/cookie-header-leak`, `hotfix/tray-exit-crash` |
| `refactor/<slug>` | Internal code restructuring with no intended behavior change | `origin/main` | `main` | `refactor/desktop-store-layout`, `refactor/relay-client-split` |
| `docs/<slug>` | Documentation, README, specs, plans, and conventions | `origin/main` | `main` | `docs/readme-redesign`, `docs/branching-strategy` |
| `chore/<slug>` | Build scripts, CI, dependencies, tooling, and test infrastructure | `origin/main` | `main` | `chore/go-127-upgrade`, `chore/ci-race-tests` |
| `task/<parent-slug>/<subtask>` | Developer or AI agent sub-branch off a main working branch | `<type>/<parent-slug>` | `<type>/<parent-slug>` | `task/all-downloads-table/sidebar-filters` |
| `release/v<X>.<Y>.<Z>` | Versioned release stabilization branch (SemVer) | `origin/main` | `main` (if release-prep commits exist) | `release/v2.2.0`, `release/v2.1.1` |

> **Why `task/<parent-slug>/<subtask>` instead of `feature/<parent-slug>/<subtask>`?**
> Git stores branches as paths under `.git/refs/heads/`. A branch named `feature/all-downloads` (file) and `feature/all-downloads/sidebar` (directory) cannot coexist in Git. Using `task/<parent-slug>/<subtask>` avoids this collision while keeping parent integration branches and individual task branches visually distinct.

### Strict Naming Standard

Every `<slug>` and `<subtask>` must follow all five rules:

1. **Describe the change (`<scope>-<action>` or `<area>-<subject>`).** A reader should immediately understand *what* is changing without opening the PR.
2. **Short and scannable:** 2–4 words after the prefix, targeting **≤ 45 characters** total.
3. **Lowercase kebab-case only:** ASCII `a-z`, `0-9`, and single hyphens `-` (plus `/` separators). No uppercase letters, underscores `_`, spaces, or leading/trailing hyphens.
4. **Use established domain terms** from [`docs/conventions.md`](conventions.md) (`hls`, `dash`, `relay`, `tray`, `cli`, `api`, `ui`, `csv`, `dpapi`), never cryptic invented abbreviations (`dlfmt`, `cfgupd`).
5. **Hard bans (strictly forbidden for AI agents and humans):**
   - **No tool/agent prefixes:** never `claude/`, `gemini/`, `agy/`, `ai/`, `codex/`, `copilot/`.
   - **No random words or hashes:** never `beautiful-bassi-0a149f`, `clever-fox-8c2d`, or auto-generated worktree names.
   - **No generic placeholders:** never `fix`, `update`, `test`, `changes`, `wip`, `temp`, `patch`, `new-feature`, `misc`, `stuff`, or `fix-1`.

### Good vs. Bad Examples

| Good | Bad | Why the bad name fails |
|---|---|---|
| `feature/all-downloads-table` | `claude/beautiful-bassi-0a149f` | Tool prefix + meaningless random slug |
| `task/all-downloads-table/column-resize` | `feature/all-downloads-table/part-2` | Git ref collision + non-descriptive `part-2` |
| `bugfix/hls-segment-resume` | `bugfix/fix_bug` | Underscore + generic placeholder |
| `hotfix/cookie-header-leak` | `hotfix/urgent` | Does not say what is being fixed |
| `enhancement/tray-speed-tooltip` | `enhancement/improve-ui-v2` | Vague placeholder + arbitrary suffix |
| `docs/readme-redesign` | `update-readme` | Missing required `<type>/` prefix |

---

## 3. Branching Workflows

### 3.1 New Feature, Enhancement, or Complex Bug Fix

Use this two-tier workflow for any feature, enhancement, or multi-step bug fix that involves multiple tasks, parallel work, or iterative PRs.

```mermaid
gitGraph
    commit id: "main: latest"
    branch feature/batch-export
    checkout feature/batch-export
    commit id: "init feature branch"
    branch task/batch-export/csv-writer
    checkout task/batch-export/csv-writer
    commit id: "add csv writer"
    commit id: "add unit tests"
    checkout feature/batch-export
    merge task/batch-export/csv-writer id: "PR: merge task"
    checkout main
    commit id: "other merged PR"
    checkout feature/batch-export
    merge main id: "sync & resolve conflicts"
    checkout main
    merge feature/batch-export id: "PR: merge feature"
    branch release/v2.2.0
    checkout release/v2.2.0
    commit id: "bump version 2.2.0"
    checkout main
    merge release/v2.2.0 tag: "v2.2.0"
```

**Steps:**

1. **Create the main working branch from `origin/main`:**
   ```powershell
   git fetch origin
   git checkout -b feature/<slug> origin/main
   git push -u origin feature/<slug>
   ```
   *(Use `enhancement/<slug>` or `bugfix/<slug>` as appropriate.)*

2. **Check out a task branch from the main working branch:**
   ```powershell
   git fetch origin
   git checkout -b task/<slug>/<subtask> origin/feature/<slug>
   ```

3. **Implement, verify, and PR back into the main working branch:**
   - Commit clean, tested changes to `task/<slug>/<subtask>`.
   - Open a PR targeting `feature/<slug>`, merge once passing, and delete `task/<slug>/<subtask>` (local + remote).

4. **Sync with `main` and resolve conflicts on the main working branch:**
   ```powershell
   git checkout feature/<slug>
   git fetch origin
   git merge origin/main
   ```
   Resolve any conflicts on `feature/<slug>` and re-run the full verification suite.

5. **PR and merge into `main`, then clean up:**
   - Open a PR from `feature/<slug>` into `main`.
   - Once merged, delete the working branch locally and remotely:
     ```powershell
     git checkout main
     git pull --ff-only origin main
     git branch -d feature/<slug>
     git push origin --delete feature/<slug>
     ```

6. **Release & tag when ready to ship (see §3.4):**
   - Multiple completed features/fixes may accumulate on `main` before shipping a version, or you may release immediately after a milestone merges.

---

### 3.2 Quick Bug Fix, Docs, Refactor, or Chore (Single-Task)

For a small, self-contained bug fix (`bugfix/`), documentation update (`docs/`), cleanup (`refactor/`), or tooling task (`chore/`), skip the `task/...` sub-branch and work directly on the working branch:

```powershell
git fetch origin
git checkout -b bugfix/<slug> origin/main
# ... fix, test, commit ...
git fetch origin
git merge origin/main        # resolve any conflicts here
git push -u origin bugfix/<slug>
```

Open a PR into `main`, merge once green, and delete `bugfix/<slug>` (local + remote).

> **Escalation rule:** If a `bugfix/<slug>` grows in scope and needs multiple tasks or contributors, treat `bugfix/<slug>` as a main working branch and split work into `task/<slug>/<subtask>` branches following §3.1.

---

### 3.3 Hotfix (Urgent Production Fix)

Hotfixes fix critical issues on the latest release and ship an immediate patch version (`vX.Y.(Z+1)`):

1. Fetch and branch directly from `origin/main`:
   ```powershell
   git fetch origin
   git checkout -b hotfix/<slug> origin/main
   ```
2. Fix the issue directly on `hotfix/<slug>` (no `task/...` sub-branch) and run all verification checks.
3. Sync with `origin/main` if needed, resolve any conflicts on `hotfix/<slug>`, open a PR, and merge into `main`.
4. Delete `hotfix/<slug>` (local + remote).
5. Immediately cut `release/vX.Y.(Z+1)` from `main`, bump the patch version, and tag `vX.Y.(Z+1)` on `main` (§3.4).

---

### 3.4 Release Branches & Version Tags

Version tags must always point to a commit on `main` so `main` remains the authoritative history of every release.

1. Cut the release branch from an up-to-date `main`:
   ```powershell
   git fetch origin
   git checkout -b release/v<X>.<Y>.<Z> origin/main
   ```
2. Update the version string in [`src/desktop/internal/version/version.go`](../src/desktop/internal/version/version.go) (and extension manifests if applicable), run full automated + manual release verification, and commit any release-prep fixes on `release/v<X>.<Y>.<Z>`.
3. Merge `release/v<X>.<Y>.<Z>` into `main` so `main` contains the release commit.
4. Create and push an annotated tag **on `main`**:
   ```powershell
   git checkout main
   git pull --ff-only origin main
   git tag -a v<X>.<Y>.<Z> -m "Release v<X>.<Y>.<Z>"
   git push origin v<X>.<Y>.<Z>
   ```
5. Delete the release branch once no longer needed (or keep only if maintaining a long-term support line).

---

## 4. Code Maintenance & Git Hygiene Rules

### Commit Message Standards

- **Imperative, concise subject line** (`≤ 72` chars), matching existing repo style:
  - Good: `Add CSV export to batch menu`, `Fix HLS segment resume after restart`
  - Bad: `fixed stuff`, `WIP`, `updates`
- **Atomic commits:** Each commit should represent one logical change and leave the build passing.
- **No AI watermarks:** Never append `Co-Authored-By:` AI trailers, "Generated by …" footers, or tool signatures to commit messages or PR descriptions.

### Required Verification Before PR or Merge

Run the relevant test and lint checks from the repository root before opening a PR or merging:

```powershell
# Go engine, CLI, and desktop app
cd src\desktop
go build ./... ; go vet ./... ; gofmt -l . ; go test ./... -count=1
cd ..\..

# Chrome extensions and desktop frontend
node --test "src/extensions/media_sniffer/tests/*.test.js" "src/extensions/pagination_controller/tests/*.test.js" "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"
```

Also verify code follows [`docs/conventions.md`](conventions.md) (file locations, `snake_case` filenames, verb-first functions, no accidental contract renames).

### Safety & Cleanup Guardrails

- **Never commit directly to `main`.** Always go through a properly named working branch and PR/merge.
- **Never force-push (`git push --force`)** to `main`, `release/*`, or shared main working branches (`feature/*`, `enhancement/*`, `bugfix/*`). Only force-push (`--force-with-lease`) on your own private `task/*` branch if rewriting unmerged local history.
- **Never stage unrelated or scratch files** (e.g. `bin/`, `.claude/`, generated test streams). Always check `git status` and `git diff --stat` before committing.
- **Prune stale branches regularly:**
  ```powershell
  git fetch --prune
  ```
  After every merge to `main` (or to a main working branch), delete the merged source branch locally (`git branch -d <branch>`) and remotely (`git push origin --delete <branch>`).
