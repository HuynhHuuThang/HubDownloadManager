# Spec: Open a URL list (Pagination Controller v0.3)

> Status: **approved 2026-11-22.**
> Builds on Subpage Scan v0.2 ([`subpage_scan.md`](subpage_scan.md)): a list run is the same kind of run as the
> links page's **Start** (S10), with addresses the user pastes instead of addresses from a harvest.

## Objective

The user has a list of addresses from somewhere else (a text file, a spreadsheet, another tool). They paste it,
one address per line, into a box on the run page and press **Start**: the controller opens each address on its own,
in the list's order, under the run page's rules (delay, tabs at once, load timeout, dwell, pause after fails) and,
with **Tell HubDownload** ticked, hands each page to HubDownload exactly as a page run does.

| As a user I want to… | so that… |
|---|---|
| paste 300 addresses and press Start | they open one by one for HubDownload without me opening any by hand |
| see before Start which lines will be skipped and why | a typo or a stray heading line doesn't surprise me later |
| mix addresses from several sites in one list | one run covers everything I collected |
| follow the run with the same table, log, Pause and Stop | nothing new to learn |

**Decisions (answered by the user, 2026-11-22):** run directly from the run page (not through the links page);
skip bad and repeated lines and say which; mixed sites allowed.

## Contracts

### 1. The box (run page, new section **Open a list**, between **Subpage Scan** and **Connection**)

> Since 2026-12-12 the box is the run page's **URL list** mode, and the page's one Start button starts it. With an
> empty box it says what is missing instead of being disabled.

- A text area, *One address per line*, and under it a live line: `42 addresses · 3 skipped` followed by the
  skipped lines, each with its reason: `line 5: not a web address`, `line 9: repeat of line 2`. Up to 10 are
  listed, then `and 7 more`.
- A button **Start 42 links** (disabled while the box holds no address, or a run is active). It uses the values in
  **Rules** and **Connection** as they are on the page now (like the main **Start**), and saves them as the user's
  defaults, as Start and Scan do.
- The box's text is kept in the page's own storage (`localStorage`, per browser) until the run starts, so a reload
  doesn't lose a long paste. A successful Start empties it.

### 2. Reading the list (`lib/url_list.js`, pure)

- Lines are split on `\n` (a `\r` before it is dropped). Each line is trimmed. Empty lines are ignored and not
  counted.
- A line is an address when `new URL(line)` parses it and its protocol is `http:` or `https:`. Anything else is
  skipped: *not a web address*.
- Repeats are found on the parsed address (`url.href`: so `HTTPS://A.com/x` repeats `https://a.com/x`); the first
  one stays, later ones are skipped: *repeat of line n*.
- The address opened is `url.href` (the browser's own form of what was typed). Fragments and queries are kept.
- At most **5,000** addresses in a list. More: Start is refused with *A list can hold at most 5,000 addresses (this
  one has 6,120).*

### 3. The run (`background.js`, request `startListRun`)

- `{ type: 'startListRun', text, settings }`. The background reads `text` again with `lib/url_list.js` (the page's
  count is only a preview) and refuses: a run already active (*A run is already active: stop it first.*), no
  address, over 5,000, bad settings.
- It starts a v0.1 run of kind **`list`**: pages `{ number, url, sourceLine, site }` in list order (`number` =
  position among the addresses, `sourceLine` = the line in the box, `site` = that address's host). Receiver: hello
  at the start, as a page run.
- `run.site` (the log's site filter and the run title) is the host when every address is on one site, otherwise
  `list · 3 sites`.
- **`go` carries each page's own site** (`site: page.site ?? run.site`). The message's fields don't change, only
  the value for a list run's pages; page and scan runs send what they send today.
- The run table and the log show each address followed by *· from line n*. The run title reads `… · list 2026…`.

## Boundaries

- **Always:** as v0.2; open only the addresses in the list, each once, in order.
- **Ask first:** any change to the protocol's fields or to HubDownload; reading a file from disk; saving lists.
- **Never:** follow links on the opened pages; open a skipped line; change a harvest.

## Testing

| Level | What | Where |
|---|---|---|
| Unit | `parseUrlList`: blank lines, `\r\n`, spaces, non-web lines, `ftp:`/`javascript:`, repeats by `href`, line numbers, 5,000 cap, the skipped summary line | `test/urllist.test.js` |
| Unit | `go` uses the page's site when it has one; `pageAddress` says *from line n* | `queue_receiver.test.js`, `log.test.js` |
| Wiring | `startListRun`: order, skipped lines never open, mixed-site `go`, one run at a time, refusals | `background.test.js` |
| Manual | `docs/spec/url_list_checks.md` with the demo site and the fake receiver | Chrome |

## Success Criteria

1. **Run:** pasting the demo's 12 post addresses `/pages/post/1/` … `/12/` with a blank line, a line `hello` and a
   repeat of post 2 shows `12 addresses · 2 skipped` with `line n: not a web address` and `line n: repeat of line
   2`; **Start 12 links** opens exactly those 12, in order, under the rules; with the fake receiver in mode *ok* each
   ends `done`; the run table and the log show *from line n*.
2. **Mixed sites:** a list with `http://127.0.0.1:8765/…` and `http://localhost:8765/…` addresses runs both; each
   `go` names its own site (the fake receiver's message log); the run is titled `list · 2 sites`.
3. **Refusals:** an empty box keeps the button disabled; a 5,001-address list is refused with the count; Start while
   a run or scan is active is refused.
4. **Never crawls:** the demo site's window prints exactly the listed `post` addresses, nothing else.
5. **Kept on reload:** a pasted list survives F5; it is gone after a successful Start.
6. v0.2's criteria still pass (the gate).

## Open Questions

None.
