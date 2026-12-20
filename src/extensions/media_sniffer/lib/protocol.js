// SPDX-License-Identifier: GPL-3.0-or-later
// The hubdl-pages protocol between the Pagination Controller and HubDownload: message shapes, validation and
// how to read a reply. The rules are in docs/design/controller_protocol.md; the rule numbers below are its.
//
// No imports and no chrome.* on purpose: HubDownload copies this file as it is, so both sides check messages the
// same way (and src/extensions/test_doubles/fake_receiver keeps a byte-identical copy).

export const PROTO = 'hubdl-pages';
export const VERSIONS = [1];

const TYPES = ['hello', 'go', 'status', 'cancel', 'progress', 'done'];
const OUTCOMES = ['ok', 'partial', 'failed', 'nothing'];
const CANCEL_REASONS = ['timeout', 'stopped', 'tab-closed'];
const STATES = ['working', 'done', 'unknown'];

const RUN_ID = /^\d{8}-\d{6}-[0-9a-f]{6}$/;
const PAGE_ID = /^p\d{1,5}$/;
const MAX_URL = 2048;
const MAX_MESSAGE = 200;
const MAX_NAME = 100;
const MAX_PAGES = 10000; // the spec's page-list cap

// A message of ours, ready to send.
export function makeMessage(type, fields = {}) {
  return { proto: PROTO, v: 1, type, ...fields };
}

// Replies. Every reply is { ok: true, … } or { ok: false, error: { code, message } }.
export const ok = (fields = {}) => ({ ok: true, ...fields });
export const refuse = (code, message = '') => ({ ok: false, error: { code, message } });

// Another extension may send other external messages: those aren't ours, and get no answer at all.
export function isOurs(message) {
  return isObject(message) && message.proto === PROTO;
}

// Checks a received message (rule 2). Fields we don't know are ignored (rule 3).
// Returns { ok: true } or { ok: false, error: { code, message } }, the second ready to send back as the reply.
export function validate(message) {
  if (!isOurs(message)) return bad('not a hubdl-pages message');
  if (!Number.isInteger(message.v)) return bad('v must be a whole number');
  if (!TYPES.includes(message.type)) return refuse('unknown_type', `unknown type ${JSON.stringify(message.type)}`);
  // hello is where the version is chosen, so its own envelope version doesn't decide anything
  if (message.type !== 'hello' && !VERSIONS.includes(message.v)) {
    return refuse('unsupported_version', `this side speaks version ${VERSIONS.join(', ')}, not ${message.v}`);
  }
  const problem = FIELDS[message.type](message);
  return problem ? bad(problem) : { ok: true };
}

// Each returns what is wrong, or nothing.
const FIELDS = {
  hello(m) {
    if (!Array.isArray(m.versions) || m.versions.length === 0 || m.versions.length > 10
      || !m.versions.every((v) => Number.isInteger(v) && v > 0)) return 'versions must list whole numbers';
    if (!isNamed(m.controller)) return 'controller must have a name and a version';
  },
  go(m) {
    const problem = pageFields(m);
    if (problem) return problem;
    if (!Number.isInteger(m.tabId) || m.tabId < 0) return 'tabId must be a whole number';
    if (!isWebUrl(m.url)) return `url must be http or https, at most ${MAX_URL} characters`;
    if (!isText(m.site, 1, 253)) return 'site must be a host name';
    const p = m.page;
    if (!isObject(p) || !Number.isInteger(p.index) || !Number.isInteger(p.total)
      || p.index < 1 || p.total < p.index || p.total > MAX_PAGES) return 'page must be { index, total }, 1 ≤ index ≤ total';
  },
  status: pageFields,
  cancel(m) {
    return pageFields(m) || (CANCEL_REASONS.includes(m.reason) ? undefined : `reason must be ${CANCEL_REASONS.join(', ')}`);
  },
  progress(m) {
    return pageFields(m) || messageField(m);
  },
  done(m) {
    return pageFields(m)
      || (OUTCOMES.includes(m.outcome) ? undefined : `outcome must be ${OUTCOMES.join(', ')}`)
      || messageField(m);
  },
};

function pageFields(m) {
  if (typeof m.runId !== 'string' || !RUN_ID.test(m.runId)) return 'runId must look like 20261110-093000-a1b2c3';
  if (typeof m.pageId !== 'string' || !PAGE_ID.test(m.pageId)) return 'pageId must look like p5';
}

function messageField(m) {
  if (m.message !== undefined && !isText(m.message, 0, MAX_MESSAGE)) return `message must be text, at most ${MAX_MESSAGE} characters`;
}

// What the other side answered, read for the message type we sent:
//   { kind: 'ok', …fields }        a valid answer
//   { kind: 'error', code, message } it refused
//   { kind: 'none' }               not a protocol reply: undefined (a listener that didn't answer, C1 check 2b),
//                                  anything without a boolean ok, or an ok reply with broken fields
export function readReply(type, reply) {
  if (!isObject(reply) || typeof reply.ok !== 'boolean') return NONE;
  if (!reply.ok) {
    const error = isObject(reply.error) ? reply.error : {};
    return {
      kind: 'error',
      code: isText(error.code, 1, 40) ? error.code : 'bad_message',
      message: isText(error.message, 0, MAX_MESSAGE) ? error.message : '',
    };
  }
  if (type === 'hello') {
    if (!VERSIONS.includes(reply.v) || !isNamed(reply.receiver)) return NONE;
    return { kind: 'ok', v: reply.v, receiver: { name: reply.receiver.name, version: reply.receiver.version } };
  }
  if (type === 'status') {
    if (!STATES.includes(reply.state)) return NONE;
    if (reply.state !== 'done') return { kind: 'ok', state: reply.state };
    if (!OUTCOMES.includes(reply.outcome) || messageField(reply)) return NONE;
    const read = { kind: 'ok', state: 'done', outcome: reply.outcome };
    if (reply.message !== undefined) read.message = reply.message;
    return read;
  }
  return { kind: 'ok' };
}

// The highest version both sides speak, or null.
export function pickVersion(theirs, ours = VERSIONS) {
  const common = ours.filter((v) => theirs.includes(v));
  return common.length ? Math.max(...common) : null;
}

// A run's id: UTC time plus 6 random hex digits, like HubDownload's job ids (20261110-093000-a1b2c3).
export function makeRunId(date = new Date(), hex = randomHex6()) {
  const two = (n) => String(n).padStart(2, '0');
  return `${date.getUTCFullYear()}${two(date.getUTCMonth() + 1)}${two(date.getUTCDate())}-`
    + `${two(date.getUTCHours())}${two(date.getUTCMinutes())}${two(date.getUTCSeconds())}-${hex}`;
}

function randomHex6() {
  const bytes = crypto.getRandomValues(new Uint8Array(3));
  return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
}

const NONE = Object.freeze({ kind: 'none' });
const bad = (message) => refuse('bad_message', message);

function isObject(value) {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isText(value, min, max) {
  return typeof value === 'string' && value.length >= min && value.length <= max;
}

function isNamed(value) {
  return isObject(value) && isText(value.name, 1, MAX_NAME) && isText(value.version, 1, MAX_NAME);
}

function isWebUrl(value) {
  if (!isText(value, 1, MAX_URL)) return false;
  try {
    const { protocol } = new URL(value);
    return protocol === 'http:' || protocol === 'https:';
  } catch {
    return false;
  }
}
