// Bearer token of a server started with --auth-token. It is asked for when the server answers 401 and
// kept in this closure only: never in the URL, in browser storage or in a message.

const SENDABLE = /^[\x20-\x7e]+$/; // what an Authorization header can carry

/**
 * Wraps `fetch`. On a 401 it calls `ask(refused)` (`refused`: a token was already tried), which resolves
 * to a token or to null when the person gives up, then sends the request again. Requests refused at the
 * same time share one question. After a refusal to answer it does not ask again until the page is reloaded.
 */
export function createAuthFetch({ fetch, ask }) {
  let token = null;
  let asking = null;
  let gaveUp = false;

  async function renew() {
    let next = await ask(token !== null);
    while (next !== null && !SENDABLE.test(next)) next = await ask(true);
    token = next;
    gaveUp = next === null;
  }

  return async function authFetch(path, opts = {}) {
    for (;;) {
      const used = token;
      const res = await fetch(path, used === null ? opts : { ...opts, headers: { ...opts.headers, Authorization: `Bearer ${used}` } });
      if (res.status !== 401 || gaveUp) return res;
      if (token === used) await (asking ??= renew().finally(() => { asking = null; }));
      if (gaveUp) return res;
    }
  };
}
