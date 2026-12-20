// SPDX-License-Identifier: GPL-3.0-or-later
// Storage for the controller (spec contract 4): fixed key names, and one write queue.
//
// Every change is a read-modify-write of one key. Two events arriving together (a reply and a tab event) would
// otherwise both read the old value and the second write would drop the first one's change. So changes run one
// after another, like src/extensions/media_sniffer/background.js does for HubDownload.

export const KEYS = Object.freeze({
  run: 'run',               // the active run (lib/queue.js), written after every step
  history: 'history',       // run records, newest first (lib/log.js)
  sites: 'sites',           // saved templates by host (lib/log.js withSite)
  settings: 'settings',     // the user's default run settings
  connection: 'connection', // { receiverId }
});

// area: chrome.storage.local, or anything with the same get / set / remove.
export function makeStore(area) {
  let queue = Promise.resolve();
  return {
    async get(key) {
      return (await area.get(key))[key];
    },

    // change(current) → the new value. The same value writes nothing; undefined removes the key.
    // Resolves with the new value; a change that throws rejects this update only, never the ones after it.
    update(key, change) {
      const result = queue.then(async () => {
        const { [key]: current } = await area.get(key);
        const next = change(current);
        if (next === current) return next;
        if (next === undefined) await area.remove(key);
        else await area.set({ [key]: next });
        return next;
      });
      queue = result.catch(() => {});
      return result;
    },
  };
}
