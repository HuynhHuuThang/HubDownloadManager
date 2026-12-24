<div align="center">

<img src="src/desktop/cmd/hubdownload/frontend/icon.png" alt="HubDownload icon" width="76" height="76" />

# HubDownload

**An open-source, IDM-style media downloader for Google Chrome on Windows.**

[![Platform: Windows 10/11](https://img.shields.io/badge/Platform-Windows%2010%20%7C%2011-0078D6?style=flat-square&logo=windows&logoColor=white)](#installation)
[![Go: 1.27+](https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white)](src/desktop/go.mod)
[![Chrome Extension: MV3](https://img.shields.io/badge/Chrome-Extension%20MV3-4285F4?style=flat-square&logo=googlechrome&logoColor=white)](src/extensions/media_sniffer/manifest.json)
[![Desktop: Wails v3](https://img.shields.io/badge/Desktop-Wails%20v3%20%2B%20WebView2-DF0000?style=flat-square)](#desktop-app)
[![License: GPL-3.0-or-later](https://img.shields.io/badge/License-GPL--3.0--or--later-2EA44F?style=flat-square)](LICENSE)

[Features](#features) · [Architecture](#architecture) · [Installation](#installation) · [Quick Start](#first-download) · [Desktop App](#desktop-app) · [CLI & API](#cli-reference) · [Security](#security--privacy) · [Development](#development)

</div>

---

## Features

HubDownload pairs a lightweight Chrome extension with a local Go download engine and a native Windows desktop app.

| Capability | What it does |
|---|---|
| **Browser Media Capture** | Detects video and audio played by pages as you browse; **Scan page** finds media that hasn't loaded yet, and opt-in page resolution opens a page URL in a background Chrome tab to catch its stream. |
| **Fast Multi-Connection Engine** | Splits files across parallel connections (`hubdl`), resumes automatically after drops or restarts, lets idle connections take over slow ranges, and supports a global bandwidth cap. |
| **HLS & DASH Streams** | Downloads `.m3u8` and `.mpd` streams segment by segment (including AES-128 encrypted HLS), resumes missing pieces, and muxes them losslessly into `.mp4` (or `.mkv`) via `ffmpeg`. |
| **Authenticated Downloads** | Replays requests with the page's `Referer`, `User-Agent`, and live Chrome cookies fetched on demand and kept strictly in memory—so members-only media works when you're signed in. |
| **Native Desktop App** | Single-window manager (`hubdownload.exe`) with **All Downloads**, **Batches**, **Review log**, **Settings**, live system tray speed indicator, Windows toast notifications, and **Start with Windows**. |
| **Logs, Lists & Automation** | Record browsed media with **Log mode**, curate and batch-download from **Review log**, import/export JSON lists, integrate with the **Pagination Controller**, or script against the CLI and local HTTP API. |

> [!NOTE]
> **Scope & boundaries:** HubDownload is built for **files you are authorized to download**. It intentionally does **not** bypass DRM (protected streams are refused), record live streams, solve CAPTCHAs, sign in on your behalf, crawl websites, or download from YouTube.

---

## Architecture

```mermaid
flowchart TB
    Page["Web Page"] --> Ext["Chrome + HubDownload Extension<br/>(sniffs media, keeps request headers)"]
    Ext -->|"Native Messaging"| Relay["hubdl native-host<br/>(relay started by Chrome; forwards calls & cookies)"]
    Relay -->|"Local HTTP (127.0.0.1 + token)"| Engine["hubdl serve<br/>(engine: queue, segmented downloads, streams, resume)"]

    App["hubdownload.exe<br/>(desktop window, tray, notifications)"] -->|"Local HTTP"| Engine
    CLI["hubdl CLI<br/>(add, status, limit, log...)"] -->|"Local HTTP"| Engine
    Scripts["Your Scripts<br/>(docs/api.md)"] -->|"Local HTTP"| Engine
```

The desktop app, CLI, and scripts are all clients of the same local engine—just like the Chrome extension. Whichever client needs the engine first starts it automatically.

### Project Layout

| Path | Description |
|---|---|
| [`src/desktop/`](src/desktop/) | **Go desktop stack** — engine, native relay, and CLI (`cmd/hubdl`), desktop app & UI (`cmd/hubdownload` + `frontend/`), and core packages (`internal/`). |
| [`src/extensions/`](src/extensions/) | **Chrome extensions** grouped by purpose — see [`src/extensions/README.md`](src/extensions/README.md). |
| [`src/extensions/media_sniffer/`](src/extensions/media_sniffer/) | The **HubDownload Media Sniffer** extension users load in Chrome. |
| [`src/extensions/pagination_controller/`](src/extensions/pagination_controller/) | The companion **Pagination Controller** extension. |
| [`src/extensions/test_doubles/`](src/extensions/test_doubles/) | Stand-in test receivers. |
| [`tests/demo_site/`](tests/demo_site/) | Local members-only demo site with direct videos and HLS/DASH streams. |
| [`tests/fixtures/lists/`](tests/fixtures/lists/) | Sample JSON lists and shared fixtures for engine and extension tests. |
| [`docs/`](docs/) | Specifications, [HTTP API guide](docs/api.md), designs, manual checks, and [conventions](docs/conventions.md). |

---

## Installation

### Prerequisites

- **OS:** Windows 10 or Windows 11 *(WebView2 is built into Windows 11 and ships with current Microsoft Edge on Windows 10)*
- **Browser:** Google Chrome
- **Build toolchain:** [Go 1.27+](https://go.dev/dl/)
- **Optional:** `ffmpeg` *(required only for HLS/DASH stream muxing)* and Python 3 *(required only for the local demo site)*

### Step-by-Step Setup

#### 1. Build the engine and desktop app

Run from the repository root:

```powershell
cd src\desktop
go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
cd ..\..
.\bin\hubdl.exe version
```

This prints the version and git commit (for example, `hubdl 2.1.0 (355b5d2)`, with `, uncommitted changes` on a dirty tree). Keep both binaries side by side in `bin\`—the app registers the `hubdl.exe` next to it with Chrome in step 3, and Chrome launches `hubdownload.exe` from beside `hubdl.exe`.

#### 2. Load the Chrome extension

1. Open `chrome://extensions` in Chrome.
2. Enable **Developer mode** (top right).
3. Click **Load unpacked** and select `src\extensions\media_sniffer`.

Its extension ID is fixed by the `key` in its manifest and is always `ijfonjjlkcfegdmelbfncgbhnoicokkl`.

#### 3. Open HubDownload once

Run the desktop app (double-click `bin\hubdownload.exe` in Explorer, or run `.\bin\hubdownload.exe`). Each time it starts it registers itself with Chrome, for the extension's fixed ID: it writes a manifest to `%LOCALAPPDATA%\HubDownload` and a single registry key under `HKEY_CURRENT_USER` (no administrator privileges required). Nothing to copy, no terminal command. Settings → **Chrome** says *Connected to Chrome* once it works, or why it couldn't register.

> [!IMPORTANT]
> **Open the app from the Start menu or Explorer.** An app started from a packaged (MSIX) app's embedded terminal (or `hubdl install` run there) writes to that app's virtualized registry copy, which Chrome cannot read, and the popup keeps saying *"HubDownload isn't connected to Chrome yet"*. Settings → **Chrome** then shows *Ready*, with a hint to open the app another way.

> [!NOTE]
> If you'd rather not open the app first, `.\bin\hubdl.exe install` registers the same thing (see the tip below).

#### 4. Check the connection

Open the HubDownload popup from the Chrome toolbar. It should show **Engine connected** within a minute: Chrome launched the relay, the relay started the desktop app in the tray, and the app started the engine. If it doesn't, close **every** Chrome window and open Chrome again.

#### 5. Install `ffmpeg` *(optional, for HLS/DASH streams)*

```powershell
winget install ffmpeg
```

Open a new terminal afterward so `ffmpeg` is on `PATH`. Verify detection in the desktop app under **Settings** (*Found: ffmpeg …*), or specify a custom binary path there. Direct file downloads work without `ffmpeg`.

> [!TIP]
> **Moving binaries, multiple Chrome profiles, or uninstalling**
> - After moving `bin\`, open the app again from its new place: it registers the `hubdl.exe` beside it.
> - The app doesn't register when `HUBDL_DIR` is set (a test or a second data folder).
> - **Fallback**, if the app can't register itself: from a Start-menu PowerShell, run `.\bin\hubdl.exe install`. For a copy of the extension with another ID, give the IDs: `.\bin\hubdl.exe install --extension-id <id1> --extension-id <id2>` registers exactly those, until the app's next start adds HubDownload's own ID back.
> - To remove Chrome's registration without deleting your downloads or settings: `.\bin\hubdl.exe uninstall`. Opening the HubDownload app registers it again, and so does Windows starting it at sign-in while Start with Windows is on.

---

## First Download

Test the entire pipeline locally with the built-in members-only demo site:

1. **Start the demo server:**
   ```powershell
   python tests\demo_site\server.py
   ```
2. **Play the video:** Open <http://127.0.0.1:8765/> in Chrome and play the video for a second. The extension badge updates to **`1`** (or **`REC`** when log mode is active).
3. **Queue the download:** Move the mouse over the video and click the **Download** button at its top right corner, or open the extension popup and click **Download** next to `demo.mp4` (*Added to HubDownload*).
4. **Watch it finish:** Click **All downloads** (top right of the popup) to open the desktop app. The video downloads using the site's login cookie and `Referer`, saves to `%USERPROFILE%\Downloads\HubDownload\Video` *(category sorting can be toggled in Settings)*, and triggers a Windows notification when finished.

Once that works, try **Scan page**, **Log mode** → **Review log**, and the demo streams page at <http://127.0.0.1:8765/stream/>.

---

## Download Button on Players

The extension puts a **Download** button on the video and audio players of any web page, frames included. It shows for 5 seconds when a player first comes on screen, then whenever the mouse is over it.

- **One click downloads the video that player is showing**, at the highest quality. For streams, HubDownload compares the length of each playlist the page loaded with the player's; if more than one could be it, the button asks **Which one?** instead of guessing.
- **Retry ⚠** means it was refused: the ⚠ opens the full reason, such as *DRM-protected stream: not downloadable*. If HubDownload isn't running, a click starts it.
- **✕** hides one button until the page is reloaded. **Show download button on players** in the popup turns them all off, in every open tab at once.
- No button on very small videos, muted looping background clips, live streams, or in fullscreen.
- **Copy report** in the popup says why a player has no button and what came of each click. It holds no cookies, tokens, or page titles, and is only ever copied to your clipboard.

To draw the button, the extension runs a script on every `http(s)` page. It needs no permission beyond those the extension already had. The script only looks for players, and after a click reads the playlists they loaded.

---

## Desktop App

`bin\hubdownload.exe` runs as a single window backed by a system tray icon. Launch it directly, let Chrome launch it on demand, or let Windows launch it at sign-in (**Start with Windows** is enabled by default).

| Area | Highlights |
|---|---|
| **All Downloads** | Live unified table with search, sorting, multi-select actions (*Pause, Resume, Cancel, Retry, Open, Show in folder, Remove from list, Delete file to Recycle Bin*), sidebar filters (*Unfinished, Finished* with date range & *Clear history*, *Failed*, and categories like *Video, Music*), status tabs, **Details** inspector (segments, URL, folder), and resizable/auto-fit columns. |
| **Batches** | Grouped view with one collapsible row per batch, per-batch report export, and quick jump via **Show this batch** from any file's menu. |
| **Review Log** | Manages items captured by Chrome's **Log mode**: rename, assign subfolders, filter, delete, **Import JSON**, **Export selected** *(credentials excluded unless opted in)*, and **Download selected** with custom batch settings. |
| **Settings** | Engine-validated defaults for every new batch (download folder, category folders, concurrency, connections, delays, retries, timeouts, cookies, global speed limit, `ffmpeg` path) plus Pagination Controller settings and recent activity. Chrome's popup **Settings** button opens this view. |
| **Status Bar & Tray** | Status bar displays engine state, active speed, speed limit, Chrome connection status, and app version/commit. The tray tooltip shows live throughput (e.g. *HubDownload: 2 downloading, 3.4 MB/s*) with actions for **Open HubDownload**, **Pause all**, **Resume all**, **Start with Windows**, and **Exit**. |
| **Lifecycle & Notifications** | Closing the window minimizes to tray while downloads continue. **Exit** confirms when downloads are active, stops the engine cleanly, and resumes from saved progress next time. Toast notifications report batch completion, partial failures, or files needing attention in Chrome—clicking one jumps straight to that batch. |

---

## Streams & Speed Limit

### HLS & DASH Streams

The extension popup detects `.m3u8` playlists and `.mpd` manifests alongside regular files, and `hubdl add-url` accepts them directly. HubDownload selects the highest quality video and matching audio, fetches segments concurrently, resumes only missing segments after a restart, and muxes them with `ffmpeg` into `.mp4` (or `.mkv` when a codec requires it) without re-encoding.

```powershell
.\bin\hubdl.exe add-url http://127.0.0.1:8765/streams/hls/master.m3u8 --name "HLS demo"
.\bin\hubdl.exe status <batch-id>
```

- `status` reports piece progress (e.g. *"412 of 980 pieces, 38.0 MiB"*) and the `joining` phase during `ffmpeg` muxing.
- **AES-128 encrypted HLS** is supported: keys are fetched like a normal player and kept strictly in memory.
- **Live streams** and **DRM-protected streams** are refused with an explicit reason.

### Global Speed Limit

Apply a single bandwidth cap across all active batches and connections from either the CLI or **Settings** *(Speed limit, MB/s)*:

```powershell
.\bin\hubdl.exe limit 2      # Cap total download speed at 2 MiB/s
.\bin\hubdl.exe limit        # Show current speed limit
.\bin\hubdl.exe limit off    # Remove speed limit
```

Changes apply to running downloads within a second and appear in both the status bar and tray tooltip.

---

## CLI Reference

Every command automatically connects to the running engine—or starts it if not running.

```text
hubdl add <list.json> [flags]          Download a JSON list
hubdl add-url <url>... [flags]         Download one or more file or stream URLs
hubdl validate <list.json>             Validate a list offline and report every issue
hubdl status [batch-id]                Show batches, or a batch's jobs, stream pieces, and settings
hubdl pause|resume|cancel|retry <id>   Control a single job or an entire batch
hubdl report <batch-id> [--csv] [-o FILE]
hubdl limit [MiB/s | off]              Show or set the global speed limit
hubdl log [--json]                     Inspect the review log populated by Log mode
hubdl log export [--with-credentials] [-o FILE] [id...]
                                       Export the review log (or selected IDs) as a list file
hubdl serve [--port 0]                 Run the engine in the current terminal
hubdl install [--extension-id <id>] · hubdl uninstall · hubdl version · hubdl help
```

### Common Examples

```powershell
.\bin\hubdl.exe add-url https://example.com/talk.mp4 --wait
.\bin\hubdl.exe add tests\demo_site\demo_list.json --parallel 2 --delay 500-2000 --wait
.\bin\hubdl.exe status
.\bin\hubdl.exe report <batch-id> --csv -o report.csv
.\bin\hubdl.exe log
.\bin\hubdl.exe log export -o my-list.json
```

> [!NOTE]
> `hubdl log export` omits cookies and tokens by default. Passing `--with-credentials` embeds each entry's `Authorization` header and current Chrome cookies (requires Chrome to be open and `-o FILE`); entries whose in-memory token Chrome no longer holds are flagged for re-capture. Defaults (`--parallel`, `--connections`, etc.) are polite on purpose—change them permanently in **Settings** or per batch via flags.

<details>
<summary><strong>All flags for <code>add</code> and <code>add-url</code></strong></summary>

| Flag | Description |
|---|---|
| `--wait` | Stay attached, show progress, and exit `0` only if every file succeeds |
| `--parallel N` | Concurrent files at a time (`1–64`, default `3`) |
| `--connections N` | Connections per file, or concurrent segments for a stream (`1–16`, default `4`) |
| `--delay MIN-MAX` | Delay range in milliseconds between requests to the same host |
| `--rpm N` | Maximum requests per minute to the same host |
| `--folder DIR` | Output directory (default `%USERPROFILE%\Downloads\HubDownload`) |
| `--category-folders on\|off` | Sort downloads into `Video`, `Music`, `Documents`, etc. (default `on`) |
| `--cookies auto\|browser\|none` | Cookie source (default `auto`: fetch from Chrome when the site requests them) |
| `--resolve browser` | Open non-media page links in a Chrome tab to capture their underlying video |
| `--poster-click` | With `--resolve browser`: click a page-filling poster once for players that require interaction |
| `--name NAME` | Custom batch display name |
| `--ca-cert FILE` · `--insecure` | Trust a custom CA certificate or disable TLS verification for local test sites *(see [Security & Privacy](#security--privacy))* |

</details>

<details>
<summary><strong>JSON list format & validation rules</strong></summary>

Only `items[].url` is required for a minimal list:

```json
{ "items": [ { "url": "https://example.com/videos/clip-001.mp4" } ] }
```

Full schema with optional metadata, headers, and integrity checks:

```json
{
  "format": "hubdownload.list",
  "version": 1,
  "includesCredentials": false,
  "defaults": {
    "folder": "my-site",
    "headers": { "Referer": "https://example.com/" }
  },
  "items": [
    {
      "url": "https://cdn.example.com/v/clip-001.mp4",
      "page": "https://example.com/videos/1",
      "title": "Clip 001",
      "fileName": "clip-001.mp4",
      "folder": "batch-a",
      "contentType": "video/mp4",
      "size": 12047950,
      "expiresAt": "2026-11-03T15:58:12Z",
      "headers": { "Referer": "https://example.com/videos/1" },
      "expect": { "size": 12047950, "sha256": "9f86d081…" }
    }
  ]
}
```

- `url` must use `http` or `https` (streams simply point `url` at a `.m3u8` or `.mpd`).
- `fileName` must be a filename (not a path) and `folder` must be a relative subfolder—`..`, drive letters, and absolute paths are rejected.
- `defaults` supply fallback values omitted on individual items.
- `expect` enforces file `size`, `sha256`, and (for streams) `duration` in seconds.
- Run `hubdl validate list.json` (or use **Import JSON** in the app) to surface every issue indexed by item (e.g. `items[3].url: …`).
- Credential fields (`headers` with auth/cookies or `cookies`) require `"includesCredentials": true`.

See contract 1 in [`docs/spec/v1.md`](docs/spec/v1.md), stream contract 9 in [`docs/spec/v2.md`](docs/spec/v2.md), and examples in [`tests/fixtures/lists/`](tests/fixtures/lists/).

</details>

### Local HTTP API

Automate HubDownload from your own scripts over `127.0.0.1`. See [`docs/api.md`](docs/api.md) for discovery, authentication, route specifications, `curl.exe` snippets, and the Python client example in [`docs/examples/hubdl_api.py`](docs/examples/hubdl_api.py).

---

## Pagination Controller Integration

The companion [**Pagination Controller**](src/extensions/pagination_controller/) extension walks a site's listing pages one by one. HubDownload can act as its **receiver**: when the controller signals a loaded tab, HubDownload captures its media (sniffed + **Scan page**), queues a deduplicated batch using your default settings, and replies *done* so the controller can advance to the next page. HubDownload never follows links on its own.

**Setup:**

1. Open the HubDownload desktop app → **Settings** → **Pagination Controller**, copy **HubDownload's extension ID**, and paste it into the controller's run page under **Connection → Receiver ID**.
2. Paste the controller's fixed ID (`aiebajklkpbfjgiikjmblcdoegkbdgdp`, also shown in `chrome://extensions`) into **Allowed controllers** and click **Save** *(an empty list rejects all controllers)*.
3. Click **Test** on the controller's run page to confirm: *Connected: HubDownload Media Sniffer …*.

*Wait after a page loads* (`2 s` default) lets page players initialize before capture, and *Recent activity* logs every message exchange. Settings are stored in `pages.json` inside the data folder. See [`docs/design/controller_protocol.md`](docs/design/controller_protocol.md) and [`docs/spec/integration.md`](docs/spec/integration.md) for the full contract.

---

## Security & Privacy

HubDownload is designed to keep credentials, local APIs, and browser state tightly scoped to your Windows user:

| Area | Protection |
|---|---|
| **Localhost-only API** | The engine binds strictly to `127.0.0.1`. Every request requires the bearer token from `%LOCALAPPDATA%\HubDownload\api.json` (readable only by your Windows user), and any request containing an `Origin` header is rejected to block cross-origin browser access. Treat `api.json` like a password. |
| **Ephemeral Chrome Cookies** | Cookies are requested on demand through Chrome's own extension API—never by reading Chrome's SQLite database—and are held in memory only. They are never written to disk, logs, review logs, or job files. |
| **Encrypted List Credentials** | Explicit credentials imported from a list (`Cookie`, `Authorization`, or `cookies` with `includesCredentials: true`) are encrypted at rest with Windows DPAPI scoped to your user account. Lists carrying credentials without that flag load with a warning. |
| **Safe Exports by Default** | Both the app and `hubdl log export` strip credentials unless you explicitly opt in (*Include credentials* checkbox with warning, or `--with-credentials`). Treat credentialed exports as sensitive files. |
| **In-Memory Tokens & Stream Keys** | Captured `Authorization` headers stay in Chrome's memory (cleared on browser restart, marking affected entries *re-capture needed*). AES-128 HLS decryption keys are fetched like a player and never persisted to disk. |
| **TLS Verification** | Prefer `--ca-cert FILE` for self-signed test servers. `--insecure` disables TLS checks for that single batch and visibly stamps the batch and its report **`TLS NOT VERIFIED`**. |
| **Bounded Browser Resolution** | `--resolve browser` only opens the exact URL in the list in your Chrome profile—never clicking links, typing, signing in, or bypassing checks (if user action is needed, the tab surfaces and waits). `--poster-click` performs at most one click on a page-filling poster. |
| **User-Scoped Footprint & Logs** | Windows registry writes (Start with Windows `Run` entry and toast activation) are strictly per-user (`HKCU`). Logs (`engine.log`, `relay.log`) record hosts, query-free paths, and statuses—never bodies, cookies, or tokens. |

---

## Development

Run the full Go build, static checks, and test suites (Go + Node.js for extensions and frontend):

```powershell
cd src\desktop
go build ./... ; go vet ./... ; gofmt -l . ; go test ./... -count=1
cd ..\..
node --test "src/extensions/media_sniffer/tests/*.test.js" "src/extensions/pagination_controller/tests/*.test.js" "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"
```

To run Go tests with the race detector (requires a C compiler on `PATH`):

```powershell
cd src\desktop
$env:CGO_ENABLED=1; go test -race ./...
```

### Further Reading

- **Codebase conventions:** [`docs/conventions.md`](docs/conventions.md)
- **Branching & maintenance rules:** [`docs/branching_strategy.md`](docs/branching_strategy.md)
- **Manual verification checklists:** [`docs/manual/`](docs/manual/)

---

## License

Licensed under the **GNU General Public License v3.0 or later** (`GPL-3.0-or-later`). See [`LICENSE`](LICENSE) for full terms.
