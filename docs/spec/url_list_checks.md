# Open a URL list: manual checks in Chrome (v0.3)

> Written before the pages were redesigned (2026-12-12). The names have changed since: see the table in
> [`docs/manual/controller_redesign.md`](../manual/controller_redesign.md).

> Spec: [`url_list.md`](url_list.md).
> "Spec #N" = success criterion N. Automated: 2026-11-22, `node --test "src/extensions/pagination_controller/tests/*.test.js"`: 257 pass.
> Checked first in a throwaway Edge with the real extension and the fake receiver (2026-11-22): the count and
> skipped lines, the paste kept across F5, a 4-address two-site list run to *finished · 4 done* with *from line n*,
> each `go` naming its own site in the fake receiver's log.

## Before

1. The demo site is running (`python D:\Code\HubDownloadManager\tests\demo_site\server.py`),
   printing one line per `/pages/` request.
2. `chrome://extensions`: reload **Pagination Controller** (its card now shows **0.3.0**) and **Fake receiver
   (Pagination Controller, dev)** (reload it too: its message log now shows the site each `go` names).
3. Fake receiver popup (puzzle icon → **Fake receiver**): mode **ok**, *done after* **2** s, *Allowed controller ID*
   = the 32 letters after `ID:` on the Pagination Controller card. Click **Clear** above its **Messages**.
4. Run page (puzzle icon → **Pagination Controller** → **Run page**): **Connection** shows
   `emfbbknpnbdfpgemdjnlfcljbojgopdm`, **Test** answers *Fake receiver 0.1.0*.

The new section **Open a list** is between **Subpage Scan** and **Connection**: a large text box, under it a grey
line (*No address yet*) on the left and the button **Start links** (greyed out) on the right.

## 1. The count and the skipped lines (spec #1, #3)

1. Click in the box and paste these 15 lines (line 13 is empty, line 14 is `hello`, line 15 repeats post 2 with
   a capital `HTTP`):
   ```
   http://127.0.0.1:8765/pages/post/1/
   http://127.0.0.1:8765/pages/post/2/
   http://127.0.0.1:8765/pages/post/3/
   http://127.0.0.1:8765/pages/post/4/
   http://127.0.0.1:8765/pages/post/5/
   http://127.0.0.1:8765/pages/post/6/
   http://127.0.0.1:8765/pages/post/7/
   http://127.0.0.1:8765/pages/post/8/
   http://127.0.0.1:8765/pages/post/9/
   http://127.0.0.1:8765/pages/post/10/
   http://127.0.0.1:8765/pages/post/11/
   http://127.0.0.1:8765/pages/post/12/

   hello
   HTTP://127.0.0.1:8765/pages/post/2/
   ```
2. Expected under the box: *12 addresses · 2 skipped*, then two grey bullet lines *line 14: not a web address* and
   *line 15: repeat of line 2*; the button reads **Start 12 links**.
3. Empty the box (Ctrl+A, Delete): *No address yet*, the button greyed out **Start links**. Press Ctrl+Z to get the
   list back.

## 2. Kept on reload (spec #5)

1. With the list in the box, press F5. The 15 lines are still there, *12 addresses · 2 skipped*.

## 3. Run it (spec #1, #4)

1. Section **Rules**: **Delay** `1000`, **Tabs at once** `1`, **Tell HubDownload** ticked. Note the demo window's
   last line.
2. Click **Start 12 links**. Expected:
   - under the box: *Started a run of 12 links (2 lines skipped): it's in the table below.*; the box is empty and the
     button greyed out; the page scrolls to the run table;
   - the **Run** title reads `127.0.0.1:8765 · list 2026…`; the main **Start** button is greyed out while it runs;
   - one background tab at a time opens and closes; the demo window prints exactly 12 new lines, all `post`,
     `/pages/post/1/` to `/pages/post/12/` in order (no `page` line, post 2 once);
   - the table lists the 12 addresses, each followed by *· from line n* (lines 1–12); after about 40 s:
     *finished · 12 done*, each **done** with *ok: fake receiver: done after 2 s*.
3. Press F5: the box stays empty (the list was used).
4. The **log** page (link **log** at the top): the 12 rows show *· from line n* in the **Page** column.

## 4. Two sites in one list (spec #2)

1. Fake receiver popup: **Clear** its messages.
2. Paste:
   ```
   http://127.0.0.1:8765/pages/post/20/
   http://localhost:8765/pages/post/21/
   ```
   *2 addresses*. Click **Start 2 links**.
3. Expected: the **Run** title reads `list · 2 sites · 2026…`; both rows **done**; the demo window prints both
   `post` lines. In the fake receiver's **Messages**: `← go p1 (127.0.0.1:8765) …` and `← go p2 (localhost:8765) …`.

## 5. Refusals (spec #3)

1. Start a long run: paste the 12 addresses from check 1 again, **Delay** `10000`, **Start 12 links**.
2. While it runs, paste anything into the box: the button stays greyed out (a run is going). Click the page's main
   **Stop** button.
3. Paste 5,001 addresses. To make them: in this page's DevTools console (F12), run
   `copy(Array.from({length: 5001}, (_, i) => 'https://a.com/' + i).join('\n'))`, then paste into the box. Expected:
   the grey line turns red, *A list can hold at most 5,000 addresses (this one has 5,001).*, and the button stays
   greyed out. Empty the box afterwards.

## Results

| # | Criterion | Automated evidence | Chrome |
|---|---|---|---|
| 1 | Run: count and skipped lines; the 12 listed open in order, `done`, *from line n* | `url_list.test.js`; `background.test.js` *url-list spec #1, wiring*; `log.test.js` *a list run…* | passed 2026-12-11 |
| 2 | Mixed sites: both run; each `go` names its own site; titled `list · 2 sites` | `queue_receiver.test.js` *a list run: each go names its page's own site…*; `background.test.js` *url-list spec #2, wiring*; `fake_receiver.test.js` (the site is logged) | passed 2026-12-11 |
| 3 | Refusals: empty box, over 5,000, a run already going | `url_list.test.js` *5,000 addresses are fine…*; `background.test.js` *url-list spec #3, wiring* | passed 2026-12-11 |
| 4 | Never crawls: only the listed addresses, each once | `background.test.js` *url-list spec #1, wiring* (exactly the listed addresses) | passed 2026-12-11 |
| 5 | Kept on reload; gone after a successful Start | (page only) | passed 2026-12-11 |
| 6 | v0.2 still passes | the whole gate (257) | not re-run in Chrome; covered by the gate |

All five Chrome checks passed on 2026-12-11: **URL list v0.3 complete.**
