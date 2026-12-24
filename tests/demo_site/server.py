"""A tiny members-only video site, for testing the extension in a real browser.

It behaves like a site with no download button (Lesson 4):
  * visiting the page sets a login cookie (HttpOnly, so page JavaScript can't read it)
  * the video answers 403 unless the request has that cookie AND a Referer from this site
  * it supports Range (206) and caps each connection at ~1 MB/s, so multiple
    connections make a visible difference (Lesson 6)

For resolve in browser (spec contract 8, T18c) it also has
  * /nomedia/  a page with nothing to play: the resolve tab comes forward and waits for you
  * /check/    a pretend bot check: 403 with `Cf-Mitigated: challenge` until you press its button
               (you do, not HubDownload), then the members-only video page
  * /poster/   a player page like Blogger's: one page-filling poster and no <video> until it is
               clicked (T18d's --poster-click)

For scan page and log mode (T19):
  * /preload/  a <video preload="none">: the browser fetches nothing until play, so only Scan page finds it
  * /auth/     fetches a small file with an Authorization header, which log mode keeps in memory only
  * /auth/other/  the same with another file, so two entries can need re-capture (T19b)

For streams (spec v2, T32), made from demo.mp4 by make_streams.py on the first run:
  * /hls/   an HLS master playlist: 360p, 720p and 1080p, the audio apart
  * /dash/  the same as DASH
  * /aes/   an AES-128 encrypted HLS stream (720p and audio)
  * /live/  a live playlist (no end): HubDownload refuses it
  * /drm/   a DASH manifest marked as DRM-protected: HubDownload refuses it
  Each page fetches its playlist the way a player does, so the extension lists it. The pieces are served
  at ~1 MB/s per connection like the video, so the progress is visible.

For the review page (T21):
  * /many/, /many/more/  links to 60 media files (videos, audio, playlists) for Scan page to log, some signed with
               an Expires that is fresh, within the hour, or past. Nothing is fetched: the links lead nowhere.

For the on-page download button (docs/spec/on_page_button.md), in players.py:
  * /players/  one page per case: a file, an audio bar, background clips, streams, two players, an advert first…
               Each says what the button should do there.

For the Pagination Controller (src/extensions/pagination_controller/, spec docs/spec/controller.md):
  * /pages/, /pages/page/2/ … /pages/page/12/  a listing in 12 pages with a WordPress-style pager and
               <link rel="next/prev">; /pages/page/13/ and beyond are 404. Every /pages/ request is printed, to
               check a controller run opened only its ticked pages.
  * For Subpage Scan (docs/spec/subpage_scan.md): each listing page has 6 posts (/pages/post/1/ … /72/), the same
               nav (4 links) and footer (3 links), post 7 linked again from page 3, and one link added by
               JavaScript after load (/pages/js/{n}/), which only a browser sees. Posts, JS links and the nav and
               footer pages answer 200 with a small page.
  * /pagemedia/page-<n>.mp4, /pagemedia/common.mp4  the listing's media, for HubDownload as the controller's
               receiver (docs/spec/integration.md): every page links its own file and the common one, except
               page 7, which has none. 256 KiB of made-up bytes each, no cookie needed; every request is printed.

Every request is printed with its Range and User-Agent. Chrome's player asks for open
ranges ("bytes=0-"); the native host probes with "bytes=0-0", then asks for closed slices.

Run:  python tests/demo_site/server.py      then open http://127.0.0.1:8765/
"""

import os
import re
import subprocess
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

import players

HERE = Path(__file__).resolve().parent
VIDEO = HERE / "demo.mp4"
STREAMS = HERE / "streams"
STREAM_TYPES = {".m3u8": "application/vnd.apple.mpegurl", ".mpd": "application/dash+xml", ".ts": "video/mp2t",
                ".m4s": "video/iso.segment", ".bin": "application/octet-stream"}
# The stream pages: path, title, the playlist they fetch, and what HubDownload should do with it.
STREAM_PAGES = {
    "/hls/": ("HLS: three qualities and separate audio", "/streams/hls/master.m3u8",
              "Download it from the popup: one .mp4 at 1080p with audio, as long as demo.mp4 (60 s)."),
    "/dash/": ("DASH: three qualities and separate audio", "/streams/dash/manifest.mpd",
               "Download it from the popup: one .mp4 at 1080p with audio, as long as demo.mp4 (60 s)."),
    "/aes/": ("HLS, AES-128 encrypted", "/streams/aes/master.m3u8",
              "Download it: HubDownload fetches the key like a player, decrypts each piece, and joins a 720p .mp4."),
    "/live/": ("A live stream", "/streams/live/index.m3u8",
               "HubDownload refuses it: \"live stream: v2 downloads finished videos only\"."),
    "/drm/": ("A DRM-protected stream", "/streams/drm/manifest.mpd",
              "HubDownload refuses it: \"DRM-protected stream: not downloadable\"."),
}
PORT = int(os.environ.get("DEMO_PORT", "8765"))  # another port, to run a second copy for tests
COOKIE = "demo_session=letmein"
PIECE = 64 * 1024
DELAY_PER_PIECE = PIECE / (1024 * 1024)  # ~1 MB/s per connection: slow enough to watch progress

PAGE = f"""<!doctype html>
<html><head><meta charset="utf-8"><title>Members-only video</title>
<style>body{{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}}
video{{width:100%;background:#000}} code{{background:#eee;padding:1px 4px}}</style></head>
<body>
<h1>Members-only video</h1>
<p>You're "logged in": this page just set the cookie <code>{COOKIE}</code>. There is no download button.</p>
<video controls src="/videos/demo.mp4"></video>
<p>Try opening <a href="/videos/demo.mp4" target="_blank" rel="noreferrer">the video URL directly</a>:
it has the cookie but no Referer, so the server answers 403.</p>
<p>There is also <a href="/stream/">a page that streams in pieces</a>, like an HLS player,
<a href="/nomedia/">a page with nothing to play</a>, <a href="/check/">the video behind a bot check</a>, and
<a href="/poster/">a player that waits for a click</a>.
For log mode: <a href="/preload/">a video that hasn't loaded</a> and <a href="/auth/">a file fetched with a token</a> (and <a href="/auth/other/">another</a>).</p>
<p>Streams: <a href="/hls/">HLS</a>, <a href="/dash/">DASH</a>, <a href="/aes/">AES-128 HLS</a>, and two HubDownload must refuse:
<a href="/live/">live</a> and <a href="/drm/">DRM</a>.</p>
<p>For the on-page button: <a href="/players/">the player pages</a>.</p>
</body></html>""".encode("utf-8")

NOMEDIA_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Nothing to play</title>
<style>body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}</style></head>
<body>
<h1>Nothing to play here</h1>
<p>This page has no video and no audio. A resolve tab that opens it comes to the front after 15 s and waits
for you; close the tab and the job fails with "the tab was closed".</p>
</body></html>"""

# Like a Blogger video page: nothing but a poster; the <video> is made only when someone clicks it.
POSTER_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Poster player</title>
<style>html,body{margin:0;height:100%;background:#000}
#poster{position:fixed;inset:0;display:flex;align-items:center;justify-content:center;cursor:pointer;
background:linear-gradient(135deg,#334,#112)}
#play{width:96px;height:96px;border-radius:50%;background:#fff3;display:flex;align-items:center;justify-content:center}
#play svg{width:44px;height:44px;fill:#fff;margin-left:6px}
video{position:fixed;inset:0;width:100%;height:100%}</style></head>
<body>
<div id="poster" aria-label="Play"><div id="play"><svg viewBox="0 0 10 10"><path d="M0 0L10 5L0 10z"/></svg></div></div>
<script>
document.getElementById('poster').addEventListener('click', (e) => {
  const video = document.createElement('video');
  video.src = '/videos/demo.mp4';
  video.controls = true;
  video.autoplay = true;
  e.currentTarget.replaceWith(video);
}, { once: true });
</script>
</body></html>"""

# A video the browser doesn't fetch until someone presses play: the network sniffer can't see it.
PRELOAD_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Not loaded yet</title>
<style>body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px} video{width:100%;background:#000}</style></head>
<body>
<h1>A video that hasn't loaded</h1>
<p>This <code>&lt;video preload="none"&gt;</code> fetches nothing until you press play, so the popup lists nothing.
<b>Scan page</b> finds it in the page itself. (Don't press play before scanning.)</p>
<video controls preload="none" src="/videos/demo.mp4"></video>
</body></html>"""

AUTH_TOKEN = "Bearer demo-token-123"

# Fetches a file with an Authorization header, as some players do with an API token.
def auth_page(title, file):
    return AUTH_PAGE.replace(b"Token player", title.encode()).replace(b"/auth/clip.mp4", file.encode())


AUTH_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Token player</title>
<style>body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}</style></head>
<body>
<h1>A file fetched with a token</h1>
<p id="s">Fetching <code>/auth/clip.mp4</code> with <code>Authorization: Bearer demo-token-123</code>...</p>
<script>
fetch('/auth/clip.mp4', { headers: { Authorization: 'Bearer demo-token-123' } })
  .then(r => { document.getElementById('s').textContent = 'The server answered ' + r.status + '.'; });
</script>
</body></html>"""

def many_page(part):
    """60 media links: 0 to 59 on /many/, 60 to 119 on /many/more/. The Expires values count from now."""
    now = int(time.time())
    kinds = [("video", "mp4"), ("video", "webm"), ("audio", "mp3"), ("audio", "m4a"), ("playlist", "m3u8")]
    expires = [None, now + 3 * 3600, now + 30 * 60, now - 3600]  # none, fresh, expiring, expired
    links = []
    for i in range(part * 60, part * 60 + 60):
        kind, ext = kinds[i % len(kinds)]
        exp = expires[i % len(expires)]
        query = f"?Expires={exp}&Signature=demo" if exp else ""
        host = ["cdn-a.example", "cdn-b.example", "media.example"][i % 3]
        links.append(f'<li><a href="https://{host}/{kind}/item-{i:03}.{ext}{query}">{kind} {i:03}</a></li>')
    title = "Many media links" + (" (more)" if part else "")
    return (f"""<!doctype html>
<html><head><meta charset="utf-8"><title>{title}</title>
<style>body{{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}} ul{{columns:3}}</style></head>
<body><h1>{title}</h1>
<p>60 links to media files, for <b>Scan page</b> with log mode on. They lead nowhere; nothing is fetched.</p>
<ul>{''.join(links)}</ul></body></html>""").encode("utf-8")


PAGES = 12  # the /pages/ listing's last page
NO_MEDIA_PAGE = 7  # the one listing page without media links (HubDownload reports "nothing")
PAGE_MEDIA_SIZE = 256 * 1024


def page_media(name):
    """The bytes of /pagemedia/<name>.mp4: made up, the same each time, different for each name."""
    line = f"HubDownload demo page media: {name}\n".encode("ascii")
    return (line * (PAGE_MEDIA_SIZE // len(line) + 1))[:PAGE_MEDIA_SIZE]


def page_media_names():
    return {f"page-{k}" for k in range(1, PAGES + 1) if k != NO_MEDIA_PAGE} | {"common"}

# The same on every listing page: Subpage Scan's 3-page rule removes them (spec #1: 7 removed as repeated).
NAV_LINKS = [("/", "Demo home"), ("/pages/about/", "About"), ("/pages/tag/news/", "News"), ("/pages/contact/", "Contact")]
FOOTER_LINKS = [("/pages/privacy/", "Privacy"), ("/pages/terms/", "Terms"), ("/pages/sitemap/", "Sitemap")]
SITE_NAV = " · ".join(f'<a href="{h}">{t}</a>' for h, t in NAV_LINKS)
SITE_FOOTER = " · ".join(f'<a href="{h}">{t}</a>' for h, t in FOOTER_LINKS)
EXTRA_PAGES = {h for h, _ in NAV_LINKS + FOOTER_LINKS if h != "/"}


def pages_leaf(path):
    """A post, a JavaScript-added link's page, or a nav/footer page under /pages/; None when path is none of them."""
    m = re.fullmatch(r"/pages/(post|js)/(\d{1,4})/", path)
    if m and 1 <= int(m.group(2)) <= (PAGES * 6 if m.group(1) == "post" else PAGES):
        title = f"Post {m.group(2)}" if m.group(1) == "post" else f"Page added by JavaScript on listing page {m.group(2)}"
    elif path in EXTRA_PAGES:
        title = path.strip("/").split("/")[-1].capitalize()
    else:
        return None
    return (f'<!doctype html><html><head><meta charset="utf-8"><title>{title}</title></head>'
            f'<body><h1>{title}</h1><p><a href="/pages/">Back to the listing</a></p></body></html>').encode("utf-8")


def pages_page(n):
    """Page n of the /pages/ listing: page 1 is /pages/, page n is /pages/page/n/. A pager like WordPress's:
    Previous, 1, the pages around n, an ellipsis, the last page, Next; the current page is not a link."""
    url = lambda k: "/pages/" if k == 1 else f"/pages/page/{k}/"
    head = []
    if n > 1:
        head.append(f'<link rel="prev" href="{url(n - 1)}">')
    if n < PAGES:
        head.append(f'<link rel="next" href="{url(n + 1)}">')
    shown = sorted({1, 2, 3, n - 1, n, n + 1, PAGES} & set(range(1, PAGES + 1)))
    pager, last = [], 0
    if n > 1:
        pager.append(f'<a class="prev page-numbers" href="{url(n - 1)}">« Previous</a>')
    for k in shown:
        if k - last > 1:
            pager.append('<span class="page-numbers dots">…</span>')
        pager.append(f'<span aria-current="page" class="page-numbers current">{k}</span>' if k == n
                     else f'<a class="page-numbers" href="{url(k)}">{k}</a>')
        last = k
    if n < PAGES:
        pager.append(f'<a class="next page-numbers" href="{url(n + 1)}">Next »</a>')
    posts = "".join(f'<li><a href="/pages/post/{(n - 1) * 6 + i}/">Post {(n - 1) * 6 + i}</a></li>' for i in range(1, 7))
    if n == 3:
        posts += '<li><a href="/pages/post/7/">Post 7 (again, from page 3)</a></li>'  # filed once, under page 2
    media = ('<p class="media">No media on this page.</p>' if n == NO_MEDIA_PAGE else
             f'<p class="media">Media: <a href="/pagemedia/page-{n}.mp4">page-{n}.mp4</a> · '
             '<a href="/pagemedia/common.mp4">common.mp4</a> (on every page)</p>')
    return (f"""<!doctype html>
<html><head><meta charset="utf-8"><title>Listing, page {n} of {PAGES}</title>{''.join(head)}
<style>body{{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}}
.nav-links a,.nav-links span{{margin-right:8px}} .current{{font-weight:bold}}</style></head>
<body><nav class="menu">{SITE_NAV}</nav>
<h1>Listing, page {n} of {PAGES}</h1>
<p>A paginated listing for the Pagination Controller.</p>
<ul id="posts">{posts}</ul>
{media}
<nav class="navigation pagination" aria-label="Posts pagination"><div class="nav-links">{''.join(pager)}</div></nav>
<footer>{SITE_FOOTER}</footer>
<script>
  // Added after load: Real tab mode sees it, Background mode (raw HTML) doesn't.
  addEventListener('DOMContentLoaded', () => {{
    const li = document.createElement('li');
    li.innerHTML = '<a href="/pages/js/{n}/">Loaded by JavaScript {n}</a>';
    document.getElementById('posts').append(li);
  }});
</script>
</body></html>""").encode("utf-8")


CHECK_COOKIE = "demo_check=passed"

# Looks like a site's bot check to HubDownload: a 403 with the header Cloudflare sends. A person passes it
# by pressing the button; HubDownload never presses anything.
CHECK_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Just a moment...</title>
<style>body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}
button{font:inherit;padding:8px 16px}</style></head>
<body>
<h1>Checking that you are a person</h1>
<p>A pretend bot check, for testing. Press the button to go on to the video.</p>
<form action="/check/pass" method="get"><button>I'm a person: continue</button></form>
</body></html>"""

# Fetches what an HLS player fetches: a playlist, an init segment and .ts pieces. The pieces
# aren't real video (nothing plays); the extension only looks at the requests.
STREAM_PAGE = b"""<!doctype html>
<html><head><meta charset="utf-8"><title>Streaming in pieces</title>
<style>body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}</style></head>
<body>
<h1>Streaming in pieces</h1>
<p>This page fetched <code>master.m3u8</code>, <code>init.mp4</code> and <code id="n">0</code> <code>.ts</code>
segments, as an HLS player does. HubDownload should list the playlist and none of the pieces. (The pieces here
are blank, so downloading this one fails at the join: for real streams see <a href="/hls/">/hls/</a>.)</p>
<script>
(async () => {
  await fetch('/stream/master.m3u8');
  await fetch('/stream/init.mp4');
  for (let i = 1; i <= 5; i++) {
    await fetch(`/stream/seg-${i}.ts`);
    document.getElementById('n').textContent = i;
  }
})();
</script>
</body></html>"""

PLAYLIST = b"""#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:2
#EXT-X-MAP:URI="init.mp4"
#EXTINF:2.0,
seg-1.ts
#EXTINF:2.0,
seg-2.ts
#EXTINF:2.0,
seg-3.ts
#EXTINF:2.0,
seg-4.ts
#EXTINF:2.0,
seg-5.ts
#EXT-X-ENDLIST
"""


def stream_page(title, playlist, expect):
    """A page that fetches its playlist the way a player does (only the playlist: enough for the
    extension to list it; nothing plays here)."""
    return f"""<!doctype html>
<html><head><meta charset="utf-8"><title>{title}</title>
<style>body{{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}} code{{background:#eee;padding:1px 4px}}</style></head>
<body>
<h1>{title}</h1>
<p>This page fetched <code>{playlist}</code>, as a streaming player does. Open the HubDownload popup: it lists the
playlist.</p>
<p>{expect}</p>
<script>fetch({playlist!r});</script>
</body></html>""".encode("utf-8")


def make_video():
    """A 60 s 720p test pattern with a tone (~12 MB), so the player has something real to play."""
    print("Generating demo.mp4 with ffmpeg (once)...")
    subprocess.run([
        "ffmpeg", "-loglevel", "error", "-y",
        "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30",
        "-f", "lavfi", "-i", "sine=frequency=440",
        "-t", "60", "-c:v", "libx264", "-b:v", "1500k", "-pix_fmt", "yuv420p",
        "-c:a", "aac", "-b:a", "96k",
        "-movflags", "+faststart",  # index at the front, so playback can start before the end arrives
        str(VIDEO),
    ], check=True)


class DemoSite(BaseHTTPRequestHandler):
    def do_GET(self):
        # Route on the path alone: a form with no fields still sends "?" (/check/pass?).
        path = urlsplit(self.path).path
        if path == "/":
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Set-Cookie", f"{COOKIE}; HttpOnly; Path=/; SameSite=Lax")
            self.end_headers()
            self.wfile.write(PAGE)
        elif path == "/videos/demo.mp4":
            self.serve_video()
        elif path == "/stream/":
            self.serve_bytes("text/html; charset=utf-8", STREAM_PAGE)
        elif path in STREAM_PAGES:
            self.serve_bytes("text/html; charset=utf-8", stream_page(*STREAM_PAGES[path]))
        elif path.startswith("/streams/"):
            self.serve_stream_file(path)
        elif path == "/nomedia/":
            self.serve_bytes("text/html; charset=utf-8", NOMEDIA_PAGE)
        elif path == "/poster/":
            self.send_response(200)  # logs in, like the members-only page
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Set-Cookie", f"{COOKIE}; HttpOnly; Path=/; SameSite=Lax")
            self.send_header("Content-Length", str(len(POSTER_PAGE)))
            self.end_headers()
            self.wfile.write(POSTER_PAGE)
        elif path == "/check/":
            self.serve_check()
        elif path in ("/many/", "/many/more/"):
            self.serve_bytes("text/html; charset=utf-8", many_page(1 if path == "/many/more/" else 0))
        elif path.startswith("/pages/"):
            # Every /pages/ request is printed, so a run can be checked against its ticked list (controller spec #8, #11).
            n = 1 if path == "/pages/" else int(path.split("/")[3]) if re.fullmatch(r"/pages/page/\d{1,4}/", path) else 0
            found = path == "/pages/" or 2 <= n <= PAGES
            leaf = None if found else pages_leaf(path)
            kind = "page" if found else "post" if leaf else "page"
            status = "200" if found or leaf else "404"
            print(f"  {status}  {kind}  {self.headers.get('Host', '-')}{path}  {time.strftime('%H:%M:%S')}", flush=True)
            if found:
                self.serve_bytes("text/html; charset=utf-8", pages_page(n))
            elif leaf:
                self.serve_bytes("text/html; charset=utf-8", leaf)
            else:
                self.send_error(404)
        elif path.startswith("/pagemedia/"):
            name = path[len("/pagemedia/"):].removesuffix(".mp4") if path.endswith(".mp4") else ""
            found = name in page_media_names()
            print(f"  {'200' if found else '404'}  pagemedia  {path}  {time.strftime('%H:%M:%S')}", flush=True)
            if found:
                self.serve_bytes("video/mp4", page_media(name))
            else:
                self.send_error(404)
        elif path.startswith("/players/"):
            self.serve_players(path)
        elif path == "/preload/":
            self.serve_bytes("text/html; charset=utf-8", PRELOAD_PAGE)
        elif path == "/auth/":
            self.serve_bytes("text/html; charset=utf-8", AUTH_PAGE)
        elif path == "/auth/other/":
            self.serve_bytes("text/html; charset=utf-8", auth_page("Another token player", "/auth/other.mp4"))
        elif path in ("/auth/clip.mp4", "/auth/other.mp4"):
            if self.headers.get("Authorization", "") != AUTH_TOKEN:
                print(f"  401  {path} without the token")
                self.send_response(401)
                self.end_headers()
                return
            self.serve_bytes("video/mp4", bytes(64 * 1024))
        elif path == "/check/pass":
            self.send_response(302)
            self.send_header("Set-Cookie", f"{CHECK_COOKIE}; HttpOnly; Path=/; SameSite=Lax")
            self.send_header("Location", "/check/")
            self.end_headers()
        elif path == "/stream/master.m3u8":
            self.serve_bytes("application/vnd.apple.mpegurl", PLAYLIST)
        elif path == "/stream/init.mp4":
            self.serve_bytes("video/mp4", bytes(1024))
        elif re.fullmatch(r"/stream/seg-\d+\.ts", path):
            self.serve_bytes("video/mp2t", bytes(188 * 100))
        else:
            self.send_error(404)

    def serve_players(self, path):
        answer = players.answer_for(path)
        if answer is None:
            self.send_error(404)
            return
        status, content_type, body, headers = answer
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        if content_type.startswith("text/html"):  # the pages log in, like the members-only page
            self.send_header("Set-Cookie", f"{COOKIE}; HttpOnly; Path=/; SameSite=Lax")
        for name, value in headers.items():
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(body)

    def serve_check(self):
        if CHECK_COOKIE not in self.headers.get("Cookie", ""):
            print("  403  bot check (Cf-Mitigated: challenge)")
            self.send_response(403)
            self.send_header("Cf-Mitigated", "challenge")
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(CHECK_PAGE)))
            self.end_headers()
            self.wfile.write(CHECK_PAGE)
            return
        self.send_response(200)  # passed: the members-only page, which logs in too
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Set-Cookie", f"{COOKIE}; HttpOnly; Path=/; SameSite=Lax")
        self.send_header("Content-Length", str(len(PAGE)))
        self.end_headers()
        self.wfile.write(PAGE)

    def serve_stream_file(self, path):
        """A playlist, manifest, piece or key from streams/, the pieces at ~1 MB/s per connection."""
        file = (STREAMS / path[len("/streams/"):]).resolve()
        if not file.is_relative_to(STREAMS.resolve()) or not file.is_file():
            self.send_error(404)
            return
        body = file.read_bytes()
        self.send_response(200)
        self.send_header("Content-Type", STREAM_TYPES.get(file.suffix, "video/mp4"))
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        print(f"  200  {path}")
        try:
            for i in range(0, len(body), PIECE):
                self.wfile.write(body[i:i + PIECE])
                if file.suffix in (".ts", ".m4s"):
                    time.sleep(DELAY_PER_PIECE)
        except (ConnectionResetError, ConnectionAbortedError, BrokenPipeError):
            pass

    def serve_bytes(self, content_type, body):
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def serve_video(self):
        has_cookie = COOKIE in self.headers.get("Cookie", "")
        referer = self.headers.get("Referer", "")
        has_referer = referer.startswith((f"http://127.0.0.1:{PORT}/", f"http://localhost:{PORT}/"))
        # The host copies Chrome's User-Agent, so this label can't tell them apart; the Range shape can.
        agent = self.headers.get("User-Agent", "-")
        who = "UA: Chrome" if "Chrome/" in agent else f"UA: {agent[:25]}"

        if not (has_cookie and has_referer):
            print(f"  403  cookie={'ok' if has_cookie else 'MISSING'}  referer={'ok' if has_referer else 'MISSING'}  [{who}]")
            self.send_response(403)
            self.end_headers()
            return

        size = VIDEO.stat().st_size
        start, end = 0, size - 1
        wanted = re.fullmatch(r"bytes=(\d+)-(\d*)", self.headers.get("Range", ""))
        if wanted:
            start = int(wanted.group(1))
            end = min(int(wanted.group(2) or end), end)
            self.send_response(206)
            self.send_header("Content-Range", f"bytes {start}-{end}/{size}")
        else:
            self.send_response(200)
        self.send_header("Content-Type", "video/mp4")
        self.send_header("Content-Length", str(end - start + 1))
        self.send_header("Accept-Ranges", "bytes")
        self.end_headers()
        print(f"  {'206' if wanted else '200'}  Range={self.headers.get('Range', '-'):<24} [{who}]")

        try:
            with open(VIDEO, "rb") as video:
                video.seek(start)
                remaining = end - start + 1
                while remaining > 0:
                    piece = video.read(min(PIECE, remaining))
                    self.wfile.write(piece)
                    remaining -= len(piece)
                    time.sleep(DELAY_PER_PIECE)
        except (ConnectionResetError, ConnectionAbortedError, BrokenPipeError):
            pass  # browsers often cancel a request and send a new Range; that's normal

    def log_message(self, *args):
        pass  # we print our own, shorter lines


def main():
    if not VIDEO.exists():
        make_video()
    if not (STREAMS / "hls" / "master.m3u8").exists():
        import make_streams
        make_streams.make()
    elif not (STREAMS / "players" / "advert" / "master.m3u8").exists():  # a streams/ folder from before they were added
        import make_streams
        make_streams.add_player_streams()
    print(f"demo.mp4: {VIDEO.stat().st_size / 1024 / 1024:.1f} MB")
    server = ThreadingHTTPServer(("127.0.0.1", PORT), DemoSite)
    print(f"Open http://127.0.0.1:{PORT}/   (Ctrl+C to stop)")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    sys.exit(main())
