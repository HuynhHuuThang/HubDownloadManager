# HubDownload code conventions

The naming and layout rules for this repository, agreed with the project owner on 2026-12-12. New code follows
them; a change that breaks one says why in its commit message.

## 1. Repository layout

```text
HubDownloadManager/
├── src/                        all source code
│   ├── desktop/                the Go module: engine, CLI (hubdl) and desktop app (hubdownload)
│   │   ├── cmd/hubdl/          the hubdl.exe command: engine, relay for Chrome, CLI
│   │   ├── cmd/hubdownload/    the desktop app (Wails): Go side + frontend/ (its window's pages)
│   │   └── internal/<package>/ the engine's packages (api, scheduler, download, stream, …)
│   ├── extensions/             every Chrome extension (Manifest V3)
│   │   ├── media_sniffer/          MAIN: "HubDownload Media Sniffer", the one users install
│   │   ├── pagination_controller/  MAIN: "Pagination Controller", drives listing pages
│   │   ├── test_doubles/           stand-ins used to test a main extension
│   │       └── fake_receiver/      plays HubDownload's part for the controller
├── tests/                      what several components test against
│   ├── demo_site/              the local test website (python tests/demo_site/server.py)
│   └── fixtures/lists/         sample JSON lists, checked by both Go and JavaScript tests
├── docs/                       specs, designs, manual checks
│   ├── conventions.md          this file
│   ├── branching_strategy.md   branching workflow, branch naming, and Git maintenance rules
│   ├── api.md                  the engine's HTTP API
│   ├── spec/ design/           what to build and how
│   ├── manual/                 step-by-step manual checks
│   └── issues/                 investigations: what was reported, how the cause was found, the fix
├── README.md  LICENSE  AGENTS.md  CLAUDE.md  GEMINI.md
└── bin/                        build output, not committed
```

- **Tests live next to the code they test.** Go requires it (`foo_test.go` beside `foo.go`); JavaScript follows it
  (each component's `tests/` folder). The root `tests/` holds only what several components share.
- **One kind of thing per folder.** Code goes under `src/`, shared test material under `tests/`, writing under
  `docs/`. Nothing else at the root besides `README.md`, `LICENSE`, and the root AI agent rule files
  (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`).

### Inside a Chrome extension

```text
<extension>/
├── manifest.json     with a fixed "key" (see §5)
├── background.js     the service worker: wires Chrome's events to lib/
├── content/          scripts Chrome runs in web pages; they only report and draw, the rules are in lib/
├── pages/            UI pages: <name>.html, <name>.js, <name>.css side by side
├── lib/              logic with no chrome.* calls, so node --test can check it
└── tests/            <module>.test.js; helpers/ for shared fakes; fixtures/ for sample data
```

Test doubles are small and may stay flat.

### Inside the Go module

- `cmd/<binary>/` per program, named after the `.exe` it builds (`hubdl`, `hubdownload`).
- `internal/<package>/` per package. Go wants package names short, lowercase, one word, **no underscores**, so these
  folders are the one exception to snake_case: `listformat`, `ratelimit`, `testserver`, `filenames`.
- `testdata/` is Go's reserved name for test fixtures inside a package (the `go` tool skips it); keep it.
- `cmd/hubdownload/frontend/` is the window's web pages. Wails serves this folder as the site root, so the pages
  (`index.html`, `review.html`, `settings.html`) stay at its top; `lib/` holds **copies** of the media sniffer's
  `lib/` modules, kept equal by `shared_test.go` (`go test ./cmd/hubdownload -run TestSharedLib -sync-lib`).

## 2. Folder and file names

- **snake_case**: lowercase words joined by `_`. `list_format.js`, `pages_receiver.js`, `settings_in_app.md`,
  `make_streams.py`, `open_site_windows.go`.
- **Say what is inside.** A folder names its purpose (`test_doubles`, `fixtures`, `demo_site`); a file names its
  one job (`relay_client.js` is the client side of the relay, `tab_resolver.js` finds media in a tab).
- **Short but clear**: two or three words is usual. `pages_receiver.js`, not `pagination_controller_message_receiver.js`.
- **Abbreviations** only when every developer knows them: `api`, `id`, `url`, `html`, `css`, `json`, `http`, `db`,
  `ui`, `cli`, `poc`, `mitm`, `hls`, `dash`, `mpd`, `aes`, `utf8`. Not invented ones (`listfmt`, `fsname`, `sim`).
- **Kept as they are**: `README.md`, `LICENSE`, `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `go.mod`, `go.sum`, `manifest.json`.
- **Test files** keep their tool's suffix: `name_test.go` (Go), `name.test.js` (node --test).
- **Platform files** keep Go's suffixes: `name_windows.go`, `name_unix.go`.

## 3. Function names

**Each language keeps its own case style.** snake_case is for files and folders only: in Go a capital first letter is
what makes a name public, and the desktop window calls Go methods by name (`main.App.LoadSettings`); JavaScript and
every browser API use camelCase. Mixing styles inside one language makes code harder to read, not easier.

| Language | Functions and methods | Types and classes | Constants |
|---|---|---|---|
| Go | `MixedCaps`: `ChangeSettings` (public), `truncateUTF8` (private) | `MixedCaps` | `MixedCaps` |
| JavaScript | `camelCase`: `makeMessage`, `readSettings` | `PascalCase`: `PagesReceiver` | `UPPER_SNAKE`: `KEEP_DONE_MS` |
| Python | `snake_case`: `make_streams` | `PascalCase`: `CertAuthority` | `UPPER_SNAKE` |

The rules, in every language:

1. **Name what it does, not what it takes.** `truncateUTF8(text, max)`, not `cut(s, n)`; `errorText(err)`, not
   `why(err)`.
2. **Start with a verb when it acts.** `createElement`, `loadSettings`, `sendDueMessages`, `runAction`,
   `chooseBest`, `recordSeen`. Common verbs: `get`/`find`/`read`/`load` (fetch), `make`/`create`/`build` (new
   value), `save`/`write`/`send`, `parse`/`format`, `check`/`validate`, `start`/`stop`, `add`/`remove`.
3. **Questions start with `is`, `has` or `can`** and return a boolean: `isAlphanumeric`, `hasCredentials`.
4. **No cryptic abbreviations, single letters or symbols** as function names (`$`, `el`, `q`, `msg`, `tmpName`).
   Single letters are fine for loop indices and one-line callbacks (`items.map((i) => i.url)`).
5. **Be consistent.** The same idea has the same name everywhere: every page's DOM helper is `getElement(id)`, every
   element maker is `createElement(tag, className, text)`, every "message of an error" is `errorText(err)`.
6. **Go idioms stay idioms.** A getter has no `Get` (`store.Dir()`, `book.Settings()`); `String()`, `Error()`,
   `New…` and interface methods keep their standard names; a method's receiver gives context, so `Book.Add` is
   enough.
7. **Short is good when the scope is small.** A three-line private helper can be `twoDigits(n)`; an exported API
   name says more (`ChangePagesSettings`).

**Never rename across a contract** without changing the contract: JSON field names (`maxActiveFiles`), protocol
message types (`go`, `done`), API paths (`/pages/settings`), storage keys and the methods the window calls by name.
Those are camelCase or fixed strings on purpose; renaming one breaks the other side.

## 4. Other names

- **Variables** follow the language's case and rules 1, 4 and 5: `allowedControllers`, not `ac`.
- **Docs** under `docs/` use snake_case file names too: `docs/spec/v2_manual_checks.md`. Manual checks are
  `t<task>_<what>.md`.
- **Branches**: lowercase kebab-case with an approved `<type>/` prefix (`feature/`, `enhancement/`, `bugfix/`,
  `hotfix/`, `refactor/`, `docs/`, `chore/`, `task/<parent-slug>/<subtask>`, `release/vX.Y.Z`) named after what the
  branch changes — e.g. `feature/all-downloads-table`, `bugfix/hls-segment-resume`. Full workflow and naming rules are
  in [`docs/branching_strategy.md`](branching_strategy.md).

## 5. Extension IDs

Each main extension has a fixed `"key"` in its manifest, so Chrome gives it the same ID in any folder:

| Extension | ID |
|---|---|
| HubDownload Media Sniffer | `ijfonjjlkcfegdmelbfncgbhnoicokkl` |
| Pagination Controller | `aiebajklkpbfjgiikjmblcdoegkbdgdp` |
| Fake receiver (test double) | `emfbbknpnbdfpgemdjnlfcljbojgopdm` |

The desktop app registers the relay for the media sniffer's ID at every start (`hubdl install` is the fallback), and the controller's *Receiver ID* and HubDownload's
*Allowed controllers* hold these IDs. A manifest test checks each key still gives its ID: changing a key changes the
ID everyone pasted, so don't.

## 6. Checklist for new code

- [ ] The file sits in the folder its purpose says (§1), with a snake_case name (§2).
- [ ] Its tests sit beside it (`tests/` or `_test.go`).
- [ ] Every new function starts with a verb (or `is`/`has`/`can`), says what it does, and uses no invented
      abbreviation (§3).
- [ ] The same idea uses the name it already has elsewhere.
- [ ] No contract name changed by accident (§3, last paragraph).
