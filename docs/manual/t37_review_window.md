# Manual check: T37, the Review log window

The app's window has a second page, **Review log**: the extension's review page, moved, working on the engine's log
(T34, T35). It has the table, filters, edits, delete, clear, Import, Export (with the credentials opt-in) and Download
selected, and it updates live while log mode in Chrome adds to it. About 25 minutes.

The extension doesn't change in this task (still 1.3.0). Its own **Review log** page still reads Chrome's old log, which
is empty since T35. The app's page is the one to check.

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`.

1. If HubDownload's tray icon is there, right-click it → **Exit**.
2. The demo site runs from the worktree (`python tests\demo_site\server.py`), and Chrome is open.
3. Open a PowerShell in the worktree folder for the commands below.
4. Rebuild both programs, so they carry this code's commit (the window's footer shows it, step 1):

   ```powershell
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   .\bin\hubdl.exe version
   ```

   **Pass:** it prints `hubdl 2.0.0-dev (355b5d2, uncommitted changes)`: the version, the last commit, and that this
   build has changes not committed yet.
5. In Chrome, open <http://127.0.0.1:8765/auth/> once. It fetches `clip.mp4` with a login token, so Chrome holds the
   token again (it forgot it when it last closed).
6. Start the app: `.\bin\hubdownload.exe`.

## 1. The page

In the window's header, next to the title, are two links: **Downloads** and **Review log**. Click **Review log**.

**Pass:**
- The header says **Review log**, and **Review log** is highlighted.
- On the right of the header: *N items*. Run `.\bin\hubdl.exe log`: its last line says the same N.
- The table lists the log: a checkbox, **Name** (a box, with the address under it), **Folder** (a box), **Site**,
  **Type**, **Size**, **Captured** and **Expiry**.
- `clip.mp4` from T35 shows the tags `video` `token` in **Type**.
- **Downloads** in the header goes back to the Downloads page, and **Review log** comes back here.
- The status line at the bottom, on both pages:
  - after *Engine 2.0.0-dev connected · …* is a green, rounded badge **● Chrome connected**. Hover it: it says what
    needs Chrome.
  - at the right end: *HubDownload 2.0.0-dev · 355b5d2 + changes*. Hover it: the full commit, its time, and *with
    changes not committed yet*. It matches `hubdl.exe version`.
- Exit Chrome completely. **Pass:** within a few seconds the badge turns amber: **● Chrome not connected**. Open
  Chrome again: it turns green again.

## 2. Log mode fills it live

Keep the app's window visible next to Chrome.

1. In Chrome, open <http://127.0.0.1:8765/many/>. Click the HubDownload icon, make sure **Log mode** is ticked, and
   click **Scan page**.

   **Pass:** within a couple of seconds, without touching the app, its count goes up by 60 and the rows appear
   (`item-000.mp4`, `item-001.webm`, …).
2. **Pass:** the **Expiry** column shows all four: *fresh*, *expiring within 1 h*, *expired* and *unknown*.

## 3. Filters

1. **Site** → `cdn-a.example`. **Pass:** only its rows; the header says *N items · 20 shown*.
2. **Type** → `audio`. **Pass:** only `.mp3` and `.m4a` rows of `cdn-a.example`.
3. Set both back to **All**, and type `item-01` in the filter box. **Pass:** only `item-010` to `item-019`.
4. Empty the filter box.

## 4. Edits

The **Name** and **Folder** boxes are checked as you type: wrong text turns the box red with the reason under the
address, and the moment the text is right again both go away. Only right text is saved, when you leave the box or
press **Enter**.

1. In `item-000.mp4`'s **Name** box, type `first.mp4` and press **Enter**. In its **Folder** box, type `scan/test`
   and press **Tab**. **Pass:** both stay. `.\bin\hubdl.exe log` shows the line ending `→ scan/test/first.mp4`.
2. Click in the same **Folder** box, press **Home**, and type `../` (the box now says `../scan/test`). **Pass:** as you
   type the second `.`, the box turns red and a red line under the address says *folder: no ".." in it*.
3. Press **Delete** three times, so the box says `scan/test` again. **Pass:** the red box and the red line go at once,
   while you are still in the box.
4. Type `../` at the start again, and press **Enter**. **Pass:** the box stays red with your text, and nothing is
   saved: `.\bin\hubdl.exe log` still ends `→ scan/test/first.mp4`.
5. Click in the box and press **Escape**. **Pass:** it goes back to `scan/test`, and the red goes.
6. In the **Name** box, select all (**Ctrl+A**) and type `a/b.mp4`. **Pass:** red, *name: a name, not a path…*. Now
   also make the **Folder** box `scan/..`: two red lines, one for each box. Fix the name back to `first.mp4`: only the
   folder's line stays. Press **Escape** in the Folder box: none.

## 5. Delete selected

1. Type `item-05` in the filter box, then tick the header checkbox (select all shown). **Pass:** 10 rows ticked;
   **Delete selected (10)**, **Download selected (10)** and **Export selected (10)** are enabled.
2. Click **Delete selected (10)**. **Pass:** a bar with a red border asks *Delete 10 items from the log? This can't
   be undone.*, with **Delete 10 items** and **Keep**.
3. Click **Keep**. **Pass:** nothing changes.
4. Click **Delete selected (10)**, then **Delete 10 items**. **Pass:** *Deleted 10 items.*, and the count drops by 10.
5. Empty the filter box.

## 6. Export without credentials

1. Tick the rows for `clip.mp4` (the `token` one) and `item-001.webm`. Leave **Include credentials** unticked.
2. Click **Export selected (2)**. **Pass:** a **Save As** dialog opens in your Downloads folder with a name like
   `hubdownload-list-20261114-1830.json`. Click **Save**.
3. **Pass:** *Exported 2 items to C:\…\hubdownload-list-….json.*
4. Open the file in Notepad. **Pass:** it has `"includesCredentials": false`, and neither `Authorization` nor
   `Cookie` appears anywhere.

## 7. Export with credentials

1. With the same two rows ticked, tick **Include credentials**. **Pass:** a red warning appears under the buttons:
   *The file will hold your cookies for these sites and any login tokens…*
2. Click **Export selected (2)**. **Pass:** the suggested name ends in `-with-credentials.json`. Save it.
3. **Pass:** the message ends *…with credentials: keep it private.*, in red.
4. Open the file in Notepad. **Pass:** `"includesCredentials": true`, and `clip.mp4`'s item has
   `"Authorization": "Bearer …"`. The engine got that from Chrome: it was never on disk before.
5. Run `.\bin\hubdl.exe validate "$env:USERPROFILE\Downloads\<that file>.json"`. **Pass:** it reports no errors.
6. Delete that file: it holds your demo login.
7. Untick **Include credentials**.

## 8. A token Chrome no longer has

1. Close Chrome completely, and open it again. Don't open `/auth/`.
2. In the app, wait until the status line says *Chrome connected*. Tick `clip.mp4` and tick **Include credentials**,
   then **Export selected (1)** and **Save**.

   **Pass:** the message says *1 item went without a login token: Chrome no longer has it. Open its page in Chrome
   again (re-capture), then try again.*, and `clip.mp4`'s row says *re-capture needed: open its page in Chrome
   again*.
3. Delete that file, and untick **Include credentials**.

## 9. Import

1. Click **Import JSON…**. An **Open** dialog appears. Pick `tests\demo_site\demo_list_20.json` in the worktree folder.

   **Pass:** *Imported demo_list_20.json: 20 new…* (fewer if some were imported before), and the rows appear.
2. Click **Import JSON…** again and pick the same file. **Pass:** *…0 new, 20 already in the log.*
3. In Notepad, make a file `bad.json` with this text, and import it:

   ```json
   {"format":"hubdownload.list","version":1,"items":[{"url":"ftp://example.com/a.mp4"}]}
   ```

   **Pass:** a red message *bad.json wasn't imported: 1 error.*, with a line under it naming `items[0].url`. Nothing
   is added.
4. Click **Import JSON…** and **Cancel** the dialog. **Pass:** nothing happens.

## 10. Download selected

1. In Chrome, open <http://127.0.0.1:8765/> once: Chrome lost the demo site's login cookie when it restarted in step
   8, and these downloads need it. Then, in the app, type `demo.mp4?n=1` in the filter box. It shows `?n=1` and `?n=10` to `?n=19`. Tick the header checkbox, then
   click **Download selected (11)**.

   **Pass:** a **Download** dialog opens, prefilled with HubDownload's defaults (the folder, files at a time, …).
   Its button says **Download 11 files**.
2. Set **Files at a time** to `0` and click **Download 11 files**. **Pass:** the box turns red with *a whole number
   from 1 to 64*, and the dialog stays.
3. Set it to `4`, set **Folder** to your Downloads folder plus `\HubDownload\review-test`, and click
   **Download 11 files**.

   **Pass:** the dialog closes. The message says *Added 11 files as batch … Follow it on the Downloads page.*, with an
   **Open Downloads** link.
4. Click **Open Downloads**. **Pass:** the batch is at the top, downloading 4 at a time, and ends with 11 done.

## 11. Clear log

This empties the whole review log. Everything in it is test data from these checks.

1. Back on **Review log**, click **Clear log…**. **Pass:** *Delete all N logged items? This can't be undone.*, with
   **Clear the log** and **Keep**.
2. Click **Keep**: nothing changes. Then **Clear log…** → **Clear the log**. **Pass:** *The log is cleared.*, the
   table is empty with *The log is empty…*, and `.\bin\hubdl.exe log` says *the review log is empty*.

## Afterwards

- Turn **Log mode** off in the popup if you don't want it on.
- `Downloads\HubDownload\review-test` can be deleted.

Tell me which step failed, if any, with what you saw.
