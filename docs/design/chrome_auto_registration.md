# Design: the app registers itself with Chrome

> Status: **approved** · 2026-12-21 · branch `enhancement/extension-auto-register`

## Why

Setting up HubDownload today needs a terminal: after loading the extension, the user copies its ID into
`hubdl install --extension-id <id>`, in a Start-menu PowerShell. The ID is the same for everyone (the manifest's fixed
`key` decides it), so the program can supply it. **Goal:** load the extension, open the app once, and it works.

## Goals

- The desktop app registers the relay for the Media Sniffer's fixed ID by itself, and repairs the registration when it
  is missing, points at a moved `hubdl.exe`, or lacks the ID.
- Settings says whether Chrome is connected, or why registering failed.
- `hubdl install` works without an ID, as the fallback.

## Not in this change

- **The Pagination Controller.** Its *Receiver ID* and HubDownload's *Allowed controllers* are still pasted by hand:
  answering no controller until the user allows one is deliberate (contract 15.5).
- Browsers other than Chrome, and systems other than Windows.
- A Chrome Web Store copy. It would probably get another ID; the ID list has room for it.

## Approaches

| Approach | For | Against |
|---|---|---|
| **The app carries the fixed ID and registers it at every start** (chosen) | No guessing, no new permissions, reuses `hubdl install`'s code | The user must open the app once; Chrome can't start it before it is registered |
| Find the ID in Chrome's profile files | Would find a copy with another ID | The format is private and may change; matching by name could register someone else's extension |
| The extension tells the app its ID | Works for any ID | Chrome refuses the connection until the ID is registered, and `allowed_origins` takes no wildcards. Another channel (a URL scheme, the HTTP API) would let anything ask to be trusted |

## Behaviour

1. **At every start**, before its window opens, the app checks the registration and writes only what differs: the
   manifest `com.hubdownload.relay.json` in the data folder, and its key under
   `HKCU\Software\Google\Chrome\NativeMessagingHosts`. A right registration is left untouched.
2. **The copy opened last wins**, as for *Start with Windows*: the manifest points at the `hubdl.exe` next to the app.
3. **IDs already registered stay.** The fixed ID is added to them.
4. **A failure changes nothing and stops nothing.** With no `hubdl.exe` beside the app, or a refused registry write,
   the earlier registration stays, the app starts normally, and Settings shows the reason.
5. **`HUBDL_DIR` set** (tests, a second data folder): the app doesn't register, so a test never takes over the user's
   Chrome. Settings says so. `hubdl install` still does what it is told.
6. **Settings** gets a **Chrome** section with one line:

   | State | Line |
   |---|---|
   | A relay is connected | *Connected to Chrome* |
   | Registered, none connected | *Ready. Chrome isn't connected: open Chrome with the HubDownload extension loaded.* |
   | Not registered | *HubDownload couldn't register itself with Chrome:* and the reason |

7. **The popup**, when Chrome knows no relay: *HubDownload isn't connected to Chrome yet: open the HubDownload app
   once.* No command, no ID.
8. **`hubdl install`** without `--extension-id` registers the fixed ID. With it, exactly the IDs given, as before.
9. **`hubdl uninstall`** removes the registration, and says that opening the app registers it again.

## Constraints

- **The registry boundary.** Spec v2 says to ask before the app writes any registry key but its own Run value. This
  design is that decision: the app may also write the relay's key. The spec is updated in the same change.
- **Packaged (MSIX) apps** give the programs they start a private copy of the registry. An app started from such a
  program's terminal registers where Chrome never looks, and can't tell. The *Ready* line's hint says to open the app
  from the Start menu or Explorer.
- Tests use a fake registry. Only the user's manual check writes the real one.
- The ID is written once in Go; a test computes it from the extension's manifest, so the two can't drift apart.

## To check by hand

Whether Chrome needs a restart after the first registration. It should not: the extension tries again within a minute,
and at once when its popup opens. The README keeps *restart Chrome* only as a fallback unless the check fails.

## Left to the builder

Names, the layout of the Settings section, and how the start result reaches the Settings page.
