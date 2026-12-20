# HubDownload engine API

The engine (`hubdl serve`) has a small HTTP API on this computer only. The CLI and the Chrome extension both use it,
the desktop app, and so can your own scripts. The full contract, with every detail, is spec contract 4 in
[`docs/spec/v1.md`](spec/v1.md), with v2's additions in [`docs/spec/v2.md`](spec/v2.md) contracts 9 to 14; this page
is the practical part.

## Finding the engine

Start it with `hubdl serve`, or run any `hubdl` command, which starts it when it isn't running. It then writes
`api.json` in its data folder, `%LOCALAPPDATA%\HubDownload` (or `%HUBDL_DIR%` when that is set):

```json
{"port": 65005, "token": "…64 hex characters…", "pid": 12345, "version": "2.0.0-dev"}
```

Every request goes to `http://127.0.0.1:<port>/v1` and must:

- carry `Authorization: Bearer <token>` (else `401`). Only `/health` works without it;
- use the host `127.0.0.1:<port>` or `localhost:<port>` (else `403`);
- carry **no `Origin` header** (else `403`). Browsers add one, so web pages can't use the API: only programs on this
  computer, which can read `api.json`, can.

**The token is a secret.** `api.json` is readable by your Windows user only. Anyone holding the token can add
downloads and change settings as you. Don't paste it into issues or logs.

## Routes

| Method & path | Body → reply |
|---|---|
| `GET /health` | → `{version, uptime, browserConnected, ffmpeg: {found, version}}`: ffmpeg is what stream jobs are joined with |
| `POST /batches` | `{list, settings?, name?}` → `201 {batchId, jobIds, warnings}`, or `400` with every problem |
| `GET /batches` · `GET /batches/{id}` | → a summary: `counts` per state, `received`, `total`, `finished`, `settings`, `tls` |
| `GET /batches/{id}/report` | → JSON rows; `?format=csv` for the CSV report |
| `GET /jobs?batch=&state=` · `GET /jobs/{id}` | → job records, each with its `category` (`video`, `music`, `documents`, `programs`, `compressed`, `images` or `other`: a guess from the address until the file has its name); a stream job (HLS or DASH) also has `stream` and `pieces: {done, total}`, and the state `joining`. A job that failed for want of the site's cookies (Chrome closed, or without a cookie for the site) has `openSite`: the page to open in Chrome before a retry |
| `POST /jobs/{id}/{pause\|resume\|cancel\|retry}` | → the job; the same actions on `/batches/{id}/…` |
| `POST /jobs/{id}/reveal` | → `204`: File Explorer opens on the finished file |
| `POST /jobs/{id}/open` | → `204`: the finished file opens in its program, as a double click in Explorer would (a program runs). Not for Chrome: the relay refuses it |
| `POST /jobs/{id}/trash` | → `204`: the finished file moves to the Recycle Bin and the job is forgotten. `409 not_moved` when the bin can't take it (open in a program, a USB stick, a network drive): then nothing changes. Not for Chrome either |
| `POST /jobs/{id}/open-site` | → `204`: Chrome opens the job's `openSite` page (a new tab, or Chrome starts with it); `409` when the job has none |
| `DELETE /jobs/{id}` · `DELETE /batches/{id}` | → `204`: forgotten; downloaded files are kept |
| `GET /settings` · `PUT /settings` | the download defaults; `PUT` changes only the fields it names. Two are global, never per batch: `maxBytesPerSecond` (the speed limit for everything, `0` for none) and `ffmpegPath` (`""`: look on `PATH`) |
| `GET /events` | Server-Sent Events: `browser`, `batch`, `job` (progress about twice a second; a stream job's carries `pieces`; empty `error`, `note`, `openSite` and a null `finishedAt` are sent too, so a client can lay an event over the job it has), `log` (`{added, changed, removed}`). `?client=app` marks the desktop app's stream, which alone also gets `show` (`{page}`) |
| `POST /shutdown` | → `202 {stopping: true}`, then the engine stops cleanly, like Ctrl+C on `hubdl serve` (the desktop app's **Exit**) |
| `GET /log` · `POST /log` · `DELETE /log` | the review log (spec v2 contract 11): every entry; add one or an array (a token among the headers is kept in memory only, a Cookie dropped); clear |
| `PATCH /log/{id}` · `DELETE /log/{id}` | `{fileName, folder}`, checked like a list item's; delete one. Ids are the entries' own, never a URL |
| `POST /log/import` · `POST /log/export` · `POST /log/download` | a list file in (every problem with its item); `{ids, withCredentials}` → `{count, text, recapture}`; `{ids, settings, name}` → a batch, plus `recapture`: entries whose token neither the engine nor Chrome has any more |
| `POST /ui/show` | `{page: "downloads"\|"review"\|"settings"}` → `202 {app: "connected"\|"started"}`: the desktop app's window opens on that page; the engine starts the app (from `hubdl.exe`'s folder) when none is connected, or answers `503 app_unavailable` |
| `GET /pages/settings` · `PUT /pages/settings` | the Pagination Controller's settings (spec contract 15.5): `{allowed: [extension ID…], settleS: 0-60, saved, receivers}`. `PUT` changes only `allowed` and `settleS`; `saved` says whether they were ever saved (the extension moves its 1.5.0 copy over once, when not), `receivers` are the extension IDs the relay is installed for (from the native host manifest). Kept in `pages.json` |
| `GET /pages/activity` · `POST /pages/activity` · `DELETE /pages/activity` | the receiver's recent messages, oldest first, at most 200 (`pages-activity.json`): `{at, dir: "in"\|"out", controller, type, pageId, page, text, result}`; add one or an array; clear |

`list` is a JSON list (see the README's *JSON list format*); `settings` are per-batch overrides of the defaults, by their
JSON names (`maxActiveFiles`, `connectionsPerFile`, `delayMs`, `requestsPerMinute`, `retries`, `folder`, `categoryFolders`, `cookies`,
`resolve`, …; the table is spec contract 3). Errors always look like this:

```json
{"error": {"code": "invalid_settings", "message": "maxActiveFiles: must be 1 to 64, got 99",
           "details": [{"field": "maxActiveFiles", "message": "must be 1 to 64, got 99"}]}}
```

## curl (PowerShell)

`curl.exe` comes with Windows. In PowerShell, write `curl.exe`, not `curl` (that's another command there).

```powershell
$api  = Get-Content "$env:LOCALAPPDATA\HubDownload\api.json" | ConvertFrom-Json
$base = "http://127.0.0.1:$($api.port)/v1"
$auth = "Authorization: Bearer $($api.token)"

curl.exe -s "$base/health"
curl.exe -s -H $auth "$base/batches"
curl.exe -s -H $auth "$base/settings"
```

Add a batch. JSON on PowerShell's command line needs awkward quoting, so put the body in a file:

```powershell
@'
{
  "name": "from curl",
  "list": { "items": [ { "url": "https://example.com/video.mp4", "fileName": "video.mp4" } ] },
  "settings": { "connectionsPerFile": 2 }
}
'@ | Set-Content -Encoding utf8 body.json

curl.exe -s -H $auth -H "Content-Type: application/json" --data-binary "@body.json" "$base/batches"
```

The answer is `{"batchId": "…", "jobIds": ["…"], "warnings": []}`. Then:

```powershell
$batch = "<the batchId>"
curl.exe -s -H $auth "$base/batches/$batch"                          # how it's going
curl.exe -s -H $auth "$base/jobs?batch=$batch"                       # each file
curl.exe -s -X POST -H $auth "$base/batches/$batch/pause"            # pause, resume, cancel, retry
curl.exe -s -H $auth "$base/batches/$batch/report?format=csv" -o report.csv
curl.exe -s -N -H $auth "$base/events"                               # live events; Ctrl+C to stop
```

Change a default (only the fields you send). The speed limit is one of them, in bytes per second (`hubdl limit 2`
does the same for 2 MiB/s):

```powershell
'{ "retries": 5 }' | Set-Content -Encoding utf8 change.json
curl.exe -s -X PUT -H $auth -H "Content-Type: application/json" --data-binary "@change.json" "$base/settings"

'{ "maxBytesPerSecond": 2097152 }' | Set-Content -Encoding utf8 limit.json
curl.exe -s -X PUT -H $auth -H "Content-Type: application/json" --data-binary "@limit.json" "$base/settings"
```

Whether ffmpeg is there, for streams:

```powershell
(curl.exe -s "$base/health" | ConvertFrom-Json).ffmpeg
```

The review log, and every entry of it as a list file without credentials (what `hubdl log export` does):

```powershell
curl.exe -s -H $auth "$base/log"
$ids = (curl.exe -s -H $auth "$base/log" | ConvertFrom-Json).id
@{ ids = @($ids); withCredentials = $false } | ConvertTo-Json | Set-Content -Encoding utf8 export.json
(curl.exe -s -H $auth -H "Content-Type: application/json" --data-binary "@export.json" "$base/log/export" | ConvertFrom-Json).text |
  Set-Content -Encoding utf8 my-list.json
```

Open the desktop app on its Review log page (it starts when it isn't running):

```powershell
'{ "page": "review" }' | Set-Content -Encoding utf8 show.json
curl.exe -s -H $auth -H "Content-Type: application/json" --data-binary "@show.json" "$base/ui/show"
```

## Python

[`docs/examples/hubdl_api.py`](examples/hubdl_api.py) adds URLs as one batch, follows it until it finishes, and prints
where each file went. It needs only the standard library:

```powershell
python docs\examples\hubdl_api.py https://example.com/a.mp4 https://example.com/b.mp4
```

```text
Batch 20261108-191908-233fb6: 2 files
  1 downloading, 1 probing - 0 of 1,048,576 bytes
  1 done, 1 failed - 1,048,576 of 1,048,576 bytes
    done  C:\Users\you\Downloads\HubDownload\a.mp4
  failed  https://example.com/b.mp4  probe example.com: server answered 404 Not Found
```

The heart of it, for your own scripts:

```python
import json, os, urllib.request

folder = os.environ.get("HUBDL_DIR") or os.path.join(os.environ["LOCALAPPDATA"], "HubDownload")
api = json.load(open(os.path.join(folder, "api.json"), encoding="utf-8"))
base = f"http://127.0.0.1:{api['port']}/v1"

def call(method, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=data, method=method)
    req.add_header("Authorization", f"Bearer {api['token']}")
    if data:
        req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req) as reply:  # 4xx raise HTTPError; its body is the engine's {"error": …}
        return json.loads(reply.read() or b"null")

added = call("POST", "/batches", {"list": {"items": [{"url": "https://example.com/video.mp4"}]}})
print(call("GET", f"/batches/{added['batchId']}"))
```

## Events

`GET /events` streams `text/event-stream`. Open it first, then load `GET /batches` and `GET /jobs`, and apply the
events on top:

```text
event: browser
data: {"connected":true}

event: job
data: {"id":"…","batchId":"…","state":"downloading","size":12047950,"received":3145728,"speed":2097152,"connections":4,…}
```

A new batch sends one `batch` event, not one per job: fetch its jobs with `GET /jobs?batch=<id>`. `event: overflow`
means your client fell behind: reconnect and load again.

A stream job's `job` events carry its pieces, and its state is `joining` while ffmpeg puts them together:

```text
event: job
data: {"id":"…","batchId":"…","state":"downloading","size":41943040,"received":16777216,…,"pieces":{"done":412,"total":980}}
```
