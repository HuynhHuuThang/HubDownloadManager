# Manual check: T23, the downloads page and the settings page

The downloads page now follows the engine's live events: progress, speed, connections, state, Pause / Resume / Cancel
/ Retry, Show in folder and Export report. The settings page edits the engine's defaults, and a value the engine
refuses shows its message next to the field. Takes about 20 minutes.

## 0. Before you start: run the new hubdl

`bin\hubdl.exe` was rebuilt for T23 (Show in folder is a new engine action).

1. Close Chrome. Task Manager → **Details** → end every `hubdl.exe`.
2. `bin\hubdl.exe version` prints `hubdl 0.1.0-dev`.
3. Open Chrome, `chrome://extensions` → HubDownload → **reload**: the version reads **0.11.0**.
4. Start the demo site (`python tests\demo_site\server.py`) and open <http://127.0.0.1:8765/> once, so Chrome has its login
   cookie.

## 1. The page

Popup → **All downloads**. **Pass:** the page says *Engine connected (0.1.0-dev)*, with **Review log** and
**Settings** links, and lists the batches from earlier checks, newest first (or says there are none).

## 2. Twenty at once, live

`tests\demo_site\demo_list_20.json` is the demo video at 20 addresses (`?n=1` to `?n=20`), into a `demo-20` subfolder.
With the downloads page open and in front:

```powershell
bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 20 --connections 2
```

**Pass:**
- A new batch appears at the top by itself (no reload), with 20 jobs.
- Each job's bar and line move about twice a second: *"3.2 MB of 11.9 MB · 2.0 MB/s · 4 s left · 2 connections"*. The
  batch line counts up: *"5/20 done, 15 to go · … of …"*.
- The page stays smooth: scrolling and clicking while it runs don't stutter.
- All 20 end **done**, and the batch shows no bar.

## 3. Pause, resume, cancel, retry

Run the list again (`--parallel 2` this time, so there's time to click), then on the new batch:

1. **Pause** a downloading job. **Pass:** it turns *paused* and its bar stops; its buttons are now Resume and Cancel.
2. **Resume** it. **Pass:** it continues from where it was (not from zero).
3. **Cancel** another job. **Pass:** *canceled*, with a **Retry** button. **Retry** it: it runs again and ends done.
4. Use the batch's **Pause all**, then **Resume all**. **Pass:** every unfinished job pauses, then continues.

## 4. Show in folder

On a **done** job, **Show in folder**. **Pass:** File Explorer opens on `Downloads\HubDownload\demo-20` with that file
selected. Delete or move that file in Explorer, press **Show in folder** again: the job says *the file isn't there
any more: it was moved or deleted*.

## 5. Export report

On a finished batch, **Export report**. **Pass:** `hubdl-report-<batch>.csv` lands in your Downloads folder, and
opens in Excel with one row per file.

## 6. Settings

From the downloads page, **Settings**.

**Pass:** the engine line says *Connected, version 0.1.0-dev*, the token's place is explained, and the form shows the
current defaults (3 files at a time, 4 connections, …). Save is greyed out until something changes.

1. *Files at a time* `99`, **Save**. **Pass:** *Not saved…*, and next to the field: *must be 1 to 64, got 99*.
2. Put it back to `3`. Delay *from* `500` *to* `100`, **Save**. **Pass:** next to the delay: *min 500 is larger than max 100*.
3. Delay *from* `0` *to* `0`, *Retries per part* `4`, **Save**. **Pass:** *Saved. New batches start from these.*
4. Reload the settings page. **Pass:** Retries shows `4`. Set it back to `3` and save.

## 7. Report the results
Pass/fail for steps 1 to 6, and anything that reads badly or feels slow.
