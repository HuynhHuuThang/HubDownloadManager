# Design: how the engine starts and stays alive

> Status: **decided** · 2026-11-03 · closed spec Open Question #2 (T2)

## Question

The spec wants the relay (`hubdl native-host`, started by Chrome) to start the engine (`hubdl serve`) if it isn't
running. On Windows, Chrome may place native hosts in a **job object**. If that job has
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, every process in it, including anything the relay starts, is killed when the
job's last handle closes. So: **does a process started by the relay outlive the relay, and outlive Chrome?**

## Method

Measured with a throwaway spike during development (not kept in this repository). The test host starts a heartbeat child in two ways:

- **plain:** `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`;
- **breakaway:** the same plus `CREATE_BREAKAWAY_FROM_JOB`, which `CreateProcess` refuses with "Access is denied"
  unless the job has `JOB_OBJECT_LIMIT_BREAKAWAY_OK`.

The host and each child report the job they are in (`IsProcessInJob`, `QueryInformationJobObject`) and its limit
flags. Two checks: A, after the host exits with Chrome still open; B, after Chrome is fully closed.

## Simulation (verified 2026-11-03, no Chrome)

A small program put itself in a job with chosen flags, then ran the spike host. The job closed when the program
exited. Status 3 s later:

| Job limit flags | plain child | breakaway child |
|---|---|---|
| `KILL_ON_JOB_CLOSE \| BREAKAWAY_OK` (0x2800) | killed | **survives** |
| `KILL_ON_JOB_CLOSE` (0x2000) | killed | refused: "Access is denied" |
| none (0x0) | **survives** | refused: "Access is denied" |

This also confirms that the job-reading code reports the flags correctly. So the host's `hostJob` field in the real
Chrome reply tells us which row applies.

## Chrome result (Chrome 156, Windows 11, run by the user 2026-11-03)

- Every host start (13 in `out\host.log`, including both buttons) reported `hostJob.inJob = false`: **Chrome does
  not put native hosts in a job object.** With no job, there is nothing to kill on close.
- Both start methods worked. `breakaway` succeeds outside a job because the flag has nothing to break away from.
- **Test A** (relay exited, Chrome open): plain and breakaway children `ALIVE`, 2m17s and 2m20s after starting.
- **Test B** (Chrome fully closed): plain and breakaway children `ALIVE`, about 4m50s after starting.
- Every child also reported `in=false`.

One limit of the spike: each mode writes one heartbeat file, so with many presses `status` shows whichever child
wrote last. That doesn't change the result, because every host and every child reported no job.

## Decision

**The relay auto-starts the engine**, as the spec planned:

1. The relay calls `GET /v1/health`. If the engine isn't running, it starts `hubdl serve` with
   `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`, with stdin/stdout/stderr on NUL, never Chrome's pipes. Then it
   waits for health to pass.
2. **Defensive check**, cheap and already proven by the simulation: before starting, the relay reads its own job.
   - Not in a job, or no kill-on-close: plain start (today's Chrome).
   - Kill-on-close with breakaway allowed: add `CREATE_BREAKAWAY_FROM_JOB`.
   - Kill-on-close without breakaway: don't start. Reply with an "engine not running: run `hubdl serve`" error, which
     the extension shows.
3. `hubdl serve` is always valid to run by hand, from the CLI, a shortcut, or at login.
   (T13: the CLI starts the engine the same way. Its stderr goes to `engine.log` in the data folder rather than NUL,
   still never a caller's pipe, and its working folder is the data folder. `internal/client/start_windows.go`.)
4. Two relays may race to start the engine. The engine must allow only one instance (a lock on its data dir; the
   loser exits quietly) and publish its port and token only once it is listening. This belongs to T11/T15.

If a Chrome update changes how hosts start, rebuild a small spike like it and run it again.
