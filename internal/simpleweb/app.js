"use strict";
(() => {
  var API = {
    session: "/api/v1/auth/session",
    join: "/api/v1/join",
    messages: "/api/v1/messages",
    history: "/api/v1/messages?limit=200",
    events: "/api/v1/ws",
    wait: "/api/v1/wait",
    leave: "/api/v1/leave",
    keep: "/api/v1/keep",
    participants: "/api/v1/participants",
    heartbeat: "/api/v1/heartbeat",
    kickPrefix: "/api/v1/participants/",
    kickAction: "/kick",
    claimAction: "/claim",
  };
  var MAX_RECONNECT_MS = 30000;
  var GROUP_WINDOW_MS = 5 * 60 * 1000;
  var SNAPSHOT_MS = 10000;
  var HEARTBEAT_MS = 20000;
  var TYPING_THROTTLE_MS = 1500;
  var TYPING_IDLE_MS = 2000;
  var TYPING_DEFAULT_TTL_MS = 4000;
  var TYPING_CUSTOM_TTL_MS = 30000;
  var MAX_FILE_BYTES = 5 * 1024 * 1024;
  var MAX_BODY_BYTES = 16384;
  var MAX_CLIENT_IDS = 500;
  var POLL_HISTORY_MS = 5000;

  var state = {
    member: null,
    room: null,
    csrf: "",
    items: [],           // {kind:"message", message} | {kind:"notice", text}
    messages: new Map(), // message id -> message
    clients: new Map(),  // sender + client_id -> message id (send dedupe)
    members: new Map(),  // member id -> {id,name,kind,online: null|true|false,last_read_seq?}
    departed: new Set(), // member ids removed by leave/kick (do not re-add from history)
    maxSeq: 0,
    lastAckedSeq: 0,
    historyRequested: false,
    historyInFlight: false,
    historyPending: false,
    historyError: false,
    mermaidCache: new Map(), // theme + "\n" + source -> svg string
    mermaidLoad: null,
    mermaidSeq: 0,
    modalSource: null,
    modalTrigger: null,
    replyTo: null,
    editingId: null,
    editDraft: "",
    editBusy: false,
    confirmDelete: null,
    deleteBusy: false,
    pendingFile: null,
    mentionItems: [],
    mentionIndex: 0,
    unreadMentions: 0,
    lastMentionId: null,
    typing: new Map(),   // member id -> {name,text,timer}
    typingActive: false,
    typingLastSentAt: 0,
    typingIdleTimer: null,
    presenceTimer: null,
    heartbeatTimer: null,
    es: null,
    polling: false,
    pollHistoryTimer: null,
    reconnectDelay: 750,
    reconnectTimer: null,
    leaving: false,
    inviteToken: "",
    keptAs: "",
    keepDialog: null,
    keepBusy: false,
    notifyMode: "off",
    activeNotifications: new Map(),
    tableModalData: null,
    tableModalTrigger: null,
    keepRequest: 0
  };

  var $ = function (id) { return document.getElementById(id); };

  var setInert = function (node, inert) {
    if (!node) return;
    if (inert) {
      node.setAttribute("inert", "");
      node.setAttribute("aria-hidden", "true");
    } else {
      node.removeAttribute("inert");
      node.removeAttribute("aria-hidden");
    }
  };

  var el = function (tag, cls, text) {
    var node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    return node;
  };

  // --- HTTP helpers --------------------------------------------------------

  var readJSON = async function (res) {
    var data = null;
    try { data = await res.json(); } catch (err) { void err; }
    if (!res.ok) {
      var error = new Error((data && data.message) ? data.message : "HTTP " + res.status);
      error.code = data ? data.code : "";
      if (data && Array.isArray(data.suggestions)) {
        error.suggestions = data.suggestions.slice();
      }
      throw error;
    }
    return data;
  };

  var rawApi = async function (path, options) {
    var res = await fetch(path, options);
    return readJSON(res);
  };

  var refreshSession = async function () {
    try {
      var data = await rawApi(API.session);
      if (!data || !data.member) return false;
      state.member = data.member;
      if (data.room) state.room = data.room;
      if (typeof data.csrf_token === "string" && data.csrf_token) state.csrf = data.csrf_token;
      state.keptAs = typeof data.kept_as === "string" ? data.kept_as : "";
      upsertMember(Object.assign({}, data.member, { online: true }));
      renderKeep();
      return true;
    } catch (err) {
      void err;
      return false;
    }
  };

  var api = async function (path, options) {
    try {
      return await rawApi(path, options);
    } catch (err) {
      if (!err || err.code !== "csrf_failed" || !options || !options.headers) throw err;
      var refreshed = await refreshSession();
      if (!refreshed) throw err;
      var retryOptions = Object.assign({}, options, { headers: Object.assign({}, options.headers) });
      retryOptions.headers["X-CSRF-Token"] = state.csrf;
      return await rawApi(path, retryOptions);
    }
  };

  var jsonInit = function (body) {
    var headers = { "Content-Type": "application/json" };
    if (state.csrf) headers["X-CSRF-Token"] = state.csrf;
    return { method: "POST", headers: headers, body: JSON.stringify(body) };
  };

  var newClientID = function () {
    if (window.crypto && typeof crypto.randomUUID === "function") return crypto.randomUUID();
    return "c-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2);
  };

  // --- Theme ---------------------------------------------------------------

  var THEME_COOKIE = "atrium_theme";
  var currentTheme = "light";

  var readThemeCookie = function () {
    try {
      if (typeof document.cookie !== "string") return "";
      var parts = document.cookie.split(";");
      for (var i = 0; i < parts.length; i++) {
        var pair = parts[i].trim().split("=");
        if (pair[0] === THEME_COOKIE && (pair[1] === "light" || pair[1] === "dark")) return pair[1];
      }
    } catch (err) {
      void err;
    }
    return "";
  };

  var systemTheme = function () {
    if (typeof window.matchMedia === "function") {
      try {
        return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
      } catch (err) {
        void err;
      }
    }
    return "light";
  };

  var applyTheme = function (theme, persist) {
    currentTheme = theme === "dark" ? "dark" : "light";
    var root = document.documentElement;
    if (root && root.setAttribute) root.setAttribute("data-theme", currentTheme);
    if (typeof document.querySelectorAll === "function") {
      var buttons = document.querySelectorAll("[data-theme-toggle]");
      for (var i = 0; i < buttons.length; i++) {
        var next = currentTheme === "dark" ? "light" : "dark";
        buttons[i].textContent = next === "dark" ? "\uf186" : "\uf185";
        buttons[i].setAttribute("aria-label", "Switch to " + next + " theme");
        buttons[i].setAttribute("title", "Switch to " + next + " theme");
      }
    }
    if (persist) {
      try {
        if (typeof document.cookie === "string") {
          document.cookie = THEME_COOKIE + "=" + currentTheme + "; Path=/; Max-Age=31536000; SameSite=Lax";
        }
      } catch (err) {
        void err;
      }
    }
  };

  var wireTheme = function () {
    applyTheme(readThemeCookie() || systemTheme(), false);
    if (typeof document.querySelectorAll !== "function") return;
    var buttons = document.querySelectorAll("[data-theme-toggle]");
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].addEventListener("click", function () {
        applyTheme(currentTheme === "dark" ? "light" : "dark", true);
        if (state.member) renderFeed();
        if (state.modalSource) renderModalDiagram();
      });
    }
  };

  // --- State mutation ------------------------------------------------------

  var toOwner = function (o) {
    if (!o || !o.name) return null;
    return { id: o.id || "", name: String(o.name) };
  };

  var upsertMember = function (m, opts) {
    if (!m || !m.id) return;
    if (state.departed.has(m.id)) return;
    var ownerAuthoritative = !!(opts && opts.ownerAuthoritative);
    var cur = state.members.get(m.id);
    if (!cur) {
      // online stays null when only inferred (a message sender), so the UI
      // shows an "unknown" marker instead of a false offline claim.
      state.members.set(m.id, {
        id: m.id,
        name: m.name || "(unknown)",
        kind: m.kind || "human",
        owner: toOwner(m.owner),
        online: (m.online === true || m.online === false) ? m.online : null,
        last_read_seq: (typeof m.last_read_seq === "number") ? m.last_read_seq : undefined
      });
      return;
    }
    if (m.name) cur.name = m.name;
    if (m.kind) cur.kind = m.kind;
    if (ownerAuthoritative) cur.owner = toOwner(m.owner);
    else if (Object.prototype.hasOwnProperty.call(m, "owner")) cur.owner = toOwner(m.owner);
    if (m.online === true || m.online === false) cur.online = m.online;
    if (typeof m.last_read_seq === "number") cur.last_read_seq = m.last_read_seq;
  };

  var removeMember = function (id) {
    if (!id) return;
    state.members.delete(id);
    state.departed.add(id);
    var typing = state.typing.get(id);
    if (typing) {
      if (typing.timer) clearTimeout(typing.timer);
      state.typing.delete(id);
      renderTyping();
    }
  };

  var validMessage = function (m) {
    return !!m && typeof m === "object" && !Array.isArray(m) &&
      typeof m.id === "string" && m.id.length > 0 &&
      typeof m.seq === "number" && isFinite(m.seq) && m.seq >= 0 &&
      typeof m.from_id === "string" && m.from_id.length > 0 &&
      typeof m.from === "string" && typeof m.body === "string";
  };

  var clientKey = function (m) {
    return String(m.from_id || "") + "\u0000" + String(m.client_id);
  };

  var addMessage = function (m) {
    if (!validMessage(m)) return false;
    if (state.messages.has(m.id)) return false;
    state.messages.set(m.id, m);
    if (m.client_id) {
      var ckey = clientKey(m);
      state.clients.delete(ckey);
      state.clients.set(ckey, m.id);
      while (state.clients.size > MAX_CLIENT_IDS) {
        var oldest = state.clients.keys().next().value;
        state.clients.delete(oldest);
      }
    }
    if (m.from_id) upsertMember({ id: m.from_id, name: m.from, kind: m.from_kind });
    if (m.seq > state.maxSeq) state.maxSeq = m.seq;
    state.items.push({ kind: "message", message: m });
    return true;
  };

  var addNotice = function (text) {
    if (!text) return;
    state.items.push({ kind: "notice", text: String(text) });
  };

  var storeMessage = function (m) {
    state.messages.set(m.id, m);
    for (var i = 0; i < state.items.length; i++) {
      var item = state.items[i];
      if (item.kind === "message" && item.message && item.message.id === m.id) {
        item.message = m;
        return true;
      }
    }
    return false;
  };

  var mergeHistory = function (list) {
    var ordered = Array.prototype.slice.call(Array.isArray(list) ? list : [])
      .sort(function (a, b) { return (a.seq || 0) - (b.seq || 0); });
    var added = false;
    var changed = Object.create(null);
    for (var i = 0; i < ordered.length; i++) {
      var incoming = ordered[i];
      if (!validMessage(incoming)) continue;
      if (!state.messages.has(incoming.id)) {
        if (addMessage(incoming)) added = true;
        continue;
      }
      var prev = state.messages.get(incoming.id);
      if (JSON.stringify(prev) === JSON.stringify(incoming)) continue;
      storeMessage(incoming);
      closeEditorIfDeleted(incoming);
      updateReplyBarFor(incoming);
      changed[incoming.id] = true;
    }
    var refreshIds = Object.create(null);
    Object.keys(changed).forEach(function (id) { refreshIds[id] = true; });
    Object.keys(changed).forEach(function (id) {
      var parent = state.messages.get(id);
      if (!parent) return;
      var quoteIds = propagateReplySnapshots(parent);
      for (var q = 0; q < quoteIds.length; q++) refreshIds[quoteIds[q]] = true;
    });
    if (added) {
      state.items = Array.from(state.messages.values())
        .sort(function (a, b) { return (a.seq || 0) - (b.seq || 0); })
        .map(function (message) { return { kind: "message", message: message }; });
      render();
      return;
    }
    Object.keys(refreshIds).forEach(function (id) { refreshMessageDom(id); });
  };

  // --- Rendering -----------------------------------------------------------

  var meID = function () {
    return state.member ? state.member.id : "";
  };

  var connectionStatus = function (text, mode) {
    var pill = $("conn-status");
    if (!pill) return;
    pill.textContent = text;
    pill.className = "conn conn-" + mode;
  };

  var timeLabel = function (iso) {
    var d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  };

  var fullTimeLabel = function (iso) {
    var d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    try {
      return d.toLocaleString([], {
        year: "numeric", month: "2-digit", day: "2-digit",
        hour: "2-digit", minute: "2-digit", second: "2-digit",
        timeZoneName: "short"
      });
    } catch (err) {
      void err;
      return d.toString();
    }
  };

  var avatar = function (seed, label, kind) {
    void seed;
    var node = el("span", "avatar" + (kind === "agent" ? " avatar-agent" : ""), label);
    return node;
  };

  var kindBadge = function (kind) {
    var k = (kind === "agent") ? "agent" : "human";
    return el("span", "badge badge-" + k, k);
  };

  var nearBottom = function (feed) {
    return feed.scrollHeight - feed.scrollTop - feed.clientHeight < 80;
  };

  var snippet = function (text, maxLen) {
    var s = String(text || "").replace(/\s+/g, " ").trim();
    if (s.length <= maxLen) return s;
    return s.slice(0, maxLen - 1).trim() + "…";
  };

  var formatFileSize = function (bytes) {
    var n = Number(bytes);
    if (!isFinite(n) || n < 0) n = 0;
    if (n < 1024) return Math.round(n) + " B";
    var units = ["KiB", "MiB", "GiB", "TiB"];
    var value = n;
    var unit = "B";
    for (var i = 0; i < units.length; i++) {
      value = value / 1024;
      unit = units[i];
      if (value < 1024) break;
    }
    return value.toFixed(1) + " " + unit;
  };

  var replySnippet = function (rep) {
    if (!rep) return "";
    if (rep.deleted) return "This message was deleted";
    var text = snippet(rep.body, 120);
    if (text) return text;
    if (rep.attachment && rep.attachment.name) return "Attachment: " + rep.attachment.name;
    return "";
  };

  var attachmentCard = function (att) {
    var card = el("div", "attachment");
    var icon = el("span", "icon attachment-icon", "\uf15b");
    icon.setAttribute("aria-hidden", "true");
    card.appendChild(icon);
    var meta = el("div", "attachment-meta");
    meta.appendChild(el("span", "attachment-name", att.name || "file"));
    meta.appendChild(el("span", "attachment-size", formatFileSize(att.size)));
    card.appendChild(meta);
    var link = document.createElement("a");
    link.className = "attachment-download";
    link.setAttribute("href", "/api/v1/files/" + encodeURIComponent(String(att.id || "")));
    link.setAttribute("download", att.name || "file");
    link.setAttribute("aria-label", "Download " + (att.name || "file"));
    var dlIcon = el("span", "icon", "\uf019");
    dlIcon.setAttribute("aria-hidden", "true");
    link.appendChild(dlIcon);
    link.appendChild(el("span", "sr-only", "Download"));
    card.appendChild(link);
    return card;
  };

  var escapeRegExp = function (s) {
    return String(s).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  };

  var appendTextWithMentions = function (parent, text) {
    var value = String(text || "");
    var names = Array.from(state.members.values())
      .map(function (m) { return m.name; })
      .filter(function (n) { return typeof n === "string" && n.length > 0; })
      .sort(function (a, b) { return b.length - a.length; });
    if (!names.length) {
      parent.appendChild(document.createTextNode(value));
      return;
    }
    var re = new RegExp("@(?:" + names.map(escapeRegExp).join("|") + ")(?=$|\\s|[.,!?;:])", "gi");
    var last = 0;
    var match;
    while ((match = re.exec(value)) !== null) {
      if (match.index > 0 && !/\s/.test(value.charAt(match.index - 1))) {
        re.lastIndex = match.index + 1;
        continue;
      }
      if (match.index > last) parent.appendChild(document.createTextNode(value.slice(last, match.index)));
      parent.appendChild(el("span", "mention", match[0]));
      last = match.index + match[0].length;
    }
    if (last < value.length) parent.appendChild(document.createTextNode(value.slice(last)));
  };

  var appendBodyWithMentions = function (container, body) {
    appendTextWithMentions(container, body);
  };

  // --- Mermaid diagrams ----------------------------------------------------

  var MERMAID_THEME_VARS = {
    light: {
      darkMode: false,
      background: "#eff1f5",
      mainBkg: "#ccd0da",
      primaryColor: "#ccd0da",
      primaryTextColor: "#4c4f69",
      primaryBorderColor: "#1550c8",
      secondaryColor: "#e6e9ef",
      tertiaryColor: "#bcc0cc",
      lineColor: "#5c5f77",
      textColor: "#4c4f69",
      nodeBorder: "#1550c8",
      clusterBkg: "#e6e9ef",
      clusterBorder: "#6c6f85",
      edgeLabelBackground: "#eff1f5",
      noteBkgColor: "#df8e1d",
      noteTextColor: "#181926",
      actorBkg: "#ccd0da",
      actorBorder: "#1550c8",
      signalColor: "#4c4f69",
      labelBoxBkgColor: "#ccd0da",
      labelTextColor: "#4c4f69",
      fontFamily: '"FiraCode Nerd Font", monospace',
      fontSize: "14px"
    },
    dark: {
      darkMode: true,
      background: "#24273a",
      mainBkg: "#363a4f",
      primaryColor: "#363a4f",
      primaryTextColor: "#cad3f5",
      primaryBorderColor: "#b7bdf8",
      secondaryColor: "#1e2030",
      tertiaryColor: "#494d64",
      lineColor: "#8087a2",
      textColor: "#cad3f5",
      nodeBorder: "#b7bdf8",
      clusterBkg: "#1e2030",
      clusterBorder: "#5b6078",
      edgeLabelBackground: "#24273a",
      noteBkgColor: "#eed49f",
      noteTextColor: "#24273a",
      actorBkg: "#363a4f",
      actorBorder: "#b7bdf8",
      signalColor: "#cad3f5",
      labelBoxBkgColor: "#363a4f",
      labelTextColor: "#cad3f5",
      fontFamily: '"FiraCode Nerd Font", monospace',
      fontSize: "14px"
    }
  };

  var mermaidConfiguredTheme = null;

  var mermaidConfig = function (theme) {
    var vars = MERMAID_THEME_VARS[theme] || MERMAID_THEME_VARS.light;
    return {
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      theme: "base",
      themeVariables: vars,
      htmlLabels: false,
      flowchart: { htmlLabels: false, useMaxWidth: true },
      sequence: { useMaxWidth: true }
    };
  };

  var loadMermaid = function () {
    if (window.mermaid) return Promise.resolve(window.mermaid);
    if (state.mermaidLoad) return state.mermaidLoad;
    state.mermaidLoad = new Promise(function (resolve, reject) {
      var script = document.createElement("script");
      script.src = "/app-mermaid.js";
      script.async = true;
      script.onload = function () {
        if (window.mermaid) resolve(window.mermaid);
        else reject(new Error("Mermaid library unavailable"));
      };
      script.onerror = function () {
        state.mermaidLoad = null;
        reject(new Error("Failed to load Mermaid library"));
      };
      var parent = document.head || document.body;
      if (parent && parent.appendChild) parent.appendChild(script);
      else reject(new Error("Mermaid script container unavailable"));
    });
    return state.mermaidLoad;
  };

  var ensureMermaid = function () {
    return loadMermaid().then(function (m) {
      if (mermaidConfiguredTheme !== currentTheme) {
        if (typeof m.initialize === "function") m.initialize(mermaidConfig(currentTheme));
        mermaidConfiguredTheme = currentTheme;
      }
      return m;
    });
  };

  var parseMermaidSegments = function (body) {
    var lines = String(body || "").split("\n");
    var segments = [];
    var buf = [];
    var openRe = /^\s*```\s*mermaid\s*$/i;
    var closeRe = /^\s*```\s*$/;
    var i = 0;
    while (i < lines.length) {
      if (openRe.test(lines[i])) {
        var j = i + 1;
        while (j < lines.length && !closeRe.test(lines[j])) j++;
        if (j < lines.length) {
          if (buf.length) {
            segments.push({ kind: "text", text: buf.join("\n") });
            buf = [];
          }
          segments.push({ kind: "mermaid", source: lines.slice(i + 1, j).join("\n").trim() });
          i = j + 1;
          continue;
        }
      }
      buf.push(lines[i]);
      i++;
    }
    if (buf.length) segments.push({ kind: "text", text: buf.join("\n") });
    return segments;
  };

  var insertSvg = function (container, svg) {
    if (!svg) throw new Error("empty diagram");
    if (typeof DOMParser !== "function") throw new Error("SVG parser unavailable");
    var parsed = new DOMParser().parseFromString(svg, "image/svg+xml");
    var root = parsed && parsed.documentElement;
    if (!root || String(root.nodeName || "").toLowerCase() === "parsererror") {
      throw new Error("invalid diagram SVG");
    }
    var node = (typeof document.importNode === "function") ? document.importNode(root, true) : root;
    container.replaceChildren(node);
  };

  var getMermaidSvg = function (source) {
    var key = currentTheme + "\n" + source;
    if (state.mermaidCache.has(key)) return Promise.resolve(state.mermaidCache.get(key));
    return ensureMermaid().then(function (m) {
      var id = "mermaid-" + (++state.mermaidSeq);
      return m.render(id, source);
    }).then(function (result) {
      var svg = result && result.svg ? result.svg : "";
      if (!svg) throw new Error("empty diagram");
      state.mermaidCache.set(key, svg);
      return svg;
    });
  };

  var showMermaidFallback = function (container, source, err, message) {
    container.replaceChildren();
    var pre = el("pre", "mermaid-fallback", source);
    container.appendChild(pre);
    var note = el("p", "mermaid-error", message || "Could not render Mermaid diagram.");
    note.setAttribute("role", "alert");
    if (err && err.message) note.setAttribute("title", String(err.message));
    container.appendChild(note);
  };

  var ZOOM_MIN = 1;
  var ZOOM_MAX = 3;
  var ZOOM_STEP = 0.25;
  var MODAL_CONTROL_IDS = [
    "diagram-close", "diagram-zoom-out", "diagram-zoom-in", "diagram-zoom-reset", "diagram-source-toggle"
  ];
  var zoomState = { zoom: 1, x: 0, y: 0, drag: null };
  var modalControls = function () {
    var controls = MODAL_CONTROL_IDS.map(function (id) { return $(id); }).filter(function (node) {
      return !!node && !node.disabled && !node.hidden;
    });
    var sourcePre = $("diagram-modal-source");
    if (sourcePre && !sourcePre.hidden) controls.push(sourcePre);
    return controls;
  };
  var isModalSourceTarget = function (target) {
    if (!target) return false;
    var sourcePre = $("diagram-modal-source");
    if (!sourcePre) return false;
    if (target === sourcePre) return true;
    if (typeof sourcePre.contains === "function" && sourcePre.contains(target)) return true;
    return !!(target.closest && target.closest(".diagram-source-modal"));
  };
  var triggerIdentity = function (trigger) {
    if (!trigger || !trigger.getAttribute) return null;
    return {
      mid: trigger.getAttribute("data-mid") || "",
      index: trigger.getAttribute("data-diagram-index") || "0"
    };
  };
  var liveDiagramTrigger = function (identity) {
    var feed = $("feed");
    if (!feed || typeof feed.querySelectorAll !== "function") return null;
    var nodes = feed.querySelectorAll(".mermaid-diagram");
    if (identity) {
      for (var i = 0; i < nodes.length; i++) {
        var node = nodes[i];
        if (!node || node.hidden) continue;
        if ((node.getAttribute("data-mid") || "") === identity.mid &&
            (node.getAttribute("data-diagram-index") || "0") === identity.index) {
          return node;
        }
      }
    }
    for (var j = 0; j < nodes.length; j++) {
      if (nodes[j] && !nodes[j].hidden) return nodes[j];
    }
    return null;
  };
  var syncModalSource = function (expanded) {
    var sourcePre = $("diagram-modal-source");
    if (sourcePre) sourcePre.hidden = !expanded;
    var sourceBtn = $("diagram-source-toggle");
    if (sourceBtn) {
      sourceBtn.setAttribute("aria-expanded", expanded ? "true" : "false");
      sourceBtn.setAttribute("aria-label", expanded ? "Hide Mermaid source" : "Show Mermaid source");
      sourceBtn.setAttribute("title", expanded ? "Hide source" : "Show source");
    }
  };

  var paintZoom = function () {
    var zoom = $("diagram-zoom");
    if (!zoom || !zoom.style) return;
    zoom.style.transform = "translate(" + zoomState.x + "px, " + zoomState.y + "px) scale(" + zoomState.zoom + ")";
  };

  var setZoom = function (value, keepPan) {
    zoomState.zoom = Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, value));
    if (!keepPan) {
      zoomState.x = 0;
      zoomState.y = 0;
    }
    paintZoom();
  };

  var stepZoom = function (steps) {
    setZoom(zoomState.zoom + steps * ZOOM_STEP, true);
  };

  var panZoom = function (dx, dy) {
    zoomState.x += dx;
    zoomState.y += dy;
    paintZoom();
  };

  var zoomOpen = function () {
    var overlay = $("diagram-modal");
    return !!(overlay && !overlay.hidden);
  };

  var restoreModalFocus = function () {
    var identity = state.modalTrigger;
    state.modalTrigger = null;
    state.modalSource = null;
    var target = liveDiagramTrigger(identity);
    if (!target) {
      var composer = $("chat-input");
      var chatForm = $("chat-form");
      if (composer && !composer.hidden && (!chatForm || !chatForm.hidden)) target = composer;
    }
    if (!target) target = $("members-toggle");
    if (target && typeof target.focus === "function") target.focus();
  };

  var renderModalDiagram = function () {
    var canvas = $("diagram-zoom");
    if (!canvas) return;
    var source = state.modalSource;
    if (!source) return;
    var sourcePre = $("diagram-modal-source");
    if (sourcePre) sourcePre.textContent = source;
    var key = currentTheme + "\n" + source;
    var showSvg = function (svg) {
      try { insertSvg(canvas, svg); } catch (err) { showMermaidFallback(canvas, source, err); }
    };
    if (state.mermaidCache.has(key)) { showSvg(state.mermaidCache.get(key)); return; }
    canvas.replaceChildren(el("p", "mermaid-loading", "Rendering diagram..."));
    getMermaidSvg(source).then(function (svg) {
      if (state.modalSource !== source) return;
      showSvg(svg);
    }).catch(function (err) {
      if (state.modalSource !== source) return;
      showMermaidFallback(canvas, source, err);
    });
  };

  var openDiagramModal = function (source, trigger) {
    var overlay = $("diagram-modal");
    if (!overlay) return;
    state.modalSource = source;
    state.modalTrigger = triggerIdentity(trigger);
    zoomState.zoom = 1;
    zoomState.x = 0;
    zoomState.y = 0;
    zoomState.drag = null;
    overlay.classList.remove("dragging");
    syncModalSource(false);
    renderModalDiagram();
    setInert($("app"), true);
    overlay.hidden = false;
    paintZoom();
    var closeBtn = $("diagram-close");
    if (closeBtn && typeof closeBtn.focus === "function") closeBtn.focus();
    else if (typeof overlay.focus === "function") overlay.focus();
  };

  var closeDiagramModal = function () {
    var overlay = $("diagram-modal");
    if (!overlay) return;
    overlay.hidden = true;
    overlay.classList.remove("dragging");
    zoomState.drag = null;
    setInert($("app"), false);
    restoreModalFocus();
  };

  var openTableModal = function (data, trigger) {
    var overlay = $("table-modal");
    var body = $("table-modal-body");
    if (!overlay || !body || !data) return;
    state.tableModalData = data;
    state.tableModalTrigger = trigger || null;
    body.replaceChildren();
    body.appendChild(buildMarkdownTable(data.header, data.aligns, data.rows));
    setInert($("app"), true);
    overlay.hidden = false;
    var closeBtn = $("table-close");
    if (closeBtn && typeof closeBtn.focus === "function") closeBtn.focus();
    else if (typeof overlay.focus === "function") overlay.focus();
  };

  var closeTableModal = function () {
    var overlay = $("table-modal");
    if (!overlay || overlay.hidden) return;
    overlay.hidden = true;
    setInert($("app"), false);
    var trigger = state.tableModalTrigger;
    state.tableModalTrigger = null;
    state.tableModalData = null;
    if (trigger && typeof trigger.focus === "function") trigger.focus();
  };

  var tableModalControls = function () {
    var controls = [$("table-close")];
    var body = $("table-modal-body");
    if (body && typeof body.querySelectorAll === "function") {
      var links = body.querySelectorAll("a");
      for (var i = 0; i < links.length; i++) controls.push(links[i]);
    }
    return controls.filter(function (node) {
      return !!node && !node.disabled && !node.hidden;
    });
  };

  var wireTableModal = function () {
    var overlay = $("table-modal");
    if (!overlay) return;
    overlay.addEventListener("click", function (ev) {
      if (ev.target === overlay) closeTableModal();
    });
    var closeBtn = $("table-close");
    if (closeBtn) closeBtn.addEventListener("click", closeTableModal);
    document.addEventListener("keydown", function (ev) {
      if (overlay.hidden) return;
      if (ev.key === "Escape") {
        if (ev.preventDefault) ev.preventDefault();
        closeTableModal();
        return;
      }
      if (ev.key !== "Tab") return;
      var controls = tableModalControls();
      if (!controls.length) return;
      var idx = controls.indexOf(document.activeElement);
      var next;
      if (ev.shiftKey) next = idx <= 0 ? controls.length - 1 : idx - 1;
      else next = idx < 0 || idx === controls.length - 1 ? 0 : idx + 1;
      if (ev.preventDefault) ev.preventDefault();
      if (controls[next] && typeof controls[next].focus === "function") controls[next].focus();
    });
  };

  var wireDiagramModal = function () {
    var overlay = $("diagram-modal");
    if (!overlay) return;
    overlay.addEventListener("click", function (ev) {
      if (ev.target === overlay) closeDiagramModal();
    });
    overlay.addEventListener("wheel", function (ev) {
      if (isModalSourceTarget(ev.target)) return;
      if (ev.preventDefault) ev.preventDefault();
      stepZoom(ev.deltaY < 0 ? 1 : -1);
    }, { passive: false });
    overlay.addEventListener("pointerdown", function (ev) {
      if (ev.target === overlay || ev.button !== 0) return;
      if (isModalSourceTarget(ev.target)) return;
      if (ev.target && typeof ev.target.closest === "function" && ev.target.closest(".diagram-toolbar")) return;
      zoomState.drag = { x: ev.clientX, y: ev.clientY, left: zoomState.x, top: zoomState.y };
      overlay.classList.add("dragging");
      if (ev.preventDefault) ev.preventDefault();
    });
    window.addEventListener("pointermove", function (ev) {
      var drag = zoomState.drag;
      if (!drag) return;
      zoomState.x = drag.left + ev.clientX - drag.x;
      zoomState.y = drag.top + ev.clientY - drag.y;
      paintZoom();
    });
    var endDrag = function () {
      zoomState.drag = null;
      overlay.classList.remove("dragging");
    };
    window.addEventListener("pointerup", endDrag);
    window.addEventListener("pointercancel", endDrag);
    var closeBtn = $("diagram-close");
    if (closeBtn) closeBtn.addEventListener("click", closeDiagramModal);
    var zoomOutBtn = $("diagram-zoom-out");
    if (zoomOutBtn) zoomOutBtn.addEventListener("click", function () { stepZoom(-1); });
    var zoomInBtn = $("diagram-zoom-in");
    if (zoomInBtn) zoomInBtn.addEventListener("click", function () { stepZoom(1); });
    var zoomResetBtn = $("diagram-zoom-reset");
    if (zoomResetBtn) zoomResetBtn.addEventListener("click", function () { setZoom(1, false); });
    var sourceBtn = $("diagram-source-toggle");
    if (sourceBtn) sourceBtn.addEventListener("click", function () {
      var sourcePre = $("diagram-modal-source");
      var expanded = sourcePre ? sourcePre.hidden : false;
      syncModalSource(expanded);
    });
    document.addEventListener("keydown", function (ev) {
      if (!zoomOpen()) return;
      if (ev.key === "Tab") {
        var controls = modalControls();
        if (!controls.length) {
          if (ev.preventDefault) ev.preventDefault();
          return;
        }
        var idx = controls.indexOf(document.activeElement);
        var next;
        if (ev.shiftKey) next = idx <= 0 ? controls.length - 1 : idx - 1;
        else next = idx < 0 || idx === controls.length - 1 ? 0 : idx + 1;
        if (ev.preventDefault) ev.preventDefault();
        if (controls[next] && typeof controls[next].focus === "function") controls[next].focus();
        return;
      }
      if (ev.key === "Escape") {
        if (ev.preventDefault) ev.preventDefault();
        closeDiagramModal();
        return;
      }
      if (isModalSourceTarget(ev.target)) return;
      var handled = true;
      switch (ev.key) {
        case "+": case "=": stepZoom(1); break;
        case "-": case "_": stepZoom(-1); break;
        case "0": setZoom(1, true); break;
        case "a": setZoom(1, false); break;
        case "h": panZoom(-40, 0); break;
        case "l": panZoom(40, 0); break;
        case "k": panZoom(0, -40); break;
        case "j": panZoom(0, 40); break;
        default: handled = false;
      }
      if (handled && ev.preventDefault) ev.preventDefault();
    });
  };

  var renderMermaidInto = function (viewport, source, mid, diagramIndex) {
    var key = currentTheme + "\n" + source;
    var showSvg = function (svg) {
      var btn = el("button", "mermaid-diagram");
      btn.type = "button";
      btn.setAttribute("aria-label", "Open Mermaid diagram");
      btn.setAttribute("title", "Open diagram");
      btn.setAttribute("data-mid", mid || "");
      btn.setAttribute("data-diagram-index", String(diagramIndex == null ? 0 : diagramIndex));
      try { insertSvg(btn, svg); } catch (err) { showMermaidFallback(viewport, source, err); return; }
      btn.addEventListener("click", function () { openDiagramModal(source, btn); });
      viewport.replaceChildren(btn);
    };
    if (state.mermaidCache.has(key)) { showSvg(state.mermaidCache.get(key)); return; }
    viewport.replaceChildren(el("p", "mermaid-loading", "Rendering diagram..."));
    getMermaidSvg(source).then(function (svg) {
      if (viewport.isConnected === false) return;
      showSvg(svg);
    }).catch(function (err) {
      if (viewport.isConnected === false) return;
      showMermaidFallback(viewport, source, err);
    });
  };

  var mermaidBlock = function (source, mid, diagramIndex) {
    var figure = el("figure", "mermaid-block");
    var viewport = el("div", "mermaid-viewport");
    var sourcePre = el("pre", "mermaid-source", source);
    sourcePre.hidden = true;
    var actions = el("div", "mermaid-actions");
    var sourceBtn = el("button", "ghost icon-btn mermaid-source-btn");
    sourceBtn.type = "button";
    sourceBtn.setAttribute("aria-label", "Show Mermaid source");
    sourceBtn.setAttribute("aria-expanded", "false");
    sourceBtn.setAttribute("title", "Show source");
    var icon = el("span", "icon", "\uf121");
    icon.setAttribute("aria-hidden", "true");
    sourceBtn.appendChild(icon);
    sourceBtn.addEventListener("click", function () {
      sourcePre.hidden = !sourcePre.hidden;
      var expanded = !sourcePre.hidden;
      sourceBtn.setAttribute("aria-expanded", expanded ? "true" : "false");
      sourceBtn.setAttribute("aria-label", expanded ? "Hide Mermaid source" : "Show Mermaid source");
      sourceBtn.setAttribute("title", expanded ? "Hide source" : "Show source");
    });
    actions.appendChild(sourceBtn);
    figure.appendChild(viewport);
    figure.appendChild(actions);
    figure.appendChild(sourcePre);
    renderMermaidInto(viewport, source, mid, diagramIndex);
    return figure;
  };

  // --- Markdown rendering --------------------------------------------------

  var MD_FENCE_OPEN = /^```\s*([A-Za-z0-9_+-]*)\s*$/;
  var MD_FENCE_CLOSE = /^```\s*$/;
  var MD_HEADING = /^(#{1,6})\s+(.*)$/;
  var MD_HR = /^\s*(?:---+|\*\*\*+|___+)\s*$/;
  var MD_UL = /^\s*[-*+]\s+(.*)$/;
  var MD_OL = /^\s*\d+[.)]\s+(.*)$/;
  var MD_QUOTE = /^\s*>\s?(.*)$/;

  var MD_ESCAPABLE = "\\*_~`[]\\";
  var isMdWordChar = function (ch) {
    return /[A-Za-z0-9_]/.test(ch || "");
  };
  var findSingleMarker = function (s, marker, start, underscore) {
    var from = start;
    while (from < s.length) {
      var idx = s.indexOf(marker, from);
      if (idx < 0) return -1;
      var prev = idx > 0 ? s.charAt(idx - 1) : "";
      var next = idx + 1 < s.length ? s.charAt(idx + 1) : "";
      if (prev === marker || next === marker) {
        from = idx + 1;
        continue;
      }
      if (underscore && isMdWordChar(next)) {
        from = idx + 1;
        continue;
      }
      return idx;
    }
    return -1;
  };

  var renderInlineLine = function (parent, line, opts) {
    var options = opts || {};
    var allowLinks = options.allowLinks !== false;
    var s = String(line || "");
    var buf = "";
    var i = 0;
    var flush = function () {
      if (!buf) return;
      appendTextWithMentions(parent, buf);
      buf = "";
    };
    while (i < s.length) {
      var ch = s.charAt(i);
      if (ch === "\\" && i + 1 < s.length && MD_ESCAPABLE.indexOf(s.charAt(i + 1)) >= 0) {
        flush();
        parent.appendChild(document.createTextNode(s.charAt(i + 1)));
        i += 2;
        continue;
      }
      if (ch === "`" && s.charAt(i - 1) !== "`" && s.charAt(i + 1) !== "`") {
        var codeEnd = s.indexOf("`", i + 1);
        if (codeEnd > i + 1 && s.charAt(codeEnd + 1) !== "`") {
          flush();
          var code = el("code");
          code.textContent = s.slice(i + 1, codeEnd);
          parent.appendChild(code);
          i = codeEnd + 1;
          continue;
        }
      }
      if (allowLinks && ch === "[") {
        var lm = /^\[([^\]]+)\]\(([^)]*)\)/.exec(s.slice(i));
        if (lm) {
          var url = lm[2].trim();
          if (/^(https?:|mailto:)/i.test(url)) {
            flush();
            var a = document.createElement("a");
            a.setAttribute("href", url);
            a.setAttribute("target", "_blank");
            a.setAttribute("rel", "noopener noreferrer nofollow");
            renderInlineLine(a, lm[1], { allowLinks: false });
            parent.appendChild(a);
            i += lm[0].length;
            continue;
          }
          buf += lm[0];
          i += lm[0].length;
          continue;
        }
      }
      var two = s.slice(i, i + 2);
      if (two === "**" || two === "__" || two === "~~") {
        var openerBlocked = (ch === "_" && isMdWordChar(s.charAt(i - 1)));
        if (!openerBlocked && s.charAt(i + 2) !== ch) {
          var close = -1;
          var from = i + 2;
          while (from < s.length) {
            var idx = s.indexOf(two, from);
            if (idx < 0) break;
            if (s.charAt(idx - 1) === ch || s.charAt(idx + 2) === ch) {
              from = idx + 1;
              continue;
            }
            if (ch === "_" && isMdWordChar(s.charAt(idx + 2))) {
              from = idx + 1;
              continue;
            }
            close = idx;
            break;
          }
          if (close > i + 2) {
            flush();
            var strong = el(two === "~~" ? "del" : "strong");
            renderInlineLine(strong, s.slice(i + 2, close), { allowLinks: allowLinks });
            parent.appendChild(strong);
            i = close + 2;
            continue;
          }
        }
      }
      if ((ch === "*" || ch === "_") && s.charAt(i - 1) !== ch && s.charAt(i + 1) !== ch) {
        if (ch !== "_" || !isMdWordChar(s.charAt(i - 1))) {
          var singleEnd = findSingleMarker(s, ch, i + 1, ch === "_");
          if (singleEnd > i + 1) {
            flush();
            var em = el("em");
            renderInlineLine(em, s.slice(i + 1, singleEnd), { allowLinks: allowLinks });
            parent.appendChild(em);
            i = singleEnd + 1;
            continue;
          }
        }
      }
      buf += ch;
      i++;
    }
    flush();
  };

  var renderInline = function (parent, text, opts) {
    var parts = String(text || "").split("\n");
    for (var i = 0; i < parts.length; i++) {
      if (i > 0) parent.appendChild(el("br"));
      renderInlineLine(parent, parts[i], opts);
    }
  };

  var splitTableRow = function (line) {
    var s = String(line || "").trim();
    if (s.charAt(0) === "|") s = s.slice(1);
    if (s.length && s.charAt(s.length - 1) === "|" && s.charAt(s.length - 2) !== "\\") {
      s = s.slice(0, -1);
    }
    var cells = [];
    var buf = "";
    var inCode = false;
    for (var i = 0; i < s.length; i++) {
      var ch = s.charAt(i);
      if (ch === "\\" && i + 1 < s.length && s.charAt(i + 1) === "|") {
        buf += "|";
        i++;
        continue;
      }
      if (ch === "`") {
        inCode = !inCode;
        buf += ch;
        continue;
      }
      if (ch === "|" && !inCode) {
        cells.push(buf.trim());
        buf = "";
        continue;
      }
      buf += ch;
    }
    cells.push(buf.trim());
    return cells;
  };

  var tableAligns = function (line) {
    if (!line || line.indexOf("-") < 0) return null;
    var cells = splitTableRow(line);
    if (!cells.length) return null;
    var aligns = [];
    for (var i = 0; i < cells.length; i++) {
      var c = cells[i];
      if (!/^:?-{3,}:?$/.test(c)) return null;
      var align = "";
      if (c.charAt(0) === ":" && c.charAt(c.length - 1) === ":") align = "center";
      else if (c.charAt(c.length - 1) === ":") align = "right";
      else if (c.charAt(0) === ":") align = "left";
      aligns.push(align);
    }
    return aligns;
  };

  var tableStart = function (lines, idx) {
    if (idx + 1 >= lines.length) return null;
    if (String(lines[idx] || "").indexOf("|") < 0) return null;
    var aligns = tableAligns(lines[idx + 1]);
    if (!aligns) return null;
    var header = splitTableRow(lines[idx]);
    if (!header.length || header.length !== aligns.length) return null;
    return { header: header, aligns: aligns };
  };

  var buildMarkdownTable = function (header, aligns, rows) {
    var tbl = el("table");
    var thead = el("thead");
    var headRow = el("tr");
    for (var tc = 0; tc < header.length; tc++) {
      var th = el("th");
      if (aligns[tc]) th.style.textAlign = aligns[tc];
      renderInline(th, header[tc]);
      headRow.appendChild(th);
    }
    thead.appendChild(headRow);
    tbl.appendChild(thead);
    var tbody = el("tbody");
    for (var r = 0; r < rows.length; r++) {
      var trow = el("tr");
      for (var tdIdx = 0; tdIdx < header.length; tdIdx++) {
        var td = el("td");
        if (aligns[tdIdx]) td.style.textAlign = aligns[tdIdx];
        renderInline(td, rows[r][tdIdx] || "");
        trow.appendChild(td);
      }
      tbody.appendChild(trow);
    }
    tbl.appendChild(tbody);
    return tbl;
  };

  var isMarkdownBlockStart = function (line) {
    return MD_FENCE_OPEN.test(line) || MD_HEADING.test(line) || MD_HR.test(line) ||
      MD_UL.test(line) || MD_OL.test(line) || MD_QUOTE.test(line);
  };

  var renderMarkdown = function (container, body) {
    var lines = String(body || "").replace(/\r\n?/g, "\n").split("\n");
    var i = 0;
    while (i < lines.length) {
      var line = lines[i];
      if (!line.trim()) {
        i++;
        continue;
      }
      var fence = line.match(MD_FENCE_OPEN);
      if (fence) {
        var j = i + 1;
        while (j < lines.length && !MD_FENCE_CLOSE.test(lines[j])) j++;
        if (j < lines.length) {
          var pre = el("pre");
          var code = el("code");
          if (fence[1]) code.className = "language-" + fence[1].toLowerCase();
          code.textContent = lines.slice(i + 1, j).join("\n");
          pre.appendChild(code);
          container.appendChild(pre);
          i = j + 1;
          continue;
        }
      }
      var table = tableStart(lines, i);
      if (table) {
        var tableRows = [];
        var rowIdx = i + 2;
        while (rowIdx < lines.length && lines[rowIdx].trim() && lines[rowIdx].indexOf("|") >= 0) {
          var cells = splitTableRow(lines[rowIdx]);
          if (cells.length < table.header.length) {
            while (cells.length < table.header.length) cells.push("");
          } else if (cells.length > table.header.length) {
            cells = cells.slice(0, table.header.length);
          }
          tableRows.push(cells);
          rowIdx++;
        }
        var tableShell = el("div", "table-shell");
        var expandBtn = el("button", "table-expand-btn", "Expand");
        expandBtn.type = "button";
        expandBtn.setAttribute("aria-label", "Open table full screen");
        expandBtn.setAttribute("title", "Open table full screen");
        var tableData = {
          header: table.header.slice(),
          aligns: table.aligns.slice(),
          rows: tableRows.map(function (r) { return r.slice(); })
        };
        expandBtn.addEventListener("click", function () {
          openTableModal(tableData, expandBtn);
        });
        tableShell.appendChild(expandBtn);
        tableShell.appendChild(el("p", "table-scroll-hint", "Swipe sideways to see the full table."));
        var tableWrap = el("div", "table-wrap");
        tableWrap.setAttribute("tabindex", "0");
        tableWrap.setAttribute("role", "region");
        tableWrap.setAttribute("aria-label", "Scrollable table");
        tableWrap.appendChild(buildMarkdownTable(table.header, table.aligns, tableRows));
        tableShell.appendChild(tableWrap);
        container.appendChild(tableShell);
        i = rowIdx;
        continue;
      }
      var heading = line.match(MD_HEADING);
      if (heading) {
        var h = el("p", "md-heading md-h" + heading[1].length);
        renderInline(h, heading[2]);
        container.appendChild(h);
        i++;
        continue;
      }
      if (MD_HR.test(line)) {
        container.appendChild(el("hr"));
        i++;
        continue;
      }
      if (MD_UL.test(line)) {
        var ul = el("ul");
        while (i < lines.length) {
          var um = lines[i].match(MD_UL);
          if (!um) break;
          var li = el("li");
          renderInline(li, um[1]);
          ul.appendChild(li);
          i++;
        }
        container.appendChild(ul);
        continue;
      }
      if (MD_OL.test(line)) {
        var ol = el("ol");
        while (i < lines.length) {
          var om = lines[i].match(MD_OL);
          if (!om) break;
          var oli = el("li");
          renderInline(oli, om[1]);
          ol.appendChild(oli);
          i++;
        }
        container.appendChild(ol);
        continue;
      }
      if (MD_QUOTE.test(line)) {
        var quoteLines = [];
        while (i < lines.length) {
          var qm = lines[i].match(MD_QUOTE);
          if (!qm) break;
          quoteLines.push(qm[1]);
          i++;
        }
        var bq = el("blockquote");
        renderInline(bq, quoteLines.join("\n"));
        container.appendChild(bq);
        continue;
      }
      var para = [line];
      i++;
      while (i < lines.length && lines[i].trim() && !isMarkdownBlockStart(lines[i]) && !tableStart(lines, i)) {
        para.push(lines[i]);
        i++;
      }
      var p = el("p");
      renderInline(p, para.join("\n"));
      container.appendChild(p);
    }
  };

  var renderMessageBody = function (container, body, mid) {
    var segments = parseMermaidSegments(body);
    var hasMermaid = false;
    for (var i = 0; i < segments.length; i++) {
      if (segments[i].kind === "mermaid") hasMermaid = true;
    }
    if (!hasMermaid) {
      renderMarkdown(container, body);
      return false;
    }
    var diagramIndex = 0;
    for (var j = 0; j < segments.length; j++) {
      var seg = segments[j];
      if (seg.kind === "mermaid") {
        container.appendChild(mermaidBlock(seg.source, mid, diagramIndex++));
        continue;
      }
      if (!seg.text) continue;
      var textDiv = el("div", "msg-text");
      renderMarkdown(textDiv, seg.text);
      container.appendChild(textDiv);
    }
    return true;
  };

  var bodyMentions = function (body, name) {
    if (!name) return false;
    var text = String(body || "");
    var re = new RegExp("@" + escapeRegExp(name) + "(?=$|\\s|[.,!?;:])", "gi");
    var match;
    while ((match = re.exec(text)) !== null) {
      if (match.index === 0 || /\s/.test(text.charAt(match.index - 1))) return true;
      re.lastIndex = match.index + 1;
    }
    return false;
  };

  var mentionsMe = function (m) {
    if (!state.member || !m) return false;
    if (m.from_id === meID()) return false;
    return bodyMentions(m.body, state.member.name);
  };

  var wsSend = function (obj) {
    var ws = state.es;
    if (!ws || ws.readyState !== 1) return false;
    try {
      ws.send(JSON.stringify(obj));
      return true;
    } catch (err) {
      void err;
      return false;
    }
  };

  var clearMentionAlert = function () {
    state.unreadMentions = 0;
    var badge = $("mention-badge");
    if (badge) {
      badge.hidden = true;
      badge.textContent = "";
    }
    document.title = "Atrium room";
  };

  var bumpMentionAlert = function (messageId) {
    state.unreadMentions += 1;
    state.lastMentionId = messageId;
    var badge = $("mention-badge");
    if (badge) {
      badge.hidden = false;
      badge.textContent = state.unreadMentions === 1
        ? "1 mention"
        : state.unreadMentions + " mentions";
    }
    document.title = "(" + state.unreadMentions + ") Atrium room";
  };

  var readReceipt = function (m) {
    if (!m || m.from_id !== meID()) return "";
    var readers = Array.from(state.members.values()).filter(function (mm) {
      return mm.id !== meID() && typeof mm.last_read_seq === "number" &&
        mm.last_read_seq >= m.seq;
    }).sort(byName);
    if (!readers.length) return "";
    var names = readers.slice(0, 3).map(function (mm) { return mm.name; }).join(", ");
    var extra = readers.length > 3 ? " +" + (readers.length - 3) : "";
    return "read by " + names + extra;
  };

  var maybeAck = function () {
    if (!state.member || document.visibilityState === "hidden") return;
    if (state.maxSeq <= state.lastAckedSeq) return;
    var seq = state.maxSeq;
    if (wsSend({ type: "ack", seq: seq })) state.lastAckedSeq = seq;
  };

  var jumpToMessage = function (id) {
    if (!id) return;
    var nodes = $("feed").querySelectorAll(".msg");
    var reduce = typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].getAttribute("data-mid") === id) {
        var node = nodes[i];
        node.scrollIntoView({ block: "center", behavior: reduce ? "auto" : "smooth" });
        node.classList.add("msg-flash");
        setTimeout(function () { node.classList.remove("msg-flash"); }, 1200);
        return;
      }
    }
  };

  var setReplyTo = function (m) {
    if (!m || m.deleted_at) return;
    state.replyTo = { id: m.id, from: m.from || "(unknown)", body: m.body || "", attachment: m.attachment || null, deleted: false };
    $("reply-from").textContent = state.replyTo.from;
    $("reply-snippet").textContent = replySnippet(state.replyTo);
    $("reply-bar").hidden = false;
    $("chat-input").focus();
  };

  var clearReplyTo = function () {
    state.replyTo = null;
    $("reply-bar").hidden = true;
    $("reply-from").textContent = "";
    $("reply-snippet").textContent = "";
  };

  var messageURL = function (id) {
    return API.messages + "/" + encodeURIComponent(String(id || ""));
  };

  var isOwnMessage = function (m) {
    return !!(m && state.member && state.member.kind !== "agent" && m.from_id === state.member.id);
  };

  var findMessageNode = function (id) {
    var feed = $("feed");
    if (!feed || typeof feed.querySelectorAll !== "function" || !id) return null;
    var nodes = feed.querySelectorAll(".msg");
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].getAttribute("data-mid") === id) return nodes[i];
    }
    return null;
  };

  var focusNode = function (node) {
    if (!node || typeof node.focus !== "function") return false;
    try {
      node.focus({ preventScroll: true });
    } catch (err) {
      void err;
      node.focus();
    }
    return true;
  };

  var groupStartFor = function (id) {
    var prev = null;
    for (var i = 0; i < state.items.length; i++) {
      var item = state.items[i];
      if (item.kind !== "message") {
        prev = null;
        continue;
      }
      var m = item.message;
      if (m.id === id) {
        return !prev || prev.from_id !== m.from_id ||
          (Date.parse(m.created_at) - Date.parse(prev.created_at)) > GROUP_WINDOW_MS;
      }
      prev = m;
    }
    return true;
  };

  var editedLabel = function (m) {
    var span = el("span", "msg-edited", "edited");
    var title = fullTimeLabel(m.edited_at);
    if (title) span.setAttribute("title", title);
    return span;
  };

  var actionButton = function (cls, label, glyph) {
    var btn = el("button", "msg-action " + cls);
    btn.type = "button";
    btn.setAttribute("aria-label", label);
    btn.setAttribute("title", label);
    var icon = el("span", "icon", glyph);
    icon.setAttribute("aria-hidden", "true");
    btn.appendChild(icon);
    return btn;
  };

  var replyQuoteElement = function (m) {
    if (!m || !m.reply_to || !m.reply_to.id) return null;
    var quote = el("button", "reply-quote");
    quote.type = "button";
    quote.setAttribute("aria-label", "Jump to replied message from " + (m.reply_to.from || "unknown"));
    quote.appendChild(el("span", "reply-quote-from", "Reply to " + (m.reply_to.from || "(unknown)")));
    quote.appendChild(el("span", "reply-quote-body", replySnippet(m.reply_to)));
    quote.addEventListener("click", function () { jumpToMessage(m.reply_to.id); });
    return quote;
  };

  var messageBubble = function (m, groupStart) {
    var wrap = el("div", "msg" + (m.from_id === meID() ? " msg-own" : "") +
      (groupStart ? " grp-start" : "") + (mentionsMe(m) ? " mention-me" : "") +
      (m.deleted_at ? " msg-deleted-wrap" : "") +
      (state.editingId === m.id ? " msg-editing" : ""));
    wrap.setAttribute("data-mid", m.id || "");
    wrap.setAttribute("tabindex", "-1");
    if (groupStart) {
      var head = el("div", "msg-head");
      head.appendChild(avatar(m.from_id || m.from, (m.from || "?").slice(0, 1).toUpperCase(), m.from_kind));
      head.appendChild(el("span", "msg-from", m.from || "(unknown)"));
      head.appendChild(kindBadge(m.from_kind));
      head.appendChild(el("span", "msg-at", timeLabel(m.created_at)));
      if (m.edited_at && !m.deleted_at) head.appendChild(editedLabel(m));
      wrap.appendChild(head);
    } else if (m.edited_at && !m.deleted_at) {
      var meta = el("div", "msg-head msg-head-meta");
      meta.appendChild(editedLabel(m));
      wrap.appendChild(meta);
    }
    if (m.deleted_at) {
      var tomb = el("div", "msg-body msg-body-deleted");
      tomb.appendChild(el("span", "msg-tombstone", "This message was deleted"));
      tomb.appendChild(el("span", "msg-deleted", "deleted"));
      wrap.appendChild(tomb);
      return wrap;
    }
    var quote = replyQuoteElement(m);
    if (quote) wrap.appendChild(quote);
    if (state.editingId === m.id) {
      var form = el("form", "edit-form");
      form.addEventListener("submit", function (ev) {
        if (ev.preventDefault) ev.preventDefault();
        void submitEdit(m.id);
      });
      var inputId = "edit-input-" + String(m.id || "").replace(/[^A-Za-z0-9_-]/g, "_");
      var errId = "edit-error-" + String(m.id || "").replace(/[^A-Za-z0-9_-]/g, "_");
      var label = el("label", "edit-label", "Edit message");
      label.setAttribute("for", inputId);
      form.appendChild(label);
      var textarea = el("textarea", "edit-input");
      textarea.id = inputId;
      textarea.rows = 3;
      textarea.setAttribute("maxlength", String(MAX_BODY_BYTES));
      textarea.setAttribute("aria-describedby", errId);
      textarea.value = typeof state.editDraft === "string" ? state.editDraft : (m.body || "");
      var error = el("p", "edit-error");
      error.id = errId;
      error.setAttribute("role", "alert");
      error.hidden = true;
      textarea.addEventListener("input", function () {
        state.editDraft = textarea.value;
        error.hidden = true;
        error.textContent = "";
      });
      textarea.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape") {
          if (ev.preventDefault) ev.preventDefault();
          if (!state.editBusy) cancelEdit(m.id, true);
        }
      });
      form.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape") {
          if (ev.preventDefault) ev.preventDefault();
          if (!state.editBusy) cancelEdit(m.id, true);
        }
      });
      var editPointerDown = false;
      form.addEventListener("mousedown", function () { editPointerDown = true; });
      form.addEventListener("pointerdown", function () { editPointerDown = true; });
      form.addEventListener("mouseup", function () {
        setTimeout(function () { editPointerDown = false; }, 0);
      });
      form.addEventListener("focusout", function (ev) {
        if (state.editBusy || state.editingId !== m.id || editPointerDown) return;
        var next = ev && ev.relatedTarget;
        if (next && form.contains && form.contains(next)) return;
        cancelEdit(m.id, true);
      });
      form.appendChild(textarea);
      form.appendChild(error);
      var editActions = el("div", "edit-actions");
      var cancelBtn = el("button", "ghost cancel-btn", "Cancel");
      cancelBtn.type = "button";
      cancelBtn.addEventListener("click", function () { cancelEdit(m.id, true); });
      var saveBtn = el("button", "save-btn", "Save");
      saveBtn.type = "button";
      saveBtn.addEventListener("click", function () { void submitEdit(m.id); });
      editActions.appendChild(cancelBtn);
      editActions.appendChild(saveBtn);
      form.appendChild(editActions);
      wrap.appendChild(form);
      return wrap;
    }
    var body = el("div", "msg-body");
    if (renderMessageBody(body, m.body || "", m.id || "")) {
      wrap.classList.add("msg-mermaid");
      body.classList.add("has-mermaid");
    }
    if (m.attachment) body.appendChild(attachmentCard(m.attachment));
    wrap.appendChild(body);
    var actions = el("div", "msg-actions");
    var replyBtn = el("button", "reply-btn");
    replyBtn.type = "button";
    replyBtn.title = "Reply to this message";
    replyBtn.setAttribute("aria-label", "Reply to " + (m.from || "message"));
    var replyIcon = el("span", "icon", "\uf112");
    replyIcon.setAttribute("aria-hidden", "true");
    replyBtn.appendChild(replyIcon);
    replyBtn.addEventListener("click", function () { setReplyTo(m); });
    actions.appendChild(replyBtn);
    if (isOwnMessage(m)) {
      var editBtn = actionButton("edit-btn", "Edit message", "\uf040");
      editBtn.addEventListener("click", function () {
        var cur = state.messages.get(m.id);
        if (cur) startEdit(cur);
      });
      var deleteBtn = actionButton("delete-btn", "Delete message", "\uf1f8");
      deleteBtn.addEventListener("click", function () {
        var cur = state.messages.get(m.id);
        if (cur) openDeleteModal(cur);
      });
      actions.appendChild(editBtn);
      actions.appendChild(deleteBtn);
    }
    var receipt = readReceipt(m);
    if (receipt) actions.appendChild(el("span", "read-by", receipt));
    wrap.appendChild(actions);
    return wrap;
  };

  var sameAttachment = function (a, b) {
    if (!a && !b) return true;
    if (!a || !b) return false;
    return a.id === b.id && a.name === b.name && a.size === b.size && a.mime === b.mime;
  };

  var propagateReplySnapshots = function (parent) {
    var changed = [];
    var deleted = !!parent.deleted_at;
    var body = deleted ? "" : (parent.body || "");
    var attachment = deleted ? null : (parent.attachment || null);
    var entries = Array.from(state.messages.entries());
    for (var i = 0; i < entries.length; i++) {
      var id = entries[i][0];
      var msg = entries[i][1];
      if (!msg || id === parent.id || !msg.reply_to || msg.reply_to.id !== parent.id) continue;
      var rep = msg.reply_to;
      if (rep.body === body && !!rep.deleted === deleted && sameAttachment(rep.attachment, attachment)) continue;
      var nextReply = Object.assign({}, rep, { body: body, deleted: deleted });
      if (attachment) nextReply.attachment = Object.assign({}, attachment);
      else delete nextReply.attachment;
      var nextMsg = Object.assign({}, msg, { reply_to: nextReply });
      storeMessage(nextMsg);
      changed.push(id);
    }
    return changed;
  };

  var refreshBubble = function (id) {
    var feed = $("feed");
    var old = findMessageNode(id);
    var m = state.messages.get(id);
    if (!feed || !old || !m || !old.parentNode || typeof old.parentNode.replaceChild !== "function") return null;
    var scrollTop = feed.scrollTop;
    var atBottom = nearBottom(feed) && feed.scrollHeight > feed.clientHeight;
    var active = document.activeElement;
    var hadFocus = !!(active && (active === old || (old.contains && old.contains(active))));
    var next = messageBubble(m, groupStartFor(id));
    old.parentNode.replaceChild(next, old);
    if (atBottom) feed.scrollTop = feed.scrollHeight;
    else feed.scrollTop = scrollTop;
    if (hadFocus && !nodeWithin(document.activeElement, next)) focusNode(next);
    return next;
  };

  var refreshMessageDom = function (id) {
    var node = findMessageNode(id);
    if (!node) return null;
    if (state.editingId === id) {
      var m = state.messages.get(id);
      var oldQuote = node.querySelectorAll(".reply-quote")[0];
      var nextQuote = replyQuoteElement(m);
      if (!oldQuote || !nextQuote || !oldQuote.parentNode || typeof oldQuote.parentNode.replaceChild !== "function") return null;
      var active = document.activeElement;
      var hadFocus = !!(active && (active === oldQuote || (oldQuote.contains && oldQuote.contains(active))));
      oldQuote.parentNode.replaceChild(nextQuote, oldQuote);
      if (hadFocus) focusNode(nextQuote);
      return nextQuote;
    }
    return refreshBubble(id);
  };

  var focusMessage = function (id) {
    var node = findMessageNode(id);
    if (node && focusNode(node)) return true;
    var composer = $("chat-input");
    return composer ? focusNode(composer) : false;
  };

  var focusEditInput = function (id) {
    var node = findMessageNode(id);
    if (!node) return false;
    var inputs = node.querySelectorAll(".edit-input");
    if (!inputs.length) return false;
    var input = inputs[0];
    focusNode(input);
    var len = String(input.value || "").length;
    if (typeof input.setSelectionRange === "function") input.setSelectionRange(len, len);
    return true;
  };

  var startEdit = function (m) {
    if (!isOwnMessage(m) || m.deleted_at) return;
    if (state.editingId && state.editingId !== m.id) cancelEdit(state.editingId, false);
    state.editingId = m.id;
    state.editDraft = m.body || "";
    state.editBusy = false;
    refreshBubble(m.id);
    focusEditInput(m.id);
  };

  var cancelEdit = function (id, restoreFocus) {
    if (state.editingId !== id) return;
    state.editingId = null;
    state.editDraft = "";
    state.editBusy = false;
    var node = refreshBubble(id);
    if (restoreFocus && node) {
      var buttons = node.querySelectorAll(".edit-btn");
      if (buttons.length && focusNode(buttons[0])) return;
      focusNode(node);
    }
  };

  var submitEdit = async function (id) {
    if (state.editBusy || state.editingId !== id) return;
    var m = state.messages.get(id);
    if (!m || m.deleted_at) {
      cancelEdit(id, true);
      return;
    }
    var node = findMessageNode(id);
    var input = node ? node.querySelectorAll(".edit-input")[0] : null;
    var errorNode = node ? node.querySelectorAll(".edit-error")[0] : null;
    var body = String(input ? input.value : state.editDraft).trim();
    var showError = function (text) {
      if (!errorNode) {
        node = findMessageNode(id);
        errorNode = node ? node.querySelectorAll(".edit-error")[0] : null;
      }
      if (errorNode) {
        errorNode.textContent = text;
        errorNode.hidden = false;
      }
    };
    if (!body) {
      showError("Message body is required.");
      if (input) focusNode(input);
      return;
    }
    var bytes = body.length;
    if (typeof TextEncoder === "function") bytes = new TextEncoder().encode(body).length;
    if (bytes > MAX_BODY_BYTES) {
      showError("Message is too large (max " + MAX_BODY_BYTES + " bytes).");
      if (input) focusNode(input);
      return;
    }
    state.editBusy = true;
    if (errorNode) {
      errorNode.hidden = true;
      errorNode.textContent = "";
    }
    var setEditDisabled = function (disabled) {
      var live = findMessageNode(id);
      if (!live) return;
      var saveBtn = live.querySelectorAll(".save-btn")[0];
      var cancelBtn = live.querySelectorAll(".cancel-btn")[0];
      if (saveBtn) saveBtn.disabled = disabled;
      if (cancelBtn) cancelBtn.disabled = disabled;
    };
    setEditDisabled(true);
    var headers = { "Content-Type": "application/json" };
    if (state.csrf) headers["X-CSRF-Token"] = state.csrf;
    try {
      var data = await api(messageURL(id), {
        method: "PATCH",
        headers: headers,
        body: JSON.stringify({ body: body })
      });
      if (!validMessage(data)) throw new Error("Invalid edit response.");
      var wasEditing = state.editingId === id;
      if (wasEditing) {
        state.editingId = null;
        state.editDraft = "";
        state.editBusy = false;
      }
      applyMessageUpdate(data);
      if (wasEditing) focusMessage(id);
    } catch (err) {
      if (state.editingId !== id) return;
      state.editBusy = false;
      node = findMessageNode(id);
      if (!node) return;
      errorNode = node.querySelectorAll(".edit-error")[0];
      if (errorNode) {
        errorNode.textContent = err && err.message ? err.message : "Could not save edit.";
        errorNode.hidden = false;
      }
      setEditDisabled(false);
    }
  };

  var closeEditorIfDeleted = function (m) {
    if (state.editingId === m.id && m.deleted_at) {
      state.editingId = null;
      state.editDraft = "";
      state.editBusy = false;
    }
  };

  var updateReplyBarFor = function (m) {
    if (!state.replyTo || state.replyTo.id !== m.id) return;
    if (m.deleted_at) {
      clearReplyTo();
      return;
    }
    state.replyTo.body = m.body || "";
    state.replyTo.attachment = m.attachment || null;
    state.replyTo.deleted = false;
    $("reply-snippet").textContent = replySnippet(state.replyTo);
  };

  var applyMessageUpdate = function (m) {
    if (!validMessage(m) || !state.messages.has(m.id)) return null;
    var keepEditor = state.editingId === m.id && !m.deleted_at;
    storeMessage(m);
    closeEditorIfDeleted(m);
    updateReplyBarFor(m);
    var quoteIds = propagateReplySnapshots(m);
    var parentNode = keepEditor ? findMessageNode(m.id) : refreshMessageDom(m.id);
    for (var i = 0; i < quoteIds.length; i++) {
      if (quoteIds[i] !== m.id) refreshMessageDom(quoteIds[i]);
    }
    return parentNode;
  };

  var upsertMessage = function (m) {
    return applyMessageUpdate(m);
  };

  var replaceMessage = function (m) {
    return applyMessageUpdate(m);
  };

  var handleMessageUpdate = function (message) {
    if (!validMessage(message)) return;
    if (!state.messages.has(message.id)) return;
    applyMessageUpdate(message);
  };

  var noticeBubble = function (item) {
    var wrap = el("div", "notice-wrap");
    wrap.appendChild(el("span", "notice", item.text));
    return wrap;
  };

  var retryHistory = function () {
    state.historyError = false;
    state.historyRequested = false;
    renderFeed();
    void refetchHistory();
  };

  var updateReadReceipts = function () {
    var feed = $("feed");
    if (!feed || typeof feed.querySelectorAll !== "function") return;
    var nodes = feed.querySelectorAll(".msg");
    for (var i = 0; i < nodes.length; i++) {
      var node = nodes[i];
      var mid = node && node.getAttribute ? node.getAttribute("data-mid") : "";
      var m = mid ? state.messages.get(mid) : null;
      if (!m) continue;
      var actionNodes = node.querySelectorAll(".msg-actions");
      if (!actionNodes.length) continue;
      var actions = actionNodes[0];
      var receipt = readReceipt(m);
      var receiptNodes = actions.querySelectorAll(".read-by");
      var existing = receiptNodes.length ? receiptNodes[0] : null;
      if (receipt) {
        if (existing) {
          if (existing.textContent !== receipt) existing.textContent = receipt;
          existing.hidden = false;
        } else {
          actions.appendChild(el("span", "read-by", receipt));
        }
      } else if (existing) {
        if (existing.parentNode && typeof existing.parentNode.removeChild === "function") {
          existing.parentNode.removeChild(existing);
        } else {
          existing.hidden = true;
          existing.textContent = "";
        }
      }
    }
  };

  var nodeWithin = function (node, ancestor) {
    var cur = node;
    while (cur) {
      if (cur === ancestor) return true;
      cur = cur.parentNode;
    }
    return false;
  };

  var closestMessage = function (node, feed) {
    var cur = node;
    while (cur && cur !== feed) {
      if (cur.className && String(cur.className).split(/\s+/).indexOf("msg") >= 0) return cur;
      cur = cur.parentNode;
    }
    return null;
  };

  var feedFocusableNodes = function (scope) {
    var out = [];
    if (!scope || typeof scope.querySelectorAll !== "function") return out;
    var found = scope.querySelectorAll("button, a, input, textarea, select");
    for (var i = 0; i < found.length; i++) out.push(found[i]);
    var tables = scope.querySelectorAll(".table-wrap");
    for (var j = 0; j < tables.length; j++) out.push(tables[j]);
    return out;
  };

  var feedFocusKey = function (node) {
    var tag = String(node.tagName || "").toUpperCase();
    var cls = String(node.className || "");
    var id = node.id || "";
    var href = node.getAttribute ? (node.getAttribute("href") || "") : "";
    var diagramIndex = node.getAttribute ? node.getAttribute("data-diagram-index") : null;
    var text = "";
    if (String(cls).split(/\s+/).indexOf("mermaid-diagram") < 0) {
      text = String(node.textContent || "").trim().slice(0, 120);
    }
    return [tag, id, cls, href, diagramIndex === null ? "" : diagramIndex, text].join("|");
  };

  var captureFeedFocus = function (feed) {
    var active = document.activeElement;
    if (!feed || !active || active === feed || !nodeWithin(active, feed)) return null;
    var msg = closestMessage(active, feed);
    var scope = msg || feed;
    var key = feedFocusKey(active);
    var candidates = feedFocusableNodes(scope);
    var ordinal = 0;
    for (var i = 0; i < candidates.length; i++) {
      if (candidates[i] === active) break;
      if (feedFocusKey(candidates[i]) === key) ordinal += 1;
    }
    return {
      mid: msg ? (msg.getAttribute("data-mid") || "") : "",
      key: key,
      ordinal: ordinal
    };
  };

  var restoreFeedFocus = function (identity) {
    if (!identity) return;
    var feed = $("feed");
    if (!feed) return;
    var scope = feed;
    if (identity.mid) {
      var msgs = feed.querySelectorAll(".msg");
      scope = null;
      for (var i = 0; i < msgs.length; i++) {
        if (msgs[i].getAttribute("data-mid") === identity.mid) {
          scope = msgs[i];
          break;
        }
      }
    }
    var target = null;
    if (scope) {
      var candidates = feedFocusableNodes(scope);
      var seen = 0;
      for (var j = 0; j < candidates.length; j++) {
        if (feedFocusKey(candidates[j]) !== identity.key) continue;
        if (seen === identity.ordinal) {
          target = candidates[j];
          break;
        }
        seen += 1;
      }
    }
    if (!target) {
      var composer = $("chat-input");
      var chatForm = $("chat-form");
      if (composer && !composer.hidden && (!chatForm || !chatForm.hidden)) target = composer;
    }
    if (!target) target = $("members-toggle");
    if (target && typeof target.focus === "function") {
      try {
        target.focus({ preventScroll: true });
      } catch (err) {
        void err;
        target.focus();
      }
    }
  };

  var renderFeed = function () {
    var feed = $("feed");
    var scrollTop = feed.scrollTop;
    var atBottom = nearBottom(feed);
    var focusIdentity = captureFeedFocus(feed);
    feed.replaceChildren();
    if (!state.items.length) {
      if (state.historyError) {
        var errorBox = el("div", "feed-empty");
        var errorText = el("p", "feed-error-text", "Could not load room history. Check your connection and try again.");
        errorText.setAttribute("role", "alert");
        errorBox.appendChild(errorText);
        var retry = el("button", "retry-btn", "Retry");
        retry.type = "button";
        retry.addEventListener("click", function () { retryHistory(); });
        errorBox.appendChild(retry);
        feed.appendChild(errorBox);
      } else {
        var message = state.historyRequested ? "No messages yet. Say hello." : "Loading messages...";
        var empty = el("p", "feed-empty", message);
        empty.setAttribute("role", "status");
        feed.appendChild(empty);
      }
    }
    var prev = null;
    for (var i = 0; i < state.items.length; i++) {
      var item = state.items[i];
      if (item.kind === "notice") {
        feed.appendChild(noticeBubble(item));
        prev = null;
        continue;
      }
      var m = item.message;
      var groupStart = !prev ||
        prev.from_id !== m.from_id ||
        (Date.parse(m.created_at) - Date.parse(prev.created_at)) > GROUP_WINDOW_MS;
      feed.appendChild(messageBubble(m, groupStart));
      prev = m;
    }
    if (atBottom) feed.scrollTop = feed.scrollHeight;
    else feed.scrollTop = scrollTop;
    restoreFeedFocus(focusIdentity);
    maybeAck();
  };

  var memberRow = function (m) {
    var li = el("li", "member");
    var av = avatar(m.id || m.name, (m.name || "?").slice(0, 1).toUpperCase(), m.kind);
    av.classList.add("member-avatar");
    li.appendChild(av);
    var meta = el("div", "member-meta");
    var row = el("div", "member-name-row");
    row.appendChild(el("span", "member-name", m.name + (m.id === meID() ? " (you)" : "")));
    var presence = m.online === true ? "Online" : (m.online === false ? "Offline" : "Presence unknown");
    var dot = el("span", "online " + (m.online === true ? "online-on" : m.online === false ? "online-off" : "online-unknown"));
    dot.setAttribute("aria-label", presence);
    dot.appendChild(el("span", "sr-only", presence));
    row.appendChild(dot);
    row.appendChild(kindBadge(m.kind));
    meta.appendChild(row);
    if (m.kind === "agent" && m.owner && m.owner.name) {
      meta.appendChild(el("span", "member-owner", "owned by " + m.owner.name));
    }
    li.appendChild(meta);
    if (m.kind === "agent" && state.member && state.member.kind === "human") {
      var actions = el("div", "member-actions");
      if (!m.owner) {
        var claim = el("button", "claim-btn ghost icon-btn");
        claim.type = "button";
        claim.setAttribute("aria-label", "Claim " + m.name + " as your agent");
        claim.setAttribute("title", "Claim");
        var claimIcon = el("span", "icon", "\uf0c1");
        claimIcon.setAttribute("aria-hidden", "true");
        claim.appendChild(claimIcon);
        claim.addEventListener("click", function () { claimMember(m, claim); });
        actions.appendChild(claim);
      }
      var kick = el("button", "kick-btn ghost icon-btn");
      kick.type = "button";
      kick.setAttribute("aria-label", "Kick " + m.name + " from the room");
      kick.setAttribute("title", "Kick");
      var kickIcon = el("span", "icon", "\uf05c");
      kickIcon.setAttribute("aria-hidden", "true");
      kick.appendChild(kickIcon);
      kick.addEventListener("click", function () { kickMember(m); });
      actions.appendChild(kick);
      li.appendChild(actions);
    }
    return li;
  };

  var groupHeader = function (text, count) {
    return el("li", "group-header", text + " (" + count + ")");
  };

  var byName = function (a, b) { return (a.name || "").localeCompare(b.name || ""); };

  var renderMembers = function () {
    var list = $("members-list");
    var members = Array.from(state.members.values());
    var humans = members.filter(function (m) { return m.kind === "human"; }).sort(byName);
    var agents = members.filter(function (m) { return m.kind === "agent"; }).sort(byName);
    list.replaceChildren();
    list.appendChild(groupHeader("Humans", humans.length));
    for (var i = 0; i < humans.length; i++) list.appendChild(memberRow(humans[i]));
    list.appendChild(groupHeader("Agents", agents.length));
    for (var j = 0; j < agents.length; j++) list.appendChild(memberRow(agents[j]));
    var room = state.room || {};
    $("room-name").textContent = room.name || room.id || "Atrium room";
    $("room-id").textContent = room.id ? "room " + room.id : "";
    $("member-count").textContent = state.members.size +
      (state.members.size === 1 ? " member" : " members");
  };

  var NOTIFY_STORAGE_KEY = "atrium_notify_mode";
  var NOTIFY_MODES = ["off", "mentions", "all"];

  var notifySupported = function () {
    return typeof window !== "undefined" &&
      typeof window.Notification === "function";
  };

  var notifyPermission = function () {
    if (!notifySupported()) return "unsupported";
    return typeof window.Notification.permission === "string" ? window.Notification.permission : "default";
  };

  var readNotifyMode = function () {
    try {
      if (typeof document.cookie !== "string") return "off";
      var parts = document.cookie.split(";");
      for (var i = 0; i < parts.length; i++) {
        var part = parts[i].trim();
        if (part.indexOf(NOTIFY_STORAGE_KEY + "=") !== 0) continue;
        var value = part.slice(NOTIFY_STORAGE_KEY.length + 1);
        if (NOTIFY_MODES.indexOf(value) >= 0) return value;
      }
    } catch (err) {
      void err;
    }
    return "off";
  };

  var writeNotifyMode = function (mode) {
    try {
      if (typeof document.cookie !== "string") return;
      document.cookie = NOTIFY_STORAGE_KEY + "=" + mode + "; Path=/; Max-Age=31536000; SameSite=Lax";
    } catch (err) {
      void err;
    }
  };

  var notifyModeLabel = function () {
    var mode = state.notifyMode || "off";
    var permission = notifyPermission();
    if (permission === "denied" || (mode !== "off" && permission !== "granted")) return "Blocked";
    if (mode === "mentions") return "Mentions";
    if (mode === "all") return "All";
    return "Off";
  };

  var renderNotify = function () {
    var btn = $("notify-btn");
    if (!btn) return;
    var supported = notifySupported();
    btn.hidden = !supported;
    if (!supported) return;
    var label = notifyModeLabel();
    var text = $("notify-label");
    if (text) text.textContent = label;
    btn.classList.toggle("notify-off", label === "Off");
    btn.classList.toggle("notify-mentions", label === "Mentions");
    btn.classList.toggle("notify-all", label === "All");
    btn.classList.toggle("notify-blocked", label === "Blocked");
    if (label === "Blocked") {
      btn.setAttribute("aria-label", "Notifications blocked. Allow notifications in browser settings");
      btn.setAttribute("title", "Notifications blocked. Allow notifications in browser settings");
    } else {
      btn.setAttribute("aria-label", "Notifications " + label + ". Change notification mode");
      btn.setAttribute("title", "Notifications: " + label + " (click to change)");
    }
  };

  var notifyActive = function () {
    if (document.visibilityState === "hidden") return true;
    return typeof document.hasFocus === "function" && !document.hasFocus();
  };

  var snippetForNotify = function (m) {
    var raw = String((m && m.body) || "").replace(/\s+/g, " ").trim();
    if (raw) {
      var chars = Array.from(raw);
      return chars.length > 140 ? chars.slice(0, 140).join("") : raw;
    }
    if (m && m.attachment && m.attachment.name) return "Attached file: " + m.attachment.name;
    return "";
  };

  var closeActiveNotifications = function () {
    state.activeNotifications.forEach(function (notification) {
      try {
        if (notification && typeof notification.close === "function") notification.close();
      } catch (err) {
        void err;
      }
    });
    state.activeNotifications.clear();
  };

  var maybeNotify = function (m) {
    if (!state.member || !m || m.deleted_at) return;
    if (!state.historyRequested) return;
    if (m.from_id === meID()) return;
    if (notifyPermission() !== "granted" || !notifyActive()) return;
    var mode = state.notifyMode || "off";
    if (mode === "off") return;
    if (mode === "mentions" && !mentionsMe(m)) return;
    var room = state.room || {};
    var title = (m.from || "Someone") + " in " + (room.name || room.id || "Atrium room");
    var notification;
    try {
      notification = new window.Notification(title, { body: snippetForNotify(m), tag: m.id || "" });
    } catch (err) {
      void err;
      return;
    }
    if (m.id) state.activeNotifications.set(m.id, notification);
    notification.addEventListener("click", function () {
      try {
        if (typeof window.focus === "function") window.focus();
      } catch (err) {
        void err;
      }
      if (m.id) jumpToMessage(m.id);
      try {
        if (notification && typeof notification.close === "function") notification.close();
      } catch (err) {
        void err;
      }
      if (m.id) state.activeNotifications.delete(m.id);
    });
  };

  var wireNotify = function () {
    var btn = $("notify-btn");
    if (btn) btn.addEventListener("click", function () {
      if (!notifySupported()) return;
      var permission = notifyPermission();
      if (permission === "denied") {
        renderNotify();
        return;
      }
      if (permission === "default") {
        var previousMode = state.notifyMode || "off";
        var request = window.Notification.requestPermission();
        Promise.resolve(request).then(function (result) {
          if (result === "granted" && previousMode === "off") {
            state.notifyMode = "mentions";
            writeNotifyMode(state.notifyMode);
          }
          renderNotify();
        }, function () {
          renderNotify();
        });
        return;
      }
      if (permission !== "granted") return;
      var idx = NOTIFY_MODES.indexOf(state.notifyMode || "off");
      state.notifyMode = NOTIFY_MODES[(idx + 1) % NOTIFY_MODES.length];
      writeNotifyMode(state.notifyMode);
      renderNotify();
    });
    document.addEventListener("visibilitychange", function () {
      if (!notifyActive()) closeActiveNotifications();
    });
    if (typeof window.addEventListener === "function") {
      window.addEventListener("focus", function () {
        if (!notifyActive()) closeActiveNotifications();
      });
    }
  };

  var KEEP_NAME_RE = /^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$/;

  var setKeepError = function (id, text) {
    var node = $(id);
    if (!node) return;
    node.textContent = text || "";
    node.hidden = !text;
  };

  var renderKeep = function () {
    var btn = $("keep-btn");
    if (!btn) return;
    var canKeep = !!(state.member && state.member.kind === "human");
    btn.hidden = !canKeep;
    var kept = state.keptAs || "";
    var label = $("keep-label");
    if (label) label.textContent = kept ? "Kept" : "Keep";
    btn.classList.toggle("kept", !!kept);
    if (kept) {
      btn.setAttribute("aria-label", "Kept as " + kept + ". Stop keeping this chat");
      btn.setAttribute("title", "Kept as " + kept + ". Click to stop keeping");
    } else {
      btn.setAttribute("aria-label", "Keep this chat permanently");
      btn.setAttribute("title", "Keep this chat permanently");
    }
  };

  var keepDialogControls = function () {
    var ids = state.keepDialog === "keep"
      ? ["keep-name", "keep-cancel", "keep-submit"]
      : ["unkeep-cancel", "unkeep-confirm"];
    return ids.map(function (id) { return $(id); }).filter(function (node) {
      return !!node && !node.disabled && !node.hidden;
    });
  };

  var openKeepModal = function (kind) {
    if (!state.member || state.member.kind !== "human" || state.keepDialog) return;
    state.keepDialog = kind;
    setKeepError("keep-error", "");
    setKeepError("unkeep-error", "");
    var modal = $(kind === "keep" ? "keep-modal" : "unkeep-modal");
    if (kind === "keep") {
      var input = $("keep-name");
      if (input) input.value = state.keptAs || "";
    }
    if (modal) modal.hidden = false;
    setInert($("app"), true);
    var focusNode = kind === "keep" ? $("keep-name") : $("unkeep-cancel");
    if (focusNode && typeof focusNode.focus === "function") focusNode.focus();
  };

  var closeKeepModal = function (force) {
    if (!state.keepDialog) return;
    if (state.keepBusy && !force) return;
    var kind = state.keepDialog;
    state.keepDialog = null;
    state.keepBusy = false;
    var modal = $(kind === "keep" ? "keep-modal" : "unkeep-modal");
    if (modal) modal.hidden = true;
    setKeepError("keep-error", "");
    setKeepError("unkeep-error", "");
    var submit = $("keep-submit");
    if (submit) submit.disabled = false;
    var confirm = $("unkeep-confirm");
    if (confirm) confirm.disabled = false;
    var keepCancel = $("keep-cancel");
    if (keepCancel) keepCancel.disabled = false;
    var unkeepCancel = $("unkeep-cancel");
    if (unkeepCancel) unkeepCancel.disabled = false;
    setInert($("app"), false);
    var btn = $("keep-btn");
    if (btn && typeof btn.focus === "function") btn.focus();
  };

  var keepNameError = function (name) {
    if (!name) return "Enter a chat name.";
    if (!KEEP_NAME_RE.test(name)) {
      return "Use 1 to 48 lowercase letters, digits, or hyphens; start and end with a letter or digit.";
    }
    return "";
  };

  var submitKeepModal = async function () {
    if (state.keepDialog !== "keep" || state.keepBusy) return;
    var input = $("keep-name");
    var name = String(input.value || "").trim();
    var localError = keepNameError(name);
    if (localError) {
      setKeepError("keep-error", localError);
      if (typeof input.focus === "function") input.focus();
      return;
    }
    var token = ++state.keepRequest;
    state.keepBusy = true;
    var submit = $("keep-submit");
    if (submit) submit.disabled = true;
    var keepCancel = $("keep-cancel");
    if (keepCancel) keepCancel.disabled = true;
    setKeepError("keep-error", "");
    try {
      var data = await api(API.keep, jsonInit({ name: name }));
      if (state.keepRequest !== token || state.keepDialog !== "keep") return;
      var slug = data && typeof data.kept_as === "string" && data.kept_as ? data.kept_as : name;
      state.keptAs = slug;
      renderKeep();
      closeKeepModal(true);
    } catch (err) {
      if (state.keepRequest !== token || state.keepDialog !== "keep") return;
      var message = err && err.message ? err.message : "Could not keep this chat.";
      if (err && err.code === "invalid_name") {
        message = keepNameError("invalid");
      }
      setKeepError("keep-error", message);
      if (typeof input.focus === "function") input.focus();
    } finally {
      if (state.keepRequest === token) {
        state.keepBusy = false;
        if (submit) submit.disabled = false;
        if (keepCancel) keepCancel.disabled = false;
      }
    }
  };

  var submitUnkeepModal = async function () {
    if (state.keepDialog !== "unkeep" || state.keepBusy) return;
    var token = ++state.keepRequest;
    state.keepBusy = true;
    var confirm = $("unkeep-confirm");
    if (confirm) confirm.disabled = true;
    var unkeepCancel = $("unkeep-cancel");
    if (unkeepCancel) unkeepCancel.disabled = true;
    setKeepError("unkeep-error", "");
    try {
      var headers = {};
      if (state.csrf) headers["X-CSRF-Token"] = state.csrf;
      await api(API.keep, { method: "DELETE", headers: headers });
      if (state.keepRequest !== token || state.keepDialog !== "unkeep") return;
      state.keptAs = "";
      renderKeep();
      closeKeepModal(true);
    } catch (err) {
      if (state.keepRequest !== token || state.keepDialog !== "unkeep") return;
      setKeepError("unkeep-error", err && err.message ? err.message : "Could not stop keeping this chat.");
      if (confirm && typeof confirm.focus === "function") confirm.focus();
    } finally {
      if (state.keepRequest === token) {
        state.keepBusy = false;
        if (confirm) confirm.disabled = false;
        if (unkeepCancel) unkeepCancel.disabled = false;
      }
    }
  };

  var wireKeep = function () {
    var btn = $("keep-btn");
    if (btn) btn.addEventListener("click", function () {
      if (state.keptAs) openKeepModal("unkeep");
      else openKeepModal("keep");
    });
    var form = $("keep-form");
    if (form) form.addEventListener("submit", function (ev) {
      if (ev.preventDefault) ev.preventDefault();
      void submitKeepModal();
    });
    var keepCancel = $("keep-cancel");
    if (keepCancel) keepCancel.addEventListener("click", function () { closeKeepModal(false); });
    var unkeepCancel = $("unkeep-cancel");
    if (unkeepCancel) unkeepCancel.addEventListener("click", function () { closeKeepModal(false); });
    var confirm = $("unkeep-confirm");
    if (confirm) confirm.addEventListener("click", function () { void submitUnkeepModal(); });
    document.addEventListener("keydown", function (ev) {
      if (!state.keepDialog) return;
      if (ev.key === "Escape") {
        if (ev.preventDefault) ev.preventDefault();
        if (!state.keepBusy) closeKeepModal(false);
        return;
      }
      if (ev.key !== "Tab") return;
      var controls = keepDialogControls();
      if (!controls.length) {
        if (ev.preventDefault) ev.preventDefault();
        return;
      }
      var idx = controls.indexOf(document.activeElement);
      var next;
      if (ev.shiftKey) next = idx <= 0 ? controls.length - 1 : idx - 1;
      else next = idx < 0 || idx === controls.length - 1 ? 0 : idx + 1;
      if (ev.preventDefault) ev.preventDefault();
      if (controls[next] && typeof controls[next].focus === "function") controls[next].focus();
    });
  };

  var deleteDialogControls = function () {
    return ["delete-cancel", "delete-confirm"].map(function (id) { return $(id); }).filter(function (node) {
      return !!node && !node.disabled && !node.hidden;
    });
  };

  var restoreDeleteFocus = function (id) {
    var node = id ? findMessageNode(id) : null;
    if (node) {
      var triggers = node.querySelectorAll(".delete-btn");
      if (triggers.length && focusNode(triggers[0])) return;
      if (focusNode(node)) return;
    }
    var composer = $("chat-input");
    if (composer && focusNode(composer)) return;
    focusNode($("members-toggle"));
  };

  var openDeleteModal = function (m) {
    if (!m || !isOwnMessage(m) || m.deleted_at || state.confirmDelete) return;
    state.confirmDelete = { id: m.id };
    state.deleteBusy = false;
    setKeepError("delete-error", "");
    var modal = $("delete-modal");
    if (modal) modal.hidden = false;
    setInert($("app"), true);
    focusNode($("delete-cancel"));
  };

  var closeDeleteModal = function (force) {
    if (!state.confirmDelete) return;
    if (state.deleteBusy && !force) return;
    var id = state.confirmDelete.id;
    state.confirmDelete = null;
    state.deleteBusy = false;
    var modal = $("delete-modal");
    if (modal) modal.hidden = true;
    setKeepError("delete-error", "");
    var confirm = $("delete-confirm");
    if (confirm) confirm.disabled = false;
    var cancel = $("delete-cancel");
    if (cancel) cancel.disabled = false;
    setInert($("app"), false);
    restoreDeleteFocus(id);
  };

  var submitDelete = async function () {
    if (!state.confirmDelete || state.deleteBusy) return;
    var id = state.confirmDelete.id;
    state.deleteBusy = true;
    var confirm = $("delete-confirm");
    var cancel = $("delete-cancel");
    if (confirm) confirm.disabled = true;
    if (cancel) cancel.disabled = true;
    setKeepError("delete-error", "");
    var headers = {};
    if (state.csrf) headers["X-CSRF-Token"] = state.csrf;
    try {
      var data = await api(messageURL(id), { method: "DELETE", headers: headers });
      if (!state.confirmDelete || state.confirmDelete.id !== id) return;
      if (!validMessage(data)) throw new Error("Invalid delete response.");
      if (state.editingId === id) {
        state.editingId = null;
        state.editDraft = "";
        state.editBusy = false;
      }
      applyMessageUpdate(data);
      closeDeleteModal(true);
    } catch (err) {
      if (!state.confirmDelete || state.confirmDelete.id !== id) return;
      state.deleteBusy = false;
      if (confirm) confirm.disabled = false;
      if (cancel) cancel.disabled = false;
      setKeepError("delete-error", err && err.message ? err.message : "Could not delete message.");
      if (confirm) focusNode(confirm);
    }
  };

  var wireDeleteModal = function () {
    var modal = $("delete-modal");
    if (!modal) return;
    var cancel = $("delete-cancel");
    if (cancel) cancel.addEventListener("click", function () { closeDeleteModal(false); });
    var confirm = $("delete-confirm");
    if (confirm) confirm.addEventListener("click", function () { void submitDelete(); });
    document.addEventListener("keydown", function (ev) {
      if (!state.confirmDelete) return;
      if (ev.key === "Escape") {
        if (ev.preventDefault) ev.preventDefault();
        if (!state.deleteBusy) closeDeleteModal(false);
        return;
      }
      if (ev.key !== "Tab") return;
      var controls = deleteDialogControls();
      if (!controls.length) {
        if (ev.preventDefault) ev.preventDefault();
        return;
      }
      var idx = controls.indexOf(document.activeElement);
      var next;
      if (ev.shiftKey) next = idx <= 0 ? controls.length - 1 : idx - 1;
      else next = idx < 0 || idx === controls.length - 1 ? 0 : idx + 1;
      if (ev.preventDefault) ev.preventDefault();
      focusNode(controls[next]);
    });
  };

  var wireEditShortcuts = function () {
    document.addEventListener("keydown", function (ev) {
      if (ev.key !== "Escape" || !state.editingId || state.editBusy) return;
      if (ev.preventDefault) ev.preventDefault();
      cancelEdit(state.editingId, true);
    });
  };

  var render = function () {
    renderFeed();
    renderMembers();
    renderKeep();
    renderNotify();
  };

  // --- Actions -------------------------------------------------------------

  var kickMember = async function (target) {
    if (!window.confirm("Kick " + target.name + " from the room?")) return;
    try {
      await api(API.kickPrefix + encodeURIComponent(target.id) + API.kickAction, jsonInit({}));
      removeMember(target.id);
      renderMembers();
    } catch (err) {
      addNotice("Kick failed: " + err.message);
      renderFeed();
    }
  };

  var claimMember = async function (target, button) {
    if (button) button.disabled = true;
    try {
      var claimed = await api(API.kickPrefix + encodeURIComponent(target.id) + API.claimAction, jsonInit({}));
      upsertMember(claimed);
      renderMembers();
    } catch (err) {
      addNotice("Claim failed: " + err.message);
      renderFeed();
    } finally {
      if (button) button.disabled = false;
    }
  };

  var leaveRoom = function () {
    if (state.leaving) return;
    state.leaving = true;
    api(API.leave, jsonInit({})).then(function () {
      teardownSession();
      showJoin();
    }, function (err) {
      state.leaving = false;
      showLocalNotice("Leave failed: " + (err && err.message ? err.message : "unknown error"));
    });
  };

  var stopPresenceTimers = function () {
    if (state.presenceTimer) {
      clearInterval(state.presenceTimer);
      state.presenceTimer = null;
    }
    if (state.heartbeatTimer) {
      clearInterval(state.heartbeatTimer);
      state.heartbeatTimer = null;
    }
  };

  var startPresenceTimers = function () {
    stopPresenceTimers();
    state.presenceTimer = setInterval(function () {
      if (document.visibilityState !== "hidden" && state.member) refreshSnapshot();
    }, SNAPSHOT_MS);
    state.heartbeatTimer = setInterval(function () {
      if (document.visibilityState !== "hidden" && state.member) sendHeartbeat();
    }, HEARTBEAT_MS);
  };

  var clearTypingState = function () {
    state.typing.forEach(function (entry) {
      if (entry.timer) clearTimeout(entry.timer);
    });
    state.typing.clear();
    renderTyping();
  };

  var teardownSession = function () {
    stopEvents();
    closeActiveNotifications();
    stopPresenceTimers();
    clearTyping();
    if (state.typingIdleTimer) {
      clearTimeout(state.typingIdleTimer);
      state.typingIdleTimer = null;
    }
    clearTypingState();
    state.member = null;
    state.room = null;
    state.csrf = "";
    state.items = [];
    state.messages.clear();
    state.clients.clear();
    state.members.clear();
    state.departed.clear();
    state.maxSeq = 0;
    state.lastAckedSeq = 0;
    state.historyRequested = false;
    state.historyInFlight = false;
    state.historyPending = false;
    state.historyError = false;
    state.pollHistoryTimer = null;
    state.mermaidCache.clear();
    state.mermaidLoad = null;
    state.mermaidSeq = 0;
    state.modalSource = null;
    state.modalTrigger = null;
    state.editingId = null;
    state.editDraft = "";
    state.editBusy = false;
    state.confirmDelete = null;
    state.deleteBusy = false;
    state.keptAs = "";
    state.keepDialog = null;
    state.keepBusy = false;
    state.keepRequest += 1;
    state.lastMentionId = null;
    clearReplyTo();
    hideMentionMenu();
    clearMentionAlert();
    if (document.body && document.body.classList) document.body.classList.remove("members-open");
    var panel = $("members-panel");
    if (panel) {
      panel.removeAttribute("role");
      panel.removeAttribute("aria-modal");
      panel.removeAttribute("aria-labelledby");
    }
    setInert($("topbar"), false);
    setInert($("chat"), false);
    var membersToggle = $("members-toggle");
    if (membersToggle) {
      var mobileNow = typeof window.matchMedia === "function" && window.matchMedia("(max-width: 900px)").matches;
      var expandedNow = mobileNow ? false : !document.body.classList.contains("members-hidden");
      membersToggle.setAttribute("aria-expanded", expandedNow ? "true" : "false");
      membersToggle.setAttribute("aria-label", expandedNow ? "Hide members" : "Show members");
      membersToggle.setAttribute("title", expandedNow ? "Hide members" : "Show members");
    }
    var modal = $("diagram-modal");
    if (modal && !modal.hidden) {
      modal.hidden = true;
      setInert($("app"), false);
    }
    var tableModal = $("table-modal");
    if (tableModal && !tableModal.hidden) {
      tableModal.hidden = true;
      setInert($("app"), false);
    }
    state.tableModalData = null;
    state.tableModalTrigger = null;
    var keepModal = $("keep-modal");
    if (keepModal) keepModal.hidden = true;
    var unkeepModal = $("unkeep-modal");
    if (unkeepModal) unkeepModal.hidden = true;
    var deleteModal = $("delete-modal");
    if (deleteModal) deleteModal.hidden = true;
    setKeepError("keep-error", "");
    setKeepError("unkeep-error", "");
    setKeepError("delete-error", "");
    var deleteConfirm = $("delete-confirm");
    if (deleteConfirm) deleteConfirm.disabled = false;
    var deleteCancel = $("delete-cancel");
    if (deleteCancel) deleteCancel.disabled = false;
    var keepSubmit = $("keep-submit");
    if (keepSubmit) keepSubmit.disabled = false;
    var unkeepConfirm = $("unkeep-confirm");
    if (unkeepConfirm) unkeepConfirm.disabled = false;
    var keepCancel = $("keep-cancel");
    if (keepCancel) keepCancel.disabled = false;
    var unkeepCancel = $("unkeep-cancel");
    if (unkeepCancel) unkeepCancel.disabled = false;
    renderKeep();
    renderNotify();
    setInert($("app"), false);
    state.leaving = false;
  };

  // --- WebSocket realtime ---------------------------------------------------

  var wsURL = function (path) {
    var scheme = location.protocol === "https:" ? "wss:" : "ws:";
    return scheme + "//" + location.host + path;
  };

  var startEvents = function () {
    stopEvents();
    connectionStatus("connecting", "connecting");
    var ws;
    try {
      ws = new WebSocket(wsURL(API.events));
    } catch (err) {
      void err;
      startPolling();
      return;
    }
    var opened = false;
    state.es = ws;
    ws.onopen = function () {
      if (state.es !== ws) return;
      opened = true;
      state.reconnectDelay = 750;
      connectionStatus("live", "live");
      void refreshSession();
      maybeAck();
      refetchHistory();
      refreshSnapshot();
    };
    ws.onmessage = function (evt) {
      if (state.es !== ws) return;
      var data;
      try { data = JSON.parse(evt.data); } catch (err) { void err; return; }
      handleEvent(data);
    };
    ws.onclose = function () {
      if (state.es !== ws) return;
      state.es = null;
      // A socket that never opened (e.g. a tunnel relay that rejects
      // WebSocket upgrades) falls back to HTTP long-polling instead of
      // retrying forever.
      if (!opened) {
        startPolling();
        return;
      }
      connectionStatus("offline", "offline");
      scheduleReconnect();
    };
    ws.onerror = function () {
      // onclose follows; avoid scheduling twice.
    };
  };

  var stopEvents = function () {
    state.polling = false;
    if (state.pollHistoryTimer) {
      clearInterval(state.pollHistoryTimer);
      state.pollHistoryTimer = null;
    }
    if (state.es) {
      try { state.es.close(); } catch (err) { void err; }
      state.es = null;
    }
    if (state.reconnectTimer) {
      clearTimeout(state.reconnectTimer);
      state.reconnectTimer = null;
    }
  };

  // HTTP long-poll fallback for relays that cannot upgrade to WebSocket.
  var startPolling = async function () {
    if (state.polling || state.leaving) return;
    state.polling = true;
    state.reconnectDelay = 750;
    connectionStatus("live", "live");
    maybeAck();
    if (state.pollHistoryTimer) clearInterval(state.pollHistoryTimer);
    state.pollHistoryTimer = setInterval(function () {
      if (state.polling && !state.leaving) void refetchHistory();
    }, POLL_HISTORY_MS);
    void refreshSnapshot();
    await refetchHistory();
    if (!state.polling || state.leaving) return;
    void pollLoop();
  };

  var pollLoop = async function () {
    while (state.polling && !state.leaving) {
      try {
        var data = await api(API.wait + "?timeout=20s&since=" + state.maxSeq);
        if (!state.polling || state.leaving) break;
        var list = (data && data.messages) || [];
        var changed = false;
        for (var i = 0; i < list.length; i++) {
          var m = list[i];
          if (!validMessage(m)) continue;
          if (addMessage(m)) {
            var wasHidden = document.visibilityState === "hidden";
            var atBottom = nearBottom($("feed"));
            changed = true;
            maybeNotify(m);
            if (mentionsMe(m) && (wasHidden || !atBottom)) {
              bumpMentionAlert(m.id);
            }
          }
        }
        if (changed) renderFeed();
        if (state.polling && !state.leaving) await refetchHistory();
      } catch (err) {
        if (!state.polling || state.leaving) break;
        if (err && (err.code === "unauthorized" || err.code === "invalid_token")) {
          void onClosedEvent();
          break;
        }
        connectionStatus("retry", "offline");
        await new Promise(function (resolve) { setTimeout(resolve, 1500); });
        if (state.polling && !state.leaving) connectionStatus("live", "live");
      }
    }
  };

  // Exponential backoff, capped at 30s.
  var scheduleReconnect = function () {
    if (state.reconnectTimer || state.leaving) return;
    var capped = Math.min(state.reconnectDelay, MAX_RECONNECT_MS);
    var wait = capped >= MAX_RECONNECT_MS ? MAX_RECONNECT_MS : capped + Math.floor(Math.random() * 400);
    state.reconnectDelay = Math.min(capped * 2, MAX_RECONNECT_MS);
    connectionStatus("retry " + Math.round(wait / 1000) + "s", "offline");
    state.reconnectTimer = setTimeout(function () {
      state.reconnectTimer = null;
      if (state.leaving) return;
      startEvents();
    }, wait);
  };

  // Typing indicator for other members. Default "typing" expires quickly;
  // custom status text (e.g. waiting for approval) stays longer.
  var renderTyping = function () {
    var box = $("typing-indicator");
    if (!box) return;
    var parts = [];
    state.typing.forEach(function (entry, id) {
      var member = state.members.get(id);
      var name = (member && member.name) || entry.name || "(unknown)";
      parts.push(entry.text === "typing" ? name + " is typing…" : name + ": " + entry.text);
    });
    box.textContent = parts.join(" · ");
    box.hidden = parts.length === 0;
  };

  var removeTyping = function (id) {
    var cur = state.typing.get(id);
    if (!cur) return;
    if (cur.timer) clearTimeout(cur.timer);
    state.typing.delete(id);
    renderTyping();
  };

  var handleTypingEvent = function (ev) {
    var m = ev.member;
    if (!m || !m.id) return;
    if (m.id === meID()) return;
    upsertMember(m);
    var text = typeof ev.text === "string" ? ev.text.trim() : "";
    var cur = state.typing.get(m.id);
    if (cur && cur.timer) clearTimeout(cur.timer);
    if (!text) {
      state.typing.delete(m.id);
      renderTyping();
      return;
    }
    var ttl = text === "typing" ? TYPING_DEFAULT_TTL_MS : TYPING_CUSTOM_TTL_MS;
    var entry = {
      name: m.name || (cur && cur.name) || "(unknown)",
      text: text,
      timer: null
    };
    entry.timer = setTimeout(function () { removeTyping(m.id); }, ttl);
    state.typing.set(m.id, entry);
    renderTyping();
  };

  var handleEvent = function (ev) {
    if (!ev || typeof ev.type !== "string") return;
    if (ev.type === "message") {
      var message = ev.message;
      if (!validMessage(message)) return;
      var prevMaxSeq = state.maxSeq;
      if (addMessage(message)) {
        var wasHidden = document.visibilityState === "hidden";
        var atBottom = nearBottom($("feed"));
        renderFeed();
        maybeNotify(message);
        if (mentionsMe(message) && (wasHidden || !atBottom)) {
          bumpMentionAlert(message.id);
        }
      }
      // If the stream dropped a message earlier, the next live seq reveals the
      // gap; refill from history so connected clients self-heal.
      if (state.historyRequested && message.seq > prevMaxSeq + 1) {
        void refetchHistory();
      }
    } else if (ev.type === "member") {
      if (ev.member && ev.member.online === false) removeMember(ev.member.id);
      else upsertMember(ev.member);
      renderMembers();
    } else if (ev.type === "owner") {
      upsertMember(ev.member, { ownerAuthoritative: true });
      renderMembers();
    } else if (ev.type === "ack") {
      upsertMember(ev.member);
      updateReadReceipts();
    } else if (ev.type === "message_update") {
      handleMessageUpdate(ev.message);
    } else if (ev.type === "typing") {
      handleTypingEvent(ev);
    } else if (ev.type === "keep") {
      state.keptAs = typeof ev.kept_as === "string" ? ev.kept_as : "";
      renderKeep();
    } else if (ev.type === "notice") {
      addNotice(ev.notice);
      renderFeed();
    } else if (ev.type === "closed") {
      onClosedEvent();
    }
  };

  // The server closes our stream after a kick or leave; verify whether the
  // session still exists and either reconnect or drop back to the join view.
  var onClosedEvent = async function () {
    stopEvents();
    if (state.leaving) return;
    connectionStatus("closed", "offline");
    var stillMember = await sessionProbe();
    if (stillMember) {
      startEvents();
    } else {
      teardownSession();
      showJoin();
    }
  };

  // --- Server calls --------------------------------------------------------

  var refetchHistory = function () {
    if (state.historyInFlight) {
      state.historyPending = true;
      return state.historyPromise;
    }
    state.historyInFlight = true;
    state.historyPromise = (async function () {
      try {
        do {
          state.historyPending = false;
          try {
            var data = await api(API.history);
            state.historyRequested = true;
            state.historyError = false;
            mergeHistory((data && data.messages) || []);
          } catch (err) {
            void err; // keep whatever feed we already have
            state.historyError = true;
            renderFeed();
          }
        } while (state.historyPending);
      } finally {
        state.historyInFlight = false;
        state.historyPromise = null;
      }
    })();
    return state.historyPromise;
  };

  // Snapshot of the participant list. The server may not expose this route;
  // in that case the UI stays event-driven and learns members from SSE.
  var refreshSnapshot = async function () {
    try {
      var data = await api(API.participants);
      var list = Array.isArray(data) ? data : (data && data.members);
      if (!Array.isArray(list)) return;
      var mentionKey = function () {
        return Array.from(state.members.values()).map(function (m) {
          return m.id + "\u0000" + (m.name || "") + "\u0000" + (m.kind || "");
        }).sort().join("\n");
      };
      var beforeMentions = mentionKey();
      var seen = Object.create(null);
      for (var i = 0; i < list.length; i++) {
        upsertMember(list[i], { ownerAuthoritative: true });
        if (list[i] && list[i].id) seen[list[i].id] = true;
      }
      Array.from(state.members.keys()).forEach(function (id) {
        if (!seen[id]) removeMember(id);
      });
      renderMembers();
      if (mentionKey() !== beforeMentions) renderFeed();
      else updateReadReceipts();
    } catch (err) {
      void err;
    } finally {
      if (state.polling) void refreshSession();
    }
  };

  var sendHeartbeat = async function () {
    if (!state.member || document.visibilityState === "hidden") return;
    try {
      var data = await api(API.heartbeat, jsonInit({}));
      if (data && data.member) {
        upsertMember(data.member);
        renderMembers();
      }
    } catch (err) {
      void err;
    }
  };

  var sessionProbe = async function () {
    try {
      var data = await api(API.session);
      if (!data || !data.member) return false;
      applySession(data);
      return true;
    } catch (err) {
      void err;
      return false;
    }
  };

  var applySession = function (data) {
    state.member = data.member || null;
    if (data.room) state.room = data.room;
    if (typeof data.csrf_token === "string" && data.csrf_token) state.csrf = data.csrf_token;
    state.keptAs = typeof data.kept_as === "string" ? data.kept_as : "";
    if (state.member) {
      var self = Object.assign({}, state.member, { online: true });
      upsertMember(self);
      showRoom();
      render();
    }
  };

  // --- Views ---------------------------------------------------------------

  var showJoin = function () {
    $("join-view").hidden = false;
    $("room-view").hidden = true;
    $("name-input").focus();
  };

  var showRoom = function () {
    $("join-view").hidden = true;
    $("room-view").hidden = false;
    // A UI session for an agent (unusual: agents normally use the HTTP API)
    // is read-only observation only.
    var readOnly = !state.member || state.member.kind === "agent";
    $("chat-form").hidden = readOnly;
    $("read-only-note").hidden = !readOnly;
    if (!readOnly) $("chat-input").focus();
  };

  var startRoom = function () {
    render();
    startPresenceTimers();
    refetchHistory();
    startEvents();
  };

  // --- Wiring --------------------------------------------------------------

  var wireJoin = function () {
    $("join-form").addEventListener("submit", function (ev) {
      ev.preventDefault();
      joinSubmit();
    });
  };

  var joinSubmit = async function () {
    var nameInput = $("name-input");
    var errLine = $("join-error");
    var joinBtn = $("join-btn");
    errLine.textContent = "";
    var name = nameInput.value.trim();
    if (!name) {
      errLine.textContent = "Enter a display name first.";
      return;
    }
    if (name.length > 32) {
      errLine.textContent = "Name must be 32 characters or fewer.";
      return;
    }
    // The link token lives in the URL fragment; it is sent only in the join
    // request body and never stored or logged by this UI.
    var token = "";
    if (location.hash.length > 1) {
      token = location.hash.slice(1);
      try { token = decodeURIComponent(token); } catch (err) { void err; }
    } else if (state.inviteToken) {
      token = state.inviteToken;
    }
    if (!token) {
      errLine.textContent = "Missing room link token. Reopen the invite link you were given.";
      return;
    }
    joinBtn.disabled = true;
    try {
      var data = await api(API.join, jsonInit({ kind: "human", name: name, token: token }));
      state.inviteToken = token;
      // Fragment is cleared exactly once, after a successful join.
      history.replaceState(null, "", location.pathname + location.search);
      state.leaving = false;
      applySession(data);
      startRoom();
    } catch (err) {
      if (err.code === "name_taken") {
        var suggestions = Array.isArray(err.suggestions) ? err.suggestions : [];
        if (suggestions.length) {
          var first = String(suggestions[0]);
          var rest = suggestions.slice(1).map(String);
          nameInput.value = first;
          errLine.textContent = "That name is taken. Try " + first +
            (rest.length ? " (also: " + rest.join(", ") + ")" : "");
        } else {
          errLine.textContent = "That name is taken in this room. Pick another.";
        }
      } else if (err.code === "invalid_link") {
        errLine.textContent = "This invite link is not valid for the room.";
      } else {
        errLine.textContent = "Join failed: " + err.message;
      }
    } finally {
      joinBtn.disabled = false;
    }
  };

  // --- Mentions --------------------------------------------------------------

  var mentionToken = function () {
    var input = $("chat-input");
    var pos = input.selectionStart == null ? input.value.length : input.selectionStart;
    var before = input.value.slice(0, pos);
    var at = before.lastIndexOf("@");
    if (at < 0) return null;
    if (at > 0 && !/\s/.test(before.charAt(at - 1))) return null;
    var query = before.slice(at + 1);
    if (/[\r\n]/.test(query)) return null;
    return { start: at, end: pos, query: query };
  };

  var hideMentionMenu = function () {
    state.mentionItems = [];
    state.mentionIndex = 0;
    $("mention-menu").hidden = true;
    $("mention-menu").replaceChildren();
    var input = $("chat-input");
    if (input && input.setAttribute) {
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
    }
  };

  var selectMention = function (member) {
    var input = $("chat-input");
    var token = mentionToken();
    if (!token) return;
    var insert = "@" + member.name + " ";
    var value = input.value.slice(0, token.start) + insert + input.value.slice(token.end);
    input.value = value;
    var caret = token.start + insert.length;
    input.setSelectionRange(caret, caret);
    hideMentionMenu();
    input.focus();
  };

  var renderMentionMenu = function () {
    var menu = $("mention-menu");
    var input = $("chat-input");
    menu.replaceChildren();
    if (!state.mentionItems.length) {
      menu.hidden = true;
      if (input && input.setAttribute) {
        input.setAttribute("aria-expanded", "false");
        input.removeAttribute("aria-activedescendant");
      }
      return;
    }
    menu.hidden = false;
    if (input && input.setAttribute) input.setAttribute("aria-expanded", "true");
    for (var i = 0; i < state.mentionItems.length; i++) {
      (function (member, idx) {
        var li = el("li", "mention-item" + (idx === state.mentionIndex ? " active" : ""));
        li.setAttribute("role", "option");
        li.setAttribute("id", "mention-option-" + idx);
        li.setAttribute("aria-selected", idx === state.mentionIndex ? "true" : "false");
        li.appendChild(el("span", "mention-name", member.name));
        li.appendChild(kindBadge(member.kind));
        li.addEventListener("mousedown", function (ev) {
          ev.preventDefault();
          selectMention(member);
        });
        menu.appendChild(li);
      })(state.mentionItems[i], i);
    }
    if (input && input.setAttribute) {
      input.setAttribute("aria-activedescendant", "mention-option-" + state.mentionIndex);
    }
  };

  var updateMentionMenu = function () {
    var token = mentionToken();
    if (!token) {
      hideMentionMenu();
      return;
    }
    var q = token.query.toLowerCase();
    var self = meID();
    var items = Array.from(state.members.values()).filter(function (m) {
      return m && m.id !== self && typeof m.name === "string" &&
        m.name.toLowerCase().indexOf(q) === 0;
    }).sort(function (a, b) {
      return a.name.localeCompare(b.name);
    }).slice(0, 8);
    state.mentionItems = items;
    state.mentionIndex = 0;
    if (!items.length) {
      hideMentionMenu();
      return;
    }
    renderMentionMenu();
  };

  var wireMentions = function () {
    var input = $("chat-input");
    input.addEventListener("input", updateMentionMenu);
    input.addEventListener("keyup", function (ev) {
      if (ev.key === "ArrowUp" || ev.key === "ArrowDown" || ev.key === "Enter" || ev.key === "Tab" || ev.key === "Escape") return;
      updateMentionMenu();
    });
    input.addEventListener("keydown", function (ev) {
      if (!state.mentionItems.length || $("mention-menu").hidden) return;
      if (ev.key === "ArrowDown") {
        ev.preventDefault();
        state.mentionIndex = (state.mentionIndex + 1) % state.mentionItems.length;
        renderMentionMenu();
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        state.mentionIndex = (state.mentionIndex - 1 + state.mentionItems.length) % state.mentionItems.length;
        renderMentionMenu();
      } else if (ev.key === "Enter" || (ev.key === "Tab" && !ev.shiftKey)) {
        ev.preventDefault();
        selectMention(state.mentionItems[state.mentionIndex]);
      } else if (ev.key === "Escape") {
        ev.preventDefault();
        hideMentionMenu();
      }
    });
    input.addEventListener("blur", function () {
      setTimeout(hideMentionMenu, 150);
    });
  };

  var clearTyping = function () {
    if (state.typingIdleTimer) {
      clearTimeout(state.typingIdleTimer);
      state.typingIdleTimer = null;
    }
    if (state.typingActive) {
      wsSend({ type: "typing", text: "" });
      state.typingActive = false;
    }
    state.typingLastSentAt = 0;
  };

  var notifyTyping = function () {
    var input = $("chat-input");
    var canType = state.member && state.member.kind !== "agent";
    var visible = document.visibilityState !== "hidden";
    var hasText = input.value.trim().length > 0;
    if (state.typingIdleTimer) {
      clearTimeout(state.typingIdleTimer);
      state.typingIdleTimer = null;
    }
    if (!canType || !visible || !hasText) {
      clearTyping();
      return;
    }
    state.typingIdleTimer = setTimeout(function () {
      state.typingIdleTimer = null;
      clearTyping();
    }, TYPING_IDLE_MS);
    var now = Date.now();
    if (!state.typingActive) {
      if (wsSend({ type: "typing", text: "typing" })) {
        state.typingActive = true;
        state.typingLastSentAt = now;
      }
    } else if (now - state.typingLastSentAt >= TYPING_THROTTLE_MS) {
      if (wsSend({ type: "typing", text: "typing" })) state.typingLastSentAt = now;
    }
  };

  var wireRoom = function () {
    $("attach-btn").addEventListener("click", function () {
      $("file-input").click();
    });
    $("file-input").addEventListener("change", handleFileSelection);
    $("file-clear").addEventListener("click", function () {
      clearPendingFile();
      var attach = $("attach-btn");
      if (attach && typeof attach.focus === "function") attach.focus();
    });
    $("chat-form").addEventListener("submit", function (ev) {
      ev.preventDefault();
      sendMessage();
    });
    $("chat-input").addEventListener("keydown", function (ev) {
      if (ev.key !== "Enter" || ev.shiftKey || ev.isComposing) return;
      var menu = $("mention-menu");
      if (menu && !menu.hidden) return;
      ev.preventDefault();
      $("chat-form").requestSubmit();
    });
    $("chat-input").addEventListener("input", notifyTyping);
    $("leave-btn").addEventListener("click", leaveRoom);
    $("mention-badge").addEventListener("click", function () {
      var id = state.lastMentionId;
      clearMentionAlert();
      if (id) jumpToMessage(id);
    });
    window.addEventListener("focus", function () {
      if (state.unreadMentions > 0) {
        clearMentionAlert();
        maybeAck();
      }
    });
    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState === "hidden") {
        clearTyping();
        return;
      }
      if (!state.member) return;
      refreshSnapshot();
      maybeAck();
      sendHeartbeat();
    });
    $("reply-cancel").addEventListener("click", function () {
      clearReplyTo();
      var input = $("chat-input");
      if (input && typeof input.focus === "function") input.focus();
    });
    var toggle = $("members-toggle");
    var readCookieValue = function (name) {
      try {
        if (typeof document.cookie !== "string") return "";
        var parts = document.cookie.split(";");
        for (var i = 0; i < parts.length; i++) {
          var pair = parts[i].trim().split("=");
          if (pair[0] === name) return pair.slice(1).join("=");
        }
      } catch (err) {
        void err;
      }
      return "";
    };
    var writeCookie = function (name, value, maxAge) {
      try {
        if (typeof document.cookie !== "string") return;
        document.cookie = name + "=" + value + "; Path=/; Max-Age=" + maxAge + "; SameSite=Lax";
      } catch (err) {
        void err;
      }
    };
    var mobileQuery = typeof window.matchMedia === "function" ? window.matchMedia("(max-width: 900px)") : null;
    var isMobileLayout = function () {
      if (mobileQuery && typeof mobileQuery.matches === "boolean") return mobileQuery.matches;
      return typeof window.matchMedia === "function" && window.matchMedia("(max-width: 900px)").matches;
    };
    var updateToggle = function (expanded) {
      toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
      toggle.setAttribute("aria-label", expanded ? "Hide members" : "Show members");
      toggle.setAttribute("title", expanded ? "Hide members" : "Show members");
    };
    var panelHidden = function () {
      return document.body.classList.contains("members-hidden");
    };
    var setMembersModal = function (open) {
      var panel = $("members-panel");
      if (open) {
        document.body.classList.add("members-open");
        if (panel) {
          panel.setAttribute("role", "dialog");
          panel.setAttribute("aria-modal", "true");
          panel.setAttribute("aria-labelledby", "members-title");
        }
        setInert($("topbar"), true);
        setInert($("chat"), true);
      } else {
        document.body.classList.remove("members-open");
        if (panel) {
          panel.removeAttribute("role");
          panel.removeAttribute("aria-modal");
          panel.removeAttribute("aria-labelledby");
        }
        setInert($("topbar"), false);
        setInert($("chat"), false);
      }
    };
    var syncMembersToggle = function () {
      updateToggle(isMobileLayout() ? document.body.classList.contains("members-open") : !panelHidden());
    };
    var openMobilePanel = function () {
      setMembersModal(true);
      updateToggle(true);
      var closeBtn = $("members-close");
      if (closeBtn && typeof closeBtn.focus === "function") closeBtn.focus();
    };
    var closeMobilePanel = function () {
      setMembersModal(false);
      syncMembersToggle();
    };
    if (readCookieValue("atrium_members_hidden") === "1") {
      document.body.classList.add("members-hidden");
    }
    syncMembersToggle();
    toggle.addEventListener("click", function () {
      if (isMobileLayout()) {
        if (document.body.classList.contains("members-open")) closeMobilePanel();
        else openMobilePanel();
        return;
      }
      var hide = document.body.classList.toggle("members-hidden");
      writeCookie("atrium_members_hidden", hide ? "1" : "0", 31536000);
      updateToggle(!hide);
    });
    $("members-close").addEventListener("click", function () {
      if (isMobileLayout()) {
        closeMobilePanel();
      } else {
        document.body.classList.add("members-hidden");
        writeCookie("atrium_members_hidden", "1", 31536000);
        updateToggle(false);
      }
      toggle.focus();
    });
    document.addEventListener("keydown", function (ev) {
      if (!isMobileLayout() || !document.body.classList.contains("members-open")) return;
      if (ev.key === "Escape") {
        closeMobilePanel();
        toggle.focus();
        return;
      }
      if (ev.key !== "Tab") return;
      var controls = [$("members-close")].concat(Array.from($("members-list").querySelectorAll("button"))).filter(function (node) {
        return !!node && !node.disabled && !node.hidden;
      });
      if (!controls.length) {
        if (ev.preventDefault) ev.preventDefault();
        return;
      }
      var idx = controls.indexOf(document.activeElement);
      var next;
      if (ev.shiftKey) next = idx <= 0 ? controls.length - 1 : idx - 1;
      else next = idx < 0 || idx === controls.length - 1 ? 0 : idx + 1;
      if (ev.preventDefault) ev.preventDefault();
      if (controls[next] && typeof controls[next].focus === "function") controls[next].focus();
    });
    var onLayoutChange = function () {
      setMembersModal(false);
      syncMembersToggle();
    };
    if (mobileQuery) {
      if (typeof mobileQuery.addEventListener === "function") mobileQuery.addEventListener("change", onLayoutChange);
      else if (typeof mobileQuery.addListener === "function") mobileQuery.addListener(onLayoutChange);
    }
  };

  var showLocalNotice = function (text) {
    var feed = $("feed");
    var wrap = el("div", "notice-wrap");
    wrap.appendChild(el("span", "notice", text));
    feed.appendChild(wrap);
    feed.scrollTop = feed.scrollHeight;
  };

  var renderFileChip = function () {
    var chip = $("file-chip");
    var nameEl = $("file-name");
    var sizeEl = $("file-size");
    var file = state.pendingFile;
    if (!file) {
      chip.hidden = true;
      nameEl.textContent = "";
      sizeEl.textContent = "";
      return;
    }
    chip.hidden = false;
    nameEl.textContent = file.name || "file";
    sizeEl.textContent = formatFileSize(file.size);
  };

  var clearPendingFile = function () {
    state.pendingFile = null;
    var input = $("file-input");
    if (input) input.value = "";
    renderFileChip();
  };

  var setPendingFile = function (file) {
    state.pendingFile = file || null;
    renderFileChip();
  };

  var handleFileSelection = function () {
    var input = $("file-input");
    var file = input && input.files && input.files[0];
    if (!file) return;
    if (!file.size) {
      clearPendingFile();
      showLocalNotice("File is empty.");
      return;
    }
    if (file.size > MAX_FILE_BYTES) {
      clearPendingFile();
      showLocalNotice("File is too large (max 5 MiB).");
      return;
    }
    setPendingFile(file);
  };

  var sendMessage = async function () {
    var input = $("chat-input");
    var body = input.value.trim();
    var file = state.pendingFile;
    if (!state.member || state.member.kind === "agent") return;
    if (!body && !file) return;
    var bodyBytes = body.length;
    if (typeof TextEncoder === "function") bodyBytes = new TextEncoder().encode(body).length;
    if (bodyBytes > MAX_BODY_BYTES) {
      showLocalNotice("Message is too large (max " + MAX_BODY_BYTES + " bytes).");
      return;
    }
    var payload = { body: body, client_id: newClientID() };
    if (state.replyTo && state.replyTo.id) payload.reply_to = state.replyTo.id;
    var options;
    if (file) {
      var form = new FormData();
      form.append("file", file);
      form.append("body", body);
      form.append("client_id", payload.client_id);
      if (payload.reply_to) form.append("reply_to", payload.reply_to);
      var headers = {};
      if (state.csrf) headers["X-CSRF-Token"] = state.csrf;
      options = { method: "POST", headers: headers, body: form };
    } else {
      options = jsonInit(payload);
    }
    input.value = "";
    hideMentionMenu();
    clearTyping();
    clearPendingFile();
    try {
      var m = await api(API.messages, options);
      addMessage(m);
      clearReplyTo();
      renderFeed();
    } catch (err) {
      input.value = body;
      if (file) setPendingFile(file);
      showLocalNotice("Send failed: " + err.message);
    }
  };

  // --- Boot ----------------------------------------------------------------

  state.notifyMode = readNotifyMode();
  wireTheme();
  wireJoin();
  wireRoom();
  wireKeep();
  wireNotify();
  wireDeleteModal();
  wireEditShortcuts();
  wireDiagramModal();
  wireTableModal();
  wireMentions();
  sessionProbe().then(function (ok) {
    if (ok) startRoom();
    else showJoin();
  });
})();
