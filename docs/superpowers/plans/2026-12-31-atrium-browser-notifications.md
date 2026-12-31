# Atrium Browser Notifications Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add browser Notification API support to the human chat UI with an Off/Mentions/All header toggle, permission handling, click-to-jump, and tests.

**Architecture:** All changes live in `internal/simpleweb` (vanilla JS/CSS/HTML + Node harness). No backend or HTTP API changes.

**Tech Stack:** Vanilla JS, Node behavior harness, Go embed/static tests.

**Spec:** `docs/superpowers/specs/2026-12-31-atrium-browser-notifications-design.md`

## Global Constraints

- Storage key `atrium_notify_mode`, values `off`/`mentions`/`all`, default `off`; wrap localStorage access in try/catch.
- Only live new messages from other members while page inactive and permission granted trigger notifications; no own messages, history merge, edits/deletes, or active-tab notifications.
- Notification title `<sender> in <room name>`, body whitespace-collapsed raw body snippet max 140 chars or `Attached file: <name>`, `tag = message id`.
- No `innerHTML`, no new dependencies, no em dashes in any new text or assets; UI tokens from `DESIGN.md` only; accessible name includes mode/action; 44px mobile target.
- Bell glyph `U+F0F3` added to `internal/simpleweb/app-font.woff2` if source font/uvx works; otherwise hide the new icon or use existing glyph and document.

## Review Focus

- Permission denied or already denied must not spam `requestPermission()` on every click and must show a clear Blocked state (test in Task 2).
- No notification when the tab is visible/focused, for own messages, for history/initial loads, or for edited/deleted messages (test in Task 2).
- Mentions mode must use existing mention detection (`@name`, case-insensitive) and not notify on unrelated messages (test in Task 2).
- Polling/long-poll fallback live messages must also notify, and reconnect/history merge must not re-notify old messages (test in Task 2).
- Notification click focuses, jumps to the message, closes the notification; focus/visibility closes active notifications (test in Task 2).

---

### Task 1: Header bell control and mode/permission state

**Files:**
- Modify: `internal/simpleweb/index.html`, `internal/simpleweb/app.css`, `internal/simpleweb/app.js`
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes: existing header button styling `.ghost`, `.icon-btn`, theme/keep patterns; `DESIGN.md`.
- Produces:
  - `#notify-btn` button in `#topbar` with icon span + `.notify-label` text span.
  - `NOTIFY_STORAGE_KEY = "atrium_notify_mode"`, `state.notifyMode` (`"off"|"mentions"|"all"`).
  - `notifySupported() bool`, `readNotifyMode() string`, `writeNotifyMode(mode)`, `renderNotify()`.

- [ ] **Step 1: Extend Node harness** with configurable fake `Notification` (`permission`, `requestPermission()` promise/counter, constructed instances list, `close()`), fake `window.focus()` counter, fake `localStorage` map, and `document.hasFocus()` option in `createApp`. Add failing tests: button hidden when Notification absent; defaults to label `Off` with accessible name/mode; stored `mentions` restores `Mentions`; clicking with permission `default` requests permission once, becomes `Mentions`, persists `atrium_notify_mode=mentions`, cycles to `All` then `Off`; denied permission shows `Blocked` without changing stored enabled mode loop; `renderNotify` updates label/title/aria.
- [ ] **Step 2: Run** `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` — expect FAIL.
- [ ] **Step 3: Implement markup/CSS** for `#notify-btn` in `#topbar` (before theme toggle), bell glyph + `.notify-label`, mode classes (`notify-off`, `notify-mentions`, `notify-all`, `notify-blocked`), mobile label collapse and 44px target using existing tokens; add `U+F0F3` to font subset if possible.
- [ ] **Step 4: Implement state/UI** helpers reading/writing localStorage safely, `renderNotify()` called from `render`, `showRoom`, teardown, and button click permission/mode transitions per spec.
- [ ] **Step 5: Run** Node harness and `go test ./internal/simpleweb` — expect PASS.
- [ ] **Step 6: Commit** `feat(web): add notification mode bell control`.

### Task 2: Trigger, render, click, and clear notifications

**Files:**
- Modify: `internal/simpleweb/app.js`
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes: Task 1 state/helpers, `mentionsMe`, `jumpToMessage`, `meID`, `state.room`, `document.visibilityState`/`hasFocus`, WebSocket `handleEvent` and polling `pollLoop` live message paths.
- Produces: `maybeNotify(m)`, `notifyActive() bool`, `snippetForNotify(m) string`, `state.activeNotifications` map; calls on new live messages only.

- [ ] **Step 1: Add failing harness tests**: hidden tab + mode `all` + other sender creates Notification with title `<sender> in <room>`, body snippet, tag id; visible/focused tab creates none; own message creates none; mode `mentions` notifies only on mention; mode `off` none; history merge/initial load creates none; live WebSocket message creates; long-poll message creates and reconnect history merge does not duplicate; deleted message creates none; attachment-only body uses `Attached file: <name>`; body snippet collapses whitespace and truncates at 140; notification click calls `window.focus`, jumps/flash message, closes notification; visibilitychange/focus closes active notifications; `new Notification` throwing is ignored.
- [ ] **Step 2: Run** Node harness — expect FAIL.
- [ ] **Step 3: Implement** `maybeNotify`/`notifyActive`/`snippetForNotify` and wire into `handleEvent` new-message branch and `pollLoop` new-message branch only; set click handler and active notification tracking; close all on visibilitychange/focus/teardown.
- [ ] **Step 4: Run** Node harness and `go test ./internal/simpleweb` — expect PASS.
- [ ] **Step 5: Commit** `feat(web): show browser notifications for new messages`.

### Task 3: Docs and final verification

**Files:**
- Modify: `README.md`, `DESIGN.md`
- Test: full gate

- [ ] **Step 1:** Document notification modes, permission/secure-context notes (HTTPS/localhost; plain LAN HTTP unsupported), and that no backend change is needed.
- [ ] **Step 2:** Run from repo root:
  - `gofmt -l .` (must print nothing)
  - `go vet ./...` (exit 0)
  - `go test -race -count=1 ./...` (all pass)
  - `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` (all pass)
- [ ] **Step 3: Commit** `docs: document browser notifications`.
