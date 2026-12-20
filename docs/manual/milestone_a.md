# Milestone A: try `hubdl` on your own site

Checkpoint 2's manual step. Everything here runs in a normal PowerShell window. Nothing is installed or registered.

## 1. The program

From the repository root:

```powershell
cd src\desktop
go build -o ..\..\bin\hubdl.exe ./cmd/hubdl
cd ..\..
.\bin\hubdl.exe version
```

`bin\` is ignored by git.

## 2. Start the engine in its own window

```powershell
.\bin\hubdl.exe serve
```

Leave this window open: it shows the engine's log (its port, and warnings such as `TLS NOT VERIFIED`). Ctrl+C stops it
cleanly, and unfinished downloads resume at the next start. If you skip this step, any `hubdl` command starts the
engine in the background instead. There is no `hubdl stop` yet; end that one in Task Manager (`hubdl.exe`).

The engine keeps its state in `%LOCALAPPDATA%\HubDownload` and saves files to `%USERPROFILE%\Downloads\HubDownload`
unless you pass `--folder`.

## 3. Download

The quickest way is URLs on the command line, in a second window:

```powershell
.\bin\hubdl.exe add-url https://your-site/video1.mp4 https://your-site/video2.mp4 --wait
```

For a longer list, write `list.json` (see `tests\fixtures\lists\example.json` for every field):

```json
{
  "format": "hubdownload.list",
  "version": 1,
  "defaults": { "folder": "my-site" },
  "items": [
    { "url": "https://your-site/video1.mp4" },
    { "url": "https://your-site/video2.mp4", "fileName": "second.mp4" }
  ]
}
```

```powershell
.\bin\hubdl.exe validate list.json
.\bin\hubdl.exe add list.json --parallel 3 --connections 4 --wait
```

`--wait` ends with exit code 0 when every file is done, 1 otherwise, and lists what failed.

## 4. Try the limits

```powershell
.\bin\hubdl.exe add list.json --parallel 2 --connections 4 --delay 500-2000 --rpm 60 --wait
```

Your server's access log should show at most 2 files at once, at most 4 connections per file, at least 0.5 s between
request starts, and at most 60 requests in any minute.

## 5. Look at the results

```powershell
.\bin\hubdl.exe status
.\bin\hubdl.exe status <batch-id>
.\bin\hubdl.exe report <batch-id> --csv -o report.csv
```

`report.csv` opens in Excel: one row per file, with its state, bytes, time, HTTP status, attempts, requests and steals.
`pause`, `resume`, `cancel` and `retry` take a batch id or a job id.

## Known limits at this point

- Pages that need a login: lists with cookies or `Authorization` are refused until the encrypted secret store (T16),
  and without them such a site answers 403.
- HLS and DASH (`.m3u8`, `.mpd`) fail with "HLS/DASH needs v2".
- A self-signed HTTPS test site fails by default; use `--ca-cert site.pem` or, as a last resort, `--insecure`.

## What to report back

Whether the files came down complete, roughly how fast compared with a browser, anything the server log shows that
looks wrong, and any message from `hubdl` that was unclear.
