# Manual check: T18d, poster click

Some player pages make no `<video>` until someone clicks their poster (Blogger's `video.g` pages, the demo's
`/poster/`). With `--poster-click`, the resolve tab clicks such a poster **once**, then calls muted `play()` again. Without
the flag nothing changes: the tab comes forward after 30 s and waits for you. Takes about 15 minutes.

## 0. Before you start: run the new hubdl

1. Close Chrome.
2. Task Manager → **Details** → end every `hubdl.exe`.
3. `bin\hubdl.exe version` prints `hubdl 0.1.0-dev`.

Open Chrome, `chrome://extensions` → HubDownload → **reload**: the version reads **0.7.1**, with no **Errors** button.
Restart the demo site (it has a new page): stop `python tests\demo_site\server.py` with Ctrl+C and start it again.

## 1. The flag needs `--resolve browser`

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/poster/ --poster-click
```

**Pass:** it refuses with *--poster-click needs --resolve browser*, and adds nothing.

## 2. Without the flag: no click

Delete `%USERPROFILE%\Downloads\HubDownload\demo.mp4` if it is there.

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/poster/ --resolve browser --wait
```

**Pass:** the tab shows a dark page with a round play button and stays like that. About 30 s later it comes to the
front and the summary says **1 needs you**. Press the play button yourself: the video plays, the tab closes a few
seconds later, and `demo.mp4` downloads. (This is T18c's behaviour, unchanged.)

## 3. With the flag: the demo poster is clicked

Delete `demo.mp4` again, then:

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/poster/ --resolve browser --poster-click --wait
```

**Pass:** you don't touch anything. About 10 s after the tab opens, the poster turns into the video player, and the tab
closes by itself a few seconds later. (If Chrome holds back video in a background tab, the tab comes forward at 30 s
first and then closes by itself: also a pass, but say which you saw.) `demo.mp4` downloads and is the same file:

```powershell
(Get-FileHash tests\demo_site\demo.mp4).Hash -eq (Get-FileHash "$env:USERPROFILE\Downloads\HubDownload\demo.mp4").Hash
```

prints `True`.

**Open the service worker's Console before running it** (`chrome://extensions` → HubDownload → **service worker**).
Each resolve step prints a line starting `HubDownload resolve:` (`open`, `loaded`, `probe`, `poster click`, `needs you`,
`answer`), with the page's host only. If step 3 fails, copy those lines: they show where it stopped.

## 4. With the flag: your Blogger link

```powershell
bin\hubdl.exe add-url "<your blogger.com/video.g?token=… link>" --resolve browser --poster-click --wait
```

**What was checked before this run:** in a test browser, the same click turned Blogger's poster into the YouTube
embed. Whether the muted `play()` that follows then starts the video inside that embed is **not proven**. Note
which of these you see:

- **A (best):** the tab never needs you. It closes by itself within about 15 s and the file downloads.
- **B:** the poster turns into the embed, but the embed waits with its own play button. At 30 s the tab comes forward,
  you press play, and the file downloads. Then the embed needs a second step (its own play button), to look at
  next.
- **C:** something else (the poster doesn't change, a wrong click, an error in the service worker's Console).

Either way, check the file in `Downloads\HubDownload` plays the full length with sound.

## 5. Never on a bot check

Clear the `127.0.0.1` cookies (padlock → **Cookies and site data**), then:

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/check/ --resolve browser --poster-click --wait
```

**Pass:** the tab comes forward at once with the check, and nothing presses its button for you, not after 10 s, not
after a minute. Press it yourself: the video downloads as in T18c.

## 6. Report the results
Pass/fail for steps 1, 2, 3 and 5, and A, B or C for step 4.
