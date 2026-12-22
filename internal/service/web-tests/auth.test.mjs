import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createAuthFetch } from "../web/auth.mjs";

const TOKEN = "made-up-token";

// A server that wants TOKEN, and a person who gives `answers` one after the other.
function fixture(...answers) {
  const seen = [], asked = [];
  const fetch = async (path, opts = {}) => {
    seen.push({ path, ...opts });
    await Promise.resolve();
    return { status: opts.headers?.Authorization === `Bearer ${TOKEN}` ? 200 : 401 };
  };
  const ask = async (refused) => { asked.push(refused); return answers.shift(); };
  return { seen, asked, request: createAuthFetch({ fetch, ask }) };
}

test("asks on a 401, sends the request again with the token, then keeps it", async () => {
  const f = fixture(TOKEN);
  const opts = { method: "POST", headers: { "Content-Type": "text/plain" }, body: "rules" };
  assert.equal((await f.request("/v1/verify", opts)).status, 200);
  assert.equal((await f.request("/v1/project")).status, 200);
  assert.deepEqual(f.asked, [false]);
  assert.deepEqual(f.seen[1], { path: "/v1/verify", method: "POST", body: "rules", headers: { "Content-Type": "text/plain", Authorization: `Bearer ${TOKEN}` } });
  assert.deepEqual(opts.headers, { "Content-Type": "text/plain" });
  assert.ok(f.seen.every((r) => !r.path.includes(TOKEN)));
});

test("an open server is never sent a token nor a question", async () => {
  const seen = [];
  const request = createAuthFetch({ fetch: async (path, opts) => { seen.push(opts); return { status: 200 }; }, ask: () => assert.fail("asked") });
  await request("/v1/project");
  assert.deepEqual(seen, [{}]);
});

test("requests refused together share one question", async () => {
  const f = fixture(TOKEN);
  const all = await Promise.all([f.request("/v1/project"), f.request("/v1/verify"), f.request("/v1/graph")]);
  assert.deepEqual(all.map((r) => r.status), [200, 200, 200]);
  assert.deepEqual(f.asked, [false]);
});

test("a refused token, or one a header cannot carry, is asked for again", async () => {
  const f = fixture("wrong", "jeton\u20ac", TOKEN);
  assert.equal((await f.request("/v1/project")).status, 200);
  assert.deepEqual(f.asked, [false, true, true]);
  assert.equal(f.seen.length, 3);
});

test("after giving up, the 401 is returned and nothing is asked again", async () => {
  const f = fixture(null);
  assert.equal((await f.request("/v1/project")).status, 401);
  assert.equal((await f.request("/v1/verify")).status, 401);
  assert.deepEqual(f.asked, [false]);
});

test("every request of the page goes through it", () => {
  const calls = (name) => readFileSync(new URL(`../web/${name}`, import.meta.url), "utf8").match(/\bfetch\(/g) ?? [];
  assert.equal(calls("app.js").length, 1);
  assert.equal(calls("project.js").length, 0);
  assert.equal(calls("shared.js").length, 0);
});
