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
    removeChild(child) {
      const i = this.children.indexOf(child);
      if (i >= 0) this.children.splice(i, 1);
      if (child) child.parentNode = null;
      return child;
    },
    replaceChild(newChild, oldChild) {
      const i = this.children.indexOf(oldChild);
      if (i < 0) return oldChild;
      if (oldChild) oldChild.parentNode = null;
      if (newChild && newChild.parentNode) {
        const j = this.children.indexOf(newChild);
        if (j >= 0) this.children.splice(j, 1);
      }
      this.children.splice(i, 1, newChild);
      if (newChild) newChild.parentNode = this;
      return oldChild;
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
    contains(other) {
      let cur = other;
      while (cur) {
        if (cur === node) return true;
        cur = cur.parentNode;
      }
      return false;
    },
    setSelectionRange(start, end) {
      node.selectionStart = start;
      node.selectionEnd = end == null ? start : end;
    },
    querySelectorAll(sel) {
      const out = [];
      const selectors = String(sel || "").split(",").map((s) => s.trim()).filter(Boolean);
      const matches = (c, selector) => {
        const m = /^([a-zA-Z0-9-]*)(?:\.([a-zA-Z0-9_-]+))?(?:#([a-zA-Z0-9_-]+))?$/.exec(selector);
        if (!m) return false;
        if (m[1] && String(c.tagName || "").toUpperCase() !== m[1].toUpperCase()) return false;
        if (m[2] && !String(c.className || "").split(/\s+/).includes(m[2])) return false;
        if (m[3] && c.id !== m[3] && (!c.attributes || c.attributes.id !== m[3])) return false;
        return true;
      };
      (function walk(n) {
        (n.children || []).forEach((c) => {
          if (!c || c.nodeType !== 1) return;
          if (selectors.some((s) => matches(c, s))) out.push(c);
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
    hasFocus() { return opts.hasFocus !== undefined ? !!opts.hasFocus : true; },
    addEventListener(type, fn) { (docListeners[type] || (docListeners[type] = [])).push(fn); },
    createElement(tag) { return makeElement(tag, "", doc); },
    createTextNode(text) { return { nodeType: 3, textContent: String(text), children: [], parentNode: null }; },
    getElementById(id) {
      if (!doc.elements.has(id)) {
        const e = makeElement("div", id, doc);
        if (["join-view", "room-view", "reply-bar", "mention-menu", "typing-indicator", "mention-badge", "read-only-note", "diagram-modal", "table-modal", "keep-modal", "unkeep-modal", "keep-error", "unkeep-error", "delete-modal", "delete-error"].includes(id)) {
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
  if (opts.cookieThrows) {
    Object.defineProperty(doc, "cookie", {
      configurable: true,
      get() { throw new Error("cookie blocked"); },
      set() { throw new Error("cookie blocked"); }
    });
  } else {
    doc.cookie = opts.cookie || "";
  }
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
    editCalls: [],
    deleteCalls: [],
    leaveCalls: [],
    keepCalls: [],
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
      if (opts.sessionHandler) return Promise.resolve(opts.sessionHandler(env, path, fetchOptions));
      return Promise.resolve(fakeResponse(sessionData));
    }
    if (path === "/api/v1/join") {
      return Promise.resolve(fakeResponse(sessionData));
    }
    if (path === "/api/v1/participants") {
      return Promise.resolve(fakeResponse({ members: participants }));
    }
    if (path === "/api/v1/leave") {
      env.leaveCalls.push({ path, options: fetchOptions });
      if (opts.leaveHandler) return Promise.resolve(opts.leaveHandler(env, path, fetchOptions));
      return Promise.resolve(fakeResponse({ ok: true }));
    }
    if (path === "/api/v1/keep") {
      let parsedBody = null;
      if (fetchOptions && typeof fetchOptions.body === "string") {
        try { parsedBody = JSON.parse(fetchOptions.body); } catch (err) { void err; }
      }
      env.keepCalls.push({ path, options: fetchOptions, body: parsedBody });
      if (opts.keepHandler) return Promise.resolve(opts.keepHandler(env, path, fetchOptions));
      if (fetchOptions && fetchOptions.method === "DELETE") return Promise.resolve(fakeResponse({ ok: true }));
      return Promise.resolve(fakeResponse({ kept_as: parsedBody && parsedBody.name ? parsedBody.name : "" }));
    }
    if (path.indexOf("/api/v1/wait") === 0) {
      env.waitCalls.push({ path, options: fetchOptions });
      if (opts.waitHandler) return opts.waitHandler(env, path, fetchOptions);
      return Promise.resolve(fakeResponse({ messages: [] }));
    }
    if (path.indexOf("/api/v1/messages/") === 0) {
      const method = fetchOptions && fetchOptions.method;
      let parsedBody = null;
      if (fetchOptions && typeof fetchOptions.body === "string") {
        try { parsedBody = JSON.parse(fetchOptions.body); } catch (err) { void err; }
      }
      if (method === "PATCH") {
        env.editCalls.push({ path, options: fetchOptions, body: parsedBody });
        if (opts.editHandler) return Promise.resolve(opts.editHandler(env, path, fetchOptions, parsedBody));
        return Promise.resolve(fakeResponse({ ok: true }));
      }
      if (method === "DELETE") {
        env.deleteCalls.push({ path, options: fetchOptions });
        if (opts.deleteHandler) return Promise.resolve(opts.deleteHandler(env, path, fetchOptions));
        return Promise.resolve(fakeResponse({ ok: true }));
      }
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

  const mediaQueries = Object.create(null);
  function getMediaQuery(query) {
    if (!mediaQueries[query]) {
      mediaQueries[query] = {
        media: query,
        matches: String(query).indexOf("900px") >= 0 ? !!opts.mobile : false,
        listeners: [],
        addEventListener(type, fn) { if (type === "change") this.listeners.push(fn); },
        removeEventListener(type, fn) {
          if (type !== "change") return;
          const i = this.listeners.indexOf(fn);
          if (i >= 0) this.listeners.splice(i, 1);
        },
        addListener(fn) { this.listeners.push(fn); },
        removeListener(fn) {
          const i = this.listeners.indexOf(fn);
          if (i >= 0) this.listeners.splice(i, 1);
        }
      };
    }
    return mediaQueries[query];
  }
  env.notifications = [];
  env.notificationRequests = 0;
  env.focusCalls = 0;
  const windowObj = {
    crypto: {},
    addEventListener(type, fn) { (winListeners[type] || (winListeners[type] = [])).push(fn); },
    confirm() { return true; },
    focus() { env.focusCalls++; },
    matchMedia(query) { return getMediaQuery(query); },
    mermaid: opts.mermaid || null
  };
  if (opts.notifications !== false) {
    const NotificationCtor = function (title, options) {
      if (opts.notificationThrows) throw new Error("notification blocked");
      this.title = title;
      this.options = options || {};
      this.tag = (options && options.tag) || "";
      this.closed = false;
      this.listeners = {};
      this.addEventListener = (type, fn) => {
        (this.listeners[type] || (this.listeners[type] = [])).push(fn);
      };
      this.close = () => { this.closed = true; };
      env.notifications.push(this);
    };
    NotificationCtor.permission = opts.notificationPermission || "default";
    NotificationCtor.requestPermission = function () {
      env.notificationRequests++;
      const result = opts.requestPermissionResult || "granted";
      NotificationCtor.permission = result;
      return Promise.resolve(result);
    };
    windowObj.Notification = NotificationCtor;
    env.Notification = NotificationCtor;
  }
  env.setVisibility = (state) => {
    doc.visibilityState = state;
    opts.hasFocus = state === "visible";
    (docListeners.visibilitychange || []).slice().forEach((fn) => fn({}));
  };
  env.winEvent = (type, ev) => {
    (winListeners[type] || []).slice().forEach((fn) => fn(ev || {}));
  };
  env.clickNotification = (index) => {
    const n = env.notifications[index || 0];
    if (n && n.listeners && n.listeners.click) n.listeners.click.slice().forEach((fn) => fn({}));
  };
  env.setMobile = function (value) {
    opts.mobile = !!value;
    Object.keys(mediaQueries).forEach((query) => {
      if (query.indexOf("900px") < 0) return;
      const mq = mediaQueries[query];
      mq.matches = opts.mobile;
      mq.listeners.slice().forEach((fn) => fn({ matches: opts.mobile, media: query }));
    });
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
    TextEncoder,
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

test("Table UI: expand opens full-screen table modal, Escape and backdrop close restore focus", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("tbl1", 1, "hum_a", "Alice", "c1", "| Status | Task |\n| --- | --- |\n| Done | very long task text here |"));
  await flush();
  const feed = env.doc.getElementById("feed");
  const expand = feed.querySelectorAll(".table-expand-btn")[0];
  assert(!!expand, "table expand button rendered");
  const modal = env.doc.getElementById("table-modal");
  assert.strictEqual(modal.hidden, true, "table modal starts hidden");
  expand.focus();
  expand.dispatchEvent("click", {});
  assert.strictEqual(modal.hidden, false, "table modal opens");
  const body = env.doc.getElementById("table-modal-body");
  assert(textOf(body).includes("very long task text here"), "modal contains full table content");
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("table-close"), "close button focused on open");
  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  assert.strictEqual(modal.hidden, true, "Escape closes table modal");
  assert.strictEqual(env.doc.activeElement, expand, "focus returns to expand button");
  expand.dispatchEvent("click", {});
  modal.dispatchEvent("click", { target: modal });
  assert.strictEqual(modal.hidden, true, "backdrop click closes table modal");
  expand.dispatchEvent("click", {});
  env.doc.getElementById("table-close").dispatchEvent("click", {});
  assert.strictEqual(modal.hidden, true, "close button closes table modal");
});

test("Notify CSS: initial polling fallback does not notify existing history", async (assert) => {
  const oldMsg = {
    id: "old1", seq: 1, client_id: "c1", from_id: "hum_a", from: "Alice",
    from_kind: "human", body: "old room message", created_at: "2026-12-18T00:00:00Z"
  };
  let waited = false;
  let resolveHistory;
  const historyGate = new Promise((resolve) => { resolveHistory = resolve; });
  const env = await createApp({
    autoOpen: false,
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted",
    historyHandler: () => historyGate,
    waitHandler: () => {
      if (!waited) {
        waited = true;
        return Promise.resolve(fakeResponse({ messages: [oldMsg] }));
      }
      return new Promise(() => {});
    }
  });
  env.setVisibility("hidden");
  env.ws.onclose({});
  await flush(40);
  assert.strictEqual(env.waitCalls.length, 0, "poll loop waits for initial history baseline");
  resolveHistory(fakeResponse({ messages: [oldMsg] }));
  await flush(80);
  assert.strictEqual(env.notifications.length, 0, "existing history over initial polling never notifies");
  assert(env.feedText().includes("old room message"), "existing history is rendered");
});

test("Notify robustness: cookie exceptions do not break boot or mode click", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookieThrows: true,
    notificationPermission: "granted"
  });
  assert.strictEqual(env.doc.getElementById("room-view").hidden, false, "chat boots with blocked cookies");
  const btn = env.doc.getElementById("notify-btn");
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Off", "starts Off without cookie");
  btn.dispatchEvent("click", {});
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Mentions", "in-memory mode still cycles");
});

test("Notify robustness: granting default permission preserves restored All mode", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "default",
    requestPermissionResult: "granted"
  });
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Blocked", "stored mode shows Blocked while permission default");
  env.doc.getElementById("notify-btn").dispatchEvent("click", {});
  await flush();
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "All", "restored All kept after grant");
  assert(env.doc.cookie.includes("atrium_notify_mode=all"), "All still stored");
});

test("Notify trigger: hidden tab mode all notifies for other senders", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted"
  });
  env.setVisibility("hidden");
  env.emit(msg("n1", 1, "hum_a", "Alice", "c1", "  hello\n\nworld  "));
  await flush();
  assert.strictEqual(env.notifications.length, 1, "one notification created");
  const n = env.notifications[0];
  assert.strictEqual(n.title, "Alice in Room One", "notification title includes sender and room");
  assert.strictEqual(n.options.body, "hello world", "body whitespace collapsed");
  assert.strictEqual(n.options.tag, "n1", "tag is message id");
});

test("Notify trigger: active tab, own message, off mode, and history merge do not notify", async (assert) => {
  const visible = await createApp({ historyMessages: [], cookie: "atrium_notify_mode=all", notificationPermission: "granted" });
  visible.emit(msg("v1", 1, "hum_a", "Alice", "c1", "visible"));
  await flush();
  assert.strictEqual(visible.notifications.length, 0, "active tab stays quiet");
  visible.setVisibility("hidden");
  visible.emit(msg("v2", 2, "hum_me", "Me", "c2", "own"));
  await flush();
  assert.strictEqual(visible.notifications.length, 0, "own message stays quiet");
  const off = await createApp({ historyMessages: [], notificationPermission: "granted" });
  off.setVisibility("hidden");
  off.emit(msg("o1", 1, "hum_a", "Alice", "c1", "off"));
  await flush();
  assert.strictEqual(off.notifications.length, 0, "off mode does not notify");
  let historyCalls = 0;
  const hist = await createApp({
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted",
    historyHandler: () => {
      historyCalls++;
      if (historyCalls === 1) return Promise.resolve(fakeResponse({ messages: [] }));
      return Promise.resolve(fakeResponse({ messages: [{
        id: "h1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
        body: "old history", created_at: "2026-12-18T00:00:00Z"
      }] }));
    }
  });
  hist.setVisibility("hidden");
  hist.open();
  await flush(40);
  assert.strictEqual(hist.notifications.length, 0, "history merge does not notify");
});

test("Notify trigger: mentions mode filters and attachment-only body has file text", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=mentions",
    notificationPermission: "granted"
  });
  env.setVisibility("hidden");
  env.emit(msg("m1", 1, "hum_a", "Alice", "c1", "no mention here"));
  await flush();
  assert.strictEqual(env.notifications.length, 0, "unrelated message ignored in mentions mode");
  env.emit(msg("m2", 2, "hum_a", "Alice", "c2", "hi @Me please check"));
  await flush();
  assert.strictEqual(env.notifications.length, 1, "mention notifies");
  env.emit(msg("m3", 3, "hum_a", "Alice", "c3", ""));
  await flush();
  assert.strictEqual(env.notifications.length, 1, "empty body without mention stays quiet in mentions mode");
});

test("Notify trigger: snippet truncates, attachment text, deleted skipped, throw ignored", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted"
  });
  env.setVisibility("hidden");
  const longBody = "a".repeat(200);
  env.emit(msg("l1", 1, "hum_a", "Alice", "c1", longBody));
  await flush();
  assert.strictEqual(env.notifications[0].options.body.length, 140, "body truncated to 140 chars");
  env.emit({
    type: "message",
    message: {
      id: "f1", seq: 2, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "", attachment: { id: "f_1", name: "report.pdf", size: 10, mime: "application/pdf" },
      created_at: "2026-12-18T00:00:00Z"
    }
  });
  await flush();
  assert.strictEqual(env.notifications[1].options.body, "Attached file: report.pdf", "attachment fallback body");
  env.emit({
    type: "message",
    message: {
      id: "d1", seq: 3, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "", deleted_at: "2026-12-18T00:00:02Z", created_at: "2026-12-18T00:00:00Z"
    }
  });
  await flush();
  assert.strictEqual(env.notifications.length, 2, "deleted message does not notify");
  const throwing = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted",
    notificationThrows: true
  });
  throwing.setVisibility("hidden");
  throwing.emit(msg("t1", 1, "hum_a", "Alice", "c1", "boom"));
  await flush();
  assert.strictEqual(throwing.notifications.length, 0, "constructor throw ignored");
});

test("Notify trigger: click focuses and jumps; visibility/focus closes active notifications", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted"
  });
  env.setVisibility("hidden");
  env.emit(msg("j1", 1, "hum_a", "Alice", "c1", "jump target"));
  await flush();
  assert.strictEqual(env.notifications.length, 1, "notification exists");
  env.clickNotification(0);
  assert.strictEqual(env.focusCalls, 1, "click focuses window");
  assert.strictEqual(env.notifications[0].closed, true, "click closes notification");
  const node = env.doc.getElementById("feed").children.find((c) => c.getAttribute && c.getAttribute("data-mid") === "j1");
  assert(!!node && node.classList.contains("msg-flash"), "click jumps/flashes message");
  env.emit(msg("j2", 2, "hum_a", "Alice", "c2", "second"));
  await flush();
  assert.strictEqual(env.notifications.length, 2, "second notification created");
  env.setVisibility("visible");
  assert.strictEqual(env.notifications[1].closed, true, "returning to tab closes active notification");
});

test("Notify trigger: long-poll delivery notifies and history does not duplicate", async (assert) => {
  let waited = false;
  const env = await createApp({
    autoOpen: false,
    historyMessages: [],
    cookie: "atrium_notify_mode=all",
    notificationPermission: "granted",
    waitHandler: (e, path) => {
      if (!waited) {
        waited = true;
        return Promise.resolve(fakeResponse({ messages: [{
          id: "p1", seq: 1, client_id: "c1", from_id: "hum_a", from: "Alice",
          from_kind: "human", body: "polled notify", created_at: "2026-12-18T00:00:00Z"
        }] }));
      }
      return new Promise(() => {});
    }
  });
  env.setVisibility("hidden");
  env.ws.onclose({});
  await flush(60);
  assert.strictEqual(env.notifications.length, 1, "long-poll message notifies once");
  assert.strictEqual(env.notifications[0].title, "Alice in Room One", "long-poll notification title");
});

test("Notify UI: bell button hidden when unsupported and defaults to Off", async (assert) => {
  const noNotif = await createApp({ historyMessages: [], notifications: false });
  assert.strictEqual(noNotif.doc.getElementById("notify-btn").hidden, true, "notify button hidden without Notification API");
  const env = await createApp({ historyMessages: [] });
  const btn = env.doc.getElementById("notify-btn");
  assert.strictEqual(btn.hidden, false, "notify button visible with Notification API");
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Off", "default label Off");
  assert(String(btn.getAttribute("aria-label") || "").includes("Off"), "accessible name includes mode");
});

test("Notify UI: stored mode restores and click cycles modes with persistence", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    cookie: "atrium_notify_mode=mentions",
    notificationPermission: "granted"
  });
  const btn = env.doc.getElementById("notify-btn");
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Mentions", "stored Mentions restored");
  btn.dispatchEvent("click", {});
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "All", "cycles to All");
  assert(env.doc.cookie.includes("atrium_notify_mode=all"), "All persisted in cookie");
  btn.dispatchEvent("click", {});
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Off", "cycles to Off");
  assert(env.doc.cookie.includes("atrium_notify_mode=off"), "Off persisted in cookie");
});

test("Notify UI: default permission requests once on enable; denied shows Blocked", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    notificationPermission: "default",
    requestPermissionResult: "granted"
  });
  const btn = env.doc.getElementById("notify-btn");
  btn.dispatchEvent("click", {});
  await flush();
  assert.strictEqual(env.notificationRequests, 1, "requests permission once");
  assert.strictEqual(String(env.doc.getElementById("notify-label").textContent), "Mentions", "starts Mentions on grant");
  assert(env.doc.cookie.includes("atrium_notify_mode=mentions"), "Mentions persisted in cookie");
  const denied = await createApp({
    historyMessages: [],
    notificationPermission: "default",
    requestPermissionResult: "denied"
  });
  denied.doc.getElementById("notify-btn").dispatchEvent("click", {});
  await flush();
  assert.strictEqual(String(denied.doc.getElementById("notify-label").textContent), "Blocked", "denied shows Blocked");
  const before = denied.notificationRequests;
  denied.doc.getElementById("notify-btn").dispatchEvent("click", {});
  await flush();
  assert.strictEqual(denied.notificationRequests, before, "denied does not spam permission requests");
});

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

test("UI-1: message id dedupe remains and different senders may reuse client_id", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("m1", 1, "hum_a", "Alice", "cid-1", "first"));
  env.emit(msg("m1", 2, "hum_a", "Alice", "cid-1", "same message id replay"));
  env.emit(msg("m3", 4, "hum_b", "Bob", "cid-1", "other sender same client id"));
  await flush();
  const feed = env.feedText();
  assert(feed.includes("first"), "first message should render");
  assert(!feed.includes("same message id replay"), "duplicate message id should be deduped");
  assert(feed.includes("other sender same client id"), "different sender + same client_id should be kept");
  assert.strictEqual(env.feedMessages().length, 2, "only two distinct messages should render");
});

test("CORE-07: a new server message id reusing an aged client_id is rendered", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  env.emit(msg("m1", 1, "hum_a", "Alice", "cid-reuse", "first"));
  env.emit(msg("m2", 3, "hum_a", "Alice", "cid-reuse", "legitimate reuse after eviction"));
  await flush();
  const feed = env.feedText();
  assert(feed.includes("first"), "first message should render");
  assert(feed.includes("legitimate reuse after eviction"), "new server message id with a reused client_id must render");
  assert.strictEqual(env.feedMessages().length, 2, "both distinct server messages should be visible");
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
  env.emit(msg("mb2", 1, "hum_a", "Alice", "cb2", "# Title\n\n### Sub\n\n- a\n- b\n\n1. one\n2. two\n\n> quoted\n\n---"));
  await flush();
  const body = lastMsgBody(env);
  ["H1", "H2", "H3", "H4", "H5", "H6"].forEach((tag) => {
    assert.strictEqual(byTag(body, tag).length, 0, "message markdown must not emit " + tag);
  });
  const headings = findAll(body, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("md-heading"));
  assert.strictEqual(headings.length, 2, "should render two styled markdown heading blocks");
  assert.strictEqual(textOf(headings[0]), "Title", "first heading text");
  assert(String(headings[0].className).split(/\s+/).includes("md-h1"), "first heading keeps h1 visual class");
  assert.strictEqual(textOf(headings[1]), "Sub", "second heading text");
  assert(String(headings[1].className).split(/\s+/).includes("md-h3"), "second heading keeps h3 visual class");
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
  assert(quotes.some((n) => textOf(n).includes("Attachment: report final.pdf")), "reply quote falls back to attachment name");
  assert(!quotes.some((n) => textOf(n).includes("📎")), "reply quote must not use decorative emoji");
  // local reply bar also shows attachment snippet for a file-only message
  const replyBtns = findAll(feed, (n) => n.nodeType === 1 &&
    String(n.className || "").split(/\s+/).includes("reply-btn"));
  replyBtns[0].dispatchEvent("click", {});
  const snippetEl = env.doc.getElementById("reply-snippet");
  assert(String(snippetEl.textContent).includes("Attachment: report final.pdf"), "reply bar snippet shows attachment name");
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

test("UI-03: mermaid modal has visible controls, traps focus, and inerts background", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src + '"></svg>' }); }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "```mermaid\nflowchart LR\n A-->B\n```", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  const trigger = feed.querySelectorAll(".mermaid-diagram")[0];
  assert(!!trigger, "diagram trigger exists");
  trigger.dispatchEvent("click", {});
  await flush(20);
  const overlay = env.doc.getElementById("diagram-modal");
  const app = env.doc.getElementById("app");
  const closeBtn = env.doc.getElementById("diagram-close");
  const sourceBtn = env.doc.getElementById("diagram-source-toggle");
  const sourcePre = env.doc.getElementById("diagram-modal-source");
  assert.strictEqual(overlay.hidden, false, "overlay opens");
  assert(app.getAttribute("inert") !== null, "background app becomes inert");
  assert.strictEqual(app.getAttribute("aria-hidden"), "true", "background app is aria-hidden");
  assert.strictEqual(env.doc.activeElement, closeBtn, "focus moves into modal close control");
  assert(sourcePre.hidden, "modal source starts hidden");

  env.doc.getElementById("diagram-zoom-in").dispatchEvent("click", {});
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1.25)", "zoom-in control works");
  env.doc.getElementById("diagram-zoom-out").dispatchEvent("click", {});
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1)", "zoom-out control works");
  env.doc.getElementById("diagram-zoom-in").dispatchEvent("click", {});
  env.doc.getElementById("diagram-zoom-reset").dispatchEvent("click", {});
  assert.strictEqual(env.doc.getElementById("diagram-zoom").style.transform, "translate(0px, 0px) scale(1)", "reset control works");

  sourceBtn.dispatchEvent("click", {});
  await flush();
  assert.strictEqual(sourcePre.hidden, false, "modal source toggle shows source");
  assert(String(sourcePre.textContent).includes("flowchart LR"), "modal source contains diagram source");
  assert.strictEqual(sourceBtn.getAttribute("aria-expanded"), "true", "source button aria-expanded true");
  assert.strictEqual(sourceBtn.getAttribute("aria-label"), "Hide Mermaid source", "source button label toggles");
  sourceBtn.dispatchEvent("click", {});
  assert.strictEqual(sourcePre.hidden, true, "source toggle hides source again");
  assert.strictEqual(sourceBtn.getAttribute("aria-expanded"), "false", "source button aria-expanded false");

  sourceBtn.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, closeBtn, "Tab wraps from last modal control to first");
  closeBtn.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: true, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, sourceBtn, "Shift+Tab wraps from first modal control to last");

  closeBtn.dispatchEvent("click", {});
  assert.strictEqual(overlay.hidden, true, "close button closes modal");
  assert(app.getAttribute("inert") === null, "inert removed on close");
  assert(app.getAttribute("aria-hidden") === null, "aria-hidden removed on close");
  assert.strictEqual(env.doc.activeElement, trigger, "focus returns to diagram trigger");
});

test("UI-03: modal source pane consumes wheel/pointer events and joins focus trap", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src + '"></svg>' }); }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "```mermaid\nflowchart LR\n A-->B\n```", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  feed.querySelectorAll(".mermaid-diagram")[0].dispatchEvent("click", {});
  await flush(20);
  const overlay = env.doc.getElementById("diagram-modal");
  const sourcePre = env.doc.getElementById("diagram-modal-source");
  const sourceBtn = env.doc.getElementById("diagram-source-toggle");
  const zoomCanvas = env.doc.getElementById("diagram-zoom");
  sourceBtn.dispatchEvent("click", {});
  assert.strictEqual(sourcePre.hidden, false, "source pane is visible");

  // Wheel over source must scroll natively, not zoom or preventDefault.
  let prevented = false;
  overlay.dispatchEvent("wheel", { target: sourcePre, deltaY: -1, preventDefault() { prevented = true; } });
  assert(!prevented, "wheel over source pane must not be prevented");
  assert.strictEqual(zoomCanvas.style.transform, "translate(0px, 0px) scale(1)", "wheel over source pane must not zoom");

  // Wheel over canvas still zooms.
  overlay.dispatchEvent("wheel", { target: zoomCanvas, deltaY: -1, preventDefault() {} });
  assert.strictEqual(zoomCanvas.style.transform, "translate(0px, 0px) scale(1.25)", "wheel over canvas still zooms");
  overlay.dispatchEvent("wheel", { target: zoomCanvas, deltaY: 1, preventDefault() {} });
  assert.strictEqual(zoomCanvas.style.transform, "translate(0px, 0px) scale(1)", "zoom restored to 1");

  // Pointerdown over source must not begin canvas dragging or preventDefault.
  prevented = false;
  overlay.dispatchEvent("pointerdown", {
    target: sourcePre, button: 0, clientX: 10, clientY: 10,
    preventDefault() { prevented = true; }
  });
  assert(!prevented, "pointerdown over source pane must not be prevented");
  assert(!overlay.classList.contains("dragging"), "pointerdown over source pane must not start dragging");

  // Source pane is in the modal focus trap order when visible.
  sourceBtn.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, sourcePre, "Tab moves from source button to source pane");
  sourcePre.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("diagram-close"), "Tab wraps from source pane to close");
  env.doc.getElementById("diagram-close").focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: true, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, sourcePre, "Shift+Tab wraps from close to source pane");
});

test("UI-03: modal focus restores to live diagram trigger after feed re-render", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src + '"></svg>' }); }
  };
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "```mermaid\nflowchart LR\n A-->B\n```", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  const oldTrigger = feed.querySelectorAll(".mermaid-diagram")[0];
  oldTrigger.dispatchEvent("click", {});
  await flush(20);
  env.emit(msg("m2", 2, "hum_b", "Bob", "c2", "message while modal open"));
  await flush(50);
  const liveTrigger = feed.querySelectorAll(".mermaid-diagram")[0];
  assert(!!liveTrigger && liveTrigger !== oldTrigger, "feed re-render replaces the diagram trigger");
  env.doc.getElementById("diagram-close").dispatchEvent("click", {});
  assert.strictEqual(env.doc.activeElement, liveTrigger, "focus restores to live diagram trigger after re-render");
  assert(env.doc.activeElement !== oldTrigger, "detached trigger is not focused");

  // Sensible fallback when every live diagram is gone.
  liveTrigger.dispatchEvent("click", {});
  await flush(20);
  feed.replaceChildren();
  env.doc.getElementById("diagram-close").dispatchEvent("click", {});
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("chat-input"), "fallback focuses visible composer when no diagram remains");
});

test("UI-focus: snapshot and ack updates keep focus on live diagram", async (assert) => {
  const mermaidMock = {
    initialize() {},
    render(id, src) { return Promise.resolve({ svg: '<svg data-src="' + src + '"></svg>' }); }
  };
  const participants = [
    { id: "hum_me", name: "Me", kind: "human", online: true },
    { id: "hum_a", name: "Alice", kind: "human", online: true, last_read_seq: 0 }
  ];
  const env = await createApp({
    mermaid: mermaidMock,
    participants,
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "```mermaid\nflowchart LR\n A-->B\n```", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  const trigger = feed.querySelectorAll(".mermaid-diagram")[0];
  trigger.dispatchEvent("click", {});
  await flush(20);
  env.doc.getElementById("diagram-close").dispatchEvent("click", {});
  assert(env.doc.activeElement === trigger, "modal close focuses live diagram");
  const firstMsg = feed.querySelectorAll(".msg")[0];

  env.emit({ type: "ack", member: { id: "hum_a", name: "Alice", kind: "human", online: true, last_read_seq: 1 } });
  await flush();
  const liveAfterAck = feed.querySelectorAll(".mermaid-diagram")[0];
  assert(env.doc.activeElement === liveAfterAck, "ack keeps focus on live diagram");
  assert(env.doc.activeElement !== env.doc.body, "ack does not drop focus to BODY");
  assert(feed.querySelectorAll(".msg")[0] === firstMsg, "ack updates in place without rebuilding feed");

  env.docEvent("visibilitychange", {});
  await flush(40);
  const liveAfterSnapshot = feed.querySelectorAll(".mermaid-diagram")[0];
  assert(env.doc.activeElement === liveAfterSnapshot, "snapshot refresh keeps focus on live diagram");
  assert(feed.contains(env.doc.activeElement), "focused diagram remains connected after snapshot");
  assert(feed.querySelectorAll(".msg")[0] === firstMsg, "snapshot refresh updates in place without rebuilding feed");
});

test("UI-focus: feed rebuild preserves focus on equivalent non-modal feed control", async (assert) => {
  const env = await createApp({
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "hello", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  const oldReply = feed.querySelectorAll(".reply-btn")[0];
  oldReply.focus();
  assert(env.doc.activeElement === oldReply, "reply button starts focused");

  env.emit({ type: "ack", member: { id: "hum_a", name: "Alice", kind: "human", online: true, last_read_seq: 1 } });
  await flush();
  assert(env.doc.activeElement === oldReply, "ack keeps the same focused feed control attached");
  assert(oldReply.parentNode !== null, "focused feed control is still connected after ack");

  env.emit(msg("m2", 2, "hum_b", "Bob", "c2", "new message"));
  await flush();
  const liveReply = feed.querySelectorAll(".msg")[0].querySelectorAll(".reply-btn")[0];
  assert(!!liveReply && liveReply !== oldReply, "feed rebuild creates a replacement reply button");
  assert(env.doc.activeElement === liveReply, "focus moves to equivalent replacement after rebuild");
  assert(env.doc.activeElement !== env.doc.body, "feed rebuild does not drop focus to BODY");
  assert(feed.contains(env.doc.activeElement), "focused replacement is inside the live feed");
});

test("UI-08/UI-14: mobile members sheet traps focus, inerts background, and resizes resync ARIA", async (assert) => {
  const participants = [
    { id: "hum_me", name: "Me", kind: "human", online: true },
    { id: "agt_b", name: "Bob", kind: "agent", online: true }
  ];
  const env = await createApp({ participants, historyMessages: [] });
  await flush(30);
  const toggle = env.doc.getElementById("members-toggle");
  const body = env.doc.body;
  const topbar = env.doc.getElementById("topbar");
  const chat = env.doc.getElementById("chat");
  const panel = env.doc.getElementById("members-panel");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "desktop starts expanded");

  env.setMobile(true);
  await flush();
  assert(!body.classList.contains("members-open"), "mobile starts closed after resize");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "false", "resize to mobile clears aria-expanded");
  assert.strictEqual(toggle.getAttribute("aria-label"), "Show members", "resize to mobile updates label");
  assert.strictEqual(toggle.getAttribute("title"), "Show members", "resize to mobile updates title");

  toggle.dispatchEvent("click", {});
  await flush();
  assert(body.classList.contains("members-open"), "mobile toggle opens sheet");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "sheet open sets aria-expanded");
  assert.strictEqual(panel.getAttribute("role"), "dialog", "open sheet has dialog role");
  assert.strictEqual(panel.getAttribute("aria-modal"), "true", "open sheet has aria-modal");
  assert(topbar.getAttribute("inert") !== null && chat.getAttribute("inert") !== null, "background is inert while sheet open");
  assert.strictEqual(topbar.getAttribute("aria-hidden"), "true", "topbar aria-hidden while sheet open");
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("members-close"), "sheet focus starts on close");

  const listBtns = env.doc.getElementById("members-list").querySelectorAll("button");
  assert(listBtns.length > 0, "member action buttons exist");
  const lastBtn = listBtns[listBtns.length - 1];
  lastBtn.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("members-close"), "Tab wraps to sheet close");
  env.doc.getElementById("members-close").focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: true, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, lastBtn, "Shift+Tab wraps to last sheet action");

  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  await flush();
  assert(!body.classList.contains("members-open"), "Escape closes sheet");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "false", "Escape updates aria-expanded");
  assert.strictEqual(env.doc.activeElement, toggle, "Escape returns focus to toggle");
  assert(topbar.getAttribute("inert") === null && chat.getAttribute("inert") === null, "inert removed after close");
  assert(panel.getAttribute("role") === null && panel.getAttribute("aria-modal") === null, "dialog attrs removed after close");

  toggle.dispatchEvent("click", {});
  await flush();
  assert(body.classList.contains("members-open"), "sheet reopens");
  env.setMobile(false);
  await flush();
  assert(!body.classList.contains("members-open"), "resize to desktop closes mobile sheet state");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "true", "resize to desktop restores expanded state");
  assert.strictEqual(toggle.getAttribute("aria-label"), "Hide members", "resize to desktop restores hide label");
  assert(topbar.getAttribute("inert") === null && chat.getAttribute("inert") === null, "resize to desktop clears inert");
  assert(panel.getAttribute("role") === null && panel.getAttribute("aria-modal") === null, "resize to desktop clears dialog attrs");
});

test("UI-14: leaving while mobile sheet is open cleans sheet and resyncs toggle", async (assert) => {
  const env = await createApp({ mobile: true, historyMessages: [] });
  await flush(30);
  const toggle = env.doc.getElementById("members-toggle");
  const body = env.doc.body;
  toggle.dispatchEvent("click", {});
  await flush();
  assert(body.classList.contains("members-open"), "sheet open before leave");
  env.doc.getElementById("leave-btn").dispatchEvent("click", {});
  await flush(40);
  assert.strictEqual(env.doc.getElementById("join-view").hidden, false, "leave shows join view");
  assert(!body.classList.contains("members-open"), "leave removes members-open");
  assert.strictEqual(env.doc.getElementById("members-panel").getAttribute("role"), null, "leave removes dialog role");
  assert.strictEqual(env.doc.getElementById("topbar").getAttribute("inert"), null, "leave clears topbar inert");
  assert.strictEqual(env.doc.getElementById("chat").getAttribute("inert"), null, "leave clears chat inert");
  assert.strictEqual(toggle.getAttribute("aria-expanded"), "false", "leave resets mobile toggle expanded");
  assert.strictEqual(toggle.getAttribute("aria-label"), "Show members", "leave resets mobile toggle label");
  assert.strictEqual(toggle.getAttribute("title"), "Show members", "leave resets mobile toggle title");
});

test("UI-09: dismissing reply bar or file chip moves focus to composer or attach button", async (assert) => {
  const env = await createApp({
    historyMessages: [{
      id: "m1", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "hello", created_at: "2026-12-18T00:00:01Z"
    }]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  const replyBtn = feed.querySelectorAll(".reply-btn")[0];
  replyBtn.dispatchEvent("click", {});
  const replyCancel = env.doc.getElementById("reply-cancel");
  replyCancel.focus();
  replyCancel.dispatchEvent("click", {});
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("chat-input"), "reply cancel returns focus to chat input");

  const fi = env.doc.getElementById("file-input");
  fi.files = [{ name: "small.txt", size: 12, type: "text/plain" }];
  fi.dispatchEvent("change", {});
  await flush();
  const fileClear = env.doc.getElementById("file-clear");
  fileClear.focus();
  fileClear.dispatchEvent("click", {});
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("attach-btn"), "file clear returns focus to attach button");
});

test("UI-13: mention listbox exposes option ids and aria-activedescendant", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    participants: [
      { id: "hum_b", name: "Bob", kind: "human" },
      { id: "hum_c", name: "Carol", kind: "human" }
    ]
  });
  await flush(30);
  const input = env.doc.getElementById("chat-input");
  input.value = "@";
  input.selectionStart = 1;
  input.selectionEnd = 1;
  input.dispatchEvent("input", {});
  await flush();
  const menu = env.doc.getElementById("mention-menu");
  assert.strictEqual(menu.hidden, false, "mention menu opens");
  assert.strictEqual(input.getAttribute("aria-expanded"), "true", "input expanded while open");
  const options = menu.querySelectorAll("li");
  assert.strictEqual(options.length, 2, "two mention options rendered");
  const firstId = options[0].getAttribute("id");
  const secondId = options[1].getAttribute("id");
  assert(firstId && secondId && firstId !== secondId, "options have distinct ids");
  assert.strictEqual(input.getAttribute("aria-activedescendant"), firstId, "active descendant points to first option");
  input.dispatchEvent("keydown", { key: "ArrowDown", preventDefault() {} });
  await flush();
  const optionsAfter = menu.children;
  assert.strictEqual(input.getAttribute("aria-activedescendant"), optionsAfter[1].getAttribute("id"), "active descendant updates on ArrowDown");
  input.dispatchEvent("keydown", { key: "Escape", preventDefault() {} });
  assert.strictEqual(menu.hidden, true, "Escape closes mention menu");
  assert.strictEqual(input.getAttribute("aria-expanded"), "false", "aria-expanded false after close");
  assert.strictEqual(input.getAttribute("aria-activedescendant"), null, "active descendant cleared after close");
});

test("UI-16: history error renders an actionable Retry button and shows loading while retrying", async (assert) => {
  let attempt = 0;
  let resolveRetry;
  const env = await createApp({
    autoOpen: false,
    historyHandler: () => {
      attempt += 1;
      if (attempt === 1) return Promise.resolve(fakeResponse({ message: "boom" }, 500));
      return new Promise((resolve) => { resolveRetry = resolve; });
    }
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  assert(env.feedText().includes("Could not load room history"), "first failure shows error copy");
  const retryBtn = byTag(feed, "BUTTON").find((b) => textOf(b) === "Retry");
  assert(!!retryBtn, "Retry button is present");
  retryBtn.dispatchEvent("click", {});
  await flush(5);
  assert(env.feedText().includes("Loading messages..."), "retry switches to loading state");
  resolveRetry(fakeResponse({
    messages: [{
      id: "m_retry", seq: 1, from_id: "hum_a", from: "Alice", from_kind: "human",
      body: "loaded after retry", created_at: "2026-12-18T00:00:01Z"
    }]
  }));
  await flush(30);
  assert(env.feedText().includes("loaded after retry"), "retry success renders history");
  assert(!env.feedText().includes("Could not load room history"), "error copy cleared after retry");
});

test("UI-19: client rejects message over 16384 UTF-8 bytes before fetching", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const input = env.doc.getElementById("chat-input");
  input.value = "😀".repeat(5000);
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert.strictEqual(env.messageCalls.length, 0, "oversize UTF-8 message must not call send API");
  assert(env.feedText().includes("too large") && env.feedText().includes("16384 bytes"), "clear byte-limit feedback shown");
  assert.strictEqual(input.value, "😀".repeat(5000), "input preserved after byte-limit rejection");
});

test("CORE-05: WebSocket open refreshes stale CSRF token", async (assert) => {
  let sessionCalls = 0;
  const env = await createApp({
    autoOpen: false,
    sessionHandler: () => {
      sessionCalls += 1;
      return fakeResponse({
        member: { id: "hum_me", name: "Me", kind: "human", online: true },
        room: { id: "room1", name: "Room One" },
        csrf_token: sessionCalls === 1 ? "csrf-old" : "csrf-new"
      });
    }
  });
  await flush(30);
  env.open();
  await flush(40);
  assert(sessionCalls >= 2, "WS onopen refreshes session");
  env.doc.getElementById("chat-input").value = "after reconnect";
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert(env.messageCalls.length === 1, "message sent after reconnect");
  assert.strictEqual(env.messageCalls[0].options.headers["X-CSRF-Token"], "csrf-new", "send uses refreshed CSRF");
});

test("CORE-05: csrf_failed response refreshes session and retries once", async (assert) => {
  let sessionCalls = 0;
  const env = await createApp({
    autoOpen: false,
    sessionHandler: () => {
      sessionCalls += 1;
      return fakeResponse({
        member: { id: "hum_me", name: "Me", kind: "human", online: true },
        room: { id: "room1", name: "Room One" },
        csrf_token: sessionCalls === 1 ? "csrf-old" : "csrf-new"
      });
    },
    messageHandler: (e, path, opts) => {
      if (opts.headers["X-CSRF-Token"] === "csrf-old") {
        return Promise.resolve(fakeResponse({ code: "csrf_failed", message: "stale csrf" }, 403));
      }
      return Promise.resolve(fakeResponse({
        id: "m_csrf", seq: 2, client_id: "c", from_id: "hum_me", from: "Me", from_kind: "human",
        body: "retried after csrf", created_at: "2026-12-18T00:00:02Z"
      }));
    }
  });
  await flush(30);
  env.doc.getElementById("chat-input").value = "retry me";
  env.doc.getElementById("chat-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(50);
  assert.strictEqual(env.messageCalls.length, 2, "csrf_failed triggers exactly one retry");
  assert.strictEqual(env.messageCalls[0].options.headers["X-CSRF-Token"], "csrf-old", "first attempt used old CSRF");
  assert.strictEqual(env.messageCalls[1].options.headers["X-CSRF-Token"], "csrf-new", "retry used refreshed CSRF");
  assert(env.feedText().includes("retried after csrf"), "retried message rendered");
  assert(!env.feedText().includes("Send failed"), "no failure notice after successful retry");
});

test("CORE-05: failed leave does not clear local session", async (assert) => {
  let fail = true;
  const env = await createApp({
    historyMessages: [],
    leaveHandler: () => fail
      ? fakeResponse({ code: "boom", message: "nope" }, 500)
      : fakeResponse({ ok: true })
  });
  await flush(30);
  env.doc.getElementById("leave-btn").dispatchEvent("click", {});
  await flush(30);
  assert.strictEqual(env.doc.getElementById("room-view").hidden, false, "failed leave keeps room view");
  assert.strictEqual(env.doc.getElementById("join-view").hidden, true, "failed leave does not show join view");
  assert(env.feedText().includes("Leave failed"), "failed leave shows feedback");
  assert.strictEqual(env.leaveCalls.length, 1, "leave request attempted");
  fail = false;
  env.doc.getElementById("leave-btn").dispatchEvent("click", {});
  await flush(30);
  assert.strictEqual(env.leaveCalls.length, 2, "leave can be retried");
  assert.strictEqual(env.doc.getElementById("join-view").hidden, false, "successful leave shows join view");
  assert.strictEqual(env.doc.getElementById("room-view").hidden, true, "successful leave hides room view");
});

test("CORE-06: authoritative participants snapshot missing owner clears stale ownership", async (assert) => {
  const participants = [
    { id: "hum_me", name: "Me", kind: "human", online: true },
    { id: "agt_b", name: "Bob", kind: "agent", online: true, owner: { id: "hum_a", name: "Alice" } }
  ];
  const env = await createApp({ participants, historyMessages: [] });
  await flush(30);
  const memberText = () => textOf(env.doc.getElementById("members-list"));
  assert(memberText().includes("owned by Alice"), "owner initially shown");
  participants[1] = { id: "agt_b", name: "Bob", kind: "agent", online: true };
  env.docEvent("visibilitychange", {});
  await flush(30);
  assert(!memberText().includes("owned by Alice"), "omitted owner in snapshot clears stale owner");
  assert(env.doc.getElementById("members-list").querySelectorAll(".claim-btn").length === 1, "claim button returns after owner clears");
});

test("CORE-06: owner event with missing or null owner clears stale ownership", async (assert) => {
  const participants = [
    { id: "hum_me", name: "Me", kind: "human", online: true },
    { id: "agt_b", name: "Bob", kind: "agent", online: true, owner: { id: "hum_a", name: "Alice" } }
  ];
  const env = await createApp({ participants, historyMessages: [] });
  await flush(30);
  const memberText = () => textOf(env.doc.getElementById("members-list"));
  assert(memberText().includes("owned by Alice"), "owner initially shown");
  env.emit({ type: "owner", member: { id: "agt_b", name: "Bob", kind: "agent", online: true } });
  await flush();
  assert(!memberText().includes("owned by Alice"), "owner event missing owner clears stale owner");
  assert(env.doc.getElementById("members-list").querySelectorAll(".claim-btn").length === 1, "claim button appears when owner clears");
  env.emit({ type: "owner", member: { id: "agt_b", name: "Bob", kind: "agent", online: true, owner: { id: "hum_a", name: "Alice" } } });
  await flush();
  assert(memberText().includes("owned by Alice"), "owner event restores owner");
  env.emit({ type: "owner", member: { id: "agt_b", name: "Bob", kind: "agent", online: true, owner: null } });
  await flush();
  assert(!memberText().includes("owned by Alice"), "owner event with null owner clears owner");
});

test("Keep UI: ephemeral header opens modal, validates, posts with CSRF, and closes", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const btn = env.doc.getElementById("keep-btn");
  const label = env.doc.getElementById("keep-label");
  const modal = env.doc.getElementById("keep-modal");
  const input = env.doc.getElementById("keep-name");
  const error = env.doc.getElementById("keep-error");
  const app = env.doc.getElementById("app");
  assert(btn.hidden === false, "keep button visible for human");
  assert.strictEqual(label.textContent, "Keep", "ephemeral label is Keep");
  assert(String(btn.getAttribute("aria-label") || "").includes("Keep"), "accessible name states Keep action");
  assert(btn.classList.contains("kept") === false, "ephemeral button not marked kept");

  btn.focus();
  btn.dispatchEvent("click", {});
  assert.strictEqual(modal.hidden, false, "keep modal opens");
  assert(app.getAttribute("inert") !== null, "app becomes inert while modal open");
  assert.strictEqual(env.doc.activeElement, input, "focus moves to name input");

  input.value = "Bad_Name";
  env.doc.getElementById("keep-form").dispatchEvent("submit", { preventDefault() {} });
  await flush();
  assert.strictEqual(env.keepCalls.length, 0, "invalid name does not POST");
  assert.strictEqual(error.hidden, false, "inline validation error shown");
  assert(String(error.textContent).length > 0, "inline validation error has text");
  assert.strictEqual(modal.hidden, false, "modal stays open on invalid name");

  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  assert.strictEqual(modal.hidden, true, "Escape closes keep modal");
  assert.strictEqual(env.doc.activeElement, btn, "Escape returns focus to keep trigger");
  assert(app.getAttribute("inert") === null, "inert cleared on close");

  btn.dispatchEvent("click", {});
  input.value = "my-chat";
  env.doc.getElementById("keep-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert.strictEqual(env.keepCalls.length, 1, "valid submit POSTs once");
  const call = env.keepCalls[0];
  assert.strictEqual(call.path, "/api/v1/keep", "keep endpoint path");
  assert.strictEqual(call.options.method, "POST", "keep uses POST");
  assert.strictEqual(call.options.headers["X-CSRF-Token"], "csrf-test", "keep sends CSRF header");
  assert.strictEqual(call.options.headers["Content-Type"], "application/json", "keep sends JSON");
  assert(call.body && call.body.name === "my-chat", "keep POST body carries name");
  assert.strictEqual(modal.hidden, true, "modal closes on success");
  assert.strictEqual(label.textContent, "Kept", "header label becomes Kept");
  assert(String(btn.getAttribute("aria-label") || "").includes("my-chat"), "kept accessible name includes slug");
  assert(String(btn.getAttribute("title") || "").includes("my-chat"), "kept title includes slug");
  assert(btn.classList.contains("kept"), "kept class applied");
  assert.strictEqual(env.doc.activeElement, btn, "focus returns to Keep button after success");
});

test("Keep UI: kept session shows Kept and unkeep confirm requires Cancel or confirm", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    session: {
      member: { id: "hum_me", name: "Me", kind: "human", online: true },
      room: { id: "room1", name: "Room One" },
      csrf_token: "csrf-test",
      kept_as: "my-chat"
    }
  });
  const btn = env.doc.getElementById("keep-btn");
  const label = env.doc.getElementById("keep-label");
  const modal = env.doc.getElementById("unkeep-modal");
  const app = env.doc.getElementById("app");
  assert.strictEqual(label.textContent, "Kept", "kept session renders Kept");
  assert(String(btn.getAttribute("aria-label") || "").includes("my-chat"), "kept session name includes slug");
  assert(String(btn.getAttribute("title") || "").includes("my-chat"), "kept session title includes slug");

  btn.focus();
  btn.dispatchEvent("click", {});
  assert.strictEqual(modal.hidden, false, "unkeep confirmation opens");
  assert(app.getAttribute("inert") !== null, "app inert during unkeep confirmation");
  assert.strictEqual(env.doc.activeElement, env.doc.getElementById("unkeep-cancel"), "safe cancel control gets focus");
  env.doc.getElementById("unkeep-cancel").dispatchEvent("click", {});
  await flush();
  assert.strictEqual(modal.hidden, true, "Cancel closes unkeep dialog");
  assert.strictEqual(env.keepCalls.length, 0, "Cancel does not call DELETE");
  assert.strictEqual(label.textContent, "Kept", "Cancel leaves kept state");
  assert.strictEqual(env.doc.activeElement, btn, "Cancel returns focus to keep button");

  btn.dispatchEvent("click", {});
  env.doc.getElementById("unkeep-confirm").dispatchEvent("click", {});
  await flush(30);
  assert.strictEqual(env.keepCalls.length, 1, "confirm sends one DELETE");
  assert.strictEqual(env.keepCalls[0].path, "/api/v1/keep", "unkeep endpoint path");
  assert.strictEqual(env.keepCalls[0].options.method, "DELETE", "unkeep uses DELETE");
  assert.strictEqual(env.keepCalls[0].options.headers["X-CSRF-Token"], "csrf-test", "unkeep sends CSRF header");
  assert.strictEqual(modal.hidden, true, "unkeep dialog closes after success");
  assert.strictEqual(label.textContent, "Keep", "header returns to Keep");
  assert(!btn.classList.contains("kept"), "kept class removed");
  assert.strictEqual(env.doc.activeElement, btn, "focus returns to keep button after unkeep");
});

test("Keep UI: server error stays in keep dialog as text", async (assert) => {
  const env = await createApp({
    historyMessages: [],
    keepHandler: () => fakeResponse({ code: "name_taken", message: "kept chat \"my-chat\" already exists" }, 409)
  });
  const btn = env.doc.getElementById("keep-btn");
  const modal = env.doc.getElementById("keep-modal");
  const input = env.doc.getElementById("keep-name");
  const error = env.doc.getElementById("keep-error");
  btn.dispatchEvent("click", {});
  input.value = "my-chat";
  env.doc.getElementById("keep-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(30);
  assert.strictEqual(env.keepCalls.length, 1, "request attempted");
  assert.strictEqual(modal.hidden, false, "dialog stays open on server error");
  assert.strictEqual(error.hidden, false, "server error rendered");
  assert(String(error.textContent).includes("already exists"), "server error text shown");
  assert.strictEqual(env.doc.getElementById("keep-label").textContent, "Keep", "header stays Keep on error");
  assert.strictEqual(env.doc.activeElement, input, "focus remains in dialog after server error");
});

test("Keep UI: Escape and Cancel are ignored while keep dialog request is busy", async (assert) => {
  let resolveKeep;
  const env = await createApp({
    historyMessages: [],
    keepHandler: () => new Promise((resolve) => { resolveKeep = resolve; })
  });
  const btn = env.doc.getElementById("keep-btn");
  const modal = env.doc.getElementById("keep-modal");
  const input = env.doc.getElementById("keep-name");
  const label = env.doc.getElementById("keep-label");
  btn.dispatchEvent("click", {});
  input.value = "my-chat";
  env.doc.getElementById("keep-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(5);
  assert.strictEqual(env.keepCalls.length, 1, "one request in flight");
  assert.strictEqual(modal.hidden, false, "modal open while request pending");

  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  env.doc.getElementById("keep-cancel").dispatchEvent("click", {});
  env.doc.getElementById("keep-form").dispatchEvent("submit", { preventDefault() {} });
  await flush(5);
  assert.strictEqual(modal.hidden, false, "Escape and Cancel ignored while busy");
  assert.strictEqual(env.keepCalls.length, 1, "duplicate submit blocked while busy");

  resolveKeep(fakeResponse({ kept_as: "my-chat" }));
  await flush(30);
  assert.strictEqual(modal.hidden, true, "modal closes when request resolves");
  assert.strictEqual(label.textContent, "Kept", "header updates to Kept");
  assert.strictEqual(env.keepCalls.length, 1, "still only one request");
  assert.strictEqual(env.doc.activeElement, btn, "focus returns to keep button");
});

test("Keep UI: long-poll fallback refreshes kept status from session", async (assert) => {
  let keptAs = "";
  const env = await createApp({
    autoOpen: false,
    historyMessages: [],
    sessionHandler: () => fakeResponse({
      member: { id: "hum_me", name: "Me", kind: "human", online: true },
      room: { id: "room1", name: "Room One" },
      csrf_token: "csrf-test",
      kept_as: keptAs
    }),
    waitHandler: () => new Promise(() => {})
  });
  const btn = env.doc.getElementById("keep-btn");
  const label = env.doc.getElementById("keep-label");
  assert(env.ws, "WebSocket should be attempted first");
  env.ws.onclose({});
  await flush(60);
  assert(env.waitCalls.length >= 1, "long-poll fallback started");
  assert.strictEqual(label.textContent, "Keep", "fallback starts ephemeral");

  keptAs = "fallback-chat";
  let presence = null;
  env.intervals.forEach((iv) => { if (iv.delay === 10000) presence = iv; });
  assert(!!presence, "presence snapshot interval exists");
  presence.fn();
  await flush(60);
  assert.strictEqual(label.textContent, "Kept", "polling session refresh updates Keep to Kept");
  assert(String(btn.getAttribute("title") || "").includes("fallback-chat"), "kept slug updated in title");

  keptAs = "";
  presence.fn();
  await flush(60);
  assert.strictEqual(label.textContent, "Keep", "polling session refresh clears Kept after unkeep");
});

test("Keep UI: realtime keep event updates header without stealing focus", async (assert) => {
  const env = await createApp({ historyMessages: [] });
  const btn = env.doc.getElementById("keep-btn");
  const label = env.doc.getElementById("keep-label");
  const input = env.doc.getElementById("chat-input");
  input.focus();
  assert.strictEqual(env.doc.activeElement, input, "composer focused before event");
  env.emit({ type: "keep", kept_as: "team-chat" });
  await flush();
  assert.strictEqual(label.textContent, "Kept", "event updates label to Kept");
  assert(String(btn.getAttribute("title") || "").includes("team-chat"), "event updates slug title");
  assert.strictEqual(env.doc.activeElement, input, "keep event keeps focus in composer");

  env.emit({ type: "keep", kept_as: "" });
  await flush();
  assert.strictEqual(label.textContent, "Keep", "empty event returns label to Keep");
  assert.strictEqual(env.doc.activeElement, input, "unkeep event keeps focus in composer");

  env.emit({ type: "keep" });
  await flush();
  assert.strictEqual(label.textContent, "Keep", "omitted kept_as also clears kept state");
});


function rawMsg(id, seq, fromID, from, body, extra) {
  return Object.assign({
    id,
    seq,
    from_id: fromID,
    from,
    from_kind: fromID.indexOf("agt_") === 0 ? "agent" : "human",
    body,
    created_at: "2026-12-18T00:00:00Z"
  }, extra || {});
}

function liveMsg(env, mid) {
  const feed = env.doc.getElementById("feed");
  return feed.querySelectorAll(".msg").find((n) => n.getAttribute("data-mid") === mid) || null;
}

function expectedTimestamp(iso) {
  return new Date(iso).toLocaleString([], {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit", timeZoneName: "short"
  });
}

test("Edit UI: own human message shows Edit/Delete buttons with accessible labels; others do not", async (assert) => {
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_me", "Me", "mine"),
      rawMsg("m2", 2, "hum_a", "Alice", "theirs"),
      rawMsg("m3", 3, "agt_b", "Bot", "agent text"),
      rawMsg("m4", 4, "hum_me", "Me", "", { deleted_at: "2026-12-18T00:10:00Z" })
    ]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  const own = liveMsg(env, "m1");
  const editBtn = own.querySelectorAll(".edit-btn")[0];
  const deleteBtn = own.querySelectorAll(".delete-btn")[0];
  assert(!!editBtn && !!deleteBtn, "own message has edit and delete buttons");
  assert.strictEqual(editBtn.tagName, "BUTTON", "edit is a real button");
  assert.strictEqual(deleteBtn.tagName, "BUTTON", "delete is a real button");
  assert.strictEqual(editBtn.getAttribute("aria-label"), "Edit message", "edit aria-label");
  assert.strictEqual(deleteBtn.getAttribute("aria-label"), "Delete message", "delete aria-label");
  assert(!!editBtn.getAttribute("title"), "edit title tooltip");
  assert(!!deleteBtn.getAttribute("title"), "delete title tooltip");
  const editIcon = editBtn.querySelectorAll(".icon")[0];
  assert(!!editIcon && editIcon.getAttribute("aria-hidden") === "true", "edit icon is decorative");
  assert.strictEqual(editIcon.textContent, "\uf040", "edit uses pencil glyph");
  const deleteIcon = deleteBtn.querySelectorAll(".icon")[0];
  assert(!!deleteIcon && deleteIcon.getAttribute("aria-hidden") === "true", "delete icon is decorative");
  assert.strictEqual(deleteIcon.textContent, "\uf1f8", "delete uses trash glyph");
  ["m2", "m3", "m4"].forEach((mid) => {
    const node = liveMsg(env, mid);
    assert.strictEqual(node.querySelectorAll(".edit-btn").length, 0, mid + " has no edit button");
    assert.strictEqual(node.querySelectorAll(".delete-btn").length, 0, mid + " has no delete button");
  });
});

test("Edit UI: Edit opens labelled textarea prefilled; Cancel, Escape, and blur restore focus", async (assert) => {
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_me", "Me", "original line 1\nline 2"),
      rawMsg("m2", 2, "hum_me", "Me", "second own")
    ]
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  let form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  assert(!!form, "edit form opens");
  const label = form.querySelectorAll("label")[0];
  const textarea = form.querySelectorAll(".edit-input")[0];
  assert(!!label && !!textarea, "edit form has label and textarea");
  assert.strictEqual(label.getAttribute("for"), textarea.id, "label points at textarea");
  assert(String(textOf(label)).toLowerCase().includes("edit"), "label names edit field");
  assert.strictEqual(textarea.value, "original line 1\nline 2", "textarea prefilled with raw body");
  assert.strictEqual(env.doc.activeElement, textarea, "focus moves to textarea");
  assert.strictEqual(textarea.selectionStart, textarea.value.length, "caret at end start");
  assert.strictEqual(textarea.selectionEnd, textarea.value.length, "caret at end");
  const saveBtn = form.querySelectorAll(".save-btn")[0];
  const cancelBtn = form.querySelectorAll(".cancel-btn")[0];
  assert(textOf(saveBtn) === "Save" && textOf(cancelBtn) === "Cancel", "Save and Cancel buttons present");

  cancelBtn.click();
  await flush(10);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 0, "Cancel closes editor");
  assert(env.feedText().includes("original line 1"), "Cancel restores original body");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1").querySelectorAll(".edit-btn")[0], "Cancel returns focus to edit button");
  assert.strictEqual(env.editCalls.length, 0, "Cancel does not PATCH");

  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  const textarea2 = form.querySelectorAll(".edit-input")[0];
  textarea2.dispatchEvent("keydown", { key: "Escape", preventDefault() {} });
  await flush(10);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 0, "Escape closes editor");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1").querySelectorAll(".edit-btn")[0], "Escape returns focus to edit button");
  assert.strictEqual(env.editCalls.length, 0, "Escape does not PATCH");

  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  form.dispatchEvent("focusout", { relatedTarget: env.doc.getElementById("chat-input") });
  await flush(10);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 0, "blur outside closes editor");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1").querySelectorAll(".edit-btn")[0], "blur returns focus to edit button");
  assert.strictEqual(env.editCalls.length, 0, "blur does not PATCH");

  // Starting another edit cancels the previous one without saving.
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  liveMsg(env, "m2").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 1, "only one editor open");
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form")[0].querySelectorAll(".edit-input")[0].value, "second own", "second edit is active");
  assert(env.feedText().includes("original line 1"), "previous message restored after implicit cancel");
  assert.strictEqual(env.editCalls.length, 0, "switching edits does not save the previous one");
});

test("Edit UI: Save PATCHes with CSRF, disables buttons while saving, renders edited label, returns focus", async (assert) => {
  const pending = { resolve: null };
  const env = await createApp({
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", "before")],
    editHandler: (e, path, opts, parsed) => {
      pending.path = path;
      pending.opts = opts;
      pending.parsed = parsed;
      return new Promise((resolve) => { pending.resolve = () => resolve(fakeResponse({
        id: "m1", seq: 1, from_id: "hum_me", from: "Me", from_kind: "human",
        body: parsed.body, created_at: "2026-12-18T00:00:00Z", edited_at: "2026-12-18T01:02:03Z"
      })); });
    }
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  const form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  const textarea = form.querySelectorAll(".edit-input")[0];
  const saveBtn = form.querySelectorAll(".save-btn")[0];
  const cancelBtn = form.querySelectorAll(".cancel-btn")[0];
  textarea.value = "  after  ";
  saveBtn.click();
  await flush(5);
  assert.strictEqual(env.editCalls.length, 1, "one PATCH sent");
  assert.strictEqual(saveBtn.disabled, true, "Save disabled while saving");
  assert.strictEqual(cancelBtn.disabled, true, "Cancel disabled while saving");
  assert.strictEqual(pending.path, "/api/v1/messages/m1", "PATCH path uses message id");
  assert.strictEqual(pending.opts.method, "PATCH", "PATCH method used");
  assert.strictEqual(pending.opts.headers["Content-Type"], "application/json", "PATCH sends JSON content type");
  assert.strictEqual(pending.opts.headers["X-CSRF-Token"], "csrf-test", "PATCH sends CSRF header");
  assert.strictEqual(pending.parsed.body, "after", "body trimmed before PATCH");
  pending.resolve();
  await flush(30);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 0, "editor closes after save");
  assert(!env.feedText().includes("before"), "old body replaced");
  assert(env.feedText().includes("after"), "new body rendered");
  const edited = env.doc.getElementById("feed").querySelectorAll(".msg-edited")[0];
  assert(!!edited, "edited label rendered");
  assert.strictEqual(textOf(edited), "edited", "edited label text");
  assert.strictEqual(edited.getAttribute("title"), expectedTimestamp("2026-12-18T01:02:03Z"), "edited title is human-readable timestamp");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1"), "focus returns to edited message");
});

test("Edit UI: empty and failed saves keep editor open with inline error and original state", async (assert) => {
  const env = await createApp({
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", "before")],
    editHandler: () => Promise.resolve(fakeResponse({ code: "boom", message: "save failed" }, 500))
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  let form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  let textarea = form.querySelectorAll(".edit-input")[0];
  textarea.value = "changed";
  form.querySelectorAll(".save-btn")[0].click();
  await flush(30);
  assert.strictEqual(env.editCalls.length, 1, "failed save attempted once");
  form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  assert(!!form, "editor stays open after failed save");
  const error = form.querySelectorAll(".edit-error")[0];
  assert(!!error && error.hidden === false, "inline error visible after failed save");
  assert(textOf(error).includes("save failed"), "server error text shown inline");
  textarea = form.querySelectorAll(".edit-input")[0];
  assert.strictEqual(textarea.value, "changed", "draft preserved after failed save");
  assert.strictEqual(form.querySelectorAll(".save-btn")[0].disabled, false, "Save re-enabled after failure");

  textarea.value = "   ";
  form.querySelectorAll(".save-btn")[0].click();
  await flush(10);
  assert.strictEqual(env.editCalls.length, 1, "empty save does not PATCH");
  form = env.doc.getElementById("feed").querySelectorAll(".edit-form")[0];
  assert(!!form, "editor stays open after empty save");
  assert(form.querySelectorAll(".edit-error")[0].hidden === false, "empty save shows inline error");
  assert(textOf(form.querySelectorAll(".edit-error")[0]).toLowerCase().includes("body"), "error mentions message body");

  form.querySelectorAll(".cancel-btn")[0].click();
  await flush(10);
  assert(env.feedText().includes("before"), "original message unchanged after rejected saves");
});

test("Delete UI: dialog opens with semantics, Cancel/Escape close, confirm DELETEs and shows tombstone", async (assert) => {
  const env = await createApp({
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", "bye secret")],
    deleteHandler: () => Promise.resolve(fakeResponse({
      id: "m1", seq: 1, from_id: "hum_me", from: "Me", from_kind: "human",
      body: "", created_at: "2026-12-18T00:00:00Z", deleted_at: "2026-12-19T00:00:00Z"
    }))
  });
  await flush(30);
  const modal = env.doc.getElementById("delete-modal");
  const app = env.doc.getElementById("app");
  const cancelBtn = env.doc.getElementById("delete-cancel");
  const confirmBtn = env.doc.getElementById("delete-confirm");
  liveMsg(env, "m1").querySelectorAll(".delete-btn")[0].click();
  await flush(5);
  assert.strictEqual(modal.hidden, false, "delete dialog opens");
  assert(app.getAttribute("inert") !== null, "app inert while delete dialog open");
  assert.strictEqual(env.doc.activeElement, cancelBtn, "safe Cancel gets initial focus");

  // Focus trap.
  cancelBtn.focus();
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, confirmBtn, "Tab moves to Delete");
  env.docEvent("keydown", { key: "Tab", shiftKey: false, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, cancelBtn, "Tab wraps to Cancel");
  env.docEvent("keydown", { key: "Tab", shiftKey: true, preventDefault() {} });
  assert.strictEqual(env.doc.activeElement, confirmBtn, "Shift+Tab wraps to Delete");

  cancelBtn.click();
  await flush(5);
  assert.strictEqual(modal.hidden, true, "Cancel closes dialog");
  assert.strictEqual(app.getAttribute("inert"), null, "inert removed");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1").querySelectorAll(".delete-btn")[0], "Cancel returns focus to delete trigger");
  assert.strictEqual(env.deleteCalls.length, 0, "Cancel does not call DELETE");

  liveMsg(env, "m1").querySelectorAll(".delete-btn")[0].click();
  env.docEvent("keydown", { key: "Escape", preventDefault() {} });
  await flush(5);
  assert.strictEqual(modal.hidden, true, "Escape closes dialog");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1").querySelectorAll(".delete-btn")[0], "Escape returns focus to delete trigger");
  assert.strictEqual(env.deleteCalls.length, 0, "Escape does not call DELETE");

  liveMsg(env, "m1").querySelectorAll(".delete-btn")[0].click();
  confirmBtn.click();
  await flush(30);
  assert.strictEqual(env.deleteCalls.length, 1, "confirm sends one DELETE");
  assert.strictEqual(env.deleteCalls[0].path, "/api/v1/messages/m1", "DELETE path uses message id");
  assert.strictEqual(env.deleteCalls[0].options.method, "DELETE", "DELETE method");
  assert.strictEqual(env.deleteCalls[0].options.headers["X-CSRF-Token"], "csrf-test", "DELETE sends CSRF header");
  assert.strictEqual(modal.hidden, true, "dialog closes after confirmed delete");
  assert.strictEqual(app.getAttribute("inert"), null, "inert cleared after confirmed delete");
  const tomb = liveMsg(env, "m1");
  assert(!!tomb, "tombstone keeps message slot");
  assert(env.feedText().includes("This message was deleted"), "tombstone text shown");
  assert.strictEqual(textOf(tomb.querySelectorAll(".msg-tombstone")[0]), "This message was deleted", "tombstone line text");
  const deletedLabel = tomb.querySelectorAll(".msg-deleted")[0];
  assert(!!deletedLabel && textOf(deletedLabel) === "deleted", "deleted label shown with tombstone");
  assert.strictEqual(tomb.querySelectorAll(".edit-btn").length, 0, "deleted message hides edit");
  assert.strictEqual(tomb.querySelectorAll(".delete-btn").length, 0, "deleted message hides delete");
  assert.strictEqual(tomb.querySelectorAll(".reply-btn").length, 0, "deleted message hides reply");
  assert.strictEqual(tomb.querySelectorAll(".attachment").length, 0, "deleted message hides attachment");
  assert(!env.feedText().includes("bye secret"), "deleted body removed from UI");
  assert.strictEqual(env.doc.activeElement, tomb, "focus lands on tombstone after actions removed");
});

test("Delete UI: failed delete keeps dialog open with error text", async (assert) => {
  const env = await createApp({
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", "keep me")],
    deleteHandler: () => Promise.resolve(fakeResponse({ code: "boom", message: "delete failed" }, 500))
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".delete-btn")[0].click();
  env.doc.getElementById("delete-confirm").click();
  await flush(30);
  const modal = env.doc.getElementById("delete-modal");
  assert.strictEqual(modal.hidden, false, "dialog stays open on failure");
  const error = env.doc.getElementById("delete-error");
  assert(error.hidden === false && textOf(error).includes("delete failed"), "delete error shown as text");
  assert.strictEqual(env.doc.getElementById("delete-confirm").disabled, false, "Delete re-enabled after failure");
  assert(env.feedText().includes("keep me"), "message not tombstoned on failed delete");
});

test("Delete UI: reply quote shows tombstone text and jump still works; deleted attachment hidden", async (assert) => {
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_me", "Me", "", {
        deleted_at: "2026-12-18T00:10:00Z",
        attachment: { id: "f_secret", name: "secret.txt", size: 5, mime: "text/plain" }
      }),
      rawMsg("m2", 2, "hum_a", "Alice", "quoting", {
        reply_to: { id: "m1", from: "Me", from_kind: "human", body: "", attachment: { id: "f_secret", name: "secret.txt", size: 5, mime: "text/plain" }, deleted: true }
      })
    ]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  const tomb = liveMsg(env, "m1");
  assert.strictEqual(feed.querySelectorAll(".attachment").length, 0, "deleted attachment card is not rendered");
  assert.strictEqual(tomb.querySelectorAll(".edit-btn").length, 0, "deleted own message has no edit action");
  assert.strictEqual(tomb.querySelectorAll(".delete-btn").length, 0, "deleted own message has no delete action");
  assert.strictEqual(tomb.querySelectorAll(".reply-btn").length, 0, "deleted message has no reply action");
  const quote = liveMsg(env, "m2").querySelectorAll(".reply-quote")[0];
  assert(!!quote, "reply quote rendered");
  const quoteBody = quote.querySelectorAll(".reply-quote-body")[0];
  assert.strictEqual(textOf(quoteBody), "This message was deleted", "deleted reply quote shows tombstone text");
  quote.click();
  assert(tomb.classList.contains("msg-flash"), "jump to deleted target flashes tombstone");
});

test("message_update: edit replaces bubble in place without scroll jump or focus loss; unknown id ignored", async (assert) => {
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_me", "Me", "one"),
      rawMsg("m2", 2, "hum_a", "Alice", "two")
    ]
  });
  await flush(30);
  const feed = env.doc.getElementById("feed");
  feed.scrollHeight = 1000;
  feed.clientHeight = 400;
  feed.scrollTop = 120;
  const input = env.doc.getElementById("chat-input");
  input.focus();
  const oldNode = liveMsg(env, "m1");
  const sibling = liveMsg(env, "m2");
  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_me", "Me", "one edited", { edited_at: "2026-12-18T02:00:00Z" })
  });
  await flush(30);
  assert.strictEqual(feed.scrollTop, 120, "scroll position preserved on in-place update");
  assert.strictEqual(env.doc.activeElement, input, "focus outside bubble preserved");
  const nextNode = liveMsg(env, "m1");
  assert(!!nextNode && nextNode !== oldNode, "target bubble re-rendered");
  assert.strictEqual(liveMsg(env, "m2"), sibling, "sibling bubble untouched (no full feed rebuild)");
  assert(env.feedText().includes("one edited"), "edited body rendered from event");
  assert.strictEqual(textOf(nextNode.querySelectorAll(".msg-edited")[0]), "edited", "edited label shown from event");
  assert.strictEqual(nextNode.querySelectorAll(".msg-edited")[0].getAttribute("title"), expectedTimestamp("2026-12-18T02:00:00Z"), "edited timestamp title");

  const beforeText = env.feedText();
  env.emit({
    type: "message_update",
    message: rawMsg("m_missing", 99, "hum_me", "Me", "ghost", { edited_at: "2026-12-18T02:01:00Z" })
  });
  await flush(10);
  assert.strictEqual(env.feedText(), beforeText, "unknown message update ignored");
  assert.strictEqual(feed.querySelectorAll(".msg").length, 2, "unknown update does not add a bubble");
  assert.strictEqual(liveMsg(env, "m1"), nextNode, "unknown update does not re-render existing bubbles");
});

test("message_update: remote edit keeps local draft, local save wins; remote delete closes editor", async (assert) => {
  const env = await createApp({
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", "original")],
    editHandler: (e, path, opts, parsed) => Promise.resolve(fakeResponse(
      rawMsg("m1", 1, "hum_me", "Me", parsed.body, { edited_at: "2026-12-18T02:00:00Z" })
    ))
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  let textarea = env.doc.getElementById("feed").querySelectorAll(".edit-input")[0];
  textarea.value = "local draft";
  textarea.dispatchEvent("input", {});
  assert.strictEqual(env.doc.activeElement, textarea, "editor focused");
  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_me", "Me", "remote edit", { edited_at: "2026-12-18T01:30:00Z" })
  });
  await flush(20);
  textarea = env.doc.getElementById("feed").querySelectorAll(".edit-input")[0];
  assert(!!textarea, "editor stays open while editing after remote edit");
  assert.strictEqual(textarea.value, "local draft", "local draft preserved after remote edit");
  assert.strictEqual(env.doc.activeElement, textarea, "focus stays in editor");
  env.doc.getElementById("feed").querySelectorAll(".edit-form")[0].querySelectorAll(".save-btn")[0].click();
  await flush(30);
  assert.strictEqual(env.editCalls.length, 1, "local save PATCHes");
  assert(env.editCalls[0].body.body === "local draft", "local draft sent");
  assert(env.feedText().includes("local draft"), "local save wins in UI");
  assert(!env.feedText().includes("remote edit"), "remote edit overwritten by local save");

  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  textarea = env.doc.getElementById("feed").querySelectorAll(".edit-input")[0];
  textarea.value = "draft before remote delete";
  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_me", "Me", "", { deleted_at: "2026-12-18T03:00:00Z" })
  });
  await flush(30);
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-form").length, 0, "remote delete closes editor");
  assert.strictEqual(env.doc.getElementById("feed").querySelectorAll(".edit-input").length, 0, "textarea removed");
  assert(env.feedText().includes("This message was deleted"), "remote delete shows tombstone");
  assert.strictEqual(textOf(liveMsg(env, "m1").querySelectorAll(".msg-deleted")[0]), "deleted", "deleted label shown");
  assert.strictEqual(env.doc.activeElement, liveMsg(env, "m1"), "focus lands on tombstone after remote delete");
  assert.strictEqual(env.editCalls.length, 1, "remote delete does not send PATCH");
});

test("History sync: reconnect merges authoritative edits and deletes into existing bubbles and quotes", async (assert) => {
  let serverMessages = [
    rawMsg("m1", 1, "hum_me", "Me", "old parent"),
    rawMsg("m2", 2, "hum_b", "Bob", "reply body", {
      reply_to: { id: "m1", from: "Me", from_kind: "human", body: "old parent" }
    }),
    rawMsg("m3", 3, "hum_a", "Alice", "unrelated sibling")
  ];
  const env = await createApp({
    autoOpen: false,
    participants: [
      { id: "hum_me", name: "Me", kind: "human", online: true },
      { id: "hum_b", name: "Bob", kind: "human", online: true },
      { id: "hum_a", name: "Alice", kind: "human", online: true }
    ],
    historyHandler: () => Promise.resolve(fakeResponse({ messages: serverMessages }))
  });
  await flush(30);
  assert(env.feedText().includes("old parent"), "initial history rendered");
  const feed = env.doc.getElementById("feed");
  feed.scrollHeight = 1000;
  feed.clientHeight = 400;
  feed.scrollTop = 140;
  const input = env.doc.getElementById("chat-input");
  input.focus();
  const sibling = liveMsg(env, "m3");

  // Reconnect history returns changed parent only; local reply must be rescrubbed/updated.
  serverMessages = [
    rawMsg("m1", 1, "hum_me", "Me", "new parent", { edited_at: "2026-12-18T04:05:06Z" }),
    rawMsg("m3", 3, "hum_a", "Alice", "unrelated sibling")
  ];
  env.open();
  await flush(60);
  assert(env.feedText().includes("new parent"), "reconnect history applies edit to existing bubble");
  assert(!env.feedText().includes("old parent"), "old edited body removed after reconnect merge");
  const edited = liveMsg(env, "m1").querySelectorAll(".msg-edited")[0];
  assert(!!edited && textOf(edited) === "edited", "edited label shown after reconnect merge");
  assert.strictEqual(edited.getAttribute("title"), expectedTimestamp("2026-12-18T04:05:06Z"), "edited timestamp title after reconnect merge");
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "new parent", "reply quote updated by history merge");
  assert.strictEqual(feed.scrollTop, 140, "scroll preserved on reconnect edit merge");
  assert.strictEqual(env.doc.activeElement, input, "focus preserved on reconnect edit merge");
  assert.strictEqual(liveMsg(env, "m3"), sibling, "unrelated bubble not rebuilt on reconnect edit merge");

  // Reconnect history returns tombstone parent only; local quote must become tombstone.
  serverMessages = [
    rawMsg("m1", 1, "hum_me", "Me", "", {
      deleted_at: "2026-12-18T05:00:00Z",
      attachment: { id: "f_secret", name: "secret.txt", size: 3, mime: "text/plain" }
    }),
    rawMsg("m3", 3, "hum_a", "Alice", "unrelated sibling")
  ];
  env.open();
  await flush(60);
  assert(env.feedText().includes("This message was deleted"), "reconnect history applies delete tombstone");
  assert(!env.feedText().includes("new parent"), "old parent body removed after reconnect delete");
  assert.strictEqual(liveMsg(env, "m1").querySelectorAll(".attachment").length, 0, "deleted attachment hidden after reconnect");
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "This message was deleted", "reply quote tombstone after history delete");
  assert.strictEqual(feed.scrollTop, 140, "scroll preserved on reconnect delete merge");
  assert.strictEqual(env.doc.activeElement, input, "focus preserved on reconnect delete merge");
});

test("message_update: live edit/delete updates reply quotes and keeps unrelated editors open", async (assert) => {
  const parentAttachment = { id: "f_1", name: "doc.txt", size: 3, mime: "text/plain" };
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_a", "Alice", "parent old", { attachment: parentAttachment }),
      rawMsg("m2", 2, "hum_b", "Bob", "bob reply", {
        reply_to: { id: "m1", from: "Alice", from_kind: "human", body: "parent old", attachment: parentAttachment }
      }),
      rawMsg("m3", 3, "hum_me", "Me", "my reply", {
        reply_to: { id: "m1", from: "Alice", from_kind: "human", body: "parent old", attachment: parentAttachment }
      })
    ]
  });
  await flush(30);
  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_a", "Alice", "parent new", {
      edited_at: "2026-12-18T03:00:00Z", attachment: parentAttachment
    })
  });
  await flush(20);
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "parent new", "live edit updates quote on other message");
  assert.strictEqual(textOf(liveMsg(env, "m3").querySelectorAll(".reply-quote-body")[0]), "parent new", "live edit updates own message quote");

  liveMsg(env, "m3").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  const feed = env.doc.getElementById("feed");
  let form = feed.querySelectorAll(".edit-form")[0];
  let ta = form.querySelectorAll(".edit-input")[0];
  ta.value = "keep this draft";
  ta.dispatchEvent("input", {});
  assert.strictEqual(env.doc.activeElement, ta, "editor focused before delete update");

  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_a", "Alice", "", { deleted_at: "2026-12-18T03:10:00Z" })
  });
  await flush(20);
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "This message was deleted", "live delete scrubs quote on other message");
  assert(env.feedText().includes("This message was deleted"), "parent tombstone rendered");
  form = feed.querySelectorAll(".edit-form")[0];
  assert(!!form, "unrelated editor stays open after live delete");
  ta = form.querySelectorAll(".edit-input")[0];
  assert.strictEqual(ta.value, "keep this draft", "draft preserved after live delete");
  assert.strictEqual(env.doc.activeElement, ta, "editor focus preserved after live delete");
  assert.strictEqual(textOf(liveMsg(env, "m3").querySelectorAll(".reply-quote-body")[0]), "This message was deleted", "quote inside open editor refreshes without closing it");
});

test("Edit/Delete UI: local responses update reply quotes in other messages", async (assert) => {
  const env = await createApp({
    historyMessages: [
      rawMsg("m1", 1, "hum_me", "Me", "before"),
      rawMsg("m2", 2, "hum_b", "Bob", "reply", {
        reply_to: { id: "m1", from: "Me", from_kind: "human", body: "before" }
      })
    ],
    editHandler: (e, path, opts, parsed) => Promise.resolve(fakeResponse(
      rawMsg("m1", 1, "hum_me", "Me", parsed.body, { edited_at: "2026-12-18T07:00:00Z" })
    )),
    deleteHandler: () => Promise.resolve(fakeResponse(
      rawMsg("m1", 1, "hum_me", "Me", "", { deleted_at: "2026-12-18T07:10:00Z" })
    ))
  });
  await flush(30);
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(10);
  const ta = env.doc.getElementById("feed").querySelectorAll(".edit-input")[0];
  ta.value = "after";
  env.doc.getElementById("feed").querySelectorAll(".save-btn")[0].click();
  await flush(30);
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "after", "local PATCH updates reply quotes");

  liveMsg(env, "m1").querySelectorAll(".delete-btn")[0].click();
  env.doc.getElementById("delete-confirm").click();
  await flush(30);
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "This message was deleted", "local DELETE updates reply quotes");
});

test("Long-poll fallback: wait timeout and periodic history merge apply edits/deletes", async (assert) => {
  let serverMessages = [
    rawMsg("m1", 1, "hum_a", "Alice", "poll old"),
    rawMsg("m2", 2, "hum_b", "Bob", "poll reply", {
      reply_to: { id: "m1", from: "Alice", from_kind: "human", body: "poll old" }
    })
  ];
  let resolveWait = null;
  let waitCount = 0;
  const env = await createApp({
    autoOpen: false,
    historyHandler: () => Promise.resolve(fakeResponse({ messages: serverMessages })),
    waitHandler: () => {
      waitCount += 1;
      if (waitCount === 1) {
        return new Promise((resolve) => { resolveWait = () => resolve(fakeResponse({ messages: [] })); });
      }
      return new Promise(() => {});
    }
  });
  await flush(30);
  assert(env.feedText().includes("poll old"), "initial history rendered");
  assert(env.ws, "WebSocket attempted first");
  env.ws.onclose({});
  await flush(60);
  assert(env.waitCalls.length >= 1, "long-poll started");
  assert(!!resolveWait, "first wait pending");

  serverMessages = [
    rawMsg("m1", 1, "hum_a", "Alice", "poll edited", { edited_at: "2026-12-18T06:00:00Z" }),
    rawMsg("m2", 2, "hum_b", "Bob", "poll reply", {
      reply_to: { id: "m1", from: "Alice", from_kind: "human", body: "poll edited" }
    })
  ];
  resolveWait();
  await flush(80);
  assert(env.feedText().includes("poll edited"), "wait timeout history merge applies edit");
  assert(!env.feedText().includes("poll old"), "old poll body removed");
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "poll edited", "poll fallback updates reply quote after edit");

  let pollTimer = null;
  env.intervals.forEach((iv) => { if (iv.delay === 5000) pollTimer = iv; });
  assert(!!pollTimer, "periodic polling history merge interval exists");
  serverMessages = [
    rawMsg("m1", 1, "hum_a", "Alice", "", { deleted_at: "2026-12-18T06:10:00Z" }),
    rawMsg("m2", 2, "hum_b", "Bob", "poll reply", {
      reply_to: { id: "m1", from: "Alice", from_kind: "human", body: "", deleted: true }
    })
  ];
  pollTimer.fn();
  await flush(80);
  assert(env.feedText().includes("This message was deleted"), "periodic poll merge applies delete");
  assert.strictEqual(textOf(liveMsg(env, "m2").querySelectorAll(".reply-quote-body")[0]), "This message was deleted", "poll fallback updates reply quote after delete");
});

test("Edit UI: Mermaid message edits as text and re-renders diagram after save; delete removes diagram", async (assert) => {
  const calls = { render: [] };
  const mermaidMock = {
    initialize() {},
    render(id, src) {
      calls.render.push(src);
      return Promise.resolve({ svg: '<svg data-src="' + src.replace(/"/g, "&quot;") + '"></svg>' });
    }
  };
  const original = "before\n\n```mermaid\nflowchart LR\n  A-->B\n```";
  const env = await createApp({
    mermaid: mermaidMock,
    historyMessages: [rawMsg("m1", 1, "hum_me", "Me", original)],
    editHandler: (e, path, opts, parsed) => Promise.resolve(fakeResponse(
      rawMsg("m1", 1, "hum_me", "Me", parsed.body, { edited_at: "2026-12-18T02:00:00Z" })
    ))
  });
  await flush(50);
  const feed = env.doc.getElementById("feed");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 1, "initial diagram renders");
  liveMsg(env, "m1").querySelectorAll(".edit-btn")[0].click();
  await flush(20);
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 0, "diagram removed while editing");
  const textarea = feed.querySelectorAll(".edit-input")[0];
  assert.strictEqual(textarea.value, original, "raw Mermaid source prefilled in editor");
  textarea.value = "after\n\n```mermaid\nflowchart LR\n  C-->D\n```";
  feed.querySelectorAll(".save-btn")[0].click();
  await flush(80);
  assert.strictEqual(env.editCalls.length, 1, "Mermaid edit saved");
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 1, "diagram re-rendered after save");
  assert(feed.querySelectorAll(".mermaid-diagram").length === 1, "diagram trigger present after save");
  assert(textOf(feed.querySelectorAll(".mermaid-diagram")[0]).includes("C-->D"), "diagram uses new source");
  assert(env.feedText().includes("after"), "text around diagram updated");
  assert(!env.feedText().includes("before"), "old text removed");

  env.emit({
    type: "message_update",
    message: rawMsg("m1", 1, "hum_me", "Me", "", { deleted_at: "2026-12-18T03:00:00Z" })
  });
  await flush(30);
  assert.strictEqual(feed.querySelectorAll(".mermaid-block").length, 0, "tombstone removes diagram");
  assert.strictEqual(feed.querySelectorAll(".mermaid-diagram").length, 0, "no diagram trigger after delete");
  assert(env.feedText().includes("This message was deleted"), "tombstone shown after diagram delete");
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
