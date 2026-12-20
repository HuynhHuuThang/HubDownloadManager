# Pagination Controller redesign (2026-12-12)

All four pages (popup, Run, Links, Log) have the desktop window's look, in light and dark. The tick box per page is
gone: you type the range, and optionally **Only** and **Skip**. Saved sites, rules, runs and links are kept.

## The new names

Every name below except *From* has an (i): hover it, click it (it stays open; Escape or a click elsewhere closes it),
or reach it with Tab.

| Before | Now |
|---|---|
| Detect from an address | **Site URL** |
| Page address, with `{n}` where the page number goes | **URL pattern** |
| Page 1's address | **First page URL** |
| From page, To page | **From**, **To** |
| Pages to open, and the tick boxes | **Only**, **Skip** |
| Delay | **Delay** |
| Tabs at once | **Tabs** |
| Load timeout | **Load timeout** |
| Pause after … skipped pages in a row | **Skip limit** |
| Tell HubDownload | **Use HubDownload** |
| Without it, keep each page open | **Open time** |
| Give a page up after | **Page timeout** (under *HubDownload checks*) |
| Ask how it's going after … s of silence | **Check after** (under *HubDownload checks*) |
| every … s | **Check every** (under *HubDownload checks*) |
| … times | **Max checks** (under *HubDownload checks*) |
| Receiver's extension ID | **Receiver ID** |
| The *Subpage Scan* tick box | The **Scan links** mode, at the top of the Run page |
| The *Open a list* section | The **URL list** mode, at the top of the Run page |

## Manual check

What the automated checks can't reach: Chrome's permission question, and the hand-over to HubDownload.

1. **Reload the extension.** Open `chrome://extensions`, find the card **Pagination Controller** (its ID starts with
   `aiebajkl`), and click the round arrow at the card's bottom right. Close any Run, Links or Log tab that was open.
2. **Popup.** Open a listing page with page numbers at the bottom. Click the puzzle icon in Chrome's toolbar, then
   **Pagination Controller**. **Pass:** the popup has a light blue header, and *URL pattern* is filled in. Hover the
   (i) beside *URL pattern*: the explanation is fully visible inside the popup.
3. **Open Run page** (the wide blue button). **Pass:** a tab opens with the same pattern and range, three modes at the
   top (*Pages*, *Scan links*, *URL list*) and the *Rules* card on the right.
4. **Detect.** Type another listing page's address in **Site URL** and click **Detect**. **Pass:** Chrome asks once to
   read that site. After **Allow**, the fields fill in.
5. **Only and Skip.** Set *To* to `1000`, *Only* to `1-4` and *Skip* to `3`. **Pass:** the box under them says
   *3 of 1,000 pages will open*, *Pages 1-2, 4*, and the blue button says **Start 3 pages**.
6. **HubDownload.** In the *Connection* card click **Test**. **Pass:** a green *Connected: HubDownload Media
   Sniffer …*. Then click **Start 3 pages**. **Pass:** pages 1, 2 and 4 open one after another, each ends as *done*
   in the table at the bottom, and HubDownload lists their media.
7. **Pause and Stop.** Start again and click **Pause** in the bar. **Pass:** the bar says *paused* and shows
   **Resume** and **Stop**. Click **Stop**: the blue Start button is back.

| Date | Result |
|---|---|
| 2026-12-12 | Passed, run by the user in Chrome |
