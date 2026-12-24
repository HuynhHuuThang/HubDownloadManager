# The on-page button vanishes on portrait videos

| | |
|---|---|
| Reported | 2026-12-12, at checkpoint B of the on-page button |
| Where | Media Sniffer, `lib/player_match.js` (who gets a button, spec 16.1) |
| Cause | A size rule meant for thumbnails also matched portrait videos in ordinary players |
| Fixed | 2026-12-12, commit *Keep the on-page button on narrow portrait videos* |
| Guarded by | `player_match.test.js`, and case **l** of the browser check (`/players/portrait/` on the demo site) |
| Confirmed | 2026-12-13, by the reporter on their own page |

This file follows the investigation in the order it happened: what was asked at each step, why that command, what came
back, and what it changed. Wrong turns are included. The video's address, its token and the name of the site are left
out on purpose: this repository is public, and the address holds a private key.

## 1. What was reported

On the reporter's site a video can be played from two servers.

- **Server 1:** they press play twice. At the second press the button *"shows but immediately disappears"*. Moving the
  mouse over the running video doesn't bring it back. The extension's popup does list the `.mp4`.
- **Server 2:** the button shows, and one click downloads. The file is an `.m3u8` (HLS).

They attached the frame source of server 1's player. Nothing showed an error.

### What the report already says

Three facts narrow the search before any command is run:

1. **The button did appear.** So the content script runs in that frame, finds the player, reaches the service worker, and
   the worker said yes at least once. Loading, permissions and messages are fine.
2. **The popup lists the file.** So capturing works. The fault is in the button, not in the sniffer.
3. **Hovering doesn't bring it back.** A button that has only faded comes back on hover. So either the mouse never reaches
   our script, or the button is not *allowed* any more.

The question became: **what changes about this player in the first second after it starts?**

## 2. Reading the code: what can take a button away?

**Why:** before testing anything, I wanted the complete list of ways a button can go. Guessing from memory misses some.

I read these files in full:

```text
src/extensions/media_sniffer/content/page_button.js     draws the button
src/extensions/media_sniffer/lib/button_requests.js     the worker's answers
src/extensions/media_sniffer/lib/player_match.js        the rules
```

`PlayerButton.draw()` is the only place that hides a button:

| Way to go | In the code | Comes back on hover? |
|---|---|---|
| Its time is over | `now >= shownUntil` | yes |
| The ✕ | `closed` | no, but nobody pressed it |
| The worker says no | `!allowed`, when `canHaveButton()` is false | **no** |
| The player left the page | `remove()` | no |

`canHaveButton()` says no for six reasons: no box on the page, a camera, a load error, "decoration" (too small, or a
muted loop), a `blob:` address without a playlist, or no usable address.

**What I suspected at this point**, most likely first:

- **A.** The player starts with the `.mp4`, then switches to a `blob:` address. With no playlist, the button goes.
- **B.** The player is inside two frames, and something on top keeps the mouse from reaching our script.
- **C.** The site replaces the `<video>` element while it starts.

The real cause is in the table above, but it was **not** on my list. That is why the next step was to record
everything, and not only to test A, B and C.

## 3. Reading the frame source

**Why:** to learn which player this is, and what address it plays.

I read the attached file and looked for four things: frames, scripts, media addresses, and sizes.

| Found | Meaning |
|---|---|
| The title *Blogger video player*, from `www.blogger.com/video.g` | Server 1 is Blogger's player |
| `https://youtube.googleapis.com/iframe_api` | It loads YouTube's player in **another** frame inside this one |
| No `<video>` element | The video is in that inner frame, so this file can't show what happens to it |
| Two formats, 18 and 22, both `video/mp4` with sound | Whole files, so a plain address is likely. Suspect A became weaker |
| `"width":202,"height":360` and `"width":406,"height":720` | **A portrait video.** I read past this at first; it turned out to be the key |

The frame source is the page as the server sent it. The fault happens later, while scripts run. So the next step had to
be a running player.

## 4. Reproducing it, and recording everything

**Why a test browser:** the repository already has one for its browser check
(`tests/browser/check_browser.mjs`): headless Edge with a temporary profile, a copy of the extension, and a stand-in
relay. It can look into the button's closed shadow root, and nothing it does reaches the installed HubDownload.

**Why record and not test one suspect:** A, B and C each predict a different change. A recording of all the player's
facts over time tells them apart in one run, and also shows a cause nobody thought of.

A throwaway script (kept outside the repository) did this:

1. Serve a small page with one `<iframe>` pointing at the player's address from the frame source.
2. Open it, wait, click the middle (first press), wait, click again (second press), then move the mouse over the video.
3. About every 60 ms, in every frame, write down what changed:

```js
// Run inside each frame through DevTools. One line per change.
[...document.querySelectorAll('video,audio')].map((v) => {
  const box = v.getBoundingClientRect();
  return {
    src: v.currentSrc,                     // suspect A: does the address change to blob:?
    w: box.width, h: box.height,           // the size rule
    dur: v.duration, net: v.networkState,  // loading and errors
    loop: v.loop, muted: v.muted, ctl: v.controls,  // the "muted loop" rule
    paused: v.paused,
  };
});
```

Next to it, the script read the class of our button's bar: `bar ready shown` (visible), `bar ready` (allowed, faded), or
no bar at all (not allowed).

```bash
node repro.mjs     # the player in a 900 x 500 frame; I chose that size without much thought. Output shortened:
```

```text
 8.55  --- click 1
 9.43  video box 889x500  address https://…/videoplayback  length unknown
 9.63  BUTTONS ["bar ready shown"]
10.12  video box 282x500  address https://…/videoplayback  length 412.8
14.61  BUTTONS ["bar ready"]             5 s later: the intro is over, as it should be
23.88  BUTTONS ["bar ready shown"]       the mouse moved over it: it is back
```

**The fault did not happen.** Still, this run answered most of the questions:

- The address is an ordinary `https` one and never becomes `blob:`. **Suspect A is out.**
- Hovering works, two frames deep. **Suspect B is out** for the player itself.
- It is the same `<video>` element all along. **Suspect C is out.**
- One thing did change within a second, and I hadn't expected it: **the box went from 889 to 282 px wide.**

YouTube's player makes the video's box as wide as the player. When the video's details arrive, it shrinks the box to the
picture. This picture is portrait, so it becomes narrow.

That pointed at the size rule: a video less than **200 px wide** or 112 px high is "decoration". At 282 px this one
passes. The picture is 0.56 times as wide as it is high, so in any player less than about **355 px high** the box falls
below 200 px. Ordinary embedded players are often 315 px high.

## 5. Testing the new suspect, with a control

**Why three runs:** if the size rule is the cause, then the frame's size alone must switch the fault on and off. To be
sure it is *that rule* and not something else about small players, the third run keeps the small frame and changes only
the rule's number, in the temporary copy of the extension.

```bash
W=640 H=360 node repro2.mjs              # just above the limit: the button should stay
W=560 H=315 node repro2.mjs              # below it: the button should vanish
MINW=100 W=560 H=315 node repro2.mjs     # the control: same small frame, limit 100 in place of 200
```

| Frame | Minimum width | Video box after loading | The button |
|---|---|---|---|
| 640 × 360 | 200 | 203 × 360 | stays, comes back on hover |
| 560 × 315 | 200 | **178 × 315** | **gone after 0.7 s, never back** |
| 560 × 315 | 100 | 178 × 315 | stays, comes back on hover |

The second line is the report, step by step: it shows, goes almost at once, hovering does nothing, and the popup still
lists the file. The third line proves the cause, because only that number differs.

## 6. Confirming it on the reporter's page

**Why:** 560 × 315 was my guess. The cause was proven for *a* page, not yet for *theirs*. One number settles it, so I
asked for one number:

1. Play the video on server 1, press **F12**, open **Console**.
2. In the dropdown that says **top**, choose the `youtube.googleapis.com` entry. The video is in that frame; from the top
   page the command finds nothing.
3. Run:

```js
document.querySelector('video').getBoundingClientRect().width
```

**Answer: 189.** Below 200, so it is the same fault.

## 7. The cause

```js
// before
if (player.width < 200 || player.height < 112) return true; // decoration
```

The rule was written with a landscape thumbnail in mind. Width and height swap roles in a portrait video, and the rule
didn't.

**Why it looked so odd:**

- *It showed first* because the box is as wide as the player until the video's details load.
- *Hovering did nothing* because the button was no longer allowed, and a button that isn't allowed ignores the mouse.
- *The popup was right* because it lists what was captured and has no size rule.
- *Server 2 worked* because its video box stayed large enough. Which player it uses wasn't examined.

**Why no test caught it:** the tests checked 199 × 300 and expected "decoration". They confirmed the rule as written; no
one had asked whether a portrait video should be caught by it.

## 8. The fix

```js
// after: the longer and the shorter side, not width and height
if (Math.max(width, height) < 200 || Math.min(width, height) < 112) return true;
```

**Why this one:** landscape videos keep exactly the same limits. Only upright ones change:

| Box | Before | After | |
|---|---|---|---|
| 560 × 315 | button | button | |
| 200 × 112 | button | button | |
| 160 × 90 | none | none | small preview |
| **178 × 315** | **none** | **button** | the reported video |
| 112 × 200 | none | button | the new lower limit, standing |
| 90 × 160 | none | none | small portrait preview |
| 150 × 150 | none | none | |

Simply lowering the width to 100 would also have cured the symptom, but it would have let small landscape previews in.

**How it was checked**, in this order:

```bash
# 1. The new tests first, before the fix. Both must fail, or they prove nothing. Both failed.
node --test src/extensions/media_sniffer/tests/player_match.test.js
node src/extensions/media_sniffer/tests/browser/check_players.mjs "l: a portrait"
# 2. After the fix: all 615 tests and all 15 browser checks passed.
node --test "src/extensions/media_sniffer/tests/*.test.js" "src/extensions/pagination_controller/tests/*.test.js" "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"
node src/extensions/media_sniffer/tests/browser/check_players.mjs
# 3. The run that showed the fault, again, with the fixed extension: the button stays and comes back on hover.
W=560 H=315 node repro2.mjs
```

**To see the case yourself**, without any outside site: run `python tests/demo_site/server.py` and open
<http://127.0.0.1:8765/players/portrait/>. The page narrows its video the way that player does.

## 9. Why it was hard to see, and what changes

The extension had decided "too small: 178 × 315" and told nobody. I looked for any record that would have said so:

```bash
grep -rnE "console\.(log|warn|error)" src/extensions/media_sniffer        # what does the extension write?
grep -oE "level=[A-Z]+" relay.log | sort | uniq -c                        # what does the relay write?
grep -oE 'msg="[^"]*"' relay.log | sort | uniq -c | sort -rn | head       # ... and about what?
```

| Place | What it held |
|---|---|
| The extension | Nothing about the button: the rule answered only yes or no |
| `engine.log` | 57 lines, all of them "listening on …" |
| `relay.log` | 8,823 lines; 7,517 of them repeat one message, *the engine isn't running* |

The extension now keeps a short history of its decisions, with the reason for each, and the popup can copy it as a
report (spec 16.8). For this fault it would have had these two lines (shortened), and sections 2 to 6 would not have been
needed:

```text
BUTTON: it plays a file. 560 x 315 px, length unknown.
NO BUTTON: too small, so taken for a preview (the limit is …). 178 x 315 px, 412.8 s.
```

`relay.log` now writes a repeated error once, and says when it is over.

## 10. What to take from it

- **Read what the report rules out first.** "It appeared" and "the popup lists it" removed most of the program.
- **Record, then suspect.** All three of my first suspects were wrong. The recording showed the cause because it wasn't
  limited to them.
- **A run that doesn't show the fault is still a result.** The 900 × 500 run ruled out A, B and C.
- **Change one thing.** The control run is what turned "it fits" into "it is this".
- **A test can agree with a wrong rule.** When a rule has numbers, test real cases, not only its edges.
