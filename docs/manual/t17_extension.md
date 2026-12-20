# Manual check: T17, the extension on the relay

What only a real Chrome can show: the extension loads as an ES module, keeps its relay port open, reopens it when
the relay exits, and lists media by the new rules. Takes about 10 minutes.

There is **no Download button** in the popup for now: downloading through the engine comes with T18.

## 0. Before you start

- `hubdl install` from T15 is still in place (`%LOCALAPPDATA%\HubDownload\com.hubdownload.relay.json` exists).
- The extension is loaded unpacked from **this worktree's** `extension` folder:
  `D:\Code\HubDownloadManager\extension`.
  If you load it from a different folder, Chrome gives it a different id: run
  `.\bin\hubdl.exe install --extension-id <new id>` again from a **Start-menu PowerShell**.

## 1. Reload

`chrome://extensions` → HubDownload → **reload** (the circular arrow). The version reads **0.4.0**.

**Pass:** no **Errors** button appears on the card. (A module that fails to load shows one at once.)

## 2. The relay connects

Open the popup on any tab.

**Pass:** under the title, within a few seconds: **Engine connected (0.1.0-dev)** in green.

If it says *HubDownload isn't installed for Chrome*, the registration isn't visible: run the install line from step 0.

## 3. A file is listed, without its cookie

```powershell
python tests\demo_site\server.py
```

Open <http://127.0.0.1:8765/> and play the video, then open the popup.

**Pass:** `demo.mp4` is listed with `video/mp4` and its size (about 12 MB). The badge says **1**.

Then on `chrome://extensions` → HubDownload → **service worker**, in the Console:

```js
JSON.stringify(await chrome.storage.session.get()).includes('letmein')
```

**Pass:** `false`. The demo site's cookie is `demo_session=letmein`; the extension no longer keeps it.

## 4. A playlist is tagged v2, its pieces aren't listed

On the demo page, click **a page that streams in pieces** (or open <http://127.0.0.1:8765/stream/>). The page counts
to 5. Open the popup.

**Pass:** one item, `master.m3u8` with a **v2** tag and *HLS/DASH playlist: downloading it needs v2*. No
`init.mp4`, no `seg-1.ts` … `seg-5.ts`. The badge says **1**.

## 5. The port reopens after the relay exits

1. Task Manager → **Details**. Right-click a column header → **Select columns** → tick **Command line**.
2. There are two `hubdl.exe`: the engine (`hubdl.exe serve …`) and the relay (`hubdl.exe chrome-extension://…`).
   End the **relay** only.
3. Open the popup.

**Pass:** it shows **Engine connected** again (for a moment you may see *relay stopped … Trying again*), and Task
Manager shows a new relay `hubdl.exe`. `%LOCALAPPDATA%\HubDownload\relay.log` has a new start line.

## 6. Report the results
Pass/fail for steps 1 to 5, and anything odd. The service worker's Console shows the errors, if any.
