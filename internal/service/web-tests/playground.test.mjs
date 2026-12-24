import { test } from "node:test";
import assert from "node:assert/strict";
import { openPage } from "./page.mjs";

test("another example replaces edited rules only when told so", () => {
  const page = openPage("internal/service/web/shared.js", "site/playground/playground.js");
  page.window.__examples = [{ rules: "rules of a" }, { rules: "rules of b" }];
  page.run("refreshAll = async () => {}; var ASKED = 0, ANSWER = false; confirm = () => { ASKED++; return ANSWER; }; 0");
  const pick = (value) => page.run(`(() => { const sel = { value: "${value}" }; pickExample(sel); return sel.value; })()`);
  pick(0);
  assert.equal(pick(1), "1");
  assert.equal(page.$("source").value, "rules of b");
  assert.equal(page.run("ASKED"), 0);

  page.$("source").value = "my rules";
  assert.equal(pick(0), "1");
  assert.equal(page.$("source").value, "my rules");
  page.run("ANSWER = true; 0");
  assert.equal(pick(0), "0");
  assert.equal(page.$("source").value, "rules of a");
});
