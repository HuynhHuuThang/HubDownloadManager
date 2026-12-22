# Design: the relay protocol (extension ⇄ `hubdl native-host`)

> Status: **built in T15** · 2026-11-06 · code: `src/desktop/internal/bridge/relay.go`
> The extension side: `src/extensions/media_sniffer/lib/relay_client.js` (T17; `provide` and the cookie replies since T18). Cookie requests added in T16; resolve requests in T18b (spec contract 8), answered by the extension since T18c, which also added `resolve-cancel`.

## The pieces

```
extension ──connectNative("com.hubdownload.relay")──► hubdl.exe chrome-extension://<id>/ --parent-window=0
          ◄── stdin/stdout: 4-byte length (native order) + UTF-8 JSON ──►   (the relay)
                                                                             │ HTTP + token, 127.0.0.1
                                                                             ▼
                                                                        hubdl serve (the engine)
```

- **Chrome starts the relay** from the host manifest that the desktop app registers at every start (`hubdl install` is the fallback). Chrome passes the
  extension's origin as the first argument and no subcommand, so `hubdl` treats a first argument starting with
  `chrome-extension://` as `native-host`.
- **One relay per port.** Each `connectNative` starts its own relay; it exits when the port closes (stdin ends).
  The engine keeps running (`engine_lifetime.md`).
- **The token never leaves the relay.** The extension sends API calls; the relay adds `Authorization`.
- **stdout carries only messages.** At start the relay keeps the real stdout for its message writer and points
  `os.Stdout` and `os.Stderr` at `relay.log`, so a stray print can't corrupt the stream.

## Messages

Every message is one JSON object with a `type`. Requests carry an `id` (a number or a string); the relay echoes
it as it came, so replies can arrive out of order.

### Extension → relay

| type | fields | what it does |
|---|---|---|
| `hello` | `id` | Finds the engine (starting it if needed) and answers with both versions |
| `api` | `id, method, path, body?` | One engine API call. `method` is `GET`, `POST`, `PUT` or `DELETE`; `path` is below `/v1` (`/batches`, `/jobs?batch=…`); `body` is any JSON value |
| `subscribe` | `id` | Starts forwarding engine events. Asking again is harmless: one stream per relay |
| `provide` | `id` | The extension can give cookies and resolve links (T16, T18b): the relay starts polling the engine for its requests. Once per relay |
| `cookie-reply` | `id, cookie, error?` | The answer to a `cookie-request`: the `Cookie` header value for its URL (`""` for none, e.g. `chrome.cookies.getAll({url})` joined as `name=value; …`), or why there is none. Nothing comes back, unless the id is unknown |
| `resolve-reply` | `id, status, media?` | The answer to a `resolve-request` (T18b). `status` is `needs-you` (sent before the final answer; the request stays open), then one of `found`, `none`, `playlist`, `stream`, `closed`, `timeout`. With `found`, `media` is `{url, contentType, size, headers}`, passed to the engine as it came. Nothing comes back, unless the id is unknown or isn't a resolve |

### Relay → extension

| type | fields | when |
|---|---|---|
| `hello` | `id, relay, engine` | `engine` is the engine's `GET /health` reply (`version`, `uptime`, `browserConnected`) |
| `reply` | `id, status, contentType, body` or `text` | An API reply, **error statuses included** (the engine's own `{error:{code,message,details}}`). JSON comes as `body` (an object or array); other text, like a CSV report, as `text` |
| `reply-part` + `reply` | `id, text` … then `id, status, contentType, parts` | A reply too big for one message (Chrome takes at most 1 MB from a host). Join the `text` of the parts in order, then parse it when `contentType` is JSON. Parts are cut between characters, at most 128 KiB each |
| `subscribed` | `id` | |
| `providing` | `id` | |
| `cookie-request` | `id, url` | The engine needs the cookies the browser would send to `url`. Answer within 10 s with `cookie-reply` and the same `id` (a string like `"c12"`) |
| `resolve-request` | `id, url, click?` | A link that isn't a media file (T18b, spec contract 8): open `url` in a background tab, find the media it plays, answer with `resolve-reply` and the same `id` (a string like `"r13"`). The engine waits up to 11 minutes; the extension gives up after 10 with `timeout`. `click: true` (T18d, the batch's `posterClick`) allows one click on a page-filling poster; it is left out otherwise |
| `resolve-cancel` | `id` | The engine stopped waiting for that resolve (T18c: its job was paused, canceled or forgotten, or the engine's 11 minutes ran out). Close its tab and send nothing more for it: a `resolve-reply` now gets `unknown_request`. Sent only for a resolve this relay forwarded and that is still open |
| `engine` | `connected, message?` | Sent once the stream is up, and again on every change. After a `connected: true` that follows a `false`, **reload** batches and jobs: events were missed |
| `event` | `event, data` | One engine event, as `GET /v1/events` sends it: `browser`, `job`, `batch`, `overflow` (spec, details settled in T12) |
| `error` | `id?, error: {code, message}` | The relay couldn't do it. No `id` when the message itself couldn't be read |

Relay error codes:

| code | meaning |
|---|---|
| `bad_message` | not a JSON object |
| `too_large` | a message over 64 MiB (the relay skips it and carries on) |
| `unknown_type` | `type` isn't one of the above |
| `bad_request` | the method or path isn't allowed (see below) |
| `engine_unavailable` | the engine couldn't be reached or started, or stopped answering. The message says why, e.g. *"start the engine yourself with `hubdl serve`"* |
| `bad_reply` | the engine's reply wasn't text |
| `unknown_request` | a `cookie-reply` or `resolve-reply` for an id this relay didn't forward, already answered, or forwarded as the other kind |

## Rules

- **Allowed paths:** `/health`, `/batches…`, `/jobs…`, `/settings`, `/log…` (T34), exactly `/ui/show` (T39, the
  popup's links to the app) and exactly `/pages/settings` and `/pages/activity` (the Pagination Controller receiver's
  settings and activity lines, spec contract 15.5) only, with an optional query. Not `/events` (use `subscribe`), not
  the rest of `/ui/`, and not `/bridge/…`, which is the relay's own channel to the engine (T16). No `.` or
  `..` parts, escaped or not; no `\`, `#` or control characters; nothing that isn't a path.
- **Starting the engine:** `hello` and `api` start it when it isn't running (as the CLI does), waiting up to 15 s.
  The event stream starts it only on its first connection. When the stream ends (the engine stopped, or an
  `overflow`), the relay retries every 2 s **without** starting it, so an engine the user stopped stays stopped
  until the extension next sends a request.
- **No answer, no resend:** when an API call gets no reply, the relay answers `engine_unavailable` and forgets
  that engine; the next request connects again. It never sends the failed call twice, since the engine may have
  acted on it (a `POST /batches` would make two batches).
- **Concurrency:** up to 8 requests run at once, so a slow report doesn't hold up the rest. Events and replies
  share one writer; each message goes out whole.
- **Cookies (T16):** after `provide`, the relay long-polls the engine's `/bridge/poll` (the only caller allowed
  there) and turns each request into a `cookie-request` or `resolve-request`; the answers go to `/bridge/reply`. A poll
  can also carry `{id, kind: "cancel"}` (no `url`) for a resolve it handed out before: that becomes `resolve-cancel`.
  (Until Settings moved into the desktop app, after 2.1.0, a `{id, kind: "settings"}` became `open-settings`; the
  relay now drops it like any kind it doesn't know.) While it polls, the
  engine counts the browser as connected (`browserConnected`, the `browser` event), and for 5 s after. Like the event
  stream, only the first connection may start the engine. Cookie values pass through in memory only.
- **Starting HubDownload (T39):** when a request needs the engine and none is running, the relay starts the desktop
  app in the tray (`hubdownload.exe --tray`, next to `hubdl.exe`), which starts the engine; without the app, or when it
  can't be started, the bare engine (`hubdl serve`), as in v1.
- **Logging:** `relay.log` in the data folder gets the start (version, extension origin), each call's method,
  path **without the query**, status, size and time, the **host** of each cookie and resolve request, each
  resolve's answer `status`, each `resolve cancel` (no address at all), and errors. **Never a body, a cookie or a media address**: lists can carry cookies,
  and found addresses are often signed.
  It starts over past 1 MiB, keeping `relay.log.old`.

## Example

```js
const port = chrome.runtime.connectNative('com.hubdownload.relay');
port.onMessage.addListener((m) => console.log(m));
port.postMessage({ id: 1, type: 'hello' });
port.postMessage({ id: 2, type: 'subscribe' });
port.postMessage({ id: 3, type: 'api', method: 'POST', path: '/batches',
                   body: { list: { items: [{ url: 'https://example.com/a.mp4' }] } } });
// ← {id:1, type:"hello", relay:"0.1.0-dev", engine:{version:"0.1.0-dev", uptime:3, browserConnected:false}}
// ← {id:2, type:"subscribed"}  ← {type:"engine", connected:true}  ← {type:"event", event:"browser", …}
// ← {id:3, type:"reply", status:201, contentType:"application/json", body:{batchId:"…", jobIds:[…], warnings:[]}}
// ← {type:"event", event:"job", data:{id:"…", state:"probing", …}} …
```
