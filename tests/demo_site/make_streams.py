"""Makes the demo site's streams from demo.mp4 with ffmpeg, once (spec v2, T32).

    streams/hls/   master.m3u8: 360p, 720p and 1080p, and the audio apart (4-second MPEG-TS pieces)
    streams/dash/  manifest.mpd: the same as DASH (fMP4 pieces, SegmentTemplate with a timeline)
    streams/aes/   master.m3u8: 720p and audio, every piece AES-128 encrypted; the key is /streams/aes/key.bin
    streams/live/  index.m3u8: the 720p pieces with no #EXT-X-ENDLIST, as a live stream looks
    streams/drm/   manifest.mpd: the DASH manifest marked with ContentProtection (Widevine-style)
    streams/players/<name>/  master.m3u8 in fMP4 pieces, which a browser can play as they are, for the /players/ pages:
                   film (demo.mp4, 60 s, three qualities), twin (another video of 60 s), short (30 s) and advert (8 s)

Each quality is encoded once (H.264 + AAC), then only packaged (-c copy) three ways. The HLS and DASH
videos are the same pictures as demo.mp4, so a download can be checked against it.

Run:  python tests/demo_site/make_streams.py   (server.py runs it when streams/ or a part of it is missing)
"""

import os
import re
import secrets
import shutil
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
VIDEO = HERE / "demo.mp4"
STREAMS = HERE / "streams"
QUALITIES = [("360p", 360, "800k"), ("720p", 720, "2500k"), ("1080p", 1080, "5000k")]


# The videos of streams/players/ besides demo.mp4: ffmpeg's test picture, length in seconds, tone in Hz. Each looks and
# sounds different, so one glance at a download says which it is.
PATTERNS = {"twin": ("testsrc=size=1280x720:rate=30", 60, 660), "short": ("testsrc=size=1280x720:rate=30,negate", 30, 880),
            "advert": ("smptebars=size=1280x720:rate=30", 8, 220)}


def ffmpeg(*args, cwd=None):
    subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin", "-y", *args], check=True, cwd=cwd)


def encode(work):
    """Each quality's video, and the audio, as files of their own; a keyframe every 4 s so every
    piece starts with one."""
    for name, height, rate in QUALITIES:
        ffmpeg("-i", str(VIDEO), "-an", "-vf", f"scale=-2:{height}", "-c:v", "libx264", "-preset", "veryfast",
               "-b:v", rate, "-pix_fmt", "yuv420p", "-g", "120", "-keyint_min", "120", "-sc_threshold", "0",
               str(work / f"{name}.mp4"))
    ffmpeg("-i", str(VIDEO), "-vn", "-c:a", "aac", "-b:a", "128k", str(work / "audio.m4a"))


def inputs(work, names):
    args = []
    for n in names:
        args += ["-i", str(work / n)]
    return args


def encode_pattern(work, picture, seconds, tone):
    """A made-up video in two qualities, and its audio, as encode() makes them."""
    work.mkdir(parents=True)
    for name, height, rate in QUALITIES[:2]:
        ffmpeg("-f", "lavfi", "-i", picture, "-t", str(seconds), "-vf", f"scale=-2:{height}", "-c:v", "libx264",
               "-preset", "veryfast", "-b:v", rate, "-pix_fmt", "yuv420p", "-force_key_frames", "expr:gte(t,n_forced*4)",
               str(work / f"{name}.mp4"))
    ffmpeg("-f", "lavfi", "-i", f"sine=frequency={tone}", "-t", str(seconds), "-c:a", "aac", "-b:a", "96k", str(work / "audio.m4a"))


def hls(work, out, qualities, key_info=None, fmp4=False):
    """A master playlist over the qualities with the audio apart: out/<quality>/index.m3u8 and
    out/audio/index.m3u8, pieces seg-N.ts, or init.mp4 and seg-N.m4s."""
    out.mkdir(parents=True)
    names = [f"{q}.mp4" for q in qualities] + ["audio.m4a"]
    args = inputs(work, names)
    for i in range(len(names)):
        args += ["-map", f"{i}"]
    stream_map = " ".join(f"v:{i},agroup:aud,name:{q}" for i, q in enumerate(qualities))
    stream_map += " a:0,agroup:aud,name:audio,default:yes"
    args += ["-c", "copy", "-f", "hls", "-hls_time", "4", "-hls_playlist_type", "vod",
             "-hls_segment_filename", f"%v/seg-%d.{'m4s' if fmp4 else 'ts'}", "-master_pl_name", "master.m3u8",
             "-var_stream_map", stream_map]
    if fmp4:
        args += ["-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4"]
    if key_info:
        args += ["-hls_key_info_file", str(key_info)]
    ffmpeg(*args, "%v/index.m3u8", cwd=out)


def dash(work, out):
    out.mkdir(parents=True)
    names = [f"{q}.mp4" for q, _, _ in QUALITIES] + ["audio.m4a"]
    args = inputs(work, names)
    for i in range(len(names)):
        args += ["-map", f"{i}"]
    args += ["-c", "copy", "-f", "dash", "-seg_duration", "4", "-use_template", "1", "-use_timeline", "1",
             "-adaptation_sets", "id=0,streams=v id=1,streams=a", "manifest.mpd"]
    ffmpeg(*args, cwd=out)


def live(out):
    """The 720p pieces as a live stream would list them: no ENDLIST, no VOD type."""
    out.mkdir(parents=True)
    vod = (STREAMS / "hls" / "720p" / "index.m3u8").read_text()
    lines = []
    for line in vod.splitlines():
        if line in ("#EXT-X-ENDLIST", "#EXT-X-PLAYLIST-TYPE:VOD"):
            continue
        lines.append(f"/streams/hls/720p/{line}" if line and not line.startswith("#") else line)
    (out / "index.m3u8").write_text("\n".join(lines) + "\n")


def drm(out):
    """The DASH manifest with ContentProtection: what a Widevine-protected site serves."""
    out.mkdir(parents=True)
    mpd = (STREAMS / "dash" / "manifest.mpd").read_text()
    protection = ('<ContentProtection schemeIdUri="urn:mpeg:dash:mp4protection:2011" value="cenc"/>'
                  '<ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"/>')
    mpd, n = re.subn(r"(<AdaptationSet[^>]*>)", r"\1" + protection, mpd, count=1)
    if n != 1:
        raise RuntimeError("no AdaptationSet in the DASH manifest")
    mpd = mpd.replace("<Period", "<BaseURL>/streams/dash/</BaseURL><Period", 1)
    (out / "manifest.mpd").write_text(mpd)


def player_streams(work, out):
    """streams/players/; work has demo.mp4's qualities (encode)."""
    hls(work, out / "film", [q for q, _, _ in QUALITIES], fmp4=True)
    for name, (picture, seconds, tone) in PATTERNS.items():
        encode_pattern(work / name, picture, seconds, tone)
        hls(work / name, out / name, [q for q, _, _ in QUALITIES[:2]], fmp4=True)


def add_player_streams():
    """Makes streams/players/ alone, for a streams/ folder from before it existed."""
    tmp = HERE / "streams.tmp"
    shutil.rmtree(tmp, ignore_errors=True)
    work = tmp / "work"
    work.mkdir(parents=True)
    print("Making the streams of the /players/ pages with ffmpeg (once; about a minute)...")
    encode(work)
    player_streams(work, tmp / "players")
    shutil.rmtree(STREAMS / "players", ignore_errors=True)
    os.replace(tmp / "players", STREAMS / "players")
    shutil.rmtree(tmp)


def make():
    if not VIDEO.exists():
        raise SystemExit("demo.mp4 is missing: run server.py once first, it makes it")
    tmp = HERE / "streams.tmp"
    shutil.rmtree(tmp, ignore_errors=True)
    work = tmp / "work"
    work.mkdir(parents=True)
    print("Making the demo streams with ffmpeg (once; about a minute)...")
    encode(work)
    global STREAMS
    final, STREAMS = STREAMS, tmp  # live() and drm() read the packaged streams from here
    hls(work, tmp / "hls", [q for q, _, _ in QUALITIES])
    dash(work, tmp / "dash")
    key = work / "key.bin"
    key.write_bytes(secrets.token_bytes(16))
    key_info = work / "key_info.txt"
    key_info.write_text(f"/streams/aes/key.bin\n{key}\n")  # the key's URI (from any playlist), then its file
    hls(work, tmp / "aes", ["720p"], key_info)
    shutil.copy(key, tmp / "aes" / "key.bin")
    live(tmp / "live")
    drm(tmp / "drm")
    player_streams(work, tmp / "players")
    shutil.rmtree(work)
    STREAMS = final
    # Swap the contents, not the folder: Windows won't rename a folder something has open (a shell in it).
    final.mkdir(exist_ok=True)
    for old in final.iterdir():
        shutil.rmtree(old) if old.is_dir() else old.unlink()
    for new in tmp.iterdir():
        os.replace(new, final / new.name)
    tmp.rmdir()
    print(f"Streams in {final}")


if __name__ == "__main__":
    sys.exit(make())
