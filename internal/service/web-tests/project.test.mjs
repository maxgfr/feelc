import { test } from "node:test";
import assert from "node:assert/strict";
import { openPage, settle } from "./page.mjs";

const SCRIPTS = ["shared.js", "app.js", "project.js"].map((f) => `internal/service/web/${f}`);
const source = (name) => `/v1/modules/${name}/source`;
const project = (a = "a1", b = "b1") => ({ name: "p", editable: true, modules: [{ name: "a", etag: a, blockers: 0 }, { name: "b", etag: b, blockers: 0 }] });

// A project with the modules a and b, neither of them opened yet.
async function openProject() {
  const page = openPage(...SCRIPTS);
  page.run("refreshAll = async () => {}; initProject(); 0");
  await settle();
  await page.call("/v1/project").answer({ ...project(), modules: [] });
  await page.call("/v1/project/health").answer({ status: "ok", blockers: 0 });
  page.run(`PROJECT = ${JSON.stringify(project())}; 0`);
  page.select = async (name) => { page.run(`void selectModule(${JSON.stringify(name)})`); await settle(); };
  page.save = async () => { page.run("void saveModule()"); await settle(); };
  return page;
}

test("the text of a module that answers late never lands in another one", async () => {
  const page = await openProject();
  await page.select("a");
  await page.select("b");
  const late = page.call(source("a"));
  await page.call(source("b")).answer("text of b", { etag: '"b1"' });
  await late.answer("text of a", { etag: '"a1"' });
  assert.equal(page.$("source").value, "text of b");
  await page.save();
  const put = page.call(source("b"), "PUT");
  assert.equal(put.body, "text of b");
  assert.equal(put.headers["If-Match"], '"b1"');
  assert.equal(page.calls.length, 1);
});

test("nothing can be typed or saved while a module loads", async () => {
  const page = await openProject();
  await page.select("a");
  await page.call(source("a")).answer("text of a", { etag: '"a1"' });
  assert.equal(page.$("source").readOnly, false);
  assert.equal(page.$("save-module-btn").disabled, false);
  await page.select("b");
  assert.equal(page.$("source").readOnly, true);
  assert.equal(page.$("save-module-btn").disabled, true);
  await page.save();
  assert.deepEqual(page.calls.map((c) => c.method), ["GET"]);
});

test("a module that cannot be loaded cannot be saved over", async () => {
  const page = await openProject();
  await page.select("a");
  await page.call(source("a")).answer("no", { status: 500 });
  assert.match(page.$("report").text, /"a" could not be loaded \(status 500\)/);
  await page.save();
  assert.equal(page.calls.length, 0);
});

test("a save over a newer version is refused and keeps the text, a save after a save is not", async () => {
  const page = await openProject();
  await page.select("a");
  await page.call(source("a")).answer("text of a", { etag: '"a1"' });
  page.$("source").value = "my edit";
  await page.save();
  await page.call(source("a"), "PUT").answer({ ...project("a2"), status: "ok", blockers: 0 });
  await page.call("/v1/project").answer(project("a2"));
  await page.call("/v1/project/health").answer({ status: "ok", blockers: 0 });
  await page.save();
  const second = page.call(source("a"), "PUT");
  assert.equal(second.headers["If-Match"], '"a2"');
  await second.answer({ error: "stale" }, { status: 412 });
  assert.equal(page.$("source").value, "my edit");
  assert.match(page.$("report").text, /not saved: "a" was changed since you opened it/);
});

test("another module is not opened while one is being saved", async () => {
  const page = await openProject();
  await page.select("a");
  await page.call(source("a")).answer("text of a", { etag: '"a1"' });
  await page.save();
  await page.select("b");
  assert.deepEqual(page.calls.map((c) => c.method), ["PUT"]);
  assert.equal(page.$("source").value, "text of a");
});

test("nothing can be typed while a module is being saved: it would not be in the file", async () => {
  const page = await openProject();
  await page.select("a");
  await page.call(source("a")).answer("text of a", { etag: '"a1"' });
  await page.save();
  assert.equal(page.$("source").readOnly, true);
  await page.call(source("a"), "PUT").answer({ error: "no" }, { status: 500 });
  assert.equal(page.$("source").readOnly, false);
});

test("a draft asked for one module is not put in another one", async () => {
  for (const [ask, path] of [["sendChat({ preventDefault() {} })", "/v1/project/chat"], ["ingest()", "/v1/ingest"]]) {
    const page = await openProject();
    page.$("chat-input").value = page.$("ingest-source").value = "write rules";
    await page.select("a");
    await page.call(source("a")).answer("text of a", { etag: '"a1"' });
    page.run(`void ${ask}`);
    await settle();
    await page.select("b");
    await page.call(source("b")).answer("text of b", { etag: '"b1"' });
    await page.call(path, "POST").answer({ message: "here: draft of a", rules: "draft of a" });
    assert.equal(page.$("source").value, "text of b", path);
    assert.match(page.$("thread").text, /draft of a[^]*it is for the module "a"/, path);
  }
});

test("edits that are not saved are dropped only when told so", async () => {
  const page = await openProject();
  const answer = (v) => page.run(`ASKED = 0; modalDialog = async () => { ASKED++; return "${v}"; }; 0`);
  await page.select("a");
  await page.call(source("a")).answer("text of a", { etag: '"a1"' });
  page.$("source").value = "my edit";
  answer("cancel");
  await page.select("b");
  assert.equal(page.$("source").value, "my edit");
  assert.equal(page.run("editedModule()"), "a");
  assert.equal(page.calls.length, 0);

  // Once saved, there is nothing to ask.
  await page.save();
  await page.call(source("a"), "PUT").answer({ ...project("a2"), status: "ok", blockers: 0 });
  await page.call("/v1/project").answer(project("a2"));
  await page.call("/v1/project/health").answer({ status: "ok", blockers: 0 });
  answer("cancel");
  await page.select("b");
  await page.call(source("b")).answer("text of b", { etag: '"b1"' });
  assert.equal(page.run("ASKED"), 0);

  page.$("source").value = "another edit";
  answer("ok");
  await page.select("a");
  await page.call(source("a")).answer("my edit", { etag: '"a2"' });
  assert.equal(page.$("source").value, "my edit");
});

test("a module is deleted only as it was listed", async () => {
  const page = await openProject();
  page.run('modalDialog = async () => "ok"; void deleteModule("b")');
  await settle();
  assert.equal(page.call("/v1/modules/b", "DELETE").headers["If-Match"], '"b1"');
});
