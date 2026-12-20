# Switching Chrome and the app to the new folder layout

After the restructure (branch `restructure`), the code lives in new folders, and both main extensions have **fixed
IDs** that no longer depend on the folder. Chrome, the relay and the Pagination Controller still point at the old
ones until you do these steps once. About 15 minutes.

| | Old | New |
|---|---|---|
| HubDownload extension folder | `extension\` | `src\extensions\media_sniffer\` |
| HubDownload extension ID | depended on the folder (yours: `anbnfhak…`) | always `ijfonjjlkcfegdmelbfncgbhnoicokkl` |
| Pagination Controller folder | `controller\` | `src\extensions\pagination_controller\` |
| Pagination Controller ID | depended on the folder | always `aiebajklkpbfjgiikjmblcdoegkbdgdp` |
| Fake receiver folder | `controller\dev\fake-receiver\` | `src\extensions\test_doubles\fake_receiver\` (ID unchanged) |
| Build from | `engine\` | `src\desktop\` |
| Demo site | `demo-site\server.py` | `tests\demo_site\server.py` |

**Before you start, know what a new ID loses.** Chrome keeps each extension's data under its ID, so the new
extensions start empty:
- HubDownload: the popup's captured lists and anything waiting in log mode's outbox (the review log itself is in the
  engine and stays).
- Pagination Controller: saved site templates, run history, and harvested links. If you need any, export or note
  them on the old controller first (its popup's **Log** and **Links** pages).

Each step says what to press and what you should see (**Pass:**).

## 1. Build from the new folder

1. Right-click the HubDownload tray icon → **Exit** (answer **Yes** if it asks about downloads).
2. Close every Chrome window.
3. In PowerShell, from the folder you keep this repository in (HUB-FOLDER below):

   ```powershell
   cd HUB-FOLDER
   git switch restructure
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   .\bin\hubdl.exe version
   ```

   **Pass:** the last line prints `hubdl 2.1.0 (…)`.

## 2. Replace the extensions in Chrome

1. Start Chrome and open `chrome://extensions`. **Developer mode** (top right) is on.
2. On the old **HubDownload Media Sniffer** card, click **Remove**, then **Remove** again in Chrome's dialog.
3. Do the same for the old **Pagination Controller** card and the old **Fake receiver** card.
4. Click **Load unpacked** and pick `HUB-FOLDER\src\extensions\media_sniffer`.
   **Pass:** the new card says **HubDownload Media Sniffer 1.6.0**, ID `ijfonjjlkcfegdmelbfncgbhnoicokkl`.
5. **Load unpacked** → `HUB-FOLDER\src\extensions\pagination_controller`.
   **Pass:** **Pagination Controller 0.3.0**, ID `aiebajklkpbfjgiikjmblcdoegkbdgdp`.
6. Only if you use it: **Load unpacked** → `HUB-FOLDER\src\extensions\test_doubles\fake_receiver`.
   **Pass:** ID `emfbbknpnbdfpgemdjnlfcljbojgopdm` (as before).

## 3. Register the relay for the new ID

Open **PowerShell from the Start menu** (not from Claude or another app's terminal: Windows gives those a private copy
of the registry), then:

```powershell
cd HUB-FOLDER
.\bin\hubdl.exe install --extension-id ijfonjjlkcfegdmelbfncgbhnoicokkl
```

**Pass:** it prints the manifest path under `%LOCALAPPDATA%\HubDownload` and the registry key. Then close every Chrome
window again and start Chrome.

## 4. Check HubDownload

1. Click the HubDownload icon in Chrome's toolbar (pin it from the puzzle icon if you don't see it).
   **Pass:** the popup says **Engine connected**, and the HubDownload tray icon appears.
2. In the popup, click **Settings**. **Pass:** the app's window opens on **Settings**, and under *Pagination
   Controller*, **HubDownload's extension ID** shows `ijfonjjlkcfegdmelbfncgbhnoicokkl`.

## 5. Reconnect the Pagination Controller

1. In the app's **Settings** → **Allowed controllers**, replace the old controller ID with
   `aiebajklkpbfjgiikjmblcdoegkbdgdp` (one per line), then click that section's **Save**.
   **Pass:** *Saved. HubDownload answers this controller.*
2. Open the controller's run page: its toolbar icon → **Run page** (bottom of the popup). Under **Connection**, put
   `ijfonjjlkcfegdmelbfncgbhnoicokkl` in **Receiver ID**, **Save**, then **Test**.
   **Pass:** *Connected: HubDownload Media Sniffer 1.6.0*.
3. Optional end-to-end run: start the demo site (`python HUB-FOLDER\tests\demo_site\server.py`), and on the run page
   run `http://127.0.0.1:8765/pages/` for pages `1-2`. **Pass:** two new batches in the app's **Downloads** page.

From now on, moving or re-cloning the repository never changes these IDs: only rebuild, reload the extensions, and
re-run step 3 if `bin\` moved (the relay is registered by its path).
