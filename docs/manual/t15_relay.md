# Manual check: T15, the Chrome relay

Two things only you can check, because they need the real registry and the real Chrome:

1. after `hubdl install`, the extension's `connectNative` reaches the relay;
2. with no engine running, the relay starts one that **keeps running after Chrome closes**.

Takes about 10 minutes. The extension is still the POC one, which talks to the old Python host; T17 moves it to
the relay. For now you talk to the relay by hand, from the extension's DevTools console.

## 0. Before you start

- **No engine running.** In Task Manager, end any `hubdl.exe`. (Also needed to rebuild `bin\hubdl.exe`.)
- `bin\hubdl.exe` is the T15 build: `bin\hubdl.exe help` lists `install` without "not implemented yet".
- Your extension's id: `chrome://extensions` → HubDownload → **ID** (32 letters).

## 1. Install (Start-menu PowerShell)

Open **PowerShell from the Start menu**, not from Claude: Claude's shells write a private copy of the
registry that Chrome never reads.

```powershell
cd D:\Code\HubDownloadManager
.\bin\hubdl.exe install --extension-id <your extension id>
```

Expect `Registered the HubDownload relay (com.hubdownload.relay) for Chrome:` and four lines: program, manifest
(`%LOCALAPPDATA%\HubDownload\com.hubdownload.relay.json`), registry key, allowed origin.
The POC's registration (`com.hubdownload.host`) is untouched, so the POC keeps working.

## 2. Talk to the relay

1. `chrome://extensions` → HubDownload → click **service worker** (under "Inspect views"). DevTools opens.
2. In its **Console**, paste:

```js
const port = chrome.runtime.connectNative('com.hubdownload.relay');
port.onMessage.addListener((m) => console.log('relay:', JSON.stringify(m)));
port.onDisconnect.addListener(() => console.log('disconnected:', chrome.runtime.lastError?.message));
port.postMessage({ id: 1, type: 'hello' });
port.postMessage({ id: 2, type: 'subscribe' });
port.postMessage({ id: 3, type: 'api', method: 'GET', path: '/batches' });
```

**Pass:** within a few seconds you see `relay: {"id":1,"type":"hello","relay":"0.1.0-dev","engine":{...}}`, then
`subscribed`, `{"type":"engine","connected":true}`, a `browser` event and one `batch` event per batch you have, and
the reply to id 3 with `"status":200`.

**If it says `disconnected: Specified native messaging host not found.`**: the registration isn't visible to
Chrome. Run step 1 again from a Start-menu PowerShell, then reload the extension.

3. Optional, a real download through the relay (any direct file link works):

```js
port.postMessage({ id: 4, type: 'api', method: 'POST', path: '/batches', body: { list: { items: [
  { url: 'https://videos.pexels.com/video-files/37852836/16057700_1080_1920_30fps.mp4' } ] } } });
```

You'll see the `201` reply, then `job` events going `probing` → `downloading` → `done`. The file lands in
`Downloads\HubDownload`.

## 3. The engine outlives Chrome

1. Close Chrome **completely** (all windows; check the tray icon too).
2. In the Start-menu PowerShell:

```powershell
.\bin\hubdl.exe status
```

**Pass:** it lists your batches and does **not** print `started the engine in the background`, which means the
engine the relay started is still running. (Task Manager also shows `hubdl.exe`.)

## 4. Report the results
Report: pass/fail for steps 2 and 3, and anything odd. If something failed, `%LOCALAPPDATA%\HubDownload\relay.log`
says what the relay saw (it never contains bodies or cookies).

Leave the relay installed: T17 uses it. `hubdl uninstall` removes it again (only ours; the POC's stays).
