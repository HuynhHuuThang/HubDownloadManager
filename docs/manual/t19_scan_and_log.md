# Manual check: T19, scan page and log mode

What only a real Chrome can show:
- **Scan page** finds a `<video preload="none">` that the network sniffer never saw.
- **Log mode** keeps what you browse from several tabs, with no cookie values, and the log survives a Chrome restart.
- An `Authorization` header stays in memory only: after a restart, its item says "re-capture needed".

Takes about 15 minutes. The review page that shows the log as a table comes with T21. Here you read the log in the
popup and in the service worker's console.

## 0. Before you start

`bin\hubdl.exe` didn't change for T19. Restart the demo site, which has two new pages: stop
`python tests\demo_site\server.py` with Ctrl+C and start it again. Then `chrome://extensions` → HubDownload → **reload**.
The version reads **0.8.0**, with no **Errors** button.

## 1. The popup has the new controls

Open the popup on any page.

**Pass:** under the engine line there is a **Log mode** switch (off), **0 logged**, and a **Scan page** button. The toolbar
badge doesn't say REC.

## 2. Scan finds what the sniffer missed

Open <http://127.0.0.1:8765/preload/>. **Don't press play.** Open the popup.

**Pass:**
- The popup lists nothing: the browser fetched no video. (If it lists `demo.mp4` anyway, Chrome ignored
  `preload="none"`; note it.)
- Press **Scan page**: it says *Scan found 1 file.*, and `demo.mp4` appears in the list with a **Download** button.
- **Download** works as in T18 (it uses the page as Referer).

## 3. Log mode from three tabs

1. In the popup, switch **Log mode** on.
   **Pass:** the badge says **REC** on every tab, the popup says **REC 0 logged**.
2. In three tabs, open:
   - <http://127.0.0.1:8765/> and play the video for a second;
   - <http://127.0.0.1:8765/stream/> (a playlist);
   - <http://127.0.0.1:8765/auth/> (it fetches a file with a token).
3. On the `/preload/` tab, press **Scan page** again.

**Pass:** the popup says **3 logged**: the video, the playlist and the token file. The scan on `/preload/` finds the
same `demo.mp4` address the members page played, and one URL is logged once. The badge still says REC on every tab,
including after you open a new page in one of them.

## 4. No cookie or token in the log

In `chrome://extensions` → HubDownload → **service worker** → Console:

```js
const { log } = await chrome.storage.local.get('log'); log.map(e => [e.url, e.kind, e.hasAuthorization ?? false])
```

**Pass:** three rows: `/videos/demo.mp4` (`media`), `/stream/master.m3u8` (`playlist`) and `/auth/clip.mp4`
(`media`), each once, and no `.ts` or `init.mp4` pieces. Only `/auth/clip.mp4` has `true`. Then:

```js
JSON.stringify(await chrome.storage.local.get()).match(/letmein|demo-token/)
```

**Pass:** `null`: neither the login cookie nor the token is stored on disk.

```js
Object.keys((await chrome.storage.session.get('logAuth')).logAuth)
```

**Pass:** `['http://127.0.0.1:8765/auth/clip.mp4']`: the token is in memory only.

## 5. After a Chrome restart

Close Chrome completely (no Chrome left in Task Manager), open it again, and open the popup.

**Pass:**
- Log mode is still on (badge REC), and the popup still says the same number logged, now with **· 1 re-capture
  needed**: the token went with the closed Chrome.
- Open <http://127.0.0.1:8765/auth/> again: *re-capture needed* goes away.

## 6. Log mode off

Switch **Log mode** off in the popup.

**Pass:** the badge shows each tab's item count again (no REC). Play the video on <http://127.0.0.1:8765/> again,
or open a new page with media: the logged count doesn't change. The log itself stays (clearing it is T21's).

## 7. Report the results
Pass/fail for steps 1 to 6, and the logged count you saw in step 3.
