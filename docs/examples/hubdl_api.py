# SPDX-License-Identifier: GPL-3.0-or-later
"""Drive the HubDownload engine from Python, with the standard library only.

    python docs/examples/hubdl_api.py https://example.com/video.mp4 [more URLs...]

It finds the running engine through api.json (start it first with `hubdl serve`, or run any hubdl command, which
starts it), adds the URLs as one batch, follows its progress until it finishes, and prints where the files went.
The token in api.json is a secret: this script sends it to the engine on 127.0.0.1 and nowhere else.
"""

import json
import os
import sys
import time
import urllib.error
import urllib.request


def engine():
    """The engine's base URL and token, from api.json in the data folder (%HUBDL_DIR% when set)."""
    folder = os.environ.get("HUBDL_DIR") or os.path.join(os.environ["LOCALAPPDATA"], "HubDownload")
    with open(os.path.join(folder, "api.json"), encoding="utf-8") as f:
        api = json.load(f)
    if not api.get("port"):
        sys.exit("The engine isn't running: start it with `hubdl serve`.")
    return f"http://127.0.0.1:{api['port']}/v1", api["token"]


def call(base, token, method, path, body=None):
    """One API call. Error statuses come back as the engine's {"error": {...}}, not as exceptions."""
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(base + path, data=data, method=method)
    request.add_header("Authorization", f"Bearer {token}")
    if data is not None:
        request.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(request, timeout=30) as reply:
            text = reply.read().decode()
    except urllib.error.HTTPError as err:
        text = err.read().decode()
    return json.loads(text) if text else None


def main(urls):
    base, token = engine()
    added = call(base, token, "POST", "/batches", {
        "name": "from Python",
        "list": {"items": [{"url": url} for url in urls]},
        "settings": {"connectionsPerFile": 4},  # anything left out comes from the engine's defaults
    })
    if "error" in added:
        for problem in added["error"].get("details") or []:
            print(f"  {problem.get('field')}: {problem.get('message')}")
        sys.exit(f"Not added: {added['error']['message']}")
    batch = added["batchId"]
    print(f"Batch {batch}: {len(added['jobIds'])} files")

    while True:
        summary = call(base, token, "GET", f"/batches/{batch}")
        counts = ", ".join(f"{n} {state}" for state, n in summary["counts"].items())
        print(f"  {counts} - {summary['received']:,} of {summary['total']:,} bytes")
        if summary["finished"]:
            break
        time.sleep(1)

    for job in call(base, token, "GET", f"/jobs?batch={batch}"):
        print(f"{job['state']:>8}  {job.get('path') or job['item']['url']}  {job.get('error', '')}")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    main(sys.argv[1:])
