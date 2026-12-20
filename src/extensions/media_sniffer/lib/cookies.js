// SPDX-License-Identifier: GPL-3.0-or-later
//
// The cookie provider (spec contract 2): when a download needs the browser's cookies, the engine asks through
// the relay, and this answers with what Chrome would send to that URL. Asked per download, never stored: the
// value goes straight back to the relay and is forgotten.
//
// getAll is chrome.cookies.getAll, passed in so node --test can fake it. It reads Chrome's cookie store
// through the API (HttpOnly cookies included), never Chrome's cookie database file.

// cookieHeader joins cookies as Chrome would send them: longer paths first (RFC 6265 5.4), name=value; ….
// A cookie with no name is sent as its value alone.
export function cookieHeader(cookies) {
  return [...(cookies || [])]
    .sort((a, b) => (b.path?.length ?? 0) - (a.path?.length ?? 0))
    .map(c => (c.name ? `${c.name}=${c.value}` : c.value))
    .join('; ');
}

// cookiesFor is the answer to one cookie request: {cookie} ("" when the site has none), or {cookie: "", error}
// when Chrome can't say. The error never holds a cookie value.
export async function cookiesFor(url, getAll) {
  let parsed;
  try {
    parsed = new URL(url);
  } catch {
    return { cookie: '', error: 'not a valid address' };
  }
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    return { cookie: '', error: 'not an http or https address' };
  }
  try {
    return { cookie: cookieHeader(await getAll({ url })) };
  } catch (err) {
    return { cookie: '', error: `Chrome couldn't read the cookies: ${err?.message || err}` };
  }
}
