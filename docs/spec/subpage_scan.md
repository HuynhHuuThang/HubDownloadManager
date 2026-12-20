# Spec: Subpage Scan (Pagination Controller v0.2)

> Status: **approved by the user** · 2026-11-22 (both open questions answered: accepted as written)
> Builds on: [`docs/spec/controller.md`](controller.md) (v0.1). Everything there still holds unless this spec says otherwise.
> The messages to HubDownload are unchanged: [`docs/design/controller_protocol.md`](../design/controller_protocol.md).

## Assumptions

Correct any of these before planning starts:

1. **"Same domain" = the same host, with `www.` ignored.** `test.com` and `www.test.com` count as one site;
   `shop.test.com` is another site and its links are dropped (subdomains are out of scope).
2. **The pages to scan are the run page's ticked pagination pages**, found exactly as in v0.1 (Detect or a typed
   template). Subpage Scan doesn't add a new way to find pagination; it adds a step after it.
3. **A link is its address without the `#fragment`.** The query string stays (`?id=5` and `?id=6` are two links).
   No other normalisation: `/a` and `/a/` are two links.
4. **Not collected:** the pagination pages themselves (every address of the template's range *from*–*to*, ticked or not,
   so a scan of pages 1–2 doesn't keep the pager's link to page 12), the page's own address,
   and anything that isn't `http(s)` (`mailto:`, `javascript:`, `tel:`, data). Those are not "subpages".
5. **The 3-page rule counts distinct pagination pages**, not occurrences. A link that appears 5 times on page 2 and
   nowhere else is kept. A scan of 1 or 2 pages therefore never deletes anything by this rule.
6. **A deleted link stays deleted for the rest of its scan.** The scan remembers deleted addresses (not shown
   anywhere), so a link removed by the 3-page rule, or by the user while the scan is still going, isn't added back
   by a later page.
7. **One scan = one harvest.** Each scan makes a new harvest in the link log; older harvests stay until cleared.
   Scanning a site again doesn't merge into an old harvest.
8. **Background mode sends the user's cookies** (`fetch` with `credentials: 'include'` from the extension), so
   members-only listings work the same as in a tab. It runs no JavaScript and follows redirects.
9. **Background mode parses HTML with a small pure extractor in `lib/`** (reads `<a href>` and `<base href>`), not
   with an offscreen document. The service worker has no `DOMParser`; an offscreen document would add a permission
   and a second page for little gain on link-only parsing.
10. **A link run is an ordinary v0.1 run** whose pages are the picked links. The 10,000-page cap per run applies.

---

## Objective

Let the user enter a root URL (the run page's *Detect from an address*, v0.1), collect the links **one level below** its pagination pages, clean that list by hand, and run the kept
links through the same opener and HubDownload hand-off that pagination pages use today.

```
 root URL ─► Detect (v0.1) ─► ticked pages 1–12 ─► Scan ─► link log (by page) ─► filter / delete ─► Start ─► run (v0.1)
                                                    │                                                         │
                                      Real tab  or  Background                                     go / done ─► HubDownload
```

### User stories

| # | As the user, I want to… | So that… |
|---|---|---|
| S1 | turn on Subpage Scan, pick Real tab or Background, and press **Scan** on the ticked pages | I get every link below the listing without opening pages by hand |
| S2 | see the links grouped under the page they came from (Page 1, Page 2, …) | I know where each link was found |
| S3 | have nav, footer and menu links (found on 3+ pages) gone automatically | the log holds mostly content, not repeated site chrome |
| S4 | type `/product/` in a filter, select the matching ones, and Delete or keep them | I clean hundreds of links in a few steps |
| S5 | close Chrome and find the log still there | a long scan or my filtering work isn't lost |
| S6 | Select all, press **Start**, and have the kept links open under my run rules and go to HubDownload | the result runs like a normal page run, with the same log and controls |

---

## Tech Stack

Unchanged from v0.1, plus:

| Part | Choice | Why |
|---|---|---|
| Link log storage | **IndexedDB** (database `subpages`), opened from the service worker and the link log page | One row per link, read in pages; holds tens of thousands of links. `chrome.storage.local` (v0.1's store) writes a whole value at once and is capped at 10 MB |
| Never evicted | `unlimitedStorage` permission | Chrome may otherwise clear an extension's IndexedDB when the disk runs low |
| Background fetch | `fetch(url, { credentials: 'include', redirect: 'follow' })` in the service worker | Needs the site's host permission, which Detect from an address already asks for |

---

## Architecture

```
 src/extensions/pagination_controller/
┌────────────────────────────────────────────────────────────────────────────────────────┐
│ run page: [x] Subpage Scan  (o) Real tab ( ) Background   [Scan]                        │
│ links page (new): harvests ▸ Page 1 ▸ Page 2 …  filter · select · delete · [Start]      │
│                                       ▲ reads IndexedDB in pages (200 rows)             │
│ background.js (the only writer)                                                         │
│   ├ scan run  = queue.js with kind 'scan'                                               │
│   │     loaded ─► action 'readLinks' ─► Real tab: executeScript(pagescan)                │
│   │                                      Background: fetch ─► lib/html_links.js          │
│   │     links ─► lib/harvest.js (pure: same-site, drop pagers, 3-page rule)             │
│   │           ─► lib/link_db.js (IndexedDB)                                              │
│   └ link run  = queue.js with kind 'pages' (v0.1), pages = picked links                 │
└────────────────────────────────────────────────────────────────────────────────────────┘
```

**The core idea:** a scan is a run of the existing queue with no receiver. Instead of `go`, a loaded page gets a
`readLinks` action, and the result is a `scanned` event that ends the page as `done`. So scans inherit pause, resume,
stop, the delay and tabs-at-once rules, load timeouts, worker-stop and Chrome-restart safety, with no second state
machine. Collecting is a pure function (`lib/harvest.js`), tested in Node. Only `lib/link_db.js` touches IndexedDB.

---

## Contracts

### 1. Starting a scan

- The run page has a **Scan links** mode *(until 2026-12-12, a **Subpage Scan** switch)*. In it the main button reads
  **Scan** and two radio buttons appear,
  **Real tab** (default) and **Background**. The choice is saved with the user's default settings (`scanMode`).
- **Scan** checks the template and selection as Start does, asks for the site's host permission if it isn't granted
  (both modes need it: Real tab to read the page, Background to fetch it), then starts a **scan run** over the
  ticked pagination pages and opens the links page on the new harvest.
- A scan run is a run: the one-run-at-a-time rule covers scans and link runs together ("a run is already active").
- Settings used by a scan: `delayMs`, `tabsAtOnce` (Background: requests at once), `loadTimeoutS` (Background: the
  fetch timeout), `pauseAfterFails`. Receiver settings are ignored; a scan sends HubDownload nothing.

### 2. Reading one page

**Real tab:** the page opens in a background tab as in v0.1. At `status: 'complete'` the controller runs
`scanLinks` (in `lib/page_scan.js`, next to v0.1's Detect scanner, which stays as it was) in it: every `a[href]`'s
address, any site, at most **5000**, in page order. Then it closes the tab.

**Background:** no tab. `fetch` the page address; a non-2xx status or a non-HTML `Content-Type` is `failed` with the
status; a network error or `loadTimeoutS` is `failed`. The body (first **5 MB**) goes to `lib/html_links.js`:

- finds `<a … href="…">` (any attribute order, `'` or `"` or unquoted, case-insensitive), ignoring `<!-- comments -->`,
  `<script>` and `<style>` content;
- resolves each against `<base href>` if present, else the response's final URL; decodes `&amp;` and the other basic
  entities in the address;
- returns at most 5000 addresses, in page order.

Both modes then hand `{ pageNumber, pageUrl, links: [href…] }` to the harvest.

### 3. Collecting (`lib/harvest.js`, pure)

Per harvest it keeps: `kept` (address → `{ firstPage, order }`), `pagesSeen` (address → set of page numbers, only
until it reaches 3), and `deleted` (addresses never to add again). For each page's links, in page order:

1. Drop it if not `http(s)`, not the same site (assumption 1), on the scan's page list, or the page's own address.
2. Strip `#fragment`.
3. If it is in `deleted`: skip.
4. Add this page to its `pagesSeen`. When that reaches **3 distinct pages**: remove it from `kept`, add it to
   `deleted`, forget its `pagesSeen`. It appears nowhere in the log after that.
5. Otherwise, if it isn't in `kept`: keep it with `firstPage` = this page and `order` = its position among this
   page's new links.

The order pages finish in (with `tabsAtOnce > 1`) can change which page a link is filed under, never whether it is
kept: a link's final state depends only on the set of pages it was seen on.

A user's Delete during a scan adds the address to `deleted` too (assumption 6).

### 4. The link log (IndexedDB `subpages`, version 1)

| Store | Key | Holds | Indexes |
|---|---|---|---|
| `harvests` | `harvestId` (`h-YYYYMMDD-HHMMSS-xxxxxx`) | `site, rootUrl, template, pages [numbers], mode, state` (`scanning`/`paused`/`done`/`stopped`), `startedAt, endedAt`, `counts { kept, removedAsRepeated, pagesScanned, pagesFailed }` | — |
| `links` | `[harvestId, url]` | `firstPage, order, foundAt` | `byPage [harvestId, firstPage, order]` |
| `scanState` | `harvestId` | `pagesSeen`, `deleted` (only while the harvest isn't `done`/`stopped`; dropped after) | — |

- Written by `background.js` only, one transaction per scanned page (links added and removed together, so a stopped
  worker never leaves half a page).
- **Kept:** every harvest until the user clears it. No automatic cap; `unlimitedStorage` and IndexedDB carry it.
  The links page shows the harvest's size estimate (`navigator.storage.estimate()`).
- The v0.1 run log (`chrome.storage.local`) is unchanged and still logs both scan runs and link runs.

### 5. The links page (`links.html`)

- **Left:** the harvests, newest first: site, date, mode, `kept` count, state (a scanning harvest updates live).
- **Main**, for the chosen harvest:
  - a summary line: `12 pages scanned · 1 failed · 418 links kept · 1,206 removed as repeated (on 3+ pages)`;
  - **Filter** box: plain text, case-insensitive, matches anywhere in the address. Empty shows all.
    Shows `42 of 418 match`;
  - one collapsible group per pagination page (**Page 1 · 37 links**, …) in page order, links in found order, each
    with a checkbox and the address (opens in a new tab on click, without starting anything); a group header
    checkbox selects that group's links the filter shows, drawn or not (so it works on a closed group too);
  - one select button that toggles: **Select all 418** with an empty filter, **Select the 42 matching** with
    one (every link the filter shows, across all groups, including those not yet drawn); once those are all
    selected it reads **Unselect all 418** / **Unselect the 42 matching** and unselects them. Plus **clear
    selection**, **Delete selected** (asks to confirm with the count; its buttons wait while it runs),
    **Clear this harvest…** (asks to confirm), and **Start** with the selected count (`Start 37 links`).
  - clicking a row (not its address) ticks its box; selected rows are highlighted. The filter, the selection and
    **Delete** stay at the top while the list scrolls.
  - an answer the background script didn't give (Chrome answers `undefined` when no handler took a request: a
    background older than the page) is shown as an error asking to reload the extension, never as a success.
- Large harvests draw 200 rows at a time per group (**Show more**); selection is held as addresses, not rows, so
  it covers undrawn links.
- **Start** makes a v0.1 run: pages = the selected links in log order (page, then found order), `number` = the
  link's position in that list, plus `sourcePage` for the log. It uses the run page's current run settings and the
  receiver as a page run does. The links stay in the harvest; Start deletes nothing.
- The run log (log page) shows a link run's entries with their address and *from page n*.

**Permissions:** (v0.2, replacing v0.1's sentence) `storage`, `unlimitedStorage`, `alarms`, `tabs`, `webNavigation`, `scripting`,
`activeTab`, optional host `<all_urls>`.

---

## Commands

```bash
node --test "src/extensions/pagination_controller/tests/*.test.js"      # all controller logic, incl. harvest, htmllinks, linkdb (fake IndexedDB)
python tests/demo_site/server.py                   # /pages/ listing, now with post pages and nav/JS links (below)
# chrome://extensions → reload src/extensions/pagination_controller/ ; run page → Detect on http://127.0.0.1:8765/pages/ → Subpage Scan → Scan
```

## Project Structure

```
src/extensions/pagination_controller/
  links.html/js/css          new: the link log page (contract 5)
  lib/harvest.js             new, pure: same-site check, pager drop, 3-page rule (contract 3)
  lib/html_links.js           new, pure: <a href> extractor for Background mode (contract 2)
  lib/link_db.js              new: the only IndexedDB code (contract 4)
  lib/queue.js               + run kind 'scan': readLinks action, scanned event
  lib/page_scan.js            + scanLinks (every link's address, cap 5000); scanPage unchanged
  background.js, run.*, log.*, popup.*, manifest.json   wiring, switch, sourcePage column, permission
  test/harvest.test.js, html_links.test.js, link_db.test.js, + cases in queue/background/manifest tests
tests/demo_site/server.py          /pages/post/{n}/ answers 200; each listing page gets the same nav + footer links,
                             one post link shared by pages 2 and 3, and one post link added by JavaScript
docs/spec/subpage_scan.md    this spec;  docs/spec/subpage_manual_checks.md written during the build
```

## Code Style

As v0.1. The harvest, like the queue, takes state and input and returns new state, so every rule is a Node test:

```js
// Adds one scanned page's links. Returns the new state and what changed, for one IndexedDB transaction.
export function addPage(state, { pageNumber, pageUrl, links }, scan) {
  const next = { kept: new Map(state.kept), pagesSeen: new Map(state.pagesSeen), deleted: new Set(state.deleted) };
  const added = [], removed = [];
  for (const href of links) {
    const url = linkFor(href, pageUrl, scan); // null: other site, a pager page, not http(s)
    if (!url || next.deleted.has(url)) continue;
    // …the 3-page rule, contract 3
  }
  return { state: next, added, removed };
}
```

## Testing Strategy

| Level | What | Where |
|---|---|---|
| Unit | the 3-page rule (1, 2, 3, 5 pages; seen twice on one page counts once; deleted never comes back; finish order changes filing, never keeping), same-site with `www.`, subdomain dropped, pager pages and own address dropped, fragment stripped, query kept | `harvest.test.js` |
| Unit | extractor: quotes, attribute order, uppercase tags, `<base>`, entities, comments/script/style ignored, relative and protocol-relative links, 5000 cap | `html_links.test.js` |
| Unit | queue kind `scan`: readLinks after load, scanned ends `done`, no messages sent, pause/stop/timeouts as v0.1 | `queue.test.js` |
| Unit | linkdb against a fake IndexedDB: one transaction per page, paged reads by page, filter + select-all-matching over undrawn rows, delete, clear | `link_db.test.js` |
| Wiring | background: Scan in both modes, fetch errors, worker restart mid-scan resumes without re-adding deleted links | `background.test.js` |
| Manifest | permissions equal the sentence in contract 5 | `manifest.test.js` |
| Manual | `docs/spec/subpage_manual_checks.md`, demo site + fake receiver | Chrome |

## Boundaries

- **Always:** as v0.1; only `lib/link_db.js` touches IndexedDB; only `background.js` writes it; confirm before Delete
  and Clear.
- **Ask first:** any change to HubDownload (`src/extensions/media_sniffer/`) or the protocol; demo site changes beyond `/pages/`; a
  second level of crawling; regex filters; an export.
- **Never:** follow a link found by a scan during the scan (a scan opens or fetches only its ticked pagination pages);
  open a link that isn't in the selected list at Start; click, type, scroll or run anything on a scanned page beyond
  reading links; store page HTML or cookies in the log.

## Success Criteria

v0.2 is done when all of these pass (demo site `/pages/`, 12 pages, 6 posts each, plus the same nav and footer links
on every page, one post linked from pages 2 and 3, one JavaScript-added link per page):

1. **Real tab scan** of pages 1–12: the harvest holds exactly **84** links, the 72 posts and the 12 JavaScript
   links, with post 7 (linked from pages 2 and 3) once, under Page 2; no nav, footer or pager link;
   `removedAsRepeated` is **7** (4 nav + 3 footer links). Exactly 12 tabs were opened, each closed after reading.
2. **Background scan** of the same pages: the same result **minus** the 12 JavaScript links (72 kept, 7 removed); no tab opened; the
   demo server's log shows exactly the 12 pagination requests and no post request.
3. **3-page rule:** a scan of pages 1–2 keeps the nav links (seen on 2 pages); a scan of 1–3 removes them; a link
   on pages 1, 2 and 12 is removed even with `tabsAtOnce 3` (unit + manual).
4. **Filter:** typing `/post/1` shows only matching links across groups with the right `x of y`; **Select the N matching**
   then Delete removes exactly those, including rows not yet drawn (a 1,000-link unit fixture).
5. **Survives restart:** close Chrome mid-scan → on reopen the scan is `paused` with the v0.1 note, the harvest shows
   the pages already scanned, Resume finishes it, and no deleted link reappears. A finished harvest is still there
   after a restart.
6. **Start:** Select all → Start on the demo harvest runs every kept link through the fake receiver in mode *ok*:
   each `done`, in log order, under `tabsAtOnce`/`delayMs`, and the run log shows each link with *from page n*.
7. **Size:** a synthetic harvest of 50,000 links (unit, fake IndexedDB; and once in Chrome via a dev button or
   console call) opens the links page, filters and draws in under 1 s per action, and survives a restart.
8. **Never crawls:** in every check above, the addresses opened or fetched by a scan equal its ticked pages, and the
   addresses opened by a link run equal its selected links (demo server log).
9. v0.1's 11 success criteria still pass.

## Decisions (answered by the user, 2026-11-22)

1. **Links already sent stay in the harvest, unmarked.** Runs never change the harvest; the run log shows what each
   link run did.
2. **The popup** gets only a **Links** link; its progress line also covers scan runs (`scanning page 5 of 12`).
   Subpage Scan itself lives on the run page and the links page.

## Open Questions

None open.
