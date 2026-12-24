import { test } from "node:test";
import assert from "node:assert/strict";
import { openPage, settle } from "./page.mjs";

const EXACT = "9007199254740993"; // 2^53 + 1: a JavaScript number prints ...992
const openEditor = () => openPage("internal/service/web/shared.js", "internal/service/web/app.js");
const plain = (v) => JSON.parse(JSON.stringify(v)); // out of the realm of the page

// The simulator of a decision d, with these number inputs, waiting for the answer of its first run.
async function openSimulator(...inputs) {
  const page = openEditor();
  page.run("initSim()");
  page.$("source").value = "rules";
  page.run("void rebuildSim()");
  await settle();
  await page.call("/v1/model", "POST").answer({ decisions: [{ name: "d" }] });
  await page.call("/v1/required", "POST").answer({ inputs: inputs.map((name) => ({ name, type: "number" })) });
  return page;
}

test("the result and the raw output show the number the engine computed", async () => {
  const page = await openSimulator("x");
  await page.call("/v1/run", "POST").answer(`{"output":${EXACT},"trace":{"path":[{"decision":"d","output":[0.10000000000000000001, ${EXACT}]}]}}`);
  const shown = page.$("result").text;
  assert.match(shown, new RegExp(`rc-val">${EXACT}<`));
  assert.match(shown, new RegExp(`"output": ${EXACT}`));
  assert.match(shown, /0\.10000000000000000001/);
  assert.doesNotMatch(shown, /9007199254740992/);
  // what is sent to be explained is the same
  page.run("void explainLast()");
  await settle();
  assert.match(page.call("/v1/assist", "POST").body, new RegExp(`"output":${EXACT}`));
});

test("a value nested in another key does not replace the input of the same name", async () => {
  const page = await openSimulator("income", "age");
  await page.edit("input", `{"prior":{"income":1},"note":"\\"income\\": 2","income":${EXACT},"age":18}`);
  assert.equal(page.run("sim.input.income"), EXACT);
  page.run('onWidgetChange({ name: "age", type: "number" }, { value: "19" })');
  assert.deepEqual(page.$("input").value.match(/\d+/g), [EXACT, "19"]);
});

test("claims drafted by the model are checked with the numbers it wrote, against the rules it read", async () => {
  const page = openEditor();
  page.$("source").value = "rules one";
  page.run("void genTests()");
  await settle();
  page.$("source").value = "rules two";
  await page.call("/v1/assist", "POST").answer({ message: `[{"decision":"d","expect":${EXACT}}]` });
  const sent = page.call("/v1/check", "POST").body;
  assert.match(sent, new RegExp(`"expect":${EXACT}`));
  assert.match(sent, /"rules one"/);
});

test("the answer about an older text is dropped", async () => {
  const page = openEditor();
  const ask = async (text) => {
    page.$("source").value = text;
    page.run("void verify(); void showGraph(); void rebuildSim()");
    await settle();
    return page.calls.splice(0);
  };
  const old = await ask("old"), now = await ask("new");
  const by = (calls, path) => calls.find((c) => c.path === path);
  await by(now, "/v1/verify").answer({ blockers: 1, report: { findings: [] } });
  await by(old, "/v1/verify").answer({ blockers: 0, report: { findings: [] } });
  assert.match(page.$("report").text, /1 blocker/);
  assert.doesNotMatch(page.$("report").text, /complete and consistent/);
  await by(now, "/v1/graph").answer({ error: { message: "new" } }, { status: 422 });
  await by(old, "/v1/graph").answer({ error: { message: "old" } }, { status: 422 });
  assert.match(page.$("graph").text, /new/);
  await by(now, "/v1/model").answer({ decisions: [{ name: "n" }] });
  await by(old, "/v1/model").answer({ decisions: [{ name: "o" }] });
  assert.equal(page.run("sim.goal"), "n");
});

test("the playground reads the numbers of the engine exactly too", async () => {
  const page = openPage("internal/service/web/shared.js", "site/playground/playground.js");
  page.window.feelc = { run: () => `{"output":${EXACT}}` };
  page.run('api("/v1/run", {}).then((res) => { window.shown = fmtVal(res.data.output); })');
  await settle();
  assert.equal(page.window.shown, EXACT);
});

test("parseJSON reads what JSON.parse reads, and refuses what it refuses", () => {
  const page = openEditor();
  for (const text of ['{"a":[1,-2.5,true,null,{}],"b":"\\u00e9 \\"x\\", [1]","":{"c":[]}}', " [ ] ", '"s"', "0", '{"a":1,"a":2}']) {
    assert.deepEqual(plain(page.run(`parseJSON(${JSON.stringify(text)})`)), JSON.parse(text));
    assert.equal(page.run(`stringifyJSON(parseJSON(${JSON.stringify(text)}), 2)`), JSON.stringify(JSON.parse(text), null, 2));
    assert.equal(page.run(`stringifyJSON(parseJSON(${JSON.stringify(text)}))`), JSON.stringify(JSON.parse(text)));
  }
  for (const text of ["", "{", "[1,]", "01", "1 2"]) assert.throws(() => page.run(`parseJSON(${JSON.stringify(text)})`), { name: "SyntaxError" });
  assert.equal(page.run("stringifyJSON({ a: undefined, b: null })"), '{"b":null}');
  assert.equal(page.run('Object.keys(parseJSON(\'{"__proto__":1}\')).join()'), "__proto__");
});

test("a value of an enumeration can hold a comma", () => {
  const page = openEditor();
  assert.deepEqual(plain(page.run(`parseEnum('in {"a, b", "c",1}')`)), ["a, b", "c", "1"]);
});
