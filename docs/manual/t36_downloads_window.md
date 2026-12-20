# Manual check: T36, the Downloads window

The app's window is now the **Downloads** page that used to be the extension's: batches and jobs, live, with their
buttons, Show in folder, Export report and folding. It adds a **History** view by date with **Clear history**, and
its status line shows the speed limit and whether Chrome is connected. About 25 minutes.

The extension doesn't change in this task (still 1.3.0). Its own **All downloads** page still works until T39 removes
it.

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`.

1. If HubDownload's tray icon is there (the blue arrow, maybe under the **^** next to the clock), right-click it →
   **Exit**. Close Chrome. In Task Manager → **Details**, end any `hubdl.exe` and `hubdownload.exe` left.
   Both programs were rebuilt: `bin\hubdl.exe` and `bin\hubdownload.exe`.
2. The demo site runs from the worktree: in its window, Ctrl+C, then
   `cd D:\Code\HubDownloadManager` and `python tests\demo_site\server.py`.
3. Open a PowerShell in the worktree folder for the commands below.
4. Open Chrome and go to <http://127.0.0.1:8765/> once, so Chrome has the demo site's login cookie.
5. Turn the speed limit off for now, so the downloads are quick: `.\bin\hubdl.exe limit off`.
6. Start the app: `.\bin\hubdownload.exe`.

   **Pass:**
   - The window's header says **Downloads**.
   - Under it is a toolbar: three joined buttons **All** (highlighted) · **Unfinished** · **History**, then
     **Collapse all** and **Expand all** on the right.
   - The status line at the bottom turns green: *Engine … connected · nothing downloading · no speed limit · Chrome
     connected*.
   - The list shows the batches from earlier checks, newest first. Finished ones are folded (▸).

## 1. Twenty at once, live

With the window in front, run:

```powershell
.\bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 20 --connections 2 --name "twenty"
```

**Pass:**
- A batch named **twenty** appears at the top by itself, open (▾), with 20 files.
- Each file's bar and line move about twice a second: *"3.2 MB of 11.9 MB · 2.0 MB/s · 4 s left · 2 connections"*.
  The batch line counts up: *"5/20 done, 15 to go · … of …"*.
- The status line says *20 downloads on the way*, then fewer.
- The window stays smooth: scrolling and clicking while it runs don't stutter.
- All 20 end **done**. The batch loses its bar and folds itself away (▸).

## 2. Pause, Resume, Cancel, Retry

Run the list again, slower, so there's time to click:

```powershell
.\bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 2 --connections 1 --name "two at a time"
```

In the new batch **two at a time**:

1. On a file that says *downloading*, click **Pause**. **Pass:** it turns *paused*, its bar stops, and its buttons
   become **Resume** and **Cancel**.
2. Click **Resume**. **Pass:** it continues from where it was, not from zero.
3. On another downloading file, click **Cancel**. **Pass:** *canceled*, with a **Retry** button. Click **Retry**: it
   runs again.
4. On the batch's own row, click **Pause all**, then **Resume all**. **Pass:** every unfinished file pauses, then
   continues.
5. Click **Cancel all**. **Pass:** the unfinished files turn *canceled*. The batch's buttons become **Retry failed**
   and **Export report**. Leave it like this for part 6.

## 3. Show in folder

Open the **twenty** batch (click its ▸ or its name). On any file, click **Show in folder**.

**Pass:** File Explorer opens on `Downloads\HubDownload\demo-20` with that file selected.

## 4. Export report

On the **twenty** batch's row, click **Export report**.

**Pass:**
- A **Save As** dialog opens in your Downloads folder, with the name `hubdl-report-<batch id>.csv`.
- Click **Save**. The window says *Saved the report to C:\…\hubdl-report-….csv.* The file opens in Excel with one row
  per file.
- Click **Export report** again, then **Cancel** in the dialog. Nothing is saved, and the window says nothing.

## 5. A stream shows its pieces

Needs ffmpeg (it's on your PATH since T30). In Chrome, open <http://127.0.0.1:8765/hls/>, click the HubDownload icon,
and click **Download** on the playlist's row.

**Pass:** in the window, a new batch with one file. While it downloads, its line counts pieces, like
*"… · 41 of 60 pieces · …"* (your numbers will differ). Then its state is *joining*, with *joining the pieces*, and
then **done**.

## 6. The status line

1. Run `.\bin\hubdl.exe limit 2`. **Pass:** within 2 seconds the status line says *speed limit 2.0 MB/s*.
2. Run `.\bin\hubdl.exe limit off`. **Pass:** *no speed limit*.
3. Close Chrome. **Pass:** within about 10 seconds the status line says *Chrome not connected*.
4. Open Chrome again. **Pass:** within about 10 seconds it says *Chrome connected* again.

## 7. History

1. Click **History** in the toolbar. **Pass:**
   - A **Finished** drop-down appears next to it, set to **Last 7 days**, and a **Clear history…** button.
   - The list shows only finished batches, under day headings (**Today**, **Yesterday**, then dates). Each batch says
     *finished HH:MM*. **twenty** is under **Today**. **two at a time** is there too: canceled counts as finished.
2. Set **Finished** to **Today**, then **All time**. **Pass:** the list changes to match. Batches from earlier checks
   appear under their own dates with **All time**.
3. Click **Unfinished**. **Pass:** only batches still running or paused, or the text *Nothing unfinished…*.
4. Click **History** again, and on **two at a time** click **Retry failed**. **Pass:** it leaves History (it's
   running again) and is listed under **Unfinished**. When it finishes, it comes back under **Today**.

## 8. History survives a restart

1. Leave **History** selected. Right-click the tray icon → **Exit**. If it asks about running downloads, click
   **Exit**.
2. Start the app again: `.\bin\hubdownload.exe`.

**Pass:** the window opens on **History**, with the same range, and lists the same finished batches as before.

## 9. Clear history

1. Start a slow batch, so something is running:
   `.\bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 1 --connections 1 --name "still running"`.
2. In **History**, set **Finished** to **Today**, and note how many batches are listed (call it N).
3. Click **Clear history…**. **Pass:** a bar with a red border asks *Forget N finished batches from today? The
   downloaded files stay where they are.*, with **Forget them** and **Keep them**.
4. Click **Keep them**. **Pass:** the bar goes and nothing changes.
5. Click **Clear history…** again, then **Forget them**. **Pass:**
   - The window says *Forgot N finished batches; the files are still there.*
   - The list says *No downloads finished today.*, and **Clear history…** is greyed out.
   - The files are still in `Downloads\HubDownload\demo-20`.
6. Click **All**. **Pass:** **still running** is there and still downloading. Batches from before today are still
   there.

## 10. When the engine restarts

With **still running** downloading, stop the engine as a crash would:

```powershell
Get-CimInstance Win32_Process -Filter "Name='hubdl.exe'" | Where-Object CommandLine -match ' serve' | ForEach-Object { Stop-Process -Id $_.ProcessId }
```

**Pass:**
- Within a few seconds the status line is green again, saying *(started by HubDownload)*.
- The list is the same as before, with no batch or file twice.
- **still running** continues by itself.

## Afterwards

- Click **Cancel all** on **still running** if you don't want it to finish.
- The `demo-20` files can be deleted.

Tell me which step failed, if any, with what you saw.
