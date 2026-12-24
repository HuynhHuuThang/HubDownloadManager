# The Chrome extensions

Every extension in this repository, by what it is for. Load one in Chrome with `chrome://extensions` →
**Developer mode** → **Load unpacked** → its folder (the one with `manifest.json`).

## Main extensions (what users run)

| Folder | Name in Chrome | What it does |
|---|---|---|
| [`media_sniffer/`](media_sniffer) | HubDownload Media Sniffer | Finds the media on the pages you visit and hands it to the HubDownload engine, from its popup or from the Download button it puts on video and audio players. Talks to the engine through the relay, which the desktop app registers with Chrome when it starts (`hubdl install` is the fallback). Also answers the Pagination Controller. |
| [`pagination_controller/`](pagination_controller) | Pagination Controller | Finds a site's listing pages, opens them one by one under your rules, and tells HubDownload when each page is ready. A separate extension, joined to HubDownload by the protocol in `docs/design/controller_protocol.md`. |

Both have a fixed ID (see `docs/conventions.md` §5).

## Test doubles (stand-ins for testing)

| Folder | Name in Chrome | What it does |
|---|---|---|
| [`test_doubles/fake_receiver/`](test_doubles/fake_receiver) | Fake receiver (Pagination Controller, dev) | Plays HubDownload's part of the protocol in a mode you pick, so the controller can be tested alone. |
