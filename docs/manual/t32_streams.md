# Manual check: T32, streams (spec v2 criteria 1, 2 and 3)

The demo site now has real streams made from `demo.mp4`: HLS (360p, 720p, 1080p, the audio apart), the same as DASH,
an AES-128 encrypted HLS, and two HubDownload must refuse (live, DRM). The extension's popup gets **Download** on
playlists. About 20 minutes.

## 0. Before you start

**Everything runs from the worktree folder** `D:\Code\HubDownloadManager`, where the
`app` branch is. The main folder `D:\Code\HubDownload` has another branch (`media-sniffer`) checked out, with an older
`tests\demo_site\server.py` that has no streams: started from there, every stream URL answers *404 Not Found*.

1. **ffmpeg:** in a new PowerShell, `ffmpeg -version` prints a version (you installed 9.0.x).
2. **New engine:** close Chrome. Task Manager → **Details** → end every `hubdl.exe` (`bin\hubdl.exe` was rebuilt).
3. **New demo site:** in the PowerShell window where the demo site runs (it shows *Open http://127.0.0.1:8765/*),
   press **Ctrl+C**. Then, in that window:
   ```powershell
   cd D:\Code\HubDownloadManager
   python tests\demo_site\server.py
   ```
   **Pass:** the first start prints *Making the demo streams with ffmpeg (once; about a minute)…*, then *Streams in
   D:\Code\HubDownloadManager\tests\demo_site\streams* (about 20 s); later starts skip
   straight to *Open http://127.0.0.1:8765/*. In Chrome, <http://127.0.0.1:8765/hls/> shows a page titled **HLS: three
   qualities and separate audio**. (A *404* page there means the old copy is still running.)
4. **New extension:** open Chrome, `chrome://extensions` → the **HubDownload** card → the round-arrow **reload** button.
   **Pass:** the card says version **1.1.0**. (Still 1.0.0? Click **Details** on the card: *Source* must end in
   `reload-skills-1eddf3\extension`. If it names another folder, **Remove** it and **Load unpacked** that folder.)
5. **The commands below** also run from the worktree folder (`.\bin\hubdl.exe` is there). In a second PowerShell:
   `cd D:\Code\HubDownloadManager`.
6. A way to check a file. Paste this into that second PowerShell; it prints each stream's type and size, and the
   duration:
   ```powershell
   function Probe($f) { ffprobe -v error -show_entries format=duration:stream=codec_type,width,height -of compact=p=0:nk=1 $f }
   ```

## 1. HLS with `hubdl add-url` (criterion 1)

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/streams/hls/master.m3u8 --folder "$env:TEMP\t32" --wait
Probe "$env:TEMP\t32\video.mp4"
```

**Pass:**
- *1/1 done*.
- `Probe` prints `video|1920|1080`, `audio`, and a duration of about `60.0`: 1080p, the highest, with its audio, as
  long as `demo.mp4`. The file is named `video.mp4` because the URL says nothing better (`/streams/hls/master.m3u8`);
  from the popup it gets the page's title (step 4).
- No `video.parts` folder is left in `%TEMP%\t32`.

## 2. DASH with `hubdl add-url` (criterion 2)

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/streams/dash/manifest.mpd --folder "$env:TEMP\t32" --wait
Probe "$env:TEMP\t32\video (1).mp4"
```

**Pass:** *1/1 done*; `video|1920|1080`, `audio`, about `60.0`.

## 3. Refusals (criterion 3)

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/streams/live/index.m3u8 http://127.0.0.1:8765/streams/drm/manifest.mpd --folder "$env:TEMP\t32" --wait
```

**Pass:** both fail, one with *live stream: v2 downloads finished videos only*, the other with *DRM-protected stream: not
downloadable*; nothing new appears in `%TEMP%\t32` (`dir $env:TEMP\t32`: still the two files of steps 1–2).

## 4. From the popup (criteria 1 and 2 again)

1. Open <http://127.0.0.1:8765/hls/>. Click the HubDownload icon.
   **Pass:** the popup lists `master.m3u8` with an **HLS** tag, the line *Stream: the highest quality, joined into one
   .mp4 (needs ffmpeg)*, and a **Download** button. No "needs v2", no "stream (blob:/MSE)" line.
2. **Download**. Then open **All downloads** (in the popup).
   **Pass:** the job shows *… of 31 pieces* climbing (15 of video, 16 of audio), then *joining the pieces*, then
   done. The file in
   `Downloads\HubDownload` is named after the page: `HLS_ three qualities and separate audio.mp4` (the `:` can't be in
   a Windows name).
3. `Probe` it. **Pass:** `video|1920|1080`, `audio`, about `60.0`.
4. The same on <http://127.0.0.1:8765/dash/>: the popup tags `manifest.mpd` **DASH**; *… of 33 pieces* (two init
   sections count too); the file is
   `DASH_ three qualities and separate audio.mp4`, `video|1920|1080`, `audio`, about `60.0`.

## 5. Encrypted, live and DRM from the popup

1. <http://127.0.0.1:8765/aes/> → Download. **Pass:** done; `HLS, AES-128 encrypted.mp4` probes `video|1280|720`,
   `audio`, about `60.0`.
2. <http://127.0.0.1:8765/live/> → Download. **Pass:** the job fails with *live stream: v2 downloads finished videos
   only*.
3. <http://127.0.0.1:8765/drm/> → Download. **Pass:** it fails with *DRM-protected stream: not downloadable*.

## 6. Resolve in browser finds a playlist

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/hls/ --resolve browser --folder "$env:TEMP\t32" --wait
```

**Pass:** a background tab opens the page, finds the playlist, and closes; *1/1 done*; the new file in `%TEMP%\t32`,
`video (2).mp4` (a list typed on the command line has no page title to name it by), probes as in step 1.

## 7. It plays (criterion 1)

Open one of the 1080p files from steps 1, 2 or 4 in Windows' own player (Media Player, or Films & TV). **Pass:** it
plays with sound (a tone over a test pattern), and dragging the slider to the middle and near the end jumps there
at once.

## Afterwards

Delete `%TEMP%\t32` and the files from steps 4–5 in `Downloads\HubDownload`.

## Report

Pass/fail for steps 1 to 7, and anything odd, especially names, the popup's wording, or how the Downloads page
shows pieces and joining.
