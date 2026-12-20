# Manual check: T33, the speed limit (spec v2 criterion 6)

One cap for everything HubDownload downloads, set with `hubdl limit` or in the extension's Settings. About 15 minutes.

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`.

1. Close Chrome. Task Manager → **Details** → end every `hubdl.exe` (`bin\hubdl.exe` was rebuilt).
2. The demo site runs from the worktree: in its window, Ctrl+C, then
   `cd D:\Code\HubDownloadManager` and `python tests\demo_site\server.py`.
3. Open Chrome, `chrome://extensions` → the **HubDownload** card → the round-arrow **reload**. **Pass:** version **1.2.0**.
4. A second PowerShell, in the worktree folder, for the commands below.

## 1. `hubdl limit`

```powershell
.\bin\hubdl.exe limit
.\bin\hubdl.exe limit 2
.\bin\hubdl.exe limit 0.01
```

**Pass:** *speed limit: off*; then *speed limit: 2.0 MiB/s for everything*; then exit with *the limit is 0.0625 (64
KiB/s) to 10240 MiB/s, or off* (nothing changed).

## 2. 2 MiB/s holds over 30 seconds (criterion 6)

Two streams at once, 4 connections each (the demo site could give about 8 MiB/s):

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/streams/hls/master.m3u8 http://127.0.0.1:8765/streams/dash/manifest.mpd --connections 4 --folder "$env:TEMP\t33" --wait
```

**Pass:** the live line shows about **2.0 MiB/s** throughout; the last line says about 72 MiB in about 36 s, with an
average between **1.9 and 2.1 MiB/s**.

## 3. `off` applies at once

1. Delete `%TEMP%\t33`, start the same command again, and wait until about 10 MiB are in.
2. In another PowerShell (worktree folder): `.\bin\hubdl.exe limit off`.

**Pass:** within a second or two the first window's speed jumps well above 2 MiB/s (the demo site's own cap is about
1 MiB/s per connection, so about 8).

## 4. The extension's Settings

1. Click the HubDownload icon → **All downloads** (top right of the popup) → the **Settings** link in the page's
   header. The page is titled **Settings**.
2. Near the bottom: **Speed limit, MB/s** (empty: no limit, since step 3) and **ffmpeg (for streams)**.
   **Pass:** under the ffmpeg box, in green: *Found: ffmpeg 9.0.1-essentials_build-www.gyan.dev* (or your version).
3. Type `1.5` in **Speed limit, MB/s** → **Save**. **Pass:** *Saved. New batches start from these; the speed limit
   applies at once.* `.\bin\hubdl.exe limit` says *1.5 MiB/s*.
4. Type `0.01` → **Save**. **Pass:** a red line under the box names the range (64 KiB to 10240 MiB); nothing is saved.
5. Type `ffmpeg` (not a full path) in the ffmpeg box → **Save**. **Pass:** red *must be an absolute path*.
6. Type `C:\nowhere` there → **Save**. **Pass:** saved, and the line under the box turns red: *Not found: stream
   downloads (HLS, DASH) need it…*. Empty the box → **Save** → green *Found…* again.
7. Empty the speed limit → **Save**. **Pass:** `.\bin\hubdl.exe limit` says *off*.

## Afterwards

Delete `%TEMP%\t33`.

## Report

Pass/fail for steps 1 to 4, and the average speed step 2 printed.
