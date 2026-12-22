// The scripts of the page, run in a small stand-in for the DOM. No request is answered and no timer fires
// until the test says so: the order of the answers is chosen, never a matter of luck or of waiting.
import vm from "node:vm";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const root = new URL("../../../", import.meta.url);

class Element {
  constructor(tag) {
    Object.assign(this, { tag, id: "", className: "", value: "", textContent: "", children: [], dataset: {}, attributes: {}, listeners: {}, style: {} });
    this.classList = { add() {}, remove() {}, toggle() {}, contains: () => false };
  }
  get innerHTML() { return this.html ?? ""; }
  set innerHTML(html) { this.html = html; this.children = []; }
  get firstChild() { return this.children[0] ?? null; }
  get text() { return [this.textContent, this.innerHTML, ...this.children.map((c) => c.text)].join(""); }
  appendChild(c) { this.children.push(c); c.parent = this; return c; }
  insertBefore(c, next) { this.children.splice(this.children.indexOf(next) < 0 ? this.children.length : this.children.indexOf(next), 0, c); c.parent = this; return c; }
  remove() { this.parent?.children.splice(this.parent.children.indexOf(this), 1); }
  setAttribute(k, v) { this.attributes[k] = v; }
  getAttribute(k) { return this.attributes[k] ?? null; }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  find(ok) { return ok(this) ? this : this.children.map((c) => c.find(ok)).find(Boolean); }
  querySelector(css) { return this.find((e) => e !== this && (css === e.tag || css === `.${e.className}`)) ?? null; }
  querySelectorAll() { return []; }
}

export function openPage(...scripts) {
  const body = new Element("body"), calls = [], timers = new Map();
  const add = (parent, tag, props) => parent.appendChild(Object.assign(new Element(tag), props));
  add(body, "main", {});
  const actions = add(body, "div", { className: ".editor .actions".slice(1) });
  for (const id of ["source", "report", "graph", "trace", "goal", "input", "json-err", "sim-form", "result", "recompute", "thread", "toasts", "chat-input", "send-btn", "auto-verify", "ingest-source", "ingest-btn", "ingest-rounds", "narration", "settings", "wasm-status"]) add(body, "div", { id });
  const window = { addEventListener() {} };
  const document = {
    body,
    createElement: (tag) => new Element(tag),
    createElementNS: (_, tag) => new Element(tag),
    getElementById: (id) => body.find((e) => e.id === id) ?? null,
    querySelector: (css) => (css === ".editor .actions" ? actions : body.querySelector(css)),
  };
  let timer = 0;
  const context = vm.createContext({
    window, document, console, CSS: { escape: (s) => s }, Event: class {},
    setTimeout: (fn) => { timers.set(++timer, fn); return timer; },
    clearTimeout: (id) => timers.delete(id),
    fetch: (path, opts = {}) => new Promise((resolve) => {
      calls.push({
        path, method: opts.method ?? "GET", headers: opts.headers ?? {}, body: opts.body,
        async answer(text, { status = 200, etag = null } = {}) {
          calls.splice(calls.indexOf(this), 1);
          text = typeof text === "string" ? text : JSON.stringify(text);
          resolve({ ok: status < 400, status, text: async () => text, headers: new Map([["ETag", etag]]) });
          await settle();
        },
      });
    }),
  });
  for (const script of scripts) {
    const filename = fileURLToPath(new URL(script, root));
    vm.runInContext(readFileSync(filename, "utf8"), context, { filename, importModuleDynamically: vm.constants.USE_MAIN_CONTEXT_DEFAULT_LOADER });
  }
  const page = {
    calls, window,
    $: document.getElementById,
    run: (code) => vm.runInContext(code, context),
    call: (path, method = "GET") => {
      const found = calls.find((c) => c.path === path && c.method === method);
      if (!found) throw new Error(`no request ${method} ${path} is waiting, only: ${calls.map((c) => `${c.method} ${c.path}`).join(", ") || "none"}`);
      return found;
    },
    async tick() { for (const [id, fn] of [...timers]) { timers.delete(id); fn(); } await settle(); },
    async edit(id, value) { Object.assign(document.getElementById(id), { value }).listeners.input(); await page.tick(); },
  };
  return page;
}

// settle lets everything that can go on without an answer or a timer go on.
export async function settle() { for (let i = 0; i < 20; i++) await new Promise(setImmediate); }
