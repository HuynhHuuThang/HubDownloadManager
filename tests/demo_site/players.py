"""The demo site's /players/ pages: one case each for the extension's on-page download button.

The cases are the table in docs/spec/on_page_button.md (Success criteria 1). Each page says what should happen. The
videos are the site's members-only demo.mp4 (cookie and Referer needed), so a download proves the headers came along.
"""

import io
import math
import struct
import time
import wave

VIDEO = "/videos/demo.mp4"

STYLE = """body{font:15px system-ui;max-width:760px;margin:24px auto;padding:0 16px}
video{display:block;width:100%;max-width:640px;aspect-ratio:16/9;background:#000;margin:12px 0}
.expect{background:#eef4ff;border-left:3px solid #1d5fe0;padding:8px 12px} code{background:#eee;padding:1px 4px}"""

# A player without a library: it feeds pieces to a <video> through a blob: address, as hls.js and dash.js do.
FEED_SCRIPT = """// feedPlayer plays tracks ({pieces, type}: addresses in order, and their codec) from a blob: address, until the video
// is given something else to play.
async function feedPlayer(video, { tracks, seconds }) {
  const source = new MediaSource();
  video.src = URL.createObjectURL(source);
  await new Promise((done) => source.addEventListener('sourceopen', done, { once: true }));
  source.duration = seconds;
  const buffers = tracks.map(({ type }) => source.addSourceBuffer(type));
  const isPlaying = () => source.readyState === 'open';
  for (let i = 0; tracks.some(({ pieces }) => i < pieces.length); i++) {
    for (const [t, { pieces }] of tracks.entries()) {
      if (i >= pieces.length) continue;
      const bytes = await (await fetch(pieces[i])).arrayBuffer();
      if (!isPlaying()) return;
      const added = new Promise((done) => buffers[t].addEventListener('updateend', done, { once: true }));
      buffers[t].appendBuffer(bytes);
      await added;
      if (!isPlaying()) return;
    }
  }
  if (Number.isFinite(seconds)) source.endOfStream();
}

// playStream plays an HLS video from its master playlist: one quality, and the sound, which is apart.
async function playStream(video, master, quality = '360p') {
  const read = async (address) => (await (await fetch(address)).text()).split('\\n').map((line) => line.trim());
  const from = (base, address) => new URL(address, new URL(base, location.href)).href;
  const lines = await read(master);
  const chosen = lines.findIndex((line) => line.startsWith(`${quality}/`));
  const [picture, sound] = lines[chosen - 1].match(/CODECS="([^"]*)"/)[1].split(',');
  let seconds = 0;
  const track = async (address, type) => {
    const playlist = from(master, address);
    const entries = await read(playlist);
    const sum = entries.filter((line) => line.startsWith('#EXTINF:')).reduce((all, line) => all + parseFloat(line.slice(8)), 0);
    seconds = Math.max(seconds, sum);
    const first = entries.find((line) => line.startsWith('#EXT-X-MAP:')).match(/URI="([^"]*)"/)[1];
    return { type, pieces: [first, ...entries.filter((line) => line && !line.startsWith('#'))].map((piece) => from(playlist, piece)) };
  };
  const tracks = [
    await track(lines[chosen], `video/mp4; codecs="${picture}"`),
    await track(lines.find((line) => line.startsWith('#EXT-X-MEDIA:')).match(/URI="([^"]*)"/)[1], `audio/mp4; codecs="${sound}"`),
  ];
  return feedPlayer(video, { tracks, seconds });
}
"""

# What the stream pages play (make_streams.py): film is demo.mp4; the others look and sound different.
FILM, TWIN, SHORT, ADVERT = (f"/streams/players/{name}/master.m3u8" for name in ("film", "twin", "short", "advert"))
# The first 360p pieces of /streams/dash/, whose manifest the page doesn't load.
DASH_PIECES = ("['init-stream0', ...Array.from({ length: 15 }, (_, i) => `chunk-stream0-${String(i + 1).padStart(5, '0')}`)]"
               ".map((name) => `/streams/dash/${name}.m4s`)")


def stream(script, players='<video controls></video>'):
    """The body of a page whose players are fed by script; `video` is the first one."""
    return (f'{players}<script src="/players/feed.js"></script>'
            f"<script>const video = document.querySelector('video'); {script}</script>")


def page(title, expect, body):
    return f"""<!doctype html>
<html><head><meta charset="utf-8"><title>{title}</title><style>{STYLE}</style></head>
<body><p><a href="/players/">All player pages</a></p>
<h1>{title}</h1>
<p class="expect"><b>Expected:</b> {expect}</p>
{body}
</body></html>"""


def rows(count):
    return "".join(f"<p>Line {i} of a long page.</p>" for i in range(1, count + 1))


# path under /players/: (case in the spec, title, what should happen, the page's body)
CASES = {
    "file": ("a", "One video file", "a button; one click downloads the file.",
             f'<video controls src="{VIDEO}"></video>'),
    "moved": ("a", "A file whose address moved",
              "a button; one click downloads it, though the browser ended up at another address.",
              '<video controls src="/players/moved.mp4"></video>'),
    "decoration": ("h", "Decoration", "no button on either; the popup lists both files.",
                   f'<p>A muted background clip that loops:</p><video autoplay muted loop src="{VIDEO}?clip=background"></video>'
                   f'<p>A 160 x 90 video:</p><video controls style="width:160px;height:90px" src="{VIDEO}?clip=small"></video>'
                   '<p><button onclick="document.querySelector(\'video\').muted = false">Turn the background clip\'s sound on</button>'
                   " and it counts as a real video: it gets a button.</p>"),
    # Blogger's player does this: its video box is as wide as the player until the video's size is known.
    "portrait": ("l", "A portrait video that narrows", "a button that stays when the video narrows, a moment after it loads.",
                 '<div style="width:560px;height:315px;background:#000"><video controls style="width:560px;height:315px;'
                 "aspect-ratio:auto;object-fit:cover;margin:auto\" onloadedmetadata=\"setTimeout(() => this.style.width = '178px', 600)\""
                 f' src="{VIDEO}?clip=portrait"></video></div>'),
    "no-playlist": ("i", "A stream without a playlist", "no button.",
                    stream(f"feedPlayer(video, {{ seconds: 12, tracks: [{{ type: 'video/mp4; codecs=\"avc1.64001e\"', pieces: {DASH_PIECES}.slice(0, 4) }}] }});")),
    "stream": ("b", "A stream (HLS)",
               "a button; one click downloads the 60 s video as one .mp4 at 1080p with sound, though the page plays 360p.",
               stream(f"playStream(video, '{FILM}');")),
    "two-streams": ("c", "Two streams of different lengths",
                    "a button on each; each downloads its own: the upper one 60 s, the lower one 30 s in inverted colours.",
                    stream(f"playStream(video, '{FILM}'); playStream(document.querySelectorAll('video')[1], '{SHORT}');",
                           "<video controls></video><video controls></video>")),
    "advert": ("d", "An advert before the video",
               "8 s of colour bars play first (muted), then the video. Once the video is there, one click downloads the 60 s video.",
               stream(f"const playFilm = () => playStream(video, '{FILM}'); playStream(video, '{ADVERT}');"
                      " video.addEventListener('ended', playFilm, { once: true });",
                      "<video controls autoplay muted></video><p><button onclick=\"playFilm()\">Skip the advert</button></p>")),
    "next-video": ("e", "The next video, without a new page",
                   "after <i>Next video</i>, one click downloads the second video: 30 s in inverted colours.",
                   stream(f"playStream(video, '{FILM}');",
                          f"<video controls></video><p><button onclick=\"playStream(video, '{SHORT}')\">Next video</button></p>")),
    "twins": ("f", "Two streams of the same length",
              "a list with two lines, both <i>same length as this player</i>. Nothing downloads until you pick one; then only that one.",
              stream(f"playStream(video, '{FILM}'); playStream(document.createElement('video'), '{TWIN}');")),
    "iframe": ("g", "A player in a frame from another address", "a button inside the frame; it works as on the page with one stream.",
               '<iframe style="width:100%;height:420px;border:0" allowfullscreen></iframe><script>'
               "const other = location.hostname === 'localhost' ? '127.0.0.1' : 'localhost';"
               "document.querySelector('iframe').src = `http://${other}:${location.port}/players/frame/`;</script>"),
    "frame": ("g", "The frame of the page above", "a button; it is the player the page with the frame shows.",
              stream(f"playStream(video, '{FILM}');")),
    "protected": ("k", "A DRM-protected stream",
                  "a button, as only HubDownload can tell. A click says <i>Added</i>, and a moment later <i>Retry</i> with a \u26a0:"
                  " <i>DRM-protected stream: not downloadable</i>.",
                  stream(f"fetch('/streams/drm/manifest.mpd'); feedPlayer(video, {{ seconds: 60, tracks: [{{ type: 'video/mp4; codecs=\"avc1.64001e\"', pieces: {DASH_PIECES} }}] }});")),
    "live": ("k", "A live stream", "no button.",
             stream(f"fetch('/streams/live/index.m3u8'); feedPlayer(video, {{ seconds: Infinity, tracks: [{{ type: 'video/mp4; codecs=\"avc1.64001e\"', pieces: {DASH_PIECES} }}] }});")),
    # A player made by a web component: the page's own document.querySelector('video') doesn't find it.
    "shadow": ("shadow", "Players inside web components",
               "a button on each of the three: in an open one, in a closed one, and in one that is only built when you press <i>Build</i>.",
               '<p>Open:</p><div id="open"></div><p>Closed:</p><div id="closed"></div>'
               '<p>Late: <button onclick="build(\'late\', \'closed\')">Build</button></p><div id="late"></div><script>const videos = {};'
               "function build(id, mode) { const root = document.getElementById(id).attachShadow({ mode });"
               " root.innerHTML = '<style>video{display:block;width:640px;height:360px;background:#000}</style><video controls></video>';"
               f" videos[id] = root.querySelector('video'); videos[id].src = `{VIDEO}?in=${{id}}`; }}"
               "build('open', 'open'); build('closed', 'closed');</script>"),
    "srcdoc": ("srcdoc", "A player in a frame without an address", "a button; one click downloads the file.",
               f'<iframe style="width:100%;height:400px;border:0" srcdoc=\'<video controls style="width:640px;height:360px" src="{VIDEO}?in=srcdoc"></video>\'></iframe>'),
    "audio": ("j", "An audio bar", "a button above the right end of the bar; one click downloads the sound.",
              '<p style="margin-bottom:56px">The bar is below.</p><audio controls src="/players/tone.wav"></audio>'),
    "source": ("source", "One file, not loaded yet", "a button, though nothing has loaded; one click downloads the file.",
               f'<video controls preload="none"><source type="video/mp4" src="{VIDEO}?file=only"></video>'),
    "sources": ("sources", "Two files, not loaded yet", "a button; one click downloads the first file, the one Chrome has chosen to play.",
                f'<video controls preload="none"><source type="video/mp4" src="{VIDEO}?file=first">'
                f'<source type="video/mp4" src="{VIDEO}?file=second"></video>'),
    "far-down": ("far-down", "A video far down the page", "the button shows for 5 seconds when you first scroll to the video.",
                 f'{rows(80)}<video controls src="{VIDEO}"></video>{rows(40)}'),
    "busy": ("busy", "A page that watches every click",
             "one click downloads the file once. The video doesn't start, and the page's own layer on top changes nothing.",
             f'<div style="position:relative"><video src="{VIDEO}"></video>'
             '<div id="layer" style="position:absolute;inset:0;z-index:2147483647"></div></div>'
             '<p>Clicks the page saw on the video: <b id="seen">0</b></p><script>'
             "const video = document.querySelector('video'); document.getElementById('layer').onclick = () => {"
             " document.getElementById('seen').textContent++; video.paused ? video.play() : video.pause(); };</script>"),
    "crowd": ("crowd", "Ten videos", "a button on each video as it comes on screen, and only one under the mouse after that.",
              "".join(f'<video controls src="{VIDEO}?n={i}"></video>' for i in range(1, 11))),
    "no-players": ("no-players", "5,000 lines and no player", "nothing.", rows(5000)),
}


def index_page():
    links = "".join(f'<li><a href="/players/{name}/">{title}</a> ({case}): {expect}</li>'
                    for name, (case, title, expect, _) in CASES.items())
    return page("Players", "each page below says what the button should do there.", f"<ol>{links}</ol>")


def tone():
    """Three seconds of a 440 Hz tone, as a WAV file."""
    out = io.BytesIO()
    with wave.open(out, "wb") as file:
        file.setnchannels(1)
        file.setsampwidth(2)
        file.setframerate(8000)
        file.writeframes(b"".join(struct.pack("<h", int(8000 * math.sin(2 * math.pi * 440 * i / 8000))) for i in range(24000)))
    return out.getvalue()


def answer_for(path):
    """(status, content type, body, extra headers) for a path under /players/, or None when there is none."""
    name = path.removeprefix("/players/").removesuffix("/")
    if path == "/players/":
        return 200, "text/html; charset=utf-8", index_page().encode("utf-8"), {}
    if path == "/players/moved.mp4":
        return 302, "text/plain", b"", {"Location": VIDEO + "?moved=1"}
    if path == "/players/missing.mp4":
        time.sleep(0.8)  # long enough for the page to have settled before its video fails
        return 404, "text/plain", b"no such video", {}
    if path == "/players/tone.wav":
        return 200, "audio/wav", tone(), {}
    if path == "/players/feed.js":
        return 200, "text/javascript; charset=utf-8", FEED_SCRIPT.encode("utf-8"), {}
    if path.endswith("/") and name in CASES:
        _, title, expect, body = CASES[name]
        return 200, "text/html; charset=utf-8", page(title, expect, body).encode("utf-8"), {}
    return None
