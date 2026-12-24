// SPDX-License-Identifier: GPL-3.0-or-later
//
// Follows the batches the on-page button just made, for a job that fails at once (spec contract 16.4): only the engine
// can tell that a stream is protected or live, and it does so after it took the batch. Pure, so node --test can drive it.
// It may keep its state in variables: the worker doesn't stop while the relay's port is open.

export const WATCH_MS = 15000;

const reasonOf = (job) => job.error || 'The download failed. HubDownload shows it under All downloads.';

export class BatchWatch {
  // jobsOf(batchId) asks the engine for a batch's jobs, for when its events may have been missed.
  constructor({ jobsOf, timers = globalThis, watchMs = WATCH_MS }) {
    Object.assign(this, { jobsOf, timers, watchMs });
    this.watched = new Map(); // batch id → {onFailure, timer}
    this.sending = 0; // batches on their way to the engine, whose ids aren't known yet
    this.early = new Map(); // batch id → reason, for failures that came while one was on its way
  }

  // follow runs send, which makes a batch and answers {batch, …}, and answers the same. When a job of that batch failed
  // before send's answer came, the answer has `failure`; when one fails within watchMs after it, onFailure(reason) is called.
  async follow(send, onFailure) {
    this.sending++;
    let result;
    let failure;
    try {
      result = await send();
      failure = this.early.get(result.batch);
    } finally {
      this.sending--;
      if (!this.sending) this.early.clear();
    }
    if (failure) return { ...result, failure };
    if (result.batch) {
      const timer = this.timers.setTimeout(() => this.watched.delete(result.batch), this.watchMs);
      this.watched.set(result.batch, { onFailure, timer });
    }
    return result;
  }

  // event takes one of the engine's events. After an overflow some are missing, so it asks.
  event(name, data) {
    if (name === 'overflow') this.recheck();
    if (name !== 'job' || data?.state !== 'failed') return;
    const watch = this.watched.get(data.batchId);
    if (!watch) {
      if (this.sending) this.early.set(data.batchId, reasonOf(data));
      return;
    }
    this.watched.delete(data.batchId);
    this.timers.clearTimeout(watch.timer);
    watch.onFailure(reasonOf(data));
  }

  // recheck asks the engine for the watched batches' jobs: an app that a click started can fail a job before its events
  // reach us again.
  async recheck() {
    await Promise.all([...this.watched.keys()].map(async (batch) => {
      for (const job of await this.jobsOf(batch).catch(() => [])) this.event('job', job);
    }));
  }
}
