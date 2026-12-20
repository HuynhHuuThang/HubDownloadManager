# Design: Dynamic Segmentation

> Status: **approved with spec v1** · 2026-11-03 · module `download-core`
> Spec: [`docs/spec/v1.md`](../spec/v1.md) (contract 3 settings, contract 5 lifecycle, success criterion 6)

## 1. Problem

The POC splits a file into N equal parts **once**, then gives each connection one part. If one connection is slow,
the file finishes only when that connection finishes. The fast ones sit idle.

Measured in the POC on the `/uneven/` test server (4 MB, 4 connections, connection 1 is 4× slower):

| Strategy | Time |
|---|---|
| Fixed split | **1.41 s** |
| Dynamic, split floor ≥ 512 KB | 1.40 s (no gain: the remaining pieces never qualified) |
| Dynamic, floor 256 KB | 0.93 s |
| Dynamic, floor 128 KB / 64 KB | **0.70 s** |
| Dynamic, floor 32 KB | 0.63 s (more requests for a small gain) |
| Ideal (no request cost) | ≈ 0.54 s |

**Goal:** keep every connection busy until the end, using as few extra HTTP requests as possible.

## 2. Terms

| Term | Meaning |
|---|---|
| **Job** | One file being downloaded |
| **Segment** | A byte range of the file owned by at most one worker at a time. Starts as one of the N initial parts; steals create more |
| **Worker** | A goroutine holding one connection. It downloads one segment at a time |
| **`written`** | Bytes of a segment that are already on disk: `[start, written)` |
| **`next`** | The first byte not yet **claimed** by the owner. Normally equal to `written`; ahead of it only while a chunk is being written |
| **`end`** | The last byte (inclusive) that still belongs to the segment. **It can only go down**, and only through a steal |
| **Steal** | An idle worker cuts the second half off another segment's unclaimed bytes and downloads it itself |
| **Victim** | The segment being cut |
| **`splitFloor`** | The smallest piece a steal may create (default 128 KiB). Below it, a new request costs more than it saves |
| **Pending queue** | Segments that exist but have no worker (after a failed request, or after a restart) |

## 3. Chosen approach: "work stealing by halving"

1. **Start like the POC:** probe, then split into `min(connectionsPerFile, total / minPartSize)` equal segments,
   one worker each.
2. **When a worker finishes its segment,** it looks for more work, in this order:
   1. take a segment from the **pending queue**;
   2. **steal**: pick the active segment with the most unclaimed bytes. If it has at least `2 × splitFloor` left,
      cut it in half: the victim keeps the first half, and the worker takes the second half as a new segment;
   3. otherwise, **exit**. There's nothing worth taking.
3. **The victim notices on its next chunk** that its `end` moved down. It writes only the bytes up to the new `end`,
   then closes its response. The server was going to send more, so the extra bytes are thrown away.

### Why halving and not something smarter (v1)

- **Halving** needs no speed estimate and is easy to test. Every steal at least halves the largest remaining piece,
  so the number of steals stays small, roughly `N × log2(size / (N × splitFloor))`. For 1 GiB, 4 connections and
  128 KiB, that's about 4 × 11 ≈ 44 extra requests, compared with 8192 for 128 KiB pieces.
- **Later improvement (not v1):** pick the victim by **time left** (remaining bytes ÷ its speed), and cut in
  proportion to the two speeds, so a fast thief takes more than half. That's the "speed-proportional splitting"
  idea. It needs speed measurements and only changes `pickVictim` and `cutPoint`, both pure functions.

### Alternatives considered

| Option | Pros | Cons | Verdict |
|---|---|---|---|
| **Fixed split** (POC) | Simplest | A slow connection holds up the file | Kept as `dynamicSplit: false` for comparison and for picky servers |
| **Piece queue** (many fixed 1 MiB pieces, like BitTorrent or aria2) | Very simple, with no shrinking ends | One request per piece: 1 GiB = 1024 requests. Each costs a round trip **and counts against `requestsPerMinute`** | Rejected: it clashes with the rate-cap feature |
| **Work stealing by halving** | Few requests, all connections busy | Needs careful locking (section 5) | **Chosen** |
| Holding the lock while writing to disk | Easier reasoning | One slow disk write blocks every worker of that file | Rejected in favour of claim → write → commit |

## 4. Data structures (Go)

All the split and steal logic lives in **one small type with no network or disk code**, so it can be tested with plain
numbers. The download code calls it; it never calls the download code.

```go
// segment is a byte range of the file. Fields are guarded by segmenter.mu.
type segment struct {
	id      int
	start   int64 // first byte, fixed when the segment is created
	written int64 // [start, written) is on disk
	next    int64 // [start, next) is claimed by the owner; next >= written
	end     int64 // last byte that still belongs here, inclusive; only ever decreases
	state   segState // pending, active, done
}

// segmenter decides who downloads which bytes. One mutex guards everything, and it is
// never held during network I/O, disk I/O or a rate-limiter wait.
type segmenter struct {
	mu       sync.Mutex
	total    int64
	floor    int64 // splitFloor
	dynamic  bool  // dynamicSplit
	segments []*segment
	pending  []*segment
}
```

### Operations

| Method | Called by | What it does |
|---|---|---|
| `newSegmenter(total, n, floor, dynamic)` | job start | Creates n equal segments, all `pending` |
| `restore(snapshot)` | job resume | Rebuilds segments from saved `{start, written, end}`; unfinished ones become `pending` with `next = written` |
| `take() (*segment, bool)` | worker looking for work | Pending queue first, then `steal()`. Marks the result `active` |
| `steal() (*segment, bool)` | inside `take` | Picks the victim (most unclaimed bytes `end - next + 1`), checks `≥ 2 × floor`, cuts at `next + remaining/2`. The victim keeps `[next, cut-1]`; the new segment is `[cut, oldEnd]` |
| `claim(s, n) (keep int64, last bool)` | worker, per chunk | `keep = min(n, end - next + 1)`, `next += keep`; `last` is true when `next > end` |
| `commit(s, upTo)` | worker, after the disk write | `written = upTo`; if `written > end`, the segment is `done` |
| `release(s)` | worker whose request failed | `next = written` (nothing in flight), state `pending`, back on the queue |
| `progress() int64` | progress reporter | Sum of `written - start` over all segments |
| `snapshot() []savedSegment` | store, every 5 s | `{start, written, end}` per unfinished segment (**`written`, never `next`**) |

### Settled in T6 (`src/desktop/internal/download/segmenter.go`)

- `claim(s, n)` also returns the **offset** to write at, so a worker never reads `next` outside the lock.
- `take()` returns `nil` for "nothing worth taking" instead of a `(segment, bool)` pair.
- `restoreSegmenter(total, floor, dynamic, saved)` fills the gaps between saved segments with **done** segments, so
  the segments still cover the whole file and `progress()` counts bytes finished before the stop. It rejects a
  snapshot whose segments overlap, fall outside the file, or have `written` outside `[start, end+1]`.
- Added `finished()` (every segment done) and a `steals` counter for the report (section 10).
- Victim ties go to the lower segment id, so tests are deterministic.
- Measured steal counts for 1 GiB, 4 connections, 128 KiB (simulation): 3 with equal speeds, 12 with one connection
  4× slower, 13 with four different speeds. That's well under the "about 44" estimate; the test fails above 2× (88).
- Simulated `/uneven/` (one connection 4× slower): dynamic finishes in 0.32× the fixed split's time; the ideal is 0.31×.

### Settled in T7 (`src/desktop/internal/download/{multi,part}.go`)

- A `job` runs the workers; `worker` is the section 6 loop, `download` asks for a segment until it is done, and
  `fetch` is one request with claim → `WriteAt` → commit per 64 KiB chunk.
- The segmenter gained `want(s)` (the `[next, end]` to request, read under the lock), `stealCount()`, and an
  owner-only `attempts` field on each segment. A worker reads `attempts` before `release`, never after.
- **Extra rounds.** A worker can release a segment just after every other worker found nothing to take and exited.
  `job.run` then sees the file unfinished and starts another round of workers (at most 10). This is a safety net for a
  timing the tests can't force, so it has no direct test.
- The rate-limiter rules ("wait first, then steal") arrive with the limiter in T10.

## 5. Concurrency rules

These are the rules that keep the file correct. Every test in section 8 checks one of them.

1. **One mutex per job** (`segmenter.mu`). There are no other locks in this logic, so there's no lock order to get wrong.
2. **The mutex is never held** while reading from the network, writing to disk, waiting on the rate limiter, or sending
   on a channel. Critical sections are a few lines of arithmetic.
3. **Only the owner** moves `next` and `written`. **Only a steal** moves `end`, and only down.
4. **A steal never takes claimed bytes.** The cut is at `next + remaining/2`, where `remaining ≥ 2 × floor`. So the cut
   is at least `floor` bytes past `next`, and a chunk the owner has already claimed is never given away.
5. **Claim → write → commit.** The owner claims a chunk under the lock, writes it with `file.WriteAt` without the lock,
   then commits under the lock. Between claim and commit, those bytes belong to the owner only.
6. **Persist `written`, not `next`.** After a crash, a claimed-but-unwritten chunk is downloaded again. It's never
   skipped.
7. **No byte range is ever lost.** A failed request puts its segment back on the pending queue (`release`). A cut-off
   half becomes a new segment before the lock is released.
8. Concurrent `file.WriteAt` calls at different offsets are correct in Go. They're checked by tests under `-race` in CI.

### Invariants (asserted in tests after every operation)

- For every segment: `start ≤ written ≤ next ≤ end + 1`.
- The segments' ranges `[start, end]` **don't overlap** and together **cover `[0, total-1]` exactly**.
- At most one worker owns a segment.
- `progress()` never decreases and never exceeds `total`.

## 6. The worker loop

```
worker(ctx, job):
  for seg := take(); seg != nil; seg = take():
      wait for the host's rate limiter and delay        # every request counts (spec contract 3)
      if seg was given away while waiting:              # see "Steal and the rate limiter"
          continue
      resp := GET Range: bytes=seg.next-seg.end, If-Range: <validator from probe>
      check: status 206, Content-Range starts at seg.next     (200 → file changed, see section 7)
      loop:
          chunk := resp.Read(64 KiB)                      # without the lock
          keep, last := claim(seg, len(chunk))             # with the lock
          WriteAt(chunk[:keep], offset)                    # without the lock
          commit(seg, offset + keep)                       # with the lock
          if last: close resp (discard the rest); break    # the end may have moved: trimmed here
          if body ended early: release(seg) with retry/backoff; break
  exit                                                    # nothing left to take
```

### Steal and the rate limiter

A stolen range is useless until its request is sent. With a low `requestsPerMinute`, the wait can be seconds. If the
worker stole first and then waited, it would sit on bytes the victim could have downloaded in that time. So:

1. **Wait for the rate limiter first, then steal.** The cut is made with the newest numbers, right before sending.
2. If nothing is worth stealing once the token arrives, give the token back. `x/time/rate` supports this with
   `Reservation.Cancel()`. The worker then exits.
3. Retries of a released segment also go through the limiter. While a segment waits on the pending queue, other
   workers can take it.

## 7. Edge cases

| Case | Behaviour |
|---|---|
| Server doesn't support Range (probe got `200`) | One connection, no segmenter, no steals |
| File smaller than `2 × splitFloor` | Nothing can be stolen; behaves like a fixed split |
| `dynamicSplit: false` | `take()` only hands out pending segments, never steals (the POC behaviour) |
| A steal or resume request gets `200` instead of `206` | The `If-Range` validator didn't match, so the file changed on the server. Stop all workers and restart the job from 0 |
| `Content-Range` start ≠ requested start | Fail that request (the POC's protection against silent corruption) and `release` the segment |
| `Content-Range` end < requested end (a CDN capped the range) | Not an error: when the body ends, request again from `next` |
| `416 Range Not Satisfiable` | The file got smaller. Restart the job |
| `429` / `503` on a new connection | The server limits connections. Release the segment, back off, and lower that job's worker count by 1 (minimum 1) |
| Body ends early (connection dropped) | `release`, then retry with backoff. Attempts reset once a request delivered at least `splitFloor` bytes, so a flaky but working server isn't killed by the retry limit. A server that never delivers still fails after `retries` |
| Disk write fails (disk full) | Not retried. The job fails with the OS error, and the `.part` file is kept for resume |
| Pause | Cancel the context; every worker commits what it wrote and stops; save a `snapshot` |
| Resume after a restart | `restore(snapshot)`, then start up to `connectionsPerFile` workers. More segments than workers is fine: the extra ones wait on the pending queue |
| Cancel | Stop the workers and delete the `.part` file |
| HTTP/2 | Closing a body early resets only that stream; the connection stays usable. With HTTP/1.1, it closes that TCP connection; the next request opens a new one |

## 8. Settings

| Setting | Default | Notes |
|---|---|---|
| `dynamicSplit` | `true` | `false` gives the POC's fixed split (for comparing, or for servers that dislike extra requests) |
| `splitFloor` | 128 KiB | Range 32 KiB–16 MiB. Lower means more requests; the POC data puts the sweet spot at 64–128 KiB |
| read chunk | 64 KiB | Constant, not a setting |

## 9. Testing

| Level | Test | Proves |
|---|---|---|
| Unit: `segmenter` only, no network | Split, claim, commit, steal and release with hand-picked numbers, including the cut arithmetic at boundaries (odd sizes, remaining exactly `2 × floor`, 1-byte files) | Operations follow section 4 |
| Unit: simulation | A fake clock and fake connection speeds drive the segmenter: random sizes, speeds, floors, and drops. The invariants are checked after every step | Rules 1–7 hold under random orders |
| Unit: request bound | The simulation counts requests for 1 GiB, 4 connections, 128 KiB | The steal count stays in the expected range |
| Integration: `/uneven/` | Real engine against `internal/testserver` | ≥ 1.6× faster than `dynamicSplit: false`, byte-identical (spec criterion 6) |
| Integration: `/flaky/` + dynamic | Drops in the middle of stolen segments | Byte-identical; releases and retries work |
| Integration: restart | Kill the engine mid-download after several steals, then restart | Resumes from `written`; the server sends ≤ 1.1× the file size |
| Integration: rate cap + dynamic | `--rpm 30` with steals happening | Steal requests respect the cap; no stolen range sits idle waiting for a token |
| Integration: file changed | The server changes its ETag mid-download | The job restarts from 0; the final file matches the new version |
| Race detector | All of the above under `go test -race` | No unguarded shared access (CI; needs a C compiler) |

## 10. Logging and the report

- Debug log for each steal: job id, victim id, `[next, cut-1]` kept, `[cut, end]` taken. **No URLs with tokens, no headers.**
- The per-job report row gets `requests` (total HTTP requests) and `steals`. This is useful when load-testing: it
  shows how much the extra connections cost the server.
