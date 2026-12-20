# Manual check: T24, following the README from scratch

T24's acceptance: *following the README from scratch on a clean user profile gets a first download working*. The
point is to catch steps the README leaves out because this computer already has them done. Takes about 20 minutes.

## What was already checked (2026-11-09)

In a fresh copy of the project (no `bin\`, no old host), **Install step 1** was followed as written: the build
works and `hubdl version` prints `hubdl 0.1.0-dev`. Every **CLI** example ran on a separate scratch engine (`add-url
--wait`, `status`, `status <batch>`, `report --csv -o`, `validate`, `help`), and so did the **Develop** commands
(build, vet, gofmt, the 189 extension tests). Every **API** example in `docs/api.md`, curl and Python, ran against a
real engine too. That found one real problem, now fixed: a request body written by PowerShell 5.1 starts with a
byte order mark, and the engine refused it.

What only you can check: steps 2 to 4 (Chrome) and **First download**, from a clean start.

## 0. A clean start

Use a **new Chrome profile**, so no earlier extension, registration or cookie helps: Chrome → your profile picture
(top right) → **Add** → *Continue without an account*. Do everything below in that profile's window.

The old registrations should be gone too:

1. Close every Chrome window. Task Manager → **Details** → end every `hubdl.exe`.
2. From a **Start-menu PowerShell** in the repository folder: `.\bin\hubdl.exe uninstall` (removes the relay's
   registration), and the two `Remove-Item` lines in `docs/design/poc_retirement.md` (the old host's, if still there).
3. Optional, for the cleanest test: delete the `bin` folder, so step 1 really builds it.

## 1. Follow the README

Open `README.md` and follow **Install** (steps 1 to 4), then **First download**, doing only what it says. Where it
says *copy its ID*, the new profile's extension has a new ID: use that one in step 3.

**Pass:** the popup says **Engine connected**, the demo video downloads with **Download**, and it lands in
`%USERPROFILE%\Downloads\HubDownload` (as `demo (1).mp4` or similar if an older one is there).

## 2. Note everything that made you stop

Anything you had to guess, look up or do that the README didn't say: a missing step, a wrong path, a message that
didn't match. That is the real result of this check.

## 3. Afterwards

Your usual profile still has its own extension ID. If you go back to it, run step 3 of the README again with that
profile's ID. To keep both profiles working, give both IDs at once by repeating the flag:
`.\bin\hubdl.exe install --extension-id <id1> --extension-id <id2>`.

## 4. Report the results
Pass or fail, and the list from step 2 (even if it is empty).
