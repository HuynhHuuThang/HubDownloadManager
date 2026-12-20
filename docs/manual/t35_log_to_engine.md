# Manual check: T35, log mode sends to the engine

Log mode now fills the **engine's** review log instead of Chrome's storage, and the log v1 kept in Chrome moves into
the engine once. About 15 minutes.

- **v1's log moves over** the first time the new extension reaches the engine, and leaves Chrome only once the engine
  has it.
- **Log mode from 3 tabs** reaches the engine, and **no cookie or token** is written to disk.
- **While the engine is down**, items wait in Chrome (500 at most) and arrive when it is back.

You read the engine's log with the new `.\bin\hubdl.exe log`. The app's review window comes with T37. Until T39 removes
it, the extension's own **Review log** page still reads Chrome's old log, which this task empties. An empty page there
is expected.

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`.

1. **While Chrome is still open, before anything else**, add a marker entry to Chrome's v1 log. This shows it moves
   over.
   1. Open `chrome://extensions`. On the **HubDownload** card, check the version.
      - If it says **1.2.0**, continue with step 2.
      - If it already says **1.3.0**, Chrome has loaded the new code and the move has already happened. Skip to
        step 3 of this section, and in part 1 only check the parts that don't need the marker.
   2. On the same card, click the **service worker** link. DevTools opens. Click its **Console** tab.
   3. Paste this and press Enter. Chrome may ask you to type `allow pasting` first.

      ```js
      const { log = [] } = await chrome.storage.local.get('log');
      await chrome.storage.local.set({ log: [...log, { url: 'http://127.0.0.1:8765/v1-marker.mp4', kind: 'media', fileName: 'from-v1.mp4', folder: 'moved' }] });
      log.length + 1
      ```

      Write down the number it prints: that's how many entries v1's log holds now, including the marker.
2. Close Chrome. In Task Manager → **Details**, end every `hubdl.exe` (`bin\hubdl.exe` was rebuilt).
3. The demo site runs from the worktree: in its window, Ctrl+C, then
   `cd D:\Code\HubDownloadManager` and `python tests\demo_site\server.py`.
4. Open a PowerShell in the worktree folder for the commands below.
5. Open Chrome, go to `chrome://extensions`, and on the **HubDownload** card click the round-arrow **reload** button.
   **Pass:** the card says version **1.3.0**.

## 1. v1's log moved into the engine

1. Wait about 5 seconds, then run:

   ```powershell
   .\bin\hubdl.exe log
   ```

   **Pass:**
   - There's one line per entry: a 16-character id, the kind, `token` for entries that were captured with a login
     token, and the address.
   - Among the lines is `http://127.0.0.1:8765/v1-marker.mp4  → moved/from-v1.mp4`.
   - The last line says *N entries in the review log*. N is at least the number you wrote down in step 0.1. It can be
     more if the engine's log already held entries.
2. In the service worker's Console (**HubDownload** card → **service worker**, a new DevTools window since the reload):

   ```js
   await chrome.storage.local.get(['log', 'logOutbox'])
   ```

   **Pass:** `{}`. v1's log has left Chrome, and nothing is waiting to be sent.
3. Click the HubDownload icon in Chrome's toolbar. **Pass:** next to the **Log mode** switch, the popup says
   *N logged*, with the same N as `hubdl log`.
4. Reload the extension again (the round arrow on its card), then run `.\bin\hubdl.exe log` again. **Pass:** the same
   count. The move happened once, and nothing was added twice.

## 2. Log mode from 3 tabs reaches the engine

1. Open the popup, then tick **Log mode**. **Pass:** the badge on the toolbar icon says **REC**.
2. Open three tabs, one after another, and wait for each page to load:
   - <http://127.0.0.1:8765/hls/> (it fetches an HLS playlist);
   - <http://127.0.0.1:8765/dash/> (a DASH manifest);
   - <http://127.0.0.1:8765/auth/> (it fetches `clip.mp4` with a login token).
3. Run `.\bin\hubdl.exe log`.

   **Pass:** these three lines, each exactly once, even if they were already in v1's log:
   - `.../streams/hls/master.m3u8` with the kind `playlist HLS`;
   - `.../streams/dash/manifest.mpd` with the kind `playlist DASH`;
   - `.../auth/clip.mp4` with the kind `media` and `token`.

   The popup's *N logged* went up by the number of those lines that are new.
4. No secret is on disk. Run:

   ```powershell
   Select-String -Path "$env:LOCALAPPDATA\HubDownload\log.json" -Pattern 'demo-token|letmein|Cookie|Authorization'
   ```

   **Pass:** it prints nothing. `.\bin\hubdl.exe log --json` shows `"hasAuthorization": true` on `clip.mp4`, and no
   `headers` with a token.

## 3. While the engine is down, items wait in Chrome

1. Stop the engine. Leave Chrome and the relay running:

   ```powershell
   Get-CimInstance Win32_Process -Filter "Name='hubdl.exe'" | Where-Object CommandLine -match ' serve' | ForEach-Object { Stop-Process -Id $_.ProcessId }
   ```

2. Open the popup. **Pass:** within a few seconds it says *log: HubDownload not reachable*. The relay starts the engine
   only when Chrome first connects, so it stays down.
3. With **Log mode** still on, open two more tabs:
   - <http://127.0.0.1:8765/aes/>;
   - <http://127.0.0.1:8765/auth/other/>.
4. Open the popup. **Pass:** *log: HubDownload not reachable · 2 waiting for HubDownload*. If either address was
   already in the engine's log, it says 1, or no waiting part at all.
5. Start the engine again: `.\bin\hubdl.exe log`. `hubdl` starts the engine when it's down. The relay notices it within
   about 2 seconds.
6. Wait 5 seconds, then run `.\bin\hubdl.exe log` again. **Pass:** `.../streams/aes/master.m3u8` (`playlist HLS`) and
   `.../auth/other.mp4` (`media`, `token`) are in the list.
7. Open the popup. **Pass:** *N logged*, with no *waiting* part. In the service worker's Console,
   `await chrome.storage.local.get('logOutbox')` gives `{}`.

## 4. After Chrome restarts, tokens need re-capture

1. Close Chrome completely, and open it again. The engine keeps running.
2. Open the popup. **Pass:** *N logged · 2 re-capture needed*: `clip.mp4` and `other.mp4`, plus any older entries with
   a token. Chrome forgot their tokens when it closed. Click **2 re-capture needed**: it lists them, each with
   **Open page**.
3. Click **Open page** on `clip.mp4`'s row, and wait for the page to load. **Pass:** reopened, the popup's count drops
   by one.

## Afterwards

- Turn **Log mode** off in the popup if you don't want it on.
- The test entries stay in the engine's log, which is harmless. To empty the log, delete
  `%LOCALAPPDATA%\HubDownload\log.json` while the engine is stopped. The app's review window (T37) will have a
  **Clear** button.

Tell me which step failed, if any, with what you saw.
