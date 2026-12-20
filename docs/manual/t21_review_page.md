# Manual check: T21, the review page

The log as a table: names and folders you can edit, filters by site, type and text, select all, delete, clear, and
each row's expiry. Needs 50+ logged items; the demo site's `/many/` pages give 120. Takes about 15 minutes.

## 0. Before you start

Restart the demo site (new pages): Ctrl+C on `python tests\demo_site\server.py`, start it again.
`chrome://extensions` → HubDownload → **reload**: the version reads **0.9.0**. `bin\hubdl.exe` didn't change.

## 1. Fill the log

1. Popup → **Log mode** on.
2. Open <http://127.0.0.1:8765/many/>, popup → **Scan page**: *Scan found 48 files, 12 playlists.*
3. Open <http://localhost:8765/many/more/> (note: **localhost**, so the review page sees a second site), popup →
   **Scan page** again.

**Pass:** the popup says about **120 logged** (plus whatever you logged before).

## 2. The page

Popup → **Review log** (top right). It opens in a new tab.

**Pass:** a table with a checkbox, **Name** and **Folder** boxes (the address under the name), Site, Type, Size,
Captured and **Expiry**. The Expiry column shows all four: **fresh**, **expiring within 1 h**, **expired** and
**unknown** (the `/many/` links are signed with times from now: +3 h, +30 min, −1 h, or none).

## 3. Filters combine, and select all takes only what is shown

1. **Site:** `127.0.0.1:8765`, **Type:** `audio`. The header says *… · 24 shown*.
2. Type `cdn-a` in the text box: fewer rows, all from `cdn-a.example`, all audio, all from `127.0.0.1:8765`.
3. Clear the text. Tick the header checkbox: *24 selected*, and **Delete selected (24)**.
4. Set Site and Type back to *All*. **Pass:** the header checkbox shows a dash (some, not all), and exactly the 24
   audio rows from `127.0.0.1` are ticked. Rows from `localhost` are not.

## 4. Edits persist

1. On any row, type a name like `my talk.mp4` in **Name**, press Enter; type `trip/day 1` in **Folder**, press Tab.
2. Type `../outside` in another row's **Folder** and press Enter. **Pass:** the box turns red and says
   *folder: no ".." in it*; it isn't saved. Fix it (empty it, or `ok`) and the red goes.
3. Close the review tab and open it again from the popup.

**Pass:** the name and folder from step 1 are still there; the refused one isn't.

## 5. Delete and clear

1. With the 24 audio rows still selected (or select a few), **Delete selected**, confirm. **Pass:** *Deleted N items.*,
   the count drops by N, and they stay gone after reopening the page. The popup's logged count drops too.
2. **Clear log**, confirm. **Pass:** *The log is cleared.*, the table says the log is empty, and the popup says
   *0 logged*.

## 6. Live while logging

With log mode still on, open the review page in one tab and <http://127.0.0.1:8765/> in another; play the video.
**Pass:** the review page gains the `demo.mp4` row by itself. (If you are typing in a box at that moment, the row
appears once you leave the box.)

## 7. Report the results
Pass/fail for steps 1 to 6, and anything that reads badly (column widths, wording).
