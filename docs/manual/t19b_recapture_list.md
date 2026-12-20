# Manual check: T19b, which entries need re-capture

With several logged files that lost their login token, the popup now says **which** ones, and opens each one's page
so it can be captured again. Takes about 10 minutes.

## 0. Before you start

Restart the demo site (it has a new page, `/auth/other/`): Ctrl+C on `python tests\demo_site\server.py`, then start it again.
`chrome://extensions` → HubDownload → **reload**: the version reads **0.8.1**.

## 1. Log two files that need a token

1. Popup → **Log mode** on.
2. Open <http://127.0.0.1:8765/auth/> and <http://127.0.0.1:8765/auth/other/> (each says *The server answered 200*).

**Pass:** the popup counts both (plus whatever you logged before), with no *re-capture needed*.

## 2. After a Chrome restart: the list

Close Chrome completely (no `chrome.exe` left in Task Manager), open it again, and open the popup.

**Pass:**
- The summary says **· 2 re-capture needed**, underlined.
- Click it: a box opens under the bar with a short explanation and two rows:
  - **clip.mp4**, *Token player*, with an **Open page** button;
  - **other.mp4**, *Another token player*, with an **Open page** button.

  Hovering a button shows the page's address. Clicking the underlined count again closes the box.

## 3. Open page captures it again

Click **Open page** on the *other.mp4* row.

**Pass:** `http://127.0.0.1:8765/auth/other/` opens in a new tab (the popup closes, as popups do). Open the popup
again: **1 re-capture needed**; its list has only *clip.mp4*. Do the same for *clip.mp4*: the count and the list are
gone.

## 4. Report the results
Pass/fail for steps 1 to 3.
