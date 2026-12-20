# Design: CI/CD and automated releases

> Status: **draft** · 2026-12-20 · for the user's review. Nothing here is built yet. Decisions still open are listed in
> §12; everything else was agreed in the discussion of 2026-12-20.

## 1. Goal

- Every pull request into `main` runs a strict, automatic quality check, so **`main` is always releasable**.
- The desktop app and the browser extensions are released **separately**, from this one repository.
- A release needs as little hand work as possible: CI builds the files, writes the changelog and release notes, creates the
  tag **on `main`** and publishes the GitHub Release, as the last step, once every check has passed.
- Everything follows [`branching_strategy.md`](../branching_strategy.md): no direct commits to `main`, tags on `main`.

## 2. What exists today

| Fact | Consequence for this design |
|---|---|
| No `.github/` folder, no CI | Everything below is new |
| Pull requests into `main` are **squash-merged** (e.g. `40a7cfb Settings in app (#3)`) | A commit made on a branch never reaches `main` as itself; `main` gets a new commit |
| Tags `v1.0.0`, `v2.0.0`, `v2.1.0` sit on the old `app` branch, **not on `main`** (`app` was squash-merged as PR #2) | They are left as they are; new tags use new names (§4) |
| One commit on `main` has no PR number (`d4d7cf7 UI/UX redesign`) | The changelog tool must handle commits without a PR |
| Versions: desktop `2.1.0` in `src/desktop/internal/version/version.go`; Media Sniffer `1.6.0` on `main` (`1.7.0` on the on-page-button branch); Pagination Controller `0.3.0`, each in its `manifest.json` | Three version numbers, three release lines |
| The build is Windows-only (`go build`, `-tags production -ldflags "-H windowsgui"` for the app; no Wails CLI step) | CI runs on GitHub's Windows runners |
| The checks every PR must pass are listed in `AGENTS.md` (Go build, vet, gofmt, tests; three `node --test` suites) | CI runs exactly these, so local and CI results agree |
| ffmpeg tests skip themselves when ffmpeg is missing; `-race` needs a C compiler | Both are extra jobs, not part of the first version (§11) |

## 3. Decisions so far

1. **One repository, separate release pipelines** per product. Splitting the extensions into their own repository was
   considered and rejected: the products don't share code at run time, but the build and tests share four things
   (the copied `frontend/lib` modules checked by `TestSharedLib`, `tests/fixtures/lists`, spec documents read by the
   extension tests, and `tests/demo_site`), and a split would break all four.
2. **Fixes always go to `main` first**, through a normal PR. Nobody fixes code on a release branch.
3. **A release branch holds only the release's own files**: its product's version file and its changelog.
4. **During a release, the fix reaches the release branch by merging `main` into it.** (An earlier idea, cherry-picking
   the fix instead, is dropped: §7 explains why it can't work with tags on `main`.)
5. **The tag is created after the release PR is merged**, on the new commit that the merge creates on `main`.
6. **The changelog is grouped by the merged PRs' branch prefixes** (`feature/`, `bugfix/`, ...), by a small tool of our
   own. Tools like `release-please` and `semantic-release` were rejected: they need Conventional Commit messages, which
   this repository doesn't use, and they want to create tags and release branches themselves.

## 4. Products

| Product | Its inputs (what goes into its release files) | Version file | Release files | Release branch | Tag |
|---|---|---|---|---|---|
| `desktop` | `src/desktop/**` | `src/desktop/internal/version/version.go` | `hubdownload-<version>-windows-amd64.zip` (`hubdl.exe`, `hubdownload.exe`), `SHA256SUMS` | `release/desktop-v2.2.0` | `desktop-v2.2.0` |
| `media-sniffer` | `src/extensions/media_sniffer/**` | its `manifest.json` (`version`) | `media-sniffer-<version>.zip`, `SHA256SUMS` | `release/media-sniffer-v1.7.0` | `media-sniffer-v1.7.0` |
| `pagination-controller` | `src/extensions/pagination_controller/**` | its `manifest.json` (`version`) | `pagination-controller-<version>.zip`, `SHA256SUMS` | `release/pagination-controller-v0.4.0` | `pagination-controller-v0.4.0` |

- The two extensions keep their own version numbers, as they do today. (Whether they should share one number instead is
  open: §12.)
- Extension zips leave out `tests/` and keep the manifest `key`, so a user who loads the zip unpacked gets the same fixed
  extension ID that `hubdl install --extension-id` registers.
- A product's **inputs** decide two things: which merged PRs appear in its changelog (§9) and what the release checks
  compare (§8). They don't limit the PR checks: every PR runs every check (§5.1).

## 5. The pipelines

```mermaid
flowchart LR
    PR["PR into main"] --> CI["ci.yml: branch name, desktop, extensions"]
    CI --> REL{"head is release/*?"}
    REL -- yes --> RJ["release jobs: guard, freeze, build, draft release"]
    REL -- no --> OK["ci-ok"]
    RJ --> OK
    OK --> MERGE["merge allowed"]
    MERGE -- "release PR merged" --> PUB["publish.yml: tag on main, publish draft"]
```

Two workflow files, both running on `windows-latest`:

### 5.1 `ci.yml`: every pull request into `main`, and pushes to `release/*`

| Job | Runs when | What it does |
|---|---|---|
| `branch-name` | every PR | The PR's head branch matches the naming rules of `AGENTS.md` and is allowed to target this base (into `main`: `feature/ enhancement/ bugfix/ hotfix/ refactor/ docs/ chore/ release/`; into a main working branch: `task/<parent-slug>/...`) |
| `desktop` | every PR | In `src/desktop`: `go build ./...`, `go vet ./...`, `gofmt -l .` (fails if it lists anything), `go test ./... -count=1`, then the two release builds from the README |
| `extensions` | every PR | The three `node --test` suites from `AGENTS.md` |
| `freeze` | PRs whose head is **not** `release/*` | §6.3: refuses feature work on a product while that product's release branch is open |
| `release-guard` | head is `release/*` | §8: the release branch changes only what it may, and is in step with `main` |
| `release-build` | head is `release/*`, after the jobs above pass | Builds the product's files, writes the release notes, and replaces the product's **draft** GitHub Release with them |
| `ci-ok` | always, last | Passes only if every job that ran passed (skipped jobs count as passed) |

- **`ci-ok` is the only required check** in `main`'s rules. Release jobs that are skipped on normal PRs then can't block
  them, and adding a job later needs no settings change.
- **No path filters on PR checks.** Every PR runs everything (a few minutes). A required check behind a path filter
  waits forever on PRs it skips, and the products' tests read each other's files (§3.1), so a wrong filter would let a
  broken change through.
- Release jobs run only when the PR's head is in this repository, never from a fork.
- Permissions: `contents: read` by default; `release-build` alone gets `contents: write` (to manage the draft release).

### 5.2 `publish.yml`: when a release PR is merged

Trigger: `pull_request` of type `closed`, merged, base `main`, head `release/<product>-v<version>`.

1. Check out `main` at the PR's merge commit (`merge_commit_sha`), with full history and tags.
2. Confirm that the product's inputs at that commit are identical to the release branch's last commit
   (`git diff --quiet <release head> <merge commit> -- <inputs>`). This proves the published files were built from the
   tagged code. If they differ, stop without tagging and report it.
3. Create the annotated tag on the merge commit (`git tag -a desktop-v2.2.0 -m "Release desktop 2.2.0"`) and push it.
4. Publish the product's draft release for that tag. Its files and notes were made and checked in §5.1.
5. Delete the release branch.

Permissions: `contents: write`. Only the built-in `GITHUB_TOKEN` is used; no personal token is stored anywhere.

## 6. The release flow, step by step

Example: desktop 2.2.0, where your manual check finds a bug partway through.

```mermaid
gitGraph
    commit id: "feature (#20)"
    branch release/desktop-v2.2.0
    checkout release/desktop-v2.2.0
    commit id: "Release desktop 2.2.0"
    checkout main
    commit id: "fix tray crash (#21)"
    checkout release/desktop-v2.2.0
    merge main id: "sync main"
    checkout main
    commit id: "Release desktop 2.2.0 (#22)" tag: "desktop-v2.2.0"
```

### 6.1 Normal release

1. **Cut.** From an up-to-date `main`, run the release tool (§9):
   ```powershell
   go -C src\tools\release run . cut desktop 2.2.0
   ```
   (`go -C` runs the tool from its own module folder; it still works on the whole repository.)
   It creates `release/desktop-v2.2.0` from `origin/main`, sets the version file, writes the new changelog section and
   commits both as `Release desktop 2.2.0`. Push the branch and open its PR into `main`.
2. **CI** (§5.1) runs every check, the guard and the freeze check, builds the files and creates the **draft** release.
3. **Manual check.** Install the draft's files on a clean Windows (desktop) or load the zip in Chrome (extensions), and
   follow the product's manual checks in `docs/manual/`.
4. **Merge** the release PR (squash). `publish.yml` (§5.2) tags `main` and publishes the release.

### 6.2 When the manual check finds a bug

1. Fix it on `bugfix/<slug>`, cut from `main`, with a normal PR into `main`.
2. Merge `main` into the release branch:
   ```powershell
   git checkout release/desktop-v2.2.0
   git merge origin/main
   ```
   Run `go -C src\tools\release run . notes desktop --update` to add the fix to the changelog section, commit, and push.
3. CI runs again and replaces the draft. Repeat the manual check, then merge as in §6.1.

### 6.3 The release freeze

While `release/<product>-v*` exists, PRs into `main` from `feature/`, `enhancement/` or `refactor/` branches that change
that product's inputs are refused by the `freeze` job (`bugfix/`, `hotfix/`, `docs/` and `chore/` are allowed). Without
the freeze, merging `main` into the release branch in §6.2 would also bring in new features that were never part of
this release's checks. Releases are short, so the wait is short. A release that is abandoned is ended by deleting its
branch.

## 7. Why the tag is made after the merge, and why there is no cherry-picking

- **Tags must point to commits on `main`.** Squash merging writes a new commit on `main`, so no commit that exists on
  the release branch ever lands on `main`. The only commit on `main` that holds the release is the one the release PR's
  merge creates; the tag can only be made after it exists.
- **The tagged code must be the code that was tested.** `main`'s rules require a branch to be up to date with `main`
  before it merges (§10). So when the release PR merges, it already contains everything on `main`, and the merge commit
  holds exactly the release branch's code. §5.2 step 2 checks this again before tagging.
- **Cherry-picking a fix into the release branch can't work here.** It was meant to leave out unrelated work that is
  already on `main`. But the release must contain all of `main` to merge, and the tag goes on `main`, so that work would
  be in the tagged code anyway. The freeze (§6.3) solves the same problem by keeping unrelated work off `main` during a
  release.

## 8. The release guard

`release-guard` runs the release tool's `check` command on the release branch. It fails, with a message saying what to
do, when any of these is false:

1. The branch name is `release/<product>-v<X.Y.Z>`, with a known product and a SemVer version.
2. The version is higher than the product's last tag, and the version file says exactly that version.
3. Compared with `origin/main`, the branch changes **only** the product's version and its changelog file. For a
   `manifest.json`, only the `version` field may differ. Any other difference means either a fix was committed on the
   release branch (fix it on `main` instead, §6.2) or `main` has moved on (merge `main` into the branch).
4. The changelog's newest section is for this version.

## 9. The release tool

A small Go program in `src/tools/release/` (its own Go module, standard library only, tests beside the code). Go
because CI and every developer already have it; no new runtime.

| Command | Used by | What it does |
|---|---|---|
| `cut <product> <version>` | you, to start a release | Checks the working tree is clean and `main` is up to date; creates the release branch from `origin/main`; writes the version and the changelog section; commits. Prints the push and PR steps. |
| `notes <product> [--update]` | you and CI | Prints the release notes for the next version; `--update` rewrites the newest changelog section |
| `check` | CI (`release-guard`) | §8 |
| `freeze` | CI (`freeze`) | §6.3 |
| `package <product> <out dir>` | CI (`release-build`) | Builds the zip(s) and `SHA256SUMS` |

**How the notes are made:**

1. Take `main`'s own commits (first parent) since the product's last tag that change the product's inputs:
   `git log --first-parent <last tag>..origin/main -- <inputs>`.
2. Read each commit's PR number from the last `(#N)` in its subject, and ask GitHub's API for that PR's title and head
   branch. A commit without a PR number is listed under *Other changes* by its subject. Release PRs are left out.
3. Group by the head branch's prefix:

   | Branch prefix | Section |
   |---|---|
   | `feature/` | New features |
   | `enhancement/` | Improvements |
   | `bugfix/`, `hotfix/` | Bug fixes |
   | `refactor/`, `chore/`, `docs/` | Maintenance |

4. Write each entry as `- <PR title> (#N)`. The release description is the same section, plus the files' SHA-256 sums.

**First release of each product.** There is no earlier tag of the new kind. The tool takes a one-time starting commit
per product instead: `f9372de` (*Merge App to main (#2)*, when `main` received v2.1.0) for all three, so the first notes
list PR #3 onward.

**Changelog files:** `docs/changelog/desktop.md`, `docs/changelog/media_sniffer.md`,
`docs/changelog/pagination_controller.md`, newest section first. They go under `docs/` because `conventions.md` keeps the
repository root to a fixed list of files (open: §12).

## 10. GitHub settings (made once, by hand, in the repository's settings)

| Setting | Value |
|---|---|
| Rules for `main` | Require a pull request; require the `ci-ok` check; **require branches to be up to date before merging**; block force pushes and deletion |
| Rules for `release/*` | Block force pushes |
| Rules for tags `desktop-v*`, `media-sniffer-v*`, `pagination-controller-v*` | Only GitHub Actions may create them; nobody may move or delete them |
| Merge methods | Squash only (what the repository already does) |
| Delete head branches after merge | On |
| Actions → workflow permissions | Read by default; the workflows ask for `contents: write` where they need it |

## 11. Rollout

Each phase follows the branching rules and is merged before the next starts.

| Phase | Branch | Delivers |
|---|---|---|
| 1 | `chore/ci-pr-checks` | `ci.yml` with `branch-name`, `desktop`, `extensions`, `ci-ok`; then the `main` rules of §10. From here on, every PR is checked. |
| 2 | `feature/release-automation`, with task branches | The release tool (§9) with its tests; release jobs in `ci.yml`; `publish.yml`; tag rules |
| 3 | inside phase 2 | First real release with the new flow (likely `media-sniffer` 1.7.0, after the on-page button is merged); fix what it finds |
| 4 | `docs/release-process` | Update `branching_strategy.md` §2 and §3.3–3.4, `AGENTS.md` (release branch names), `conventions.md` (`.github/`, `docs/changelog/`), the comment in `version.go`, and a release section in `README.md` |
| Later | separate `chore/` branches | Nightly job with `-race`, ffmpeg and the extension browser check; code signing; Chrome Web Store |

**To verify during phase 1 and 2** (facts this design assumes but nobody has run yet): Go 1.27 installs on the Windows
runner through `actions/setup-go` with `go-version-file`; the Windows runner has a C compiler for `-race`; publishing a
draft release after its annotated tag was pushed keeps that tag as it is; the whole check takes a few minutes.

## 12. Open decisions

| # | Question | Recommendation |
|---|---|---|
| 1 | Release branch and tag names per product (§4) need a change to the branching rules, which only allow `release/vX.Y.Z` | Adopt `release/<product>-vX.Y.Z` and `<product>-vX.Y.Z` |
| 2 | The two extensions: own version numbers (as now) or one shared number and one release | Own numbers, as now |
| 3 | Between releases, should version files end in `-dev`? | No: they keep the last released number (as `main` does today), and the guard makes each release raise it. `-dev` would need one more PR after every release. The build already records the commit. |
| 4 | Changelog location: `docs/changelog/` or a `CHANGELOG.md` at the root (needs a conventions change) | `docs/changelog/` |
| 5 | Code signing (without it, Windows SmartScreen warns on first run) | Not in the first version; revisit before announcing the project |
| 6 | Chrome Web Store publishing | Not in the first version; GitHub Releases only |
| 7 | GitHub Releases for the old `v1.0.0`–`v2.1.0` tags | Leave them as plain tags |

## 13. Risks and limits

- **Freeze friction.** A long manual check holds feature PRs for that product. Keep release branches short-lived.
- **The tool asks GitHub's API for PR details.** In CI the built-in token is enough. Running `cut` or `notes` locally needs
  `gh auth login` (or works without it on a public repository, within GitHub's limit of 60 unauthenticated calls per
  hour).
- **No automatic rollback.** A bad release is fixed by a new patch release (`hotfix/` then `release/<product>-vX.Y.Z+1`).
  Tags are never moved or deleted.
- **Desktop and extension versions can drift.** The relay's hello message carries the app's version, but nothing checks
  that the two sides are compatible. Release notes should say which desktop version an extension release needs until
  there is such a check.
