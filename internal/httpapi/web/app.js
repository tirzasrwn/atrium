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
    events: null
  };

  const PAGE_SIZE = 200;

  let pendingToken = "";
  let refreshTimer = null;
  let refreshing = false;
  let filterVersion = 0;

  function isAdmin() {
    return !!(state.session && state.session.role === "admin");
  }

  function humanName() {
    return state.session && state.session.human ? state.session.human.name : "";
  }

  function setConnection(text) {
    const el = $("connection");
    if (el) el.textContent = text;
  }

  function showNotice(message, isError) {
    const el = $("notice");
    if (!el) return;
    el.textContent = message || "";
    el.hidden = !message;
    el.classList.toggle("error", !!isError);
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
    btn.disabled = !state.hasMore || state.oldestSeq == null;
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
    if (!state.hasMore || state.oldestSeq == null) return;
    const version = filterVersion;
    const btn = $("load-older-btn");
    if (btn) btn.disabled = true;
    try {
      const data = await apiGet("/api/v1/messages?" + messagesQuery(state.oldestSeq));
      if (version !== filterVersion) return;
      const incoming = data.messages || [];
      state.messages = mergeMessages(state.messages, incoming);
      state.hasMore = incoming.length === PAGE_SIZE;
      updateOldestSeq();
      renderFeed();
    } finally {
      if (version === filterVersion) updateLoadOlderControl();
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

  function renderRoom() {
    const room = state.room;
    if (!room) return;
    $("room-meta").textContent = "Room " + room.id + " · " + room.status + " · host " + room.host_name;
    const paused = room.status === "paused";
    const banner = $("room-banner");
    banner.hidden = !paused;
    banner.textContent = paused ? "Room is paused — agents cannot post or nudge until the host unpauses." : "";
    const admin = isAdmin();
    $("admin-room-controls").hidden = !admin;
    $("admin-tokens-section").hidden = !admin;
    $("admin-tools-section").hidden = !admin;
    if (admin) {
      $("pause-btn").disabled = paused;
      $("unpause-btn").disabled = !paused;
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

  function renderParticipants() {
    const list = $("participants-list");
    list.replaceChildren();
    if (!state.participants.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No participants yet.";
      list.append(li);
      return;
    }
    const admin = isAdmin();
    const myName = humanName();
    for (const p of state.participants) {
      const li = document.createElement("li");
      const dot = document.createElement("span");
      dot.className = "dot " + (p.online ? "online" : "offline");
      dot.title = p.online ? "online" : "offline";
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.append(dot);
      title.append(document.createTextNode(p.name));
      const sub = document.createElement("div");
      sub.className = "muted";
      sub.textContent = (p.owner ? "owner " + p.owner : "no owner") +
        (p.muted ? " · muted" : "") + (p.online ? " · online" : " · offline");
      info.append(title, sub);
      li.append(info);

      const actions = document.createElement("div");
      actions.className = "item-actions";
      if (admin || (p.owner && p.owner === myName)) {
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
        actions.append(muteBtn);
      }
      if (admin) {
        const kickBtn = document.createElement("button");
        kickBtn.type = "button";
        kickBtn.className = "danger";
        kickBtn.textContent = "Kick";
        kickBtn.addEventListener("click", function () {
          runAction(async function () {
            await apiPost("/api/v1/participants/" + encodeURIComponent(p.id) + "/kick", {});
            await Promise.all([loadParticipants(), loadHumans()]);
          }, kickBtn);
        });
        actions.append(kickBtn);
      }
      li.append(actions);
      list.append(li);
    }
  }

  function renderHumans() {
    const list = $("humans-list");
    list.replaceChildren();
    if (!state.humans.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No humans yet.";
      list.append(li);
      return;
    }
    const admin = isAdmin();
    for (const h of state.humans) {
      const li = document.createElement("li");
      const dot = document.createElement("span");
      dot.className = "dot " + (h.online ? "online" : "offline");
      dot.title = h.online ? "online" : "offline";
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.append(dot);
      title.append(document.createTextNode(h.name));
      const sub = document.createElement("div");
      sub.className = "muted";
      const agents = Array.isArray(h.agents) && h.agents.length ? " · agents: " + h.agents.join(", ") : "";
      sub.textContent = (h.role || "human") + (h.online ? " · online" : " · offline") + agents;
      info.append(title, sub);
      li.append(info);
      if (admin) {
        const actions = document.createElement("div");
        actions.className = "item-actions";
        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "danger";
        revokeBtn.textContent = "Revoke";
        revokeBtn.addEventListener("click", function () {
          runAction(async function () {
            await apiPost("/api/v1/humans/" + encodeURIComponent(h.id) + "/revoke", {});
            await Promise.all([loadHumans(), loadParticipants()]);
          }, revokeBtn);
        });
        actions.append(revokeBtn);
        li.append(actions);
      }
      list.append(li);
    }
  }

  function renderFeed() {
    const feed = $("feed");
    feed.replaceChildren();
    updateLoadOlderControl();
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
      const section = document.createElement("section");
      section.className = "thread";
      const head = document.createElement("div");
      head.className = "thread-head";
      const title = document.createElement("h3");
      title.textContent = "Thread " + key;
      head.append(title);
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
              await Promise.all([loadThreads(), loadMessages()]);
            }, resumeBtn);
          });
          head.append(resumeBtn);
        }
      }
      section.append(head);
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
  }

  function renderMessage(msg) {
    const article = document.createElement("article");
    article.className = "message";

    const meta = document.createElement("div");
    meta.className = "meta";
    const head = document.createElement("span");
    head.textContent = "#" + (msg.seq != null ? msg.seq : "-") + " · " +
      (msg.from || "?") + " → " + (msg.to || "?") + " · " + (msg.type || "chat");
    meta.append(head);
    if (msg.status) {
      const badge = document.createElement("span");
      badge.className = "badge status " + msg.status;
      badge.textContent = msg.status;
      meta.append(badge);
    }
    const time = document.createElement("time");
    time.className = "muted";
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
      ["open", "acknowledged", "resolved"].forEach(function (st) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.textContent = st;
        btn.disabled = msg.status === st;
        btn.addEventListener("click", function () {
          runAction(async function () {
            await apiPost("/api/v1/messages/" + encodeURIComponent(msg.id) + "/status", { state: st });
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
    const previous = select.value;
    select.replaceChildren();
    if (!state.participants.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "No participants";
      select.append(opt);
      return;
    }
    const myName = humanName();
    const sorted = state.participants.slice().sort(function (a, b) {
      const ownA = a.owner === myName ? 0 : 1;
      const ownB = b.owner === myName ? 0 : 1;
      if (ownA !== ownB) return ownA - ownB;
      return (a.name || "").localeCompare(b.name || "");
    });
    for (const p of sorted) {
      const opt = document.createElement("option");
      opt.value = p.name;
      opt.textContent = p.name + " · " + (p.owner || "no owner") +
        (p.owner === myName ? " (yours)" : "") + (p.muted ? " · muted" : "");
      select.append(opt);
    }
    if (previous && Array.from(select.options).some(function (o) { return o.value === previous; })) {
      select.value = previous;
    } else {
      const own = sorted.find(function (p) { return p.owner === myName; });
      if (own) select.value = own.name;
    }
  }

  function renderNudgeThreads() {
    const select = $("nudge-thread");
    const previous = select.value;
    select.replaceChildren();
    const none = document.createElement("option");
    none.value = "";
    none.textContent = "New thread";
    select.append(none);
    for (const t of state.threads) {
      const opt = document.createElement("option");
      opt.value = t.id;
      opt.textContent = t.id + (t.paused ? " (paused)" : "");
      select.append(opt);
    }
    if (previous && Array.from(select.options).some(function (o) { return o.value === previous; })) {
      select.value = previous;
    }
  }

  function showTokenLink(link) {
    const wrap = $("token-link-wrap");
    const input = $("token-link");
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

  function renderTokens() {
    const list = $("tokens-list");
    list.replaceChildren();
    if (!isAdmin()) return;
    if (!state.tokens.length) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "No tokens yet.";
      list.append(li);
      return;
    }
    for (const token of state.tokens) {
      const li = document.createElement("li");
      const info = document.createElement("div");
      info.className = "item-info";
      const title = document.createElement("div");
      title.className = "item-title";
      title.textContent = token.kind + " · " + token.id;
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
          runAction(async function () {
            const issued = await apiPost("/api/v1/admin/tokens/" + encodeURIComponent(token.id) + "/rotate", {});
            showTokenLink(issued && issued.link ? issued.link : "");
            await loadTokens();
          }, rotateBtn);
        });
        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "danger";
        revokeBtn.textContent = "Revoke";
        revokeBtn.addEventListener("click", function () {
          runAction(async function () {
            await apiPost("/api/v1/admin/tokens/" + encodeURIComponent(token.id) + "/revoke", {});
            await loadTokens();
          }, revokeBtn);
        });
        actions.append(rotateBtn, revokeBtn);
        li.append(actions);
      }
      list.append(li);
    }
  }

  function updateTokenForm() {
    const agent = $("token-kind").value === "agent";
    $("token-owner").disabled = !agent;
    $("token-uses").disabled = !agent;
  }

  function openEvents() {
    if (state.events) state.events.close();
    const es = new EventSource("/api/v1/ui/events");
    state.events = es;
    es.onopen = function () { setConnection("live"); };
    es.onerror = function () { setConnection("reconnecting"); };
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

  async function start() {
    $("claim-view").hidden = true;
    $("auth-view").hidden = true;
    $("app-view").hidden = false;
    $("page-label").textContent = isAdmin() ? "admin" : "observer";
    renderRoom();
    $("admin-tokens-section").hidden = !isAdmin();
    $("admin-tools-section").hidden = !isAdmin();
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

    $("nudge-form").addEventListener("submit", function (e) {
      e.preventDefault();
      const participant = $("nudge-participant").value;
      const body = $("nudge-body").value.trim();
      const threadId = $("nudge-thread").value;
      if (!participant) {
        showNotice("Select a participant first.", true);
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
        await loadMessages();
      }, btn);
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

    $("token-kind").addEventListener("change", updateTokenForm);

    $("token-form").addEventListener("submit", function (e) {
      e.preventDefault();
      const kind = $("token-kind").value;
      const payload = { kind: kind };
      if (kind === "agent") {
        const owner = $("token-owner").value.trim();
        if (!owner) {
          showNotice("Owner is required for agent tokens.", true);
          return;
        }
        payload.owner = owner;
        const usesRaw = $("token-uses").value.trim();
        if (usesRaw) {
          const uses = parseInt(usesRaw, 10);
          if (!Number.isFinite(uses) || uses < 1) {
            showNotice("Uses must be a positive number.", true);
            return;
          }
          payload.uses = uses;
        }
      }
      const btn = $("token-submit");
      runAction(async function () {
        const issued = await apiPost("/api/v1/admin/tokens", payload);
        showTokenLink(issued && issued.link ? issued.link : "");
        await loadTokens();
      }, btn);
    });

    $("copy-token-link").addEventListener("click", async function () {
      const input = $("token-link");
      if (!input.value) return;
      try {
        await navigator.clipboard.writeText(input.value);
        showNotice("Link copied.");
      } catch (_) {
        input.focus();
        input.select();
        try {
          document.execCommand("copy");
          showNotice("Link copied.");
        } catch (__) {
          showNotice("Select and copy the link manually.");
        }
      }
    });

    $("pause-btn").addEventListener("click", function (e) {
      runAction(async function () {
        await apiPost("/api/v1/admin/pause", {});
        await loadRoom();
      }, e.currentTarget);
    });

    $("unpause-btn").addEventListener("click", function (e) {
      runAction(async function () {
        await apiPost("/api/v1/admin/unpause", {});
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
  updateTokenForm();
  boot();
})();
