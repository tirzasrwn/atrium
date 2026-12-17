(function () {
  "use strict";

  const $ = function (id) { return document.getElementById(id); };

  const state = {
    page: document.body.dataset.page || "observer",
    roomId: document.body.dataset.roomId || "",
    session: null,
    room: null,
    participants: [],
    humans: [],
    threads: [],
    messages: [],
    tokens: [],
    filters: { from: "", to: "", type: "", thread_id: "" },
    oldestSeq: null,
    hasMore: false,
    activeTab: "monitor",
    events: null
  };

  const PAGE_SIZE = 200;

  let pendingToken = "";
  let refreshTimer = null;
  let refreshing = false;
  let loadOlderBusy = false;
  let filterVersion = 0;
  let noticeTimer = null;

  function isAdmin() {
    return !!(state.session && state.session.role === "admin");
  }

  function humanName() {
    return state.session && state.session.human ? state.session.human.name : "";
  }

  function ownAgentTargets() {
    const myName = humanName();
    if (!myName) return [];
    return state.participants.filter(function (p) { return p.owner === myName; });
  }

  function setConnection(text) {
    const el = $("connection");
    if (el) el.textContent = text;
  }

  function showNotice(message, isError) {
    const el = $("notice");
    if (!el) return;
    if (noticeTimer) clearTimeout(noticeTimer);
    const text = $("notice-text");
    if (text) {
      text.textContent = message || "";
    } else {
      el.textContent = message || "";
    }
    el.hidden = !message;
    el.classList.toggle("error", !!isError);
    if (message && !isError) {
      noticeTimer = setTimeout(function () {
        el.hidden = true;
      }, 4500);
    }
  }

  function confirmAction(message) {
    return window.confirm(message);
  }

  function showAuthMessage(message) {
    $("claim-view").hidden = true;
    $("app-view").hidden = true;
    $("auth-view").hidden = false;
    $("auth-message").textContent = message;
  }

  function formatTime(value) {
    if (!value) return "";
    const d = new Date(value);
    return Number.isNaN(d.getTime()) ? value : d.toLocaleString();
  }

  async function readJSON(res) {
    let data = null;
    const text = await res.text();
    if (text) {
      try { data = JSON.parse(text); } catch (_) { data = null; }
    }
    if (!res.ok) {
      const message = data && data.message ? data.message : "Request failed (" + res.status + ")";
      const err = new Error(message);
      if (data && data.code) err.code = data.code;
      throw err;
    }
    return data;
  }

  async function apiGet(path) {
    const res = await fetch(path, {
      credentials: "same-origin",
      headers: { "Accept": "application/json" }
    });
    return readJSON(res);
  }

  async function apiPost(path, body) {
    const headers = {
      "Accept": "application/json",
      "Content-Type": "application/json"
    };
    if (state.session && state.session.csrf_token) {
      headers["X-CSRF-Token"] = state.session.csrf_token;
    }
    const res = await fetch(path, {
      method: "POST",
      credentials: "same-origin",
      headers: headers,
      body: JSON.stringify(body || {})
    });
    if (res.status === 204) return null;
    return readJSON(res);
  }

  async function exchange(token, name) {
    const payload = { token: token };
    if (name) payload.name = name;
    const res = await fetch("/auth/exchange", {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "Accept": "application/json",
        "Content-Type": "application/json"
      },
      body: JSON.stringify(payload)
    });
    return readJSON(res);
  }

  async function loadSession() {
    state.session = await apiGet("/api/v1/auth/session");
  }

  async function loadRoom() {
    state.room = await apiGet("/api/v1/room");
    renderRoom();
  }

  async function loadParticipants() {
    const data = await apiGet("/api/v1/participants");
    state.participants = data.participants || [];
    renderParticipants();
    renderOwnAgents();
    renderNudgeOptions();
  }

  async function loadHumans() {
    const data = await apiGet("/api/v1/humans");
    state.humans = data.humans || [];
    renderHumans();
  }

  async function loadThreads() {
    const data = await apiGet("/api/v1/threads");
    state.threads = data.threads || [];
    renderFeed();
    renderNudgeThreads();
    renderManageThreads();
  }

  function messagesQuery(before) {
    const params = new URLSearchParams();
    params.set("limit", "200");
    params.set("order", "desc");
    if (before != null) params.set("before", String(before));
    const f = state.filters;
    ["from", "to", "type", "thread_id"].forEach(function (key) {
      const value = (f[key] || "").trim();
      if (value) params.set(key, value);
    });
    return params.toString();
  }

  function renderFilterStatus() {
    const el = $("filter-status");
    if (!el) return;
    const parts = [];
    const f = state.filters;
    ["from", "to", "type", "thread_id"].forEach(function (key) {
      if ((f[key] || "").trim()) parts.push(key + "=" + f[key].trim());
    });
    el.textContent = parts.length ? "Filters: " + parts.join(" · ") : "";
  }

  function mergeMessages(existing, incoming) {
    const byId = new Map();
    existing.forEach(function (msg) {
      byId.set(msg.id, msg);
    });
    incoming.forEach(function (msg) {
      byId.set(msg.id, msg);
    });
    return Array.from(byId.values()).sort(function (a, b) {
      return (a.seq || 0) - (b.seq || 0);
    });
  }

  function updateOldestSeq() {
    let oldest = null;
    for (const msg of state.messages) {
      if (msg.seq == null) continue;
      if (oldest === null || msg.seq < oldest) oldest = msg.seq;
    }
    state.oldestSeq = oldest;
  }

  function updateLoadOlderControl() {
    const btn = $("load-older-btn");
    if (!btn) return;
    btn.hidden = !state.hasMore;
    btn.disabled = !state.hasMore || state.oldestSeq == null || loadOlderBusy;
  }

  async function loadLatestMessages(reset) {
    const version = filterVersion;
    const data = await apiGet("/api/v1/messages?" + messagesQuery());
    if (version !== filterVersion) return;
    const incoming = data.messages || [];
    if (reset) {
      state.messages = mergeMessages([], incoming);
      state.hasMore = incoming.length === PAGE_SIZE;
    } else {
      const hadMessages = state.messages.length > 0;
      state.messages = mergeMessages(state.messages, incoming);
      if (!hadMessages) state.hasMore = incoming.length === PAGE_SIZE;
    }
    updateOldestSeq();
    renderFilterStatus();
    renderFeed();
  }

  async function loadMessages() {
    return loadLatestMessages(false);
  }

  async function loadOlderMessages() {
    if (loadOlderBusy || !state.hasMore || state.oldestSeq == null) return;
    loadOlderBusy = true;
    const version = filterVersion;
    updateLoadOlderControl();
    try {
      const data = await apiGet("/api/v1/messages?" + messagesQuery(state.oldestSeq));
      if (version !== filterVersion) return;
      const incoming = data.messages || [];
      state.messages = mergeMessages(state.messages, incoming);
      state.hasMore = incoming.length === PAGE_SIZE;
      updateOldestSeq();
      renderFeed();
    } finally {
      loadOlderBusy = false;
      updateLoadOlderControl();
    }
  }

  async function reloadMessagesForFilters() {
    filterVersion += 1;
    state.messages = [];
    state.oldestSeq = null;
    state.hasMore = false;
    renderFilterStatus();
    renderFeed();
    await loadLatestMessages(true);
  }

  async function loadTokens() {
    if (!isAdmin()) {
      state.tokens = [];
      renderTokens();
      return;
    }
    const data = await apiGet("/api/v1/admin/tokens");
    state.tokens = data.tokens || [];
    renderTokens();
  }

  async function refreshAll() {
    const tasks = [loadRoom(), loadParticipants(), loadHumans(), loadThreads(), loadMessages()];
    if (isAdmin()) tasks.push(loadTokens());
    await Promise.all(tasks);
  }

  function renderTopbar() {
    const admin = isAdmin();
    const badge = $("role-badge");
    if (badge) {
      badge.hidden = !state.session;
      badge.textContent = state.session ? (admin ? "Host" : "Observer") : "";
    }
    const pill = $("room-status-pill");
    if (pill) {
      if (state.room) {
        const paused = state.room.status === "paused";
        pill.hidden = false;
        pill.className = "pill " + (paused ? "paused" : "active");
        pill.textContent = paused ? "Room: Paused" : "Room: Active";
      } else {
        pill.hidden = true;
      }
    }
  }

  function showTab(name) {
    if (!isAdmin()) {
      name = "monitor";
      state.activeTab = "monitor";
    } else if (name !== "manage") {
      state.activeTab = "monitor";
    } else {
      state.activeTab = "manage";
    }
    const admin = isAdmin();
    $("view-tabs").hidden = !admin;
    $("tab-manage").hidden = !admin;
    $("tab-monitor").setAttribute("aria-selected", String(state.activeTab === "monitor"));
    $("tab-manage").setAttribute("aria-selected", String(state.activeTab === "manage"));
    $("monitor-view").hidden = state.activeTab !== "monitor";
    $("manage-view").hidden = state.activeTab !== "manage";
    if (state.activeTab === "manage") {
      loadTokens().catch(function () {});
    }
  }

  function renderRoom() {
    const room = state.room;
    if (!room) return;
    renderTopbar();
    const paused = room.status === "paused";
    const banner = $("room-banner");
    banner.hidden = !paused;
    banner.textContent = paused ? "Room is paused — agents cannot post or nudge until the host unpauses." : "";
    const meta = $("manage-room-meta");
    if (meta) meta.textContent = "Room " + room.id + " · " + room.status + " · host " + room.host_name;
    const roomIdInput = $("room-id-text");
    if (roomIdInput) roomIdInput.value = room.id || "";
    if (isAdmin()) {
      const pauseBtn = $("pause-btn");
      const unpauseBtn = $("unpause-btn");
      if (pauseBtn) pauseBtn.disabled = paused;
      if (unpauseBtn) unpauseBtn.disabled = !paused;
    }
  }

  async function runAction(fn, button) {
    if (button) button.disabled = true;
    try {
      await fn();
    } catch (err) {
      showNotice(err && err.message ? err.message : String(err), true);
    } finally {
      if (button) button.disabled = false;
    }
  }

  function makeDot(online) {
    const dot = document.createElement("span");
    dot.className = "dot " + (online ? "online" : "offline");
    dot.title = online ? "online" : "offline";
    return dot;
  }

  function renderParticipants() {
    const list = $("participants-list");
    if (!list) return;
    list.replaceChildren();
    if (!state.participants.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No participants yet.";
      list.append(li);
    } else {
      for (const p of state.participants) {
        const li = document.createElement("li");
        const info = document.createElement("div");
        info.className = "item-info";
        const title = document.createElement("div");
        title.className = "item-title";
        title.append(makeDot(p.online));
        title.append(document.createTextNode(p.name));
        const sub = document.createElement("div");
        sub.className = "muted";
        sub.textContent = (p.owner ? "owner " + p.owner : "no owner") +
          (p.muted ? " · muted" : "") + (p.online ? " · online" : " · offline");
        info.append(title, sub);
        li.append(info);
        list.append(li);
      }
    }
    renderManageParticipants();
  }

  function renderOwnAgents() {
    const list = $("own-agents-list");
    if (!list) return;
    const own = ownAgentTargets();
    const count = $("own-agents-count");
    const empty = $("own-agents-empty");
    const composer = $("nudge-composer");
    if (count) count.textContent = own.length ? String(own.length) : "";
    if (empty) empty.hidden = own.length > 0;
    if (composer) composer.hidden = own.length === 0;
    list.replaceChildren();
    for (const p of own) {
      const li = document.createElement("li");
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.append(makeDot(p.online));
      title.append(document.createTextNode(p.name));
      const sub = document.createElement("div");
      sub.className = "muted";
      sub.textContent = (p.online ? "online" : "offline") + (p.muted ? " · muted" : "");
      info.append(title, sub);
      li.append(info);

      const actions = document.createElement("div");
      actions.className = "item-actions";
      const muteBtn = document.createElement("button");
      muteBtn.type = "button";
      muteBtn.textContent = p.muted ? "Unmute" : "Mute";
      muteBtn.addEventListener("click", function () {
        const action = p.muted ? "unmute" : "mute";
        runAction(async function () {
          await apiPost("/api/v1/participants/" + encodeURIComponent(p.id) + "/" + action, {});
          await loadParticipants();
        }, muteBtn);
      });
      const nudgeBtn = document.createElement("button");
      nudgeBtn.type = "button";
      nudgeBtn.textContent = "Nudge";
      nudgeBtn.addEventListener("click", function () {
        const select = $("nudge-participant");
        if (select && Array.from(select.options).some(function (o) { return o.value === p.name; })) {
          select.value = p.name;
          renderNudgeThreads();
        }
        const body = $("nudge-body");
        if (body) body.focus();
      });
      actions.append(muteBtn, nudgeBtn);
      li.append(actions);
      list.append(li);
    }
  }

  function renderManageParticipants() {
    const list = $("manage-participants-list");
    if (!list || !isAdmin()) return;
    list.replaceChildren();
    if (!state.participants.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No participants yet.";
      list.append(li);
      return;
    }
    for (const p of state.participants) {
      const li = document.createElement("li");
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.append(makeDot(p.online));
      title.append(document.createTextNode(p.name));
      const sub = document.createElement("div");
      sub.className = "muted";
      sub.textContent = (p.owner ? "owner " + p.owner : "no owner") +
        (p.muted ? " · muted" : "") + (p.online ? " · online" : " · offline");
      info.append(title, sub);
      li.append(info);

      const actions = document.createElement("div");
      actions.className = "item-actions";
      const muteBtn = document.createElement("button");
      muteBtn.type = "button";
      muteBtn.textContent = p.muted ? "Unmute" : "Mute";
      muteBtn.addEventListener("click", function () {
        const action = p.muted ? "unmute" : "mute";
        runAction(async function () {
          await apiPost("/api/v1/participants/" + encodeURIComponent(p.id) + "/" + action, {});
          await loadParticipants();
        }, muteBtn);
      });
      const kickBtn = document.createElement("button");
      kickBtn.type = "button";
      kickBtn.className = "danger";
      kickBtn.textContent = "Kick";
      kickBtn.addEventListener("click", function () {
        if (!confirmAction("Kick " + p.name + "? Their token is revoked immediately; history stays.")) return;
        runAction(async function () {
          await apiPost("/api/v1/participants/" + encodeURIComponent(p.id) + "/kick", {});
          showNotice("Kicked " + p.name + ".");
          await Promise.all([loadParticipants(), loadHumans()]);
        }, kickBtn);
      });
      actions.append(muteBtn, kickBtn);
      li.append(actions);
      list.append(li);
    }
  }

  function renderHumans() {
    const names = $("humans-datalist");
    if (names) {
      names.replaceChildren();
      for (const h of state.humans) {
        const opt = document.createElement("option");
        opt.value = h.name;
        names.append(opt);
      }
    }
    const count = $("humans-count");
    if (count) count.textContent = state.humans.length ? String(state.humans.length) : "";

    const sidebar = $("humans-list");
    if (sidebar) {
      sidebar.replaceChildren();
      if (!state.humans.length) {
        const li = document.createElement("li");
        li.className = "muted";
        li.textContent = "No humans yet.";
        sidebar.append(li);
      } else {
        for (const h of state.humans) {
          const li = document.createElement("li");
          const info = document.createElement("div");
          info.className = "item-info";
          const title = document.createElement("div");
          title.className = "item-title";
          title.append(makeDot(h.online));
          title.append(document.createTextNode(h.name));
          const sub = document.createElement("div");
          sub.className = "muted";
          const agents = Array.isArray(h.agents) && h.agents.length ? " · agents: " + h.agents.join(", ") : "";
          sub.textContent = (h.role || "human") + (h.online ? " · online" : " · offline") + agents;
          info.append(title, sub);
          li.append(info);
          sidebar.append(li);
        }
      }
    }

    const manage = $("manage-humans-list");
    if (manage) {
      manage.replaceChildren();
      if (!isAdmin()) return;
      if (!state.humans.length) {
        const li = document.createElement("li");
        li.className = "muted";
        li.textContent = "No humans yet.";
        manage.append(li);
        return;
      }
      for (const h of state.humans) {
        const li = document.createElement("li");
        const info = document.createElement("div");
        info.className = "item-info";
        const title = document.createElement("div");
        title.className = "item-title";
        title.append(makeDot(h.online));
        title.append(document.createTextNode(h.name));
        const sub = document.createElement("div");
        sub.className = "muted";
        const agents = Array.isArray(h.agents) && h.agents.length ? " · agents: " + h.agents.join(", ") : "";
        sub.textContent = (h.role || "human") + (h.online ? " · online" : " · offline") + agents;
        info.append(title, sub);
        li.append(info);
        const actions = document.createElement("div");
        actions.className = "item-actions";
        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "danger";
        revokeBtn.textContent = "Revoke";
        revokeBtn.disabled = h.role === "host";
        revokeBtn.title = h.role === "host" ? "Host identity cannot be revoked" : "";
        revokeBtn.addEventListener("click", function () {
          if (!confirmAction("Revoke Web UI sessions for " + h.name + "? Their agents keep running until kicked.")) return;
          runAction(async function () {
            await apiPost("/api/v1/humans/" + encodeURIComponent(h.id) + "/revoke", {});
            showNotice("Revoked human " + h.name + ".");
            await Promise.all([loadHumans(), loadParticipants()]);
          }, revokeBtn);
        });
        actions.append(revokeBtn);
        li.append(actions);
        manage.append(li);
      }
    }
  }

  function plainSnippet(markdown, maxLen) {
    let text = String(markdown || "");
    text = text.replace(/```[\s\S]*?```/g, " ");
    text = text.replace(/`([^`]*)`/g, "$1");
    text = text.replace(/!\[[^\]]*\]\([^)]*\)/g, " ");
    text = text.replace(/\[([^\]]*)\]\([^)]*\)/g, "$1");
    text = text.replace(/[#>*_~|]+/g, " ");
    text = text.replace(/\s+/g, " ").trim();
    if (!text) return "";
    if (text.length > maxLen) return text.slice(0, Math.max(1, maxLen - 1)).trim() + "…";
    return text;
  }

  function threadTitle(threadId, messages) {
    const root = messages.find(function (m) { return m.id === threadId; }) || null;
    if (root) {
      const snippet = plainSnippet(root.body, 80);
      return {
        title: "#" + root.seq + " · " + (root.from || "?") + " → " + (root.to || "?"),
        subtitle: snippet || "(no text)",
        root: root
      };
    }
    return { title: "Thread", subtitle: "Root message is outside the loaded page.", root: null };
  }

  function renderFeed() {
    const feed = $("feed");
    if (!feed) return;
    feed.replaceChildren();
    updateLoadOlderControl();
    renderNudgeThreads();
    const messages = state.messages.slice().sort(function (a, b) {
      return (a.seq || 0) - (b.seq || 0);
    });
    $("feed-count").textContent = messages.length + (messages.length === 1 ? " message" : " messages");
    if (!messages.length) {
      const p = document.createElement("p");
      p.className = "muted";
      p.textContent = "No messages yet.";
      feed.append(p);
      return;
    }
    const groups = new Map();
    for (const msg of messages) {
      const key = msg.thread_id || msg.id || "general";
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(msg);
    }
    const keys = Array.from(groups.keys()).sort(function (a, b) {
      return (groups.get(a)[0].seq || 0) - (groups.get(b)[0].seq || 0);
    });
    for (const key of keys) {
      const thread = state.threads.find(function (t) { return t.id === key; });
      const info = threadTitle(key, messages);
      const section = document.createElement("section");
      section.className = "thread";
      const head = document.createElement("div");
      head.className = "thread-head";
      const title = document.createElement("h3");
      title.className = "thread-title";
      title.textContent = info.title;
      title.title = "Thread ID: " + key;
      head.append(title);
      if (info.root && info.root.type) {
        const typeBadge = document.createElement("span");
        typeBadge.className = "badge type type-" + info.root.type;
        typeBadge.textContent = info.root.type;
        head.append(typeBadge);
      }
      if (info.root && info.root.status) {
        const statusBadge = document.createElement("span");
        statusBadge.className = "badge status " + info.root.status;
        statusBadge.textContent = info.root.status;
        head.append(statusBadge);
      }
      if (thread && thread.paused) {
        const badge = document.createElement("span");
        badge.className = "badge warn";
        badge.textContent = "paused";
        head.append(badge);
        if (isAdmin()) {
          const resumeBtn = document.createElement("button");
          resumeBtn.type = "button";
          resumeBtn.textContent = "Resume thread";
          resumeBtn.addEventListener("click", function () {
            runAction(async function () {
              await apiPost("/api/v1/admin/threads/" + encodeURIComponent(key) + "/resume", {});
              showNotice("Thread resumed.");
              await Promise.all([loadThreads(), loadMessages()]);
            }, resumeBtn);
          });
          head.append(resumeBtn);
        }
      }
      section.append(head);
      if (info.subtitle) {
        const subtitle = document.createElement("p");
        subtitle.className = "thread-subtitle";
        subtitle.textContent = info.subtitle;
        section.append(subtitle);
      }
      if (thread && thread.paused) {
        const warning = document.createElement("p");
        warning.className = "thread-warning";
        warning.textContent = "Thread paused: reply limit reached. New replies and nudges in this thread are blocked until resumed.";
        section.append(warning);
      }
      for (const msg of groups.get(key)) {
        section.append(renderMessage(msg));
      }
      feed.append(section);
    }
    renderManageThreads();
  }

  function renderManageThreads() {
    const list = $("paused-threads-list");
    if (!list || !isAdmin()) return;
    list.replaceChildren();
    const paused = state.threads.filter(function (t) { return t.paused; });
    if (!paused.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No paused threads.";
      list.append(li);
      return;
    }
    for (const t of paused) {
      const info = threadTitle(t.id, state.messages);
      const li = document.createElement("li");
      const wrap = document.createElement("div");
      wrap.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.textContent = info.title;
      const sub = document.createElement("div");
      sub.className = "muted";
      sub.textContent = info.subtitle || ("Thread ID " + t.id);
      wrap.append(title, sub);
      li.append(wrap);
      const actions = document.createElement("div");
      actions.className = "item-actions";
      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = "Resume thread";
      btn.addEventListener("click", function () {
        runAction(async function () {
          await apiPost("/api/v1/admin/threads/" + encodeURIComponent(t.id) + "/resume", {});
          showNotice("Thread resumed.");
          await Promise.all([loadThreads(), loadMessages()]);
        }, btn);
      });
      actions.append(btn);
      li.append(actions);
      list.append(li);
    }
  }

  function renderMessage(msg) {
    const article = document.createElement("article");
    article.className = "message" + (msg.id !== msg.thread_id ? " reply" : "");

    const meta = document.createElement("div");
    meta.className = "meta";
    const sender = document.createElement("span");
    sender.className = "sender";
    sender.textContent = (msg.from || "?") + " → " + (msg.to || "?");
    meta.append(sender);
    if (msg.type) {
      const typeBadge = document.createElement("span");
      typeBadge.className = "badge type type-" + msg.type;
      typeBadge.textContent = msg.type;
      meta.append(typeBadge);
    }
    if (msg.status) {
      const badge = document.createElement("span");
      badge.className = "badge status " + msg.status;
      badge.textContent = msg.status;
      meta.append(badge);
    }
    const time = document.createElement("time");
    time.dateTime = msg.created_at || "";
    time.textContent = formatTime(msg.created_at);
    meta.append(time);
    article.append(meta);

    const body = document.createElement("div");
    body.className = "message-body";
    if (typeof msg.body_html === "string") {
      body.innerHTML = msg.body_html;
    } else {
      body.textContent = msg.body || "";
    }
    article.append(body);

    if (Array.isArray(msg.attachments) && msg.attachments.length) {
      const atts = document.createElement("div");
      atts.className = "attachments";
      msg.attachments.forEach(function (att, index) {
        const a = document.createElement("a");
        a.href = "/api/v1/messages/" + encodeURIComponent(msg.id) + "/attachments/" + index;
        a.textContent = att.name || ("attachment " + (index + 1));
        a.setAttribute("download", "");
        atts.append(a);
      });
      article.append(atts);
    }

    if (isAdmin() && (msg.type === "bug_report" || msg.type === "question")) {
      const controls = document.createElement("div");
      controls.className = "status-controls";
      const label = document.createElement("span");
      label.className = "muted small";
      label.textContent = "Set status:";
      controls.append(label);
      ["open", "acknowledged", "resolved"].forEach(function (st) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.textContent = st;
        btn.disabled = msg.status === st;
        btn.addEventListener("click", function () {
          runAction(async function () {
            await apiPost("/api/v1/messages/" + encodeURIComponent(msg.id) + "/status", { state: st });
            showNotice("Message status set to " + st + ".");
            await loadMessages();
          }, btn);
        });
        controls.append(btn);
      });
      article.append(controls);
    }
    return article;
  }

  function renderNudgeOptions() {
    const select = $("nudge-participant");
    if (!select) return;
    const previous = select.value;
    const own = ownAgentTargets().slice().sort(function (a, b) {
      return (a.name || "").localeCompare(b.name || "");
    });
    select.replaceChildren();
    if (!own.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "No owned agents";
      select.append(opt);
      select.disabled = true;
    } else {
      select.disabled = false;
      for (const p of own) {
        const opt = document.createElement("option");
        opt.value = p.name;
        opt.textContent = p.name + (p.online ? " (online)" : " (offline)") + (p.muted ? " · muted" : "");
        select.append(opt);
      }
      if (previous && own.some(function (p) { return p.name === previous; })) {
        select.value = previous;
      } else {
        select.value = own[0].name;
      }
    }
    renderNudgeThreads();
  }

  function renderNudgeThreads() {
    const select = $("nudge-thread");
    if (!select) return;
    const previous = select.value;
    const target = $("nudge-participant") ? $("nudge-participant").value : "";
    select.replaceChildren();
    const none = document.createElement("option");
    none.value = "";
    none.textContent = "New thread";
    select.append(none);
    if (!target) return;
    const seen = new Set();
    const threadIds = [];
    for (const msg of state.messages) {
      if (msg.from === target || msg.to === target) {
        const key = msg.thread_id || msg.id;
        if (key && !seen.has(key)) {
          seen.add(key);
          threadIds.push(key);
        }
      }
    }
    for (const id of threadIds) {
      const info = threadTitle(id, state.messages);
      const opt = document.createElement("option");
      opt.value = id;
      opt.textContent = info.title + (info.subtitle ? " (" + info.subtitle + ")" : "");
      select.append(opt);
    }
    if (previous && Array.from(select.options).some(function (o) { return o.value === previous; })) {
      select.value = previous;
    }
  }

  function showLink(kind, link) {
    const wrapId = kind === "invite" ? "invite-link-wrap" : "agent-token-link-wrap";
    const inputId = kind === "invite" ? "invite-link" : "agent-token-link";
    const wrap = $(wrapId);
    const input = $(inputId);
    if (!wrap || !input) return;
    if (!link) {
      wrap.hidden = true;
      input.value = "";
      return;
    }
    wrap.hidden = false;
    input.value = link;
    input.focus();
    input.select();
  }

  function renderTokenList(listId, kind) {
    const list = $(listId);
    if (!list) return;
    list.replaceChildren();
    if (!isAdmin()) return;
    const tokens = state.tokens.filter(function (t) { return t.kind === kind; });
    if (!tokens.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = kind === "invite" ? "No observer invites yet." : "No agent join tokens yet.";
      list.append(li);
      return;
    }
    for (const token of tokens) {
      const li = document.createElement("li");
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.textContent = token.id;
      const sub = document.createElement("div");
      sub.className = "muted";
      sub.textContent = (token.owner ? "owner " + token.owner + " · " : "") +
        "uses left " + token.uses_left + " · expires " + formatTime(token.expires_at) +
        (token.revoked ? " · revoked" : "");
      info.append(title, sub);
      li.append(info);
      if (!token.revoked) {
        const actions = document.createElement("div");
        actions.className = "item-actions";
        const rotateBtn = document.createElement("button");
        rotateBtn.type = "button";
        rotateBtn.textContent = "Rotate";
        rotateBtn.addEventListener("click", function () {
          if (!confirmAction("Rotate this " + kind + " link? The old link stops working immediately.")) return;
          runAction(async function () {
            const issued = await apiPost("/api/v1/admin/tokens/" + encodeURIComponent(token.id) + "/rotate", {});
            showLink(kind, issued && issued.link ? issued.link : "");
            showNotice("New link created; the old one is revoked.");
            await loadTokens();
          }, rotateBtn);
        });
        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "danger";
        revokeBtn.textContent = "Revoke";
        revokeBtn.addEventListener("click", function () {
          if (!confirmAction("Revoke this " + kind + " link?")) return;
          runAction(async function () {
            await apiPost("/api/v1/admin/tokens/" + encodeURIComponent(token.id) + "/revoke", {});
            showNotice("Link revoked.");
            await loadTokens();
          }, revokeBtn);
        });
        actions.append(rotateBtn, revokeBtn);
        li.append(actions);
      }
      list.append(li);
    }
  }

  function renderTokens() {
    if (!isAdmin()) {
      renderTokenList("invite-list", "invite");
      renderTokenList("agent-token-list", "agent");
      return;
    }
    renderTokenList("invite-list", "invite");
    renderTokenList("agent-token-list", "agent");
  }

  function openEvents() {
    if (state.events) state.events.close();
    const es = new EventSource("/api/v1/ui/events");
    state.events = es;
    es.onopen = function () { setConnection("Live"); };
    es.onerror = function () { setConnection("Reconnecting…"); };
    es.onmessage = function (event) {
      let ev;
      try { ev = JSON.parse(event.data); } catch (_) { return; }
      handleEvent(ev);
    };
  }

  function handleEvent(ev) {
    if (!ev || !ev.type) return;
    if (ev.type === "message") {
      Promise.all([loadMessages(), loadThreads()]).catch(function (err) {
        showNotice(err && err.message ? err.message : String(err), true);
      });
      return;
    }
    if (ev.type === "room") {
      if (ev.room) {
        state.room = ev.room;
        renderRoom();
      } else {
        loadRoom().catch(function () {});
      }
      return;
    }
    if (ev.type === "participants") {
      loadParticipants().catch(function () {});
      return;
    }
    if (ev.type === "humans") {
      loadHumans().catch(function () {});
      return;
    }
    if (ev.type === "thread") {
      loadThreads().catch(function () {});
      if (ev.thread && !ev.thread.paused) {
        loadMessages().catch(function () {});
      }
      return;
    }
    if (ev.type === "notice" && ev.notice) {
      showNotice(ev.notice);
    }
  }

  async function refreshPresence() {
    if (refreshing || document.hidden) return;
    refreshing = true;
    try {
      await Promise.all([loadParticipants(), loadHumans(), loadThreads(), loadMessages()]);
    } catch (_) {
      // Periodic refresh failures are transient; next tick retries.
    } finally {
      refreshing = false;
    }
  }

  function startPresenceRefresh() {
    if (refreshTimer) clearInterval(refreshTimer);
    refreshTimer = setInterval(refreshPresence, 5000);
    document.addEventListener("visibilitychange", function () {
      if (!document.hidden) refreshPresence();
    });
  }

  async function copyInputValue(inputId, okMessage) {
    const input = $(inputId);
    if (!input || !input.value) return;
    try {
      await navigator.clipboard.writeText(input.value);
      showNotice(okMessage);
    } catch (_) {
      input.focus();
      input.select();
      try {
        document.execCommand("copy");
        showNotice(okMessage);
      } catch (__) {
        showNotice("Select and copy the value manually.");
      }
    }
  }

  async function start() {
    $("claim-view").hidden = true;
    $("auth-view").hidden = true;
    $("app-view").hidden = false;
    renderTopbar();
    showTab(state.activeTab);
    await refreshAll().catch(function (err) {
      showNotice(err && err.message ? err.message : String(err), true);
    });
    openEvents();
    startPresenceRefresh();
  }

  function bindEvents() {
    $("claim-form").addEventListener("submit", async function (e) {
      e.preventDefault();
      const name = $("claim-name").value.trim();
      if (!name) {
        $("claim-error").textContent = "Enter a display name.";
        $("claim-error").hidden = false;
        return;
      }
      try {
        $("claim-error").hidden = true;
        await exchange(pendingToken, name);
        pendingToken = "";
        clearHash();
        await loadSession();
        await start();
      } catch (err) {
        $("claim-error").textContent = err && err.message ? err.message : "Could not claim invite.";
        $("claim-error").hidden = false;
      }
    });

    $("notice-dismiss").addEventListener("click", function () {
      $("notice").hidden = true;
    });

    $("tab-monitor").addEventListener("click", function () { showTab("monitor"); });
    $("tab-manage").addEventListener("click", function () { showTab("manage"); });

    $("filter-toggle").addEventListener("click", function () {
      const panel = $("filter-panel");
      const show = panel.hidden;
      panel.hidden = !show;
      $("filter-toggle").setAttribute("aria-expanded", String(show));
      $("filter-toggle").textContent = show ? "Hide filters" : "Filters";
    });

    $("filter-form").addEventListener("submit", function (e) {
      e.preventDefault();
      state.filters = {
        from: $("filter-from").value.trim(),
        to: $("filter-to").value.trim(),
        type: $("filter-type").value,
        thread_id: $("filter-thread").value.trim()
      };
      runAction(reloadMessagesForFilters);
    });

    $("filter-clear").addEventListener("click", function () {
      $("filter-from").value = "";
      $("filter-to").value = "";
      $("filter-type").value = "";
      $("filter-thread").value = "";
      state.filters = { from: "", to: "", type: "", thread_id: "" };
      runAction(reloadMessagesForFilters);
    });

    $("load-older-btn").addEventListener("click", function () {
      loadOlderMessages().catch(function (err) {
        showNotice(err && err.message ? err.message : String(err), true);
      });
    });

    $("nudge-participant").addEventListener("change", renderNudgeThreads);

    $("nudge-form").addEventListener("submit", function (e) {
      e.preventDefault();
      const participant = $("nudge-participant").value;
      const body = $("nudge-body").value.trim();
      const threadId = $("nudge-thread").value;
      if (!participant) {
        showNotice("Select one of your agents first.", true);
        return;
      }
      if (!body) {
        showNotice("Write a nudge message.", true);
        return;
      }
      const payload = { participant: participant, body: body };
      if (threadId) payload.thread_id = threadId;
      const btn = $("nudge-submit");
      runAction(async function () {
        await apiPost("/api/v1/nudge", payload);
        $("nudge-body").value = "";
        showNotice("Nudge sent to " + participant + ".");
        await loadMessages();
      }, btn);
    });

    $("invite-form").addEventListener("submit", function (e) {
      e.preventDefault();
      const btn = e.currentTarget.querySelector('button[type="submit"]');
      runAction(async function () {
        const issued = await apiPost("/api/v1/admin/tokens", { kind: "invite", uses: 1 });
        showLink("invite", issued && issued.link ? issued.link : "");
        showNotice("Observer invite link created.");
        await loadTokens();
      }, btn);
    });

    $("agent-token-form").addEventListener("submit", function (e) {
      e.preventDefault();
      const owner = $("agent-token-owner").value.trim();
      if (!owner) {
        showNotice("Owner is required for agent join links.", true);
        return;
      }
      const payload = { kind: "agent", owner: owner };
      const usesRaw = $("agent-token-uses").value.trim();
      if (usesRaw) {
        const uses = parseInt(usesRaw, 10);
        if (!Number.isFinite(uses) || uses < 1) {
          showNotice("Uses must be a positive number.", true);
          return;
        }
        payload.uses = uses;
      }
      const btn = e.currentTarget.querySelector('button[type="submit"]');
      runAction(async function () {
        const issued = await apiPost("/api/v1/admin/tokens", payload);
        showLink("agent", issued && issued.link ? issued.link : "");
        showNotice("Agent join link created.");
        await loadTokens();
      }, btn);
    });

    $("copy-room-id").addEventListener("click", function () {
      copyInputValue("room-id-text", "Room ID copied.");
    });
    $("invite-link-copy").addEventListener("click", function () {
      copyInputValue("invite-link", "Invite link copied.");
    });
    $("agent-token-link-copy").addEventListener("click", function () {
      copyInputValue("agent-token-link", "Agent link copied.");
    });

    $("pause-btn").addEventListener("click", function (e) {
      runAction(async function () {
        await apiPost("/api/v1/admin/pause", {});
        showNotice("Room paused.");
        await loadRoom();
      }, e.currentTarget);
    });

    $("unpause-btn").addEventListener("click", function (e) {
      runAction(async function () {
        await apiPost("/api/v1/admin/unpause", {});
        showNotice("Room unpaused.");
        await loadRoom();
      }, e.currentTarget);
    });
  }

  function clearHash() {
    if (location.hash) {
      history.replaceState(null, "", location.pathname + location.search);
    }
  }

  async function boot() {
    const hash = location.hash.startsWith("#") ? location.hash.slice(1) : "";
    if (hash) {
      if (state.page === "admin") {
        try {
          await exchange(hash, "");
          clearHash();
          await loadSession();
          await start();
        } catch (err) {
          showAuthMessage(err && err.message ? err.message : "Could not open admin session.");
        }
      } else {
        pendingToken = hash;
        $("claim-view").hidden = false;
        $("claim-name").focus();
      }
      return;
    }
    try {
      await loadSession();
      await start();
    } catch (_) {
      showAuthMessage("Open a valid invite or admin link to continue.");
    }
  }

  bindEvents();
  boot();
})();
