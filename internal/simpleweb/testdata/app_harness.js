"use strict";
const fs = require("fs");
const vm = require("vm");

const appPath = process.argv[2];
if (!appPath) {
  console.error("usage: node harness.js <app.js>");
  process.exit(2);
}
const appJS = fs.readFileSync(appPath, "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add(...names) { names.forEach((n) => set.add(n)); },
    remove(...names) { names.forEach((n) => set.delete(n)); },
    contains(name) { return set.has(name); },
    toggle(name, force) {
      if (force === undefined) force = !set.has(name);
      if (force) set.add(name); else set.delete(name);
      return force;
    }
  };
}

function makeElement(tag, id, doc) {
  const listeners = Object.create(null);
  const attrs = Object.create(null);
  const node = {
    nodeType: 1,
    tagName: String(tag || "div").toUpperCase(),
    id: id || "",
    className: "",
    textContent: "",
    value: "",
    hidden: false,
    disabled: false,
    children: [],
    style: {},
    attributes: attrs,
    scrollHeight: 0,
    scrollTop: 0,
    clientHeight: 0,
    selectionStart: 0,
    selectionEnd: 0,
    classList: makeClassList(),
    appendChild(child) {
      if (child && child.parentNode) {
        const i = this.children.indexOf(child);
        if (i >= 0) this.children.splice(i, 1);
      }
      this.children.push(child);
      if (child) child.parentNode = this;
      return child;
    },
    replaceChildren(...nodes) {
      this.children.forEach((c) => { if (c) c.parentNode = null; });
      this.children = [];
      nodes.forEach((n) => this.appendChild(n));
    },
    setAttribute(name, value) { attrs[name] = String(value); },
    getAttribute(name) {
      return Object.prototype.hasOwnProperty.call(attrs, name) ? attrs[name] : null;
    },
    removeAttribute(name) { delete attrs[name]; },
    addEventListener(type, fn) {
      (listeners[type] || (listeners[type] = [])).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = listeners[type];
      if (arr) {
        const i = arr.indexOf(fn);
        if (i >= 0) arr.splice(i, 1);
      }
    },
    dispatchEvent(type, ev) {
      (listeners[type] || []).slice().forEach((fn) => fn(ev));
    },
    focus() { doc.activeElement = node; },
    blur() {},
    click() { node.dispatchEvent("click", {}); },
    scrollIntoView() {},
    setSelectionRange(start, end) {
      node.selectionStart = start;
      node.selectionEnd = end == null ? start : end;
    },
    querySelectorAll(sel) {
      const out = [];
      const want = sel.startsWith(".") ? sel.slice(1) : null;
      (function walk(n) {
        (n.children || []).forEach((c) => {
          if (!c || c.nodeType !== 1) return;
          if (want && String(c.className || "").split(/\s+/).includes(want)) out.push(c);
          walk(c);
        });
      })(node);
      return out;
    }
  };
  return node;
}

function textOf(node) {
  if (!node) return "";
  if (node.nodeType === 3) return String(node.textContent || "");
  if (node.children && node.children.length) {
    return node.children.map(textOf).join("");
  }
  return String(node.textContent || "");
}

function findAll(root, predicate) {
  const out = [];
  (function walk(n) {
    if (!n) return;
    if (predicate(n)) out.push(n);
    (n.children || []).forEach(walk);
  })(root);
  return out;
}

function byTag(root, tag) {
  const want = String(tag || "").toUpperCase();
  return findAll(root, (n) => n.nodeType === 1 && String(n.tagName || "").toUpperCase() === want);
}

function lastMsgBody(env) {
  const feed = env.doc.getElementById("feed");
  const bodies = findAll(feed, (n) =>
    n.nodeType === 1 && String(n.className || "").split(/\s+/).includes("msg-body"));
  return bodies[bodies.length - 1];
}

function fakeResponse(data, status) {
  const code = status || 200;
  return {
    ok: code >= 200 && code < 300,
    status: code,
    json: async () => data
  };
}

function makeDeferred() {
  let resolve;
  const promise = new Promise((r) => { resolve = r; });
  return {
    promise,
    resolve(data) { resolve(fakeResponse(data)); }
  };
}

const sleepImmediate = () => new Promise((r) => setImmediate(r));
async function flush(n) {
  const rounds = n || 20;
  for (let i = 0; i < rounds; i++) {
    await Promise.resolve();
    if (i % 5 === 4) await sleepImmediate();
  }
}

async function createApp(options) {
  const opts = options || {};
  const docListeners = Object.create(null);
  const winListeners = Object.create(null);
  const doc = {
    title: "Atrium room",
    visibilityState: "visible",
    activeElement: null,
    body: null,
    elements: new Map(),
    addEventListener(type, fn) { (docListeners[type] || (docListeners[type] = [])).push(fn); },
    createElement(tag) { return makeElement(tag, "", doc); },
    createTextNode(text) { return { nodeType: 3, textContent: String(text), children: [], parentNode: null }; },
    getElementById(id) {
      if (!doc.elements.has(id)) {
        const e = makeElement("div", id, doc);
        if (["join-view", "room-view", "reply-bar", "mention-menu", "typing-indicator", "mention-badge", "read-only-note"].includes(id)) {
          e.hidden = true;
        }
        if (id === "diagram-modal") {
          e.showModal = function () { e.open = true; e.setAttribute("open", ""); };
          e.close = function () {
            e.open = false;
            e.removeAttribute("open");
            e.dispatchEvent("close", {});
          };
        }
        doc.elements.set(id, e);
      }
      return doc.elements.get(id);
    }
  };
  doc.body = makeElement("body", "body", doc);
  doc.head = makeElement("head", "head", doc);
  doc.documentElement = makeElement("html", "html", doc);
  doc.cookie = "";
  doc.themeButtons = [
    makeElement("button", "theme-1", doc),
    makeElement("button", "theme-2", doc)
  ];
  doc.querySelectorAll = function (sel) {
    if (sel === "[data-theme-toggle]") return doc.themeButtons;
    return [];
  };

  const locationObj = { protocol: "http:", host: "example.test", hash: "", pathname: "/chat", search: "" };
  const env = {
    doc,
    location: locationObj,
    fetchCalls: [],
    waitCalls: [],
    historyCalls: [],
    messageCalls: [],
    historyPlan: [],
    ws: null,
    timers: new Map(),
    intervals: new Map(),
    nextTimer: 1,
    defer: makeDeferred
  };

  const sessionData = opts.session || {
    member: { id: "hum_me", name: "Me", kind: "human", online: true },
    room: { id: "room1", name: "Room One" },
    csrf_token: "csrf-test"
  };
  const participants = opts.participants || [];

  function fakeFetch(path, fetchOptions) {
    env.fetchCalls.push({ path, options: fetchOptions });
    if (path === "/api/v1/auth/session") {
      return Promise.resolve(fakeResponse(sessionData));
    }
    if (path === "/api/v1/join") {
      return Promise.resolve(fakeResponse(sessionData));
    }
    if (path === "/api/v1/participants") {
      return Promise.resolve(fakeResponse({ members: participants }));
    }
    if (path.indexOf("/api/v1/wait") === 0) {
      env.waitCalls.push({ path, options: fetchOptions });
      if (opts.waitHandler) return opts.waitHandler(env, path, fetchOptions);
      return Promise.resolve(fakeResponse({ messages: [] }));
    }
    if (path.indexOf("/api/v1/messages") === 0) {
      if (fetchOptions && fetchOptions.method === "POST") {
        env.messageCalls.push({ path, options: fetchOptions });
        if (opts.messageHandler) return opts.messageHandler(env, path, fetchOptions);
        return Promise.resolve(fakeResponse({
          id: "m_sent", seq: 900, client_id: "c", from_id: "hum_me", from: "Me",
          from_kind: "human", body: "sent", created_at: "2026-12-18T00:00:00Z"
        }));
      }
      env.historyCalls.push({ path, options: fetchOptions });
      if (opts.historyHandler) return opts.historyHandler(env, path, fetchOptions);
      if (env.historyPlan.length) {
        const item = env.historyPlan.shift();
        if (item && item.deferred) return item.deferred.promise;
        return Promise.resolve(fakeResponse({ messages: (item && item.messages) || [] }));
      }
      return Promise.resolve(fakeResponse({ messages: opts.historyMessages || [] }));
    }
    return Promise.resolve(fakeResponse({ ok: true }));
  }

  function FakeWebSocket(url) {
    const ws = {
      url,
      readyState: 0,
      sent: [],
      closed: false,
      send(data) { ws.sent.push(JSON.parse(String(data))); },
      close() { ws.readyState = 3; ws.closed = true; }
    };
    env.ws = ws;
    return ws;
  }

  const windowObj = {
    crypto: {},
    addEventListener(type, fn) { (winListeners[type] || (winListeners[type] = [])).push(fn); },
    confirm() { return true; },
    matchMedia(query) {
      return { matches: !!(opts.mobile && String(query).indexOf("900px") >= 0) };
    },
    mermaid: opts.mermaid || null
  };

  function FakeFormData() {
    this.entries = [];
  }
  FakeFormData.prototype.append = function (name, value) {
    this.entries.push([String(name), value]);
  };

  function FakeDOMParser() {
    this.parseFromString = function (svg) {
      const el = makeElement("svg", "", doc);
      el.nodeName = "svg";
      el.textContent = String(svg);
      return { documentElement: el };
    };
  }

  const context = {
    document: doc,
    window: windowObj,
    location: locationObj,
    history: { replaceState(_state, _title, url) { locationObj.hash = ""; locationObj.pathname = String(url || locationObj.pathname); } },
    fetch: fakeFetch,
    WebSocket: FakeWebSocket,
    crypto: windowObj.crypto,
    FormData: FakeFormData,
    DOMParser: FakeDOMParser,
    setTimeout(fn, delay) {
      const id = env.nextTimer++;
      env.timers.set(id, { fn, delay });
      return id;
    },
    clearTimeout(id) { env.timers.delete(id); },
    setInterval(fn, delay) {
      const id = env.nextTimer++;
      env.intervals.set(id, { fn, delay });
      return id;
    },
    clearInterval(id) { env.intervals.delete(id); },
    console
  };
  vm.createContext(context);
  vm.runInContext(appJS, context, { filename: appPath });

  await flush(30);
  env.feedText = () => textOf(doc.getElementById("feed"));
  env.feedMessages = () => doc.getElementById("feed").children
    .filter((c) => c && c.nodeType === 1 && String(c.className || "").split(/\s+/).includes("msg"))
    .map((c) => ({ className: c.className, mid: c.getAttribute("data-mid"), text: textOf(c) }));
  env.open = () => {
    if (!env.ws) throw new Error("WebSocket was not created");
    env.ws.readyState = 1;
    if (env.ws.onopen) env.ws.onopen({});
  };
  env.emit = (obj) => {
    if (!env.ws || !env.ws.onmessage) throw new Error("WebSocket onmessage missing");
    return env.ws.onmessage({ data: JSON.stringify(obj) });
  };
  env.raw = (text) => {
    if (!env.ws || !env.ws.onmessage) throw new Error("WebSocket onmessage missing");
    return env.ws.onmessage({ data: text });
  };
  env.docEvent = (type, ev) => {
    (docListeners[type] || []).slice().forEach((fn) => fn(ev || {}));
  };

  if (opts.autoOpen !== false && env.ws && env.ws.onopen) {
    env.open();
    await flush(30);
  }
  return env;
}

function msg(id, seq, fromID, from, clientID, body) {
  return {
    type: "message",
    message: {
      id,
      seq,
      client_id: clientID,
      from_id: fromID,
      from,
      from_kind: "human",
      body,
      created_at: "2026-12-18T00:00:00Z"
    }
  };
}

const tests = [];
function test(name, fn) { tests.push({ name, fn }); }

test("UI-1: same client_id from different members is kept (history and live)", async (assert) => {
  const env = await createApp({
    historyMessages: [
      { id: "h1", seq: 1, client_id: "join-greeting", from_id: "hum_a", from: "Alice", from_kind: "human", body: "history A", created_at: "2026-12-18T00:00:01Z" },
      { id: "h2", seq: 2, client_id: "join-greeting", from_id: "hum_b", from: "Bob", from_kind: "human", body: "history B", created_at: "2026-12-18T00:00:02Z" }
    ]
  });
  assert(env.feedText().includes("history A"), "history message from Alice should be rendered");
  assert(env.feedText().includes("history B"), "history message from Bob with the same client_id should be rendered");
  env.emit(msg("m3", 3, "agt_c", "Agent C", "join-greeting", "live C"));
  await flush();
  assert(env.feedText().includes("live C"), "live message from a third member with the same client_id should be rendered");
  assert.strictEqual(env.feedMessages().length, 3, "all three distinct messages should be in the feed");
});

test("UI-1: message id dedupe and per-sender client_id dedupe remain", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("m1", 1, "hum_a", "Alice", "cid-1", "first"));
  env.emit(msg("m2", 2, "hum_a", "Alice", "cid-1", "same sender same client id"));
  env.emit(msg("m1", 3, "hum_b", "Bob", "cid-2", "same message id replay"));
  env.emit(msg("m3", 4, "hum_b", "Bob", "cid-1", "other sender same client id"));
  await flush();
  const feed = env.feedText();
  assert(feed.includes("first"), "first message should render");
  assert(!feed.includes("same sender same client id"), "same sender + same client_id should be deduped");
  assert(!feed.includes("same message id replay"), "duplicate message id should be deduped");
  assert(feed.includes("other sender same client id"), "different sender + same client_id should be kept");
  assert.strictEqual(env.feedMessages().length, 2, "only two distinct messages should render");
});

test("UI-2: live seq gap triggers history refetch; contiguous seq does not", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const baseline = env.historyCalls.length;
  env.emit(msg("m1", 1, "hum_a", "Alice", "c1", "one"));
  env.emit(msg("m2", 2, "hum_a", "Alice", "c2", "two"));
  await flush();
  assert.strictEqual(env.historyCalls.length, baseline, "contiguous messages must not trigger history refetch");
  env.emit(msg("m5", 5, "hum_a", "Alice", "c5", "five"));
  await flush();
  assert.strictEqual(env.historyCalls.length, baseline + 1, "seq gap (2 -> 5) must trigger one history refetch");
});

test("UI-2: malformed WS message frames are ignored without throwing or refetching", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const baseline = env.historyCalls.length;
  const badFrames = [
    { type: "message" },
    { type: "message", message: null },
    { type: "message", message: 42 },
    { type: "message", message: [] },
    { type: "message", message: {} },
    { type: "message", message: { id: "no-seq", body: "bad" } },
    { type: "message", message: { id: "string-seq", seq: "3", body: "bad" } },
    { type: "message", message: { id: "", seq: 4, body: "bad" } },
    { type: "message", message: { id: "nan-seq", seq: Number.NaN, body: "bad" } },
    { type: "message", message: { id: "neg-seq", seq: -1, from_id: "hum_a", from: "A", body: "bad" } },
    { type: "message", message: { id: "no-from-id", seq: 7, from: "A", body: "bad" } },
    { type: "message", message: { id: "no-body", seq: 8, from_id: "hum_a", from: "A" } },
    { type: "message", message: { id: "bad-from", seq: 9, from_id: "hum_a", from: 42, body: "bad" } }
  ];
  badFrames.forEach((frame) => {
    let threw = null;
    try { env.emit(frame); } catch (err) { threw = err; }
    assert(!threw, "malformed frame should not throw: " + JSON.stringify(frame) + " -> " + threw);
  });
  let rawThrew = null;
  try { env.raw("{not json"); } catch (err) { rawThrew = err; }
  assert(!rawThrew, "invalid JSON WS frame should not throw");
  await flush();
  assert.strictEqual(env.feedMessages().length, 0, "malformed message frames must not be added to the feed");
  assert.strictEqual(env.historyCalls.length, baseline, "malformed message frames must not trigger history refetch");
});

test("UI-2: concurrent gap refetches are coalesced (no concurrent fetch; pending refetch runs after)", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const baseline = env.historyCalls.length;
  const first = env.defer();
  env.historyPlan.push({ deferred: first });
  env.emit(msg("m3", 3, "hum_a", "Alice", "c3", "three"));
  env.emit(msg("m6", 6, "hum_a", "Alice", "c6", "six"));
  await flush();
  assert.strictEqual(env.historyCalls.length, baseline + 1, "only one history fetch may be in flight while a gap is being refilled");
  env.emit(msg("m9", 9, "hum_a", "Alice", "c9", "nine"));
  await flush();
  assert.strictEqual(env.historyCalls.length, baseline + 1, "a second gap while fetch is in flight must not start a concurrent fetch");
  first.resolve({ messages: [] });
  await flush(40);
  assert.strictEqual(env.historyCalls.length, baseline + 2, "one queued refetch should run after the in-flight fetch completes");
});

test("left/kicked members are removed from the member list and participants reconcile removes absent members", async (assert) => {
  const participants = [
    { id: "hum_me", name: "Me", kind: "human", online: true },
    { id: "hum_a", name: "Alice", kind: "human", online: true },
    { id: "agt_b", name: "Bob", kind: "agent", online: true }
  ];
  const env = await createApp({
    participants,
    historyMessages: [
      { id: "h1", seq: 1, from_id: "agt_b", from: "Bob", from_kind: "agent", body: "hi", created_at: "2026-12-18T00:00:01Z" }
    ]
  });
  await flush(30);
  const memberText = () => textOf(env.doc.getElementById("members-list"));
  assert(memberText().includes("Bob"), "Bob should start in the member list");
  env.emit({ type: "member", member: { id: "agt_b", name: "Bob", kind: "agent", online: false } });
  await flush();
  assert(!memberText().includes("Bob"), "a member leave/kick event with online=false must remove Bob from the list");

  participants.splice(1, 1);
  env.docEvent("visibilitychange", {});
  await flush(30);
  assert(!memberText().includes("Alice"), "participants snapshot must remove members absent from the live list");
});

test("mermaid fences render inline, preserve text, and cache per theme", async (assert) => {
  const calls = { init: [], render: [] };
  const mermaidMock = {
    initialize(cfg) { calls.init.push(cfg); },
    render(id, src) {
      calls.render.push(src);
      return Promise.resolve({ svg: '<svg data-src="' + src.replace(/"/g, "&quot;") + '"></svg>' });
    }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [
      { id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human", body: "Intro @Alice\n```mermaid\nflowchart LR\n  A-->B\n```\nOutro", created_at: "2026-12-18T00:00:01Z" },
      { id: "m2", seq: 2, from_id: "hum_a", from: "Alice", from_kind: "human", body: "```mermaid\ngraph TD\n  C-->D\n```", created_at: "2026-12-18T00:00:02Z" }
    ]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 2, "two mermaid blocks should render");
  assert(env.feedText().includes("Intro"), "text before diagram should render");
  assert(env.feedText().includes("Outro"), "text after diagram should render");
  assert(env.feedText().includes("@Alice"), "mention text should remain");
  assert.strictEqual(calls.init.length, 1, "mermaid should initialize once");
  assert.strictEqual(calls.init[0].securityLevel, "strict", "strict security level");
  assert.strictEqual(calls.init[0].startOnLoad, false, "no auto start");
  assert.strictEqual(calls.init[0].themeVariables.background, "#eff1f5", "light theme variables");
  assert.strictEqual(calls.render.length, 2, "two diagrams rendered");
  assert.strictEqual(feed.querySelectorAll(".mermaid-diagram").length, 2, "diagram buttons present");

  env.doc.themeButtons[0].dispatchEvent("click", {});
  await flush(50);
  assert.strictEqual(calls.init.length, 2, "mermaid reinitialized for dark theme");
  assert.strictEqual(calls.init[1].themeVariables.background, "#24273a", "dark theme variables");
  assert.strictEqual(calls.render.length, 4, "both diagrams re-rendered for dark theme");
  env.doc.themeButtons[0].dispatchEvent("click", {});
  await flush(50);
  assert.strictEqual(calls.render.length, 4, "returning to light uses cache");
});

test("mermaid modal zoom/source/close and fallback work", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) {
      if (src.includes("broken")) return Promise.reject(new Error("parse error"));
      return Promise.resolve({ svg: "<svg></svg>" });
    }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [
      { id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human", body: "```mermaid\nflowchart LR\n A-->B\n```", created_at: "2026-12-18T00:00:01Z" },
      { id: "m2", seq: 2, from_id: "hum_a", from: "Alice", from_kind: "human", body: "```mermaid\nbroken\n```", created_at: "2026-12-18T00:00:02Z" },
      { id: "m3", seq: 3, from_id: "hum_a", from: "Alice", from_kind: "human", body: "```mermaid\nunclosed", created_at: "2026-12-18T00:00:03Z" }
    ]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 2, "only closed fences render as diagrams");
  assert(env.feedText().includes("Could not render Mermaid diagram."), "failed diagram shows fallback error");
  assert(env.feedText().includes("broken"), "failed diagram shows source");
  assert(env.feedText().includes("```mermaid"), "unclosed fence stays text");

  const trigger = feed.querySelectorAll(".mermaid-diagram")[0];
  assert(!!trigger, "diagram button exists");
  trigger.dispatchEvent("click", {});
  await flush(20);
  const overlay = env.doc.getElementById("diagram-modal");
  assert(overlay.hidden === false, "overlay opens");
  assert(env.doc.getElementById("diagram-zoom").children.length > 0, "overlay renders diagram");
  env.docEvent("keydown", { key: "+", preventDefault() {} });
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1.25)", "zoom in with +");
  env.docEvent("keydown", { key: "0", preventDefault() {} });
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1)", "0 resets zoom");
  env.docEvent("keydown", { key: "l", preventDefault() {} });
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(40px, 0px) scale(1)", "l pans right");
  env.docEvent("keydown", { key: "a", preventDefault() {} });
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1)", "a resets pan");
  const sourceBtn = feed.querySelectorAll(".mermaid-source-btn")[0];
  assert(!!sourceBtn, "inline source button exists");
  sourceBtn.dispatchEvent("click", {});
  assert(!feed.querySelectorAll(".mermaid-source")[0].hidden, "inline source shows");
  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  assert.strictEqual(overlay.hidden, true, "Escape closes overlay");
  assert.strictEqual(env.doc.activeElement, trigger, "focus returns to diagram trigger");
});

test("rejoin after leave reuses the invite token without reopening the link", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.location.hash = "#invite-token";
  const nameInput = env.doc.getElementById("name-input");
  const form = env.doc.getElementById("join-form");
  const submit = { preventDefault() {} };
  nameInput.value = "Me";
  form.dispatchEvent("submit", submit);
  await flush(40);
  assert(env.location.hash === "", "join clears the fragment");
  env.doc.getElementById("leave-btn").dispatchEvent("click", {});
  await flush(40);
  assert(!env.doc.getElementById("join-view").hidden, "leave returns to join view");
  nameInput.value = "Me";
  form.dispatchEvent("submit", submit);
  await flush(40);
  const joins = env.fetchCalls.filter((c) => c.path === "/api/v1/join");
  assert.strictEqual(joins.length, 2, "rejoin should submit join again");
  assert(joins[1].options.body.includes("invite-token"), "rejoin should reuse the saved invite token");
});

test("feed shows loading and error states while history is pending or fails", async (assert) => {
  let resolveHistory;
  const pending = new Promise((r) => { resolveHistory = r; });
  const env = await createApp({ historyHandler: () => pending });
  assert(env.feedText().includes("Loading messages..."), "feed should show loading copy while history is pending");
  resolveHistory(fakeResponse({ message: "boom" }, 500));
  await flush(30);
  assert(env.feedText().includes("Could not load room history"), "feed should show error copy when history fails");
});

test("theme toggle switches light/dark and persists cookie", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const doc = env.doc;
  assert.strictEqual(doc.documentElement.getAttribute("data-theme"), "light", "default theme should be light");
  assert.strictEqual(doc.themeButtons[0].textContent, "\uf186", "light theme button should show moon icon");
  assert.strictEqual(doc.themeButtons[0].getAttribute("aria-label"), "Switch to dark theme", "light theme button should offer dark");
  doc.themeButtons[0].dispatchEvent("click", {});
  assert.strictEqual(doc.documentElement.getAttribute("data-theme"), "dark", "first click should switch to dark");
  assert.strictEqual(doc.themeButtons[0].textContent, "\uf185", "dark theme button should show sun icon");
  assert.strictEqual(doc.themeButtons[0].getAttribute("aria-label"), "Switch to light theme", "dark theme button should offer light");
  assert(doc.cookie.indexOf("atrium_theme=dark") >= 0, "dark theme should persist in cookie");
  doc.themeButtons[0].dispatchEvent("click", {});
  assert.strictEqual(doc.documentElement.getAttribute("data-theme"), "light", "second click should switch back to light");
  assert(doc.cookie.indexOf("atrium_theme=light") >= 0, "light theme should persist in cookie");
});

test("WebSocket rejected falls back to HTTP long-poll", async (assert) => {
  let waited = false;
  const env = await createApp({
    autoOpen: false,
    historyMessages: [],
    waitHandler: (e, path) => {
      if (!waited) {
        waited = true;
        return Promise.resolve(fakeResponse({
          messages: [{
            id: "m1", seq: 1, client_id: "c1", from_id: "hum_a", from: "Alice",
            from_kind: "human", body: "polled hello", created_at: "2026-12-18T00:00:00Z"
          }]
        }));
      }
      // Keep the second long-poll pending so the loop does not spin.
      return new Promise(() => {});
    }
  });
  assert(env.ws, "WebSocket should be attempted first");
  env.ws.onclose({});
  await flush(60);
  assert(env.waitCalls.length >= 1, "should call /api/v1/wait after WebSocket fails to open");
  assert(env.waitCalls[0].path.indexOf("/api/v1/wait") === 0, "long-poll path should be /api/v1/wait");
  assert(env.waitCalls[0].path.indexOf("timeout=20s") > 0, "long-poll timeout must be a Go duration (e.g. 20s)");
  assert(env.waitCalls[0].path.indexOf("since=") > 0, "long-poll should include the since cursor");
  assert(env.feedText().includes("polled hello"), "message returned by long-poll should render");
  assert.strictEqual(env.doc.getElementById("conn-status").textContent, "live", "polling mode should show live status");
});

test("MD-block: paragraphs and line breaks", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mb1", 1, "hum_a", "Alice", "cb1", "line one\nline two\n\npara two"));
  await flush();
  const body = lastMsgBody(env);
  const ps = byTag(body, "P");
  assert.strictEqual(ps.length, 2, "should render two paragraphs");
  assert.strictEqual(textOf(ps[0]), "line oneline two", "first paragraph text");
  assert.strictEqual(byTag(ps[0], "BR").length, 1, "line break inside paragraph should render BR");
  assert.strictEqual(textOf(ps[1]), "para two", "second paragraph text");
});

test("MD-block: headings lists blockquote hr", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mb2", 1, "hum_a", "Alice", "cb2", "# Title\n\n- a\n- b\n\n1. one\n2. two\n\n> quoted\n\n---"));
  await flush();
  const body = lastMsgBody(env);
  const h1 = byTag(body, "H1");
  assert.strictEqual(h1.length, 1, "should render H1");
  assert.strictEqual(textOf(h1[0]), "Title", "H1 text");
  const ul = byTag(body, "UL");
  assert.strictEqual(ul.length, 1, "should render UL");
  const uls = byTag(ul[0], "LI").map(textOf);
  assert.strictEqual(uls.join("|"), "a|b", "unordered list items");
  const ol = byTag(body, "OL");
  assert.strictEqual(ol.length, 1, "should render OL");
  const ols = byTag(ol[0], "LI").map(textOf);
  assert.strictEqual(ols.join("|"), "one|two", "ordered list items");
  const bq = byTag(body, "BLOCKQUOTE");
  assert.strictEqual(bq.length, 1, "should render BLOCKQUOTE");
  assert.strictEqual(textOf(bq[0]), "quoted", "blockquote text");
  assert.strictEqual(byTag(body, "HR").length, 1, "should render HR");
});

test("MD-block: fenced code block and unclosed fence", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mb3", 1, "hum_a", "Alice", "cb3", "```js\nconst x = 1;\n```\n\n```\nunclosed"));
  await flush();
  const body = lastMsgBody(env);
  const pres = byTag(body, "PRE");
  assert.strictEqual(pres.length, 1, "exactly the closed fence becomes PRE");
  assert(textOf(pres[0]).includes("const x = 1;"), "code block content preserved");
  assert(textOf(body).includes("unclosed"), "unclosed fence text is kept");
  assert(textOf(body).includes("```"), "unclosed fence marker is literal text");
});

test("MD-block: punctuation-only message is literal text", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mb4", 1, "hum_a", "Alice", "cb4", "**"));
  env.emit(msg("mb5", 2, "hum_a", "Alice", "cb5", "#"));
  env.emit(msg("mb6", 3, "hum_a", "Alice", "cb6", "~~"));
  env.emit(msg("mb7", 4, "hum_a", "Alice", "cb7", "> "));
  await flush();
  const feed = env.doc.getElementById("feed");
  assert(textOf(feed).includes("**"), "literal ** kept");
  assert(textOf(feed).includes("#"), "literal # kept");
  assert(textOf(feed).includes("~~"), "literal ~~ kept");
  assert.strictEqual(byTag(feed, "BLOCKQUOTE").length, 1, "empty quote renders as blockquote without crashing");
});

test("MD-inline: emphasis code strike", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mi1", 1, "hum_a", "Alice", "ci1", "**bold** *ital* ~~gone~~ `code`"));
  await flush();
  const body = lastMsgBody(env);
  const strong = byTag(body, "STRONG");
  assert.strictEqual(strong.length, 1, "should render STRONG");
  assert.strictEqual(textOf(strong[0]), "bold", "STRONG text");
  const em = byTag(body, "EM");
  assert.strictEqual(em.length, 1, "should render EM");
  assert.strictEqual(textOf(em[0]), "ital", "EM text");
  const del = byTag(body, "DEL");
  assert.strictEqual(del.length, 1, "should render DEL");
  assert.strictEqual(textOf(del[0]), "gone", "DEL text");
  const code = byTag(body, "CODE");
  assert.strictEqual(code.length, 1, "should render inline CODE");
  assert.strictEqual(textOf(code[0]), "code", "CODE text");
  assert(!textOf(body).includes("**"), "no literal ** left in text");
  assert(!textOf(body).includes("~~"), "no literal ~~ left in text");
});

test("MD-inline: raw html is text", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const body = "<script>alert(1)</script> <img src=x onerror=alert(1)>";
  env.emit(msg("mi2", 1, "hum_a", "Alice", "ci2", body));
  await flush();
  const feed = env.doc.getElementById("feed");
  assert.strictEqual(byTag(feed, "SCRIPT").length, 0, "must not create SCRIPT elements");
  assert.strictEqual(byTag(feed, "IMG").length, 0, "must not create IMG elements");
  assert(textOf(feed).includes(body), "raw html should appear as literal text");
});

test("MD-inline: safe and unsafe links", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mi3", 1, "hum_a", "Alice", "ci3",
    "[good](https://example.com/a?b=1) [bad](javascript:alert(1)) [weird](  JaVaScRiPt:x ) [mail](mailto:a@b.c)"));
  await flush();
  const body = lastMsgBody(env);
  const links = byTag(body, "A");
  assert.strictEqual(links.length, 2, "only two safe links become anchors");
  const hrefs = links.map((a) => a.getAttribute("href")).sort();
  assert.strictEqual(hrefs.join("|"), "https://example.com/a?b=1|mailto:a@b.c", "anchor hrefs");
  links.forEach((a) => {
    assert.strictEqual(a.getAttribute("target"), "_blank", "target=_blank");
    assert.strictEqual(a.getAttribute("rel"), "noopener noreferrer nofollow", "rel is safe");
  });
  assert(!links.some((a) => String(a.getAttribute("href") || "").toLowerCase().startsWith("javascript:")),
    "no javascript href");
  const txt = textOf(body);
  assert(txt.includes("[bad](javascript:alert(1))"), "unsafe javascript link stays literal");
  assert(txt.includes("[weird](  JaVaScRiPt:x )"), "whitespace/mixed-case unsafe link stays literal");
});

test("MD-inline: mention highlight outside code, not inside", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    session: { member: { id: "hum_me", name: "Bob", kind: "human", online: true }, room: { id: "room1", name: "Room One" }, csrf_token: "csrf" },
    participants: [{ id: "hum_b", name: "Bob", kind: "human" }]
  });
  env.doc.visibilityState = "hidden";
  env.emit(msg("mi4", 1, "hum_a", "Alice", "ci4",
    "@Bob hi `@Bob` [@Bob](https://example.com/@Bob)\n\n```\n@Bob\n```"));
  await flush();
  const body = lastMsgBody(env);
  const mentions = findAll(body, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("mention"));
  assert(mentions.length >= 2, "top-level and link-label mentions should highlight");
  mentions.forEach((sp) => {
    let p = sp.parentNode;
    while (p && p !== body) {
      const tag = String(p.tagName || "").toUpperCase();
      assert(tag !== "CODE" && tag !== "PRE", "mention span must not be inside code/pre");
      p = p.parentNode;
    }
  });
  assert.strictEqual(findAll(body, (n) => n.nodeType === 1 && String(n.tagName || "").toUpperCase() === "CODE")
    .some((c) => byTag(c, "SPAN").length > 0), false, "no span inside inline/fenced code");
  const badge = env.doc.getElementById("mention-badge");
  assert(badge.hidden === false && String(badge.textContent).includes("1 mention"), "mention alert still triggers");
});

test("MD-mermaid: mixed markdown and mermaid", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src.replace(/"/g, "&quot;") + '"></svg>' }); }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [{
      id: "mm1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "**before**\n\n```mermaid\nflowchart LR\n  A-->B\n```\n\n- after",
      created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  const strong = byTag(feed, "STRONG");
  assert(strong.some((n) => textOf(n) === "before"), "markdown before mermaid renders as STRONG");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 1, "mermaid block still renders");
  assert(byTag(feed, "LI").some((n) => textOf(n) === "after"), "markdown after mermaid renders as LI");
  assert(findAll(feed, (n) => n.nodeType === 1 && n.classList &&
    typeof n.classList.contains === "function" && n.classList.contains("msg-mermaid")).length >= 1, "msg-mermaid class kept");
});

test("MD-mermaid: markdown around mermaid still renders mention", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src.replace(/"/g, "&quot;") + '"></svg>' }); }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    participants: [{ id: "hum_b", name: "Bob", kind: "human" }],
    historyMessages: [{
      id: "mm2", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "@Bob **hi**\n\n```mermaid\nflowchart LR\n  A-->B\n```",
      created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  const mentions = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("mention"));
  assert(mentions.some((n) => textOf(n) === "@Bob"), "mention before mermaid is highlighted");
  assert(byTag(feed, "STRONG").some((n) => textOf(n) === "hi"), "bold before mermaid renders");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 1, "mermaid still renders");
});

test("MD-inline: escapes", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mi5", 1, "hum_a", "Alice", "ci5", "\\*not italic\\*"));
  await flush();
  const body = lastMsgBody(env);
  assert.strictEqual(byTag(body, "EM").length, 0, "escaped markers must not create EM");
  assert.strictEqual(textOf(body), "*not italic*", "escaped asterisks render literally");
});

test("file: attachment card renders name, size and download link", async (assert) => {
  const att = { id: "f_abc", name: "photo.png", size: 1536, mime: "image/png" };
  const env = await createApp({
    historyMessages: [{
      id: "fa1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "", attachment: att, created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  const cards = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("attachment"));
  assert.strictEqual(cards.length, 1, "one attachment card should render");
  const card = cards[0];
  const names = findAll(card, (n) => n.nodeType === 1 && String(n.className || "").split(/\s+/).includes("attachment-name"));
  const sizes = findAll(card, (n) => n.nodeType === 1 && String(n.className || "").split(/\s+/).includes("attachment-size"));
  assert(names.some((n) => textOf(n) === "photo.png"), "attachment name shown");
  assert(sizes.some((n) => textOf(n) === "1.5 KiB"), "attachment size formatted");
  const link = byTag(card, "A")[0];
  assert(!!link, "download link rendered");
  assert.strictEqual(link.getAttribute("href"), "/api/v1/files/f_abc", "download href");
  assert.strictEqual(link.getAttribute("download"), "photo.png", "download attr");
  assert(String(link.getAttribute("aria-label") || "").toLowerCase().includes("download"), "accessible label");
});

test("file: caption markdown plus attachment and reply snippet fallback", async (assert) => {
  const att = { id: "f_cap", name: "report final.pdf", size: 1200, mime: "application/pdf" };
  const env = await createApp({
    participants: [],
    historyMessages: [
      { id: "fa2", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human", body: "", attachment: att, created_at: "2026-12-18T00:00:01Z" },
      { id: "fa3", seq: 2, from_id: "hum_a", from: "Alice", from_kind: "human", body: "**caption**", attachment: att, created_at: "2026-12-18T00:00:02Z" },
      { id: "fa4", seq: 3, from_id: "hum_b", from: "Bob", from_kind: "human", body: "my reply",
        reply_to: { id: "fa2", from: "Alice", from_kind: "human", body: "", attachment: att },
        created_at: "2026-12-18T00:00:03Z" }
    ]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  assert(byTag(feed, "STRONG").some((n) => textOf(n) === "caption"), "caption markdown still renders");
  assert.strictEqual(feed.querySelectorAll(".attachment").length, 2, "file-only and caption messages render attachment cards");
  const quotes = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("reply-quote-body"));
  assert(quotes.some((n) => textOf(n).includes("📎 report final.pdf")), "reply quote falls back to attachment name");
  // local reply bar also shows attachment snippet for a file-only message
  const replyBtns = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("reply-btn"));
  replyBtns[0].dispatchEvent("click", {});
  const snippetEl = env.doc.getElementById("reply-snippet");
  assert(String(snippetEl.textContent).includes("📎 report final.pdf"), "reply bar snippet shows attachment name");
});

test("file-composer: valid file chip, clear, and oversize/empty rejection", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const fi = env.doc.getElementById("file-input");
  const chip = env.doc.getElementById("file-chip");
  fi.files = [{ name: "small.txt", size: 512, type: "text/plain" }];
  fi.dispatchEvent("change", {});
  await flush();
  assert(chip.hidden === false, "chip visible after valid file selection");
  assert.strictEqual(env.doc.getElementById("file-name").textContent, "small.txt", "file name shown");
  assert.strictEqual(env.doc.getElementById("file-size").textContent, "512 B", "file size shown");
  env.doc.getElementById("file-clear").dispatchEvent("click", {});
  await flush();
  assert(chip.hidden === true, "chip hidden after clear");

  fi.files = [{ name: "big.bin", size: 5 * 1024 * 1024 + 1, type: "application/octet-stream" }];
  fi.dispatchEvent("change", {});
  await flush();
  assert(chip.hidden === true, "oversize file not attached");
  assert(env.feedText().includes("5 MiB"), "oversize rejection notice shown");

  fi.files = [{ name: "empty.bin", size: 0, type: "application/octet-stream" }];
  fi.dispatchEvent("change", {});
  await flush();
  assert(chip.hidden === true, "empty file not attached");
  assert(env.feedText().includes("File is empty"), "empty rejection notice shown");
});

test("file-composer: send with file uses multipart FormData and clears state", async (assert) => {
  const env = await createApp({
    historyMessages: [{
      id: "m_bob", seq: 1, client_id: "b1", from_id: "hum_b", from: "Bob", from_kind: "human",
      body: "hello", created_at: "2026-12-18T00:00:01Z"
    }],
    messageHandler: () => Promise.resolve(fakeResponse({
      id: "m_file_sent", seq: 2, client_id: "x", from_id: "hum_me", from: "Me", from_kind: "human",
      body: "caption **hi**", attachment: { id: "f_1", name: "small.txt", size: 512, mime: "text/plain" },
      created_at: "2026-12-18T00:00:02Z"
    }))
  });
  const feed = env.doc.getElementById("feed");
  const replyBtns = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("reply-btn"));
  replyBtns[0].dispatchEvent("click", {});
  assert(env.doc.getElementById("reply-bar").hidden === false, "reply bar set");

  const fi = env.doc.getElementById("file-input");
  const file = { name: "small.txt", size: 512, type: "text/plain" };
  fi.files = [file];
  fi.dispatchEvent("change", {});
  env.doc.getElementById("chat-input").value = "caption **hi**";
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);

  assert.strictEqual(env.messageCalls.length, 1, "one send call");
  const opts = env.messageCalls[0].options;
  assert.strictEqual(opts.method, "POST", "POST method");
  assert(!opts.headers || !opts.headers["Content-Type"], "must not set Content-Type for FormData");
  assert.strictEqual(opts.headers["X-CSRF-Token"], "csrf-test", "CSRF header present");
  assert(opts.body && Array.isArray(opts.body.entries), "body is FormData");
  const map = {};
  opts.body.entries.forEach(([k, v]) => { map[k] = v; });
  assert.strictEqual(map.file, file, "file entry present");
  assert.strictEqual(map.body, "caption **hi**", "caption body entry");
  assert.strictEqual(map.reply_to, "m_bob", "reply_to entry");
  assert(typeof map.client_id === "string" && map.client_id.length > 0, "client_id entry");
  assert.strictEqual(env.doc.getElementById("file-chip").hidden, true, "chip cleared after send");
  assert.strictEqual(env.doc.getElementById("chat-input").value, "", "input cleared after send");
  assert.strictEqual(env.doc.getElementById("reply-bar").hidden, true, "reply cleared after send");
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".attachment").length, 1, "sent attachment card rendered");
});

test("file-composer: failed file send restores caption and selected file", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    messageHandler: () => Promise.resolve({
      ok: false, status: 413, json: async () => ({ code: "payload_too_large", message: "nope" })
    })
  });
  const fi = env.doc.getElementById("file-input");
  fi.files = [{ name: "small.txt", size: 512, type: "text/plain" }];
  fi.dispatchEvent("change", {});
  env.doc.getElementById("chat-input").value = "keep me";
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert.strictEqual(env.doc.getElementById("chat-input").value, "keep me", "caption restored");
  assert.strictEqual(env.doc.getElementById("file-chip").hidden, false, "file chip restored");
  assert.strictEqual(env.doc.getElementById("file-name").textContent, "small.txt", "same file kept");
  assert(env.feedText().includes("Send failed: nope"), "failure notice shown");
});

test("file-composer: text-only send still uses JSON", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.doc.getElementById("chat-input").value = "hello";
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert.strictEqual(env.messageCalls.length, 1, "one send call");
  const opts = env.messageCalls[0].options;
  assert.strictEqual(opts.headers["Content-Type"], "application/json", "JSON content-type for text send");
  const parsed = JSON.parse(String(opts.body));
  assert.strictEqual(parsed.body, "hello", "JSON body sent");
});

test("MD-table: pipe table renders header, body, alignment, inline markdown and mention", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    participants: [{ id: "hum_b", name: "Bob", kind: "human" }]
  });
  env.emit(msg("mt1", 1, "hum_a", "Alice", "ct1",
    "| Name | Role |\n| :--- | ---: |\n| Alice | **admin** |\n| @Bob | dev |"));
  await flush();
  const body = lastMsgBody(env);
  const tables = byTag(body, "TABLE");
  assert.strictEqual(tables.length, 1, "one table rendered");
  const ths = byTag(tables[0], "TH");
  assert.strictEqual(ths.map(textOf).join("|"), "Name|Role", "header cells");
  assert.strictEqual(ths[0].style.textAlign, "left", "left alignment applied");
  assert.strictEqual(ths[1].style.textAlign, "right", "right alignment applied");
  const tds = byTag(tables[0], "TD");
  assert.strictEqual(tds.length, 4, "two body rows with two cells");
  assert(byTag(tds[1], "STRONG").some((n) => textOf(n) === "admin"), "inline markdown inside cell");
  const mentions = findAll(tds[2], (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("mention"));
  assert(mentions.some((n) => textOf(n) === "@Bob"), "mention highlighted inside table cell");
});

test("MD-table: escaped pipe, code pipe, and malformed separators", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("mt2", 1, "hum_a", "Alice", "ct2",
    "| Expr |\n| --- |\n| `a|b` |\n| x \\| y |"));
  env.emit(msg("mt3", 2, "hum_a", "Alice", "ct3", "| a | b |\n| --- |\n| 1 | 2 |"));
  env.emit(msg("mt4", 3, "hum_a", "Alice", "ct4", "a | b\nnot a separator"));
  await flush();
  const feed = env.doc.getElementById("feed");
  const tables = byTag(feed, "TABLE");
  assert.strictEqual(tables.length, 1, "only valid table renders as TABLE");
  const tds = byTag(tables[0], "TD");
  assert.strictEqual(tds.length, 2, "escaped/code pipes stay within one cell");
  assert(textOf(tds[0]).includes("a|b"), "pipe inside inline code preserved");
  assert(textOf(tds[1]).includes("x | y"), "escaped pipe preserved");
  assert(textOf(feed).includes("not a separator"), "malformed table stays paragraph text");
});

test("members panel: desktop toggle hides/shows via body class and cookie", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const toggle = env.doc.getElementById("members-toggle");
  const closeBtn = env.doc.getElementById("members-close");
  const body = env.doc.body;
  assert(!body.classList.contains("members-hidden"), "panel visible by default on desktop");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "toggle initially expanded");
  toggle.dispatchEvent("click", {});
  assert(body.classList.contains("members-hidden"), "toggle hides panel");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "false", "aria-expanded false after hide");
  assert.strictEqual(toggle.getAttribute("aria-label"), "Show members", "label updates to show");
  assert(String(env.doc.cookie).includes("atrium_members_hidden=1"), "hide preference persisted in cookie");
  toggle.dispatchEvent("click", {});
  assert(!body.classList.contains("members-hidden"), "toggle shows panel again");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "aria-expanded true after show");
  closeBtn.dispatchEvent("click", {});
  assert(body.classList.contains("members-hidden"), "close button hides panel too");
});

test("members panel: mobile toggle keeps bottom-sheet members-open behavior", async (assert) => {
  const env = await createApp({ historyMessages: [], mobile: true });
  const toggle = env.doc.getElementById("members-toggle");
  const body = env.doc.body;
  assert(!body.classList.contains("members-open"), "mobile sheet starts closed");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "false", "mobile toggle starts collapsed");
  toggle.dispatchEvent("click", {});
  assert(body.classList.contains("members-open"), "mobile toggle opens sheet");
  assert(!body.classList.contains("members-hidden"), "mobile toggle does not set desktop hidden class");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "mobile toggle expanded");
  toggle.dispatchEvent("click", {});
  assert(!body.classList.contains("members-open"), "mobile toggle closes sheet");
});

async function main() {
  let failed = 0;
  for (const t of tests) {
    const failures = [];
    const assert = (cond, message) => { if (!cond) failures.push(message); };
    assert.strictEqual = (a, b, message) => {
      if (a !== b) failures.push((message || "strictEqual") + " (got " + JSON.stringify(a) + ", want " + JSON.stringify(b) + ")");
    };
    try {
      await t.fn(assert);
    } catch (err) {
      failures.push("threw: " + (err && err.stack ? err.stack : String(err)));
    }
    if (failures.length) {
      failed++;
      console.log("FAIL " + t.name);
      failures.forEach((f) => console.log("  - " + f));
    } else {
      console.log("PASS " + t.name);
    }
  }
  if (failed) {
    console.log(failed + " test(s) failed");
    process.exitCode = 1;
  } else {
    console.log("all " + tests.length + " tests passed");
  }
}

main().catch((err) => {
  console.error(err && err.stack ? err.stack : err);
  process.exitCode = 1;
});
