# Manual check: T22, import, export and Download selected

The review page's last three buttons:
- **Export selected** writes a list file that `hubdl validate` passes, with no credentials unless you opt in.
- **Import JSON…** loads a list into the log, or shows every problem with its item number.
- **Download selected** opens the settings dialog and creates a batch with exactly those settings.

Takes about 20 minutes.

## 0. Before you start: run the new hubdl

`bin\hubdl.exe` was rebuilt for T22 (a batch now reports its settings).

1. Close Chrome. Task Manager → **Details** → end every `hubdl.exe`.
2. `bin\hubdl.exe version` prints `hubdl 0.1.0-dev`.
3. Open Chrome, `chrome://extensions` → HubDownload → **reload**: the version reads **0.10.0**.
4. Start the demo site: `python tests\demo_site\server.py`.

## 1. Something to work with

1. Popup → **Log mode** on.
2. Open <http://127.0.0.1:8765/> and play the video for a second (this logs `demo.mp4`).
3. Open <http://127.0.0.1:8765/auth/> (this logs `clip.mp4`, captured with a login token).
4. Open <http://127.0.0.1:8765/many/> and press **Scan page**.
5. Popup → **Review log**.

## 2. Export without credentials

1. Tick `demo.mp4`, `clip.mp4` and a few `/many/` rows. **Export selected (N)**.
   **Pass:** the file `hubdownload-list-….json` lands in your Downloads folder, and the page says *Exported N items*.
2. In PowerShell (adjust the name):

```powershell
bin\hubdl.exe validate "$env:USERPROFILE\Downloads\hubdownload-list-20261108-1530.json"
Select-String -Path "$env:USERPROFILE\Downloads\hubdownload-list-*.json" -Pattern 'Cookie|Authorization|letmein|demo-token'
```

**Pass:** `OK: N items, 0 errors, 0 warnings`, and the search finds nothing.

## 3. Export with credentials

1. Tick **Include credentials**. **Pass:** a red warning appears under the buttons.
2. **Export selected** again. **Pass:** the file name ends `-with-credentials.json`, and the message is red.
3. Validate it as in step 2. **Pass:** `OK`, with **0 warnings** (it says `includesCredentials: true`). The search
   now finds `Cookie: demo_session=letmein` on `demo.mp4` (fetched from Chrome at export time) and
   `Authorization: Bearer demo-token-123` on `clip.mp4`.
4. **Delete that file now**: it holds a login.

## 4. Import

1. **Import JSON…** → `tests\fixtures\lists\broken.json` (in this repository).
   **Pass:** red: *broken.json wasn't imported: 6 errors.* with nine lines under it, the same as
   `bin\hubdl.exe validate tests\fixtures\lists\broken.json` prints (each with its `items[N]`). The table doesn't change.
2. **Import JSON…** → `tests\fixtures\lists\example.json`. **Pass:** green: *Imported example.json: 2 new.* The two
   `cdn.example.com` clips appear in the table (their downloads would fail: that host isn't real).
3. Import `example.json` again. **Pass:** *0 new, 2 already in the log.*

## 5. Download selected, with custom settings

1. Untick everything, tick only `demo.mp4`. **Download selected (1)**.
   **Pass:** a dialog prefilled with the engine's defaults (folder, 3 at a time, 4 connections, delay 0 to 0…). The
   poster-click box is greyed out until *Links that are web pages* is set to *find the media in a Chrome tab*.
2. Type `99` in *Files at a time* and press **Download 1 file**. **Pass:** the field turns red, *from 1 to 64, not 99*,
   and the dialog stays.
3. Set: Files at a time `2`, Connections `3`, Delay `100` to `900`, Requests per minute `120`, Retries `5`. Leave
   Cookies on *auto* (the demo video needs them). **Download 1 file**.
   **Pass:** the dialog closes. *Added to HubDownload: 1 file in batch b…* The video downloads.
4. Check the settings through the API:

```powershell
bin\hubdl.exe status <the batch id>
```

**Pass:** the second line reads
`settings: 2 at a time, 3 connections each, delay 100-900 ms, 120 requests/min per host, 5 retries, cookies auto, resolve off, folder …`
with the folder from the dialog.

## 6. Report the results
Pass/fail for steps 2 to 5, and anything that reads badly in the dialog.
