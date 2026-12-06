import { test } from "node:test";
import assert from "node:assert/strict";
import { createConfigStore } from "../web/config-store.mjs";
const key = "feelc.llm";
const initial = { provider: "anthropic", model: "example", apiKey: "dummy-test-key" };
function fixture(canWrite = true) {
  const old = new Map([[key, JSON.stringify(initial)]]);
  let data = null;
  return {
    old,
    storage: { getItem: (k) => old.get(k) ?? null, removeItem: (k) => old.delete(k) },
    sealed: { get: async () => data, set: async (_, value) => { if (!canWrite) return false; data = value; return true; } },
  };
}
test("migrates settings only after durable sealed write", async () => {
  const f = fixture();
  const store = createConfigStore(f);
  assert.equal(await store.load(), true);
  assert.deepEqual(store.current(), initial);
  assert.equal(f.old.has(key), false);
  const reopened = createConfigStore(f);
  await reopened.load();
  assert.deepEqual(reopened.current(), initial);
});
test("failed migration leaves original intact for retry", async () => {
  const f = fixture(false);
  const store = createConfigStore(f);
  assert.equal(await store.load(), false);
  assert.deepEqual(store.current(), initial);
  assert.equal(f.old.get(key), JSON.stringify(initial));
});
test("new writes never go through plaintext storage", async () => {
  const f = fixture();
  await createConfigStore(f).save({ ...initial, apiKey: "replacement" });
  assert.equal(f.old.has(key), false);
});
