# Manual check: the on-page download button

> Spec: [`docs/spec/on_page_button.md`](../spec/on_page_button.md)
>
> You run this in your own Chrome, with the real HubDownload. The same pages are checked automatically in a test
> browser by `node src/extensions/media_sniffer/tests/browser/check_players.mjs`.

## Before you start

1. **Load the new version.** Open `chrome://extensions`. Find the card titled **HubDownload Media Sniffer** (its ID is
   `ijfonjjlkcfegdmelbfncgbhnoicokkl`; *Pagination Controller* is another one). Press the round arrow **↻** at the
   bottom right of that card, next to its on/off switch.
   - You should see: no red **Errors** button on the card. If there is one, press it and send me the text.
   - If Chrome shows a question about new permissions, stop and tell me: there should be none.
2. **Start the demo site**, in a terminal at `D:\Code\HubDownloadManager`, and leave it running:
   ```powershell
   python tests/demo_site/server.py
   ```
   If it says the port is in use, it is already running: go on.
3. Open <http://127.0.0.1:8765/players/>. You should see a list of 23 pages. Each page says in a blue box what to expect.

Pages that were already open before step 1 have no button until you reload them (F5).

## Checkpoint B: players of plain files

| # | Open | Do | You should see |
|---|---|---|---|
| 1 | **One video file** | Wait, without moving the mouse | A blue **Download** button with a small **✕**, at the video's top right corner, for about 5 seconds; then it fades |
| 2 | the same page | Move the mouse over the video, then hold it still | The button comes back, and fades 3 seconds after the mouse stops |
| 3 | the same page | Click **Download** | It says **Added** in green. The video doesn't start playing. `demo.mp4` downloads in HubDownload |
| 4 | the same page | Press F5, then click the **✕** | The button goes away and doesn't come back when you move the mouse. After F5 it is there again |
| 5 | **Decoration** | Move over both videos | No button on either |
| 6 | the same page | Press **Turn the background clip's sound on** | The large video now gets a button |
| 7 | **A stream without a playlist** | Move over the video | No button |
| 8 | **An audio bar** | Move over the bar, then up to the button, and click it | The button is just above the bar's right end; `tone.wav` downloads |
| 9 | **A video far down the page** | Wait 10 seconds, then scroll down to the video | The button shows for 5 seconds when the video comes on screen |
| 10 | any of them | Switch Windows between light and dark mode | The button follows |

**Check the file of row 3.** In HubDownload, right-click `demo.mp4` in **All Downloads** → **Show in folder**. Copy the file's
path (Shift + right-click → **Copy as path**), and paste it in place of the first path:

```powershell
Get-FileHash "PASTE THE PATH HERE", "D:\Code\HubDownloadManager\tests\demo_site\demo.mp4" | Format-List Hash, Path
```

Both `Hash` lines must be the same.

### Your own site

1. Open a page of your site with an ordinary `.mp4` video and move the mouse over the video. Click **Download**.
   - You should see: the button, then **Added**, and the right video in HubDownload.
   - No button? Tell me what the HubDownload popup lists on that page.
2. Open a page that uses `.ts` files and play the video for a few seconds. **No button is expected yet** (streams come in
   phase 3). Open the HubDownload popup from Chrome's toolbar, and look at the list under **Media on this tab**:
   - an entry with the tag **HLS**: the `.ts` files are pieces of an `.m3u8` video. This is what the plan expects.
   - no **HLS** entry, or only *"1 stream (blob:/MSE): not downloadable"*: tell me. The plan needs a change first.
3. If your site has players inside frames from another address, open one of those pages too. A frame with an `.mp4` player
   should already have its button.

### After the portrait fix: your server 1, and the report

Do step 1 of *Before you start* again (**↻** on the **HubDownload Media Sniffer** card), then reload your page with F5.
If the demo site is still running from before, stop it (Ctrl+C in its terminal) and start it again: the old one doesn't
have the new page.

1. **The demo's copy of the fault.** Open <http://127.0.0.1:8765/players/portrait/>. The video narrows a moment after it
   loads, and the **Download** button stays. Move the mouse over the narrow picture: the button comes back.
2. **Your site, server 1.** Play the same video. The button should stay for 5 seconds after it appears, and come back
   when the mouse is over **the picture itself** (not the black area beside it). Click **Download**: it says **Added**,
   and the right video arrives in HubDownload.
3. **The report.** On that tab, open the HubDownload popup from Chrome's toolbar and scroll to its **last** line. Press
   **Copy report**.
   - You should see: *Copied. Read it before you share it…*, and a box with the same text.
   - Under **WHAT THE BUTTON DID** there should be lines with `BUTTON: it plays a file`, `the button shows by itself`,
     `the button shows under the mouse`, `CLICK` and `ADDED`.
   - Check that you find no `?`, no token and no page title in it.

## Checkpoint C: streams

Do all of *Before you start* again: **↻** on the **HubDownload Media Sniffer** card, then stop the demo site (Ctrl+C in its
terminal) and start it again. HubDownload should be running.

The demo's videos look different, so you can tell which file you got: **film** is the colourful moving test picture,
**short** is a test picture in inverted colours, **twin** is a test picture with a large counting number, and **advert** is
still colour bars. Open each page from <http://127.0.0.1:8765/players/>.

| # | Open | Do | You should see |
|---|---|---|---|
| 1 | **A stream (HLS)** | Move the mouse over the video, click **Download** | *Checking…*, *Adding…*, then **Added**. `film.mp4` in HubDownload: 1920 × 1080, 1 minute, with sound |
| 2 | **Two streams of different lengths** | Click **Download** on the lower video | `short.mp4`, 30 seconds, inverted colours |
| 3 | **An advert before the video** | Wait about 8 seconds until the colour bars are over, then click **Download** | `film.mp4` again, not the colour bars |
| 4 | **The next video, without a new page** | Press **Next video**, then click **Download** | `short.mp4`, 30 seconds |
| 5 | **Two streams of the same length** | Click **Download** | The button says **Which one?**, with a list: `twin/master.m3u8` and `film/master.m3u8`, both *HLS · 1:00 · same length as this player*. Nothing downloads yet |
| 6 | the same page | Press Esc; open the list again and click beside it; open it again and press **✕** | The list closes each time, and the button is still there |
| 7 | the same page | Open the list and click `twin/master.m3u8` | **Added**, and only `twin.mp4` arrives |
| 8 | **A player in a frame from another address** | Click **Download** on the video | `film.mp4` |
| 9 | **A DRM-protected stream** | Click **Download** | **Added**; then the download fails in HubDownload with *DRM-protected stream: not downloadable*. (Since phase 4 the button says so: checkpoint D, row 1) |
| 10 | **A live stream** | Move the mouse over the video | No button |

### Your own site

1. A page that plays an `.m3u8`, in the player your site uses. Click **Download** on the video. The video on screen must be
   the one that arrives: check its picture and its length.
2. If the page plays an **advert first**, click **Download** after the advert is over.
3. Play a **second video** on the same tab without reloading, if your site can do that, and download that one too.
4. If you get the **list**, tell me what its lines say. It opens when HubDownload isn't certain.

If a file is wrong, a button is missing, or the list opens when you think it shouldn't: press **Copy report** in the popup
on that tab, before closing it, and paste it here. Its line `compared … streams` says what was found and why.

## Checkpoint D: errors, the switch, and the whole thing

Do *Before you start* again: **↻** on the **HubDownload Media Sniffer** card, which must now say **1.7.0**, then stop the demo
site (Ctrl+C in its terminal) and start it again. HubDownload should be running. Reload pages that were already open (F5).

### The new parts

| # | Open | Do | You should see |
|---|---|---|---|
| 1 | **A DRM-protected stream** | Click **Download** | *Added* for a blink, then a blue **Retry** with a red **⚠** and the **✕**. It stays, also without the mouse |
| 2 | the same page | Click the **⚠** | A small box right under the button: *DRM-protected stream: not downloadable*, and a **Copy** button |
| 3 | the same page | Select the text with the mouse; then press **Copy** and paste it somewhere (Notepad, say) | The text can be selected; the button says **Copied**, and the same text is pasted |
| 4 | the same page | Press **Esc**; click ⚠ and then beside the box; click ⚠ and then **✕** | The box closes each time, and **Retry** is still there |
| 5 | the same page | Click **Retry** | It tries again, with the same result. (In HubDownload each try is a failed download of its own: remove them when you like) |
| 6 | **One video file** | First stop HubDownload: right-click its icon in the Windows tray (by the clock, maybe behind the **^**) → **Exit**. Then click **Download** on the page | **Starting HubDownload…**, and after some seconds **Added**. The tray icon is back, and `demo.mp4` arrives once |
| 7 | **One video file** and, in a second window beside it, **An audio bar** | Open the popup from Chrome's toolbar. Under the line with **Log mode** and **Scan page**, untick **Show download button on players** | The buttons are gone in both windows at once, and don't come back under the mouse |
| 8 | the same two | Tick it again | The buttons are back, without a reload |
| 9 | **Players inside web components** | Move the mouse over each video; then press **Build** and move over the third | A button on each of the three. The third one's can take a second |
| 10 | **A player in a frame without an address** | Click **Download** | **Added**; `demo.mp4` arrives |
| 11 | **One video file** | Press the player's own fullscreen button, move the mouse, then leave with Esc | No button in fullscreen; it is back after it |

### Nothing else changed

| # | Do | You should see |
|---|---|---|
| 12 | On <http://127.0.0.1:8765/>, play the video, open the popup, press **Scan page**, then **Download** beside `demo.mp4` | As before: the file is listed, *Scan found…*, *Added to HubDownload* |
| 13 | Tick **Log mode**, reload that page and play the video, then open **Review log** in the popup. Untick **Log mode** after it | The badge says **REC** meanwhile; `demo.mp4` is in the review log |
| 14 | If you use the Pagination Controller: on its run page, press **Test** | *Connected: HubDownload Media Sniffer 1.7.0* |

### Your own site, once more

Open the pages you use most: server 1 (`.mp4`), server 2 (`.m3u8`), and one with the player in a frame. One click on each must
bring the video on screen.

**When something goes wrong later:** don't close the tab (its history goes with it). Press **Copy report** on that tab, read
the text, and paste it to me with one sentence about what you expected. Reloading the page is fine: the history stays.

## Results

| Checkpoint | Date | Result |
|---|---|---|
| B: plain files | 2026-12-12 | The demo pages work. Own site: server 2 (`.m3u8`) works from the button and from the popup. Server 1 (an `.mp4` in Blogger's player) lost its button: [the investigation](../issues/button_vanishes_on_portrait_videos.md). Fixed, and it keeps its button there too (2026-12-13) |
| C: streams | 2026-12-13 | Streams download correctly on the demo pages and on your own site |
| D: the whole thing | 2026-12-14 | Everything in the checkpoint D guide works in your Chrome |
