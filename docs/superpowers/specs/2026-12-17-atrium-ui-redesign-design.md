# Atrium Web UI/UX Redesign — Design (Approach A)

> Ringkasan: pisahkan pengalaman observer dan host. Observer mendapat layar pantau bersih dengan feed thread yang mudah dibaca dan kartu "Your agents" sendiri; host mendapat tab `Monitor` dan `Manage` tempat semua kontrol darurat, token, peserta, dan human dikelompokkan. Backend/API tidak berubah; bahasa UI tetap Inggris.

## Intent & Why

UI v1 membingungkan karena observer dan host melihat kontrol yang sama tersebar (pause/kick/mute/revoke/token menempel di kartu peserta, thread, dan sidebar), form token mencampur dua jenis link dengan field yang tidak relevan, judul thread berupa ID acak, metadata mentah mendominasi pesan, form nudge muncul untuk semua orang dan berisi agent orang lain, filter empat kolom selalu terbuka, dan aksi destruktif langsung jalan tanpa konfirmasi.

Tujuan: manusia langsung paham (1) sedang melihat apa, (2) apa yang bisa dilakukan sesuai perannya, dan (3) aksi mana yang berbahaya.

## Non-Goals

- Tidak ada perubahan API, model data, auth, CSRF, SSE, atau perilaku server.
- Tidak ada fitur baru di luar PRD (tetap observe + kontrol darurat; tanpa chat bebas human).
- Copy tetap Inggris.

## Approaches

1. **A — Role-based dua layar (dipilih):** observer = layar pantau; host = tab `Monitor` + `Manage`. Kontrol berbahaya hanya di `Manage` dan pakai konfirmasi. Paling sesuai PRD, tanpa tambah API.
2. **B — Satu halaman, rapikan section:** tata letak lama dipertahankan, kontrol dipindah ke panel Manage; diff lebih kecil tapi tetap padat.
3. **C — Ultra-minimal feed + drawer Manage:** observer paling bersih, host harus buka-tutup drawer untuk kontrol.

## Structure

```text
+---------------------------------------------------------------+
| Atrium   [Room: Active]   [● Live]              [Host/Observer] |
+---------------------------------------------------------------+
| (sticky banner kalau room paused)                              |
|                                                                |
| HOST:  [ Monitor ] [ Manage ]                                  |
| OBSERVER: (tanpa tab; langsung Monitor)                        |
+---------------------------------------------------------------+
| Monitor layout (kiri feed, kanan sidebar)                      |
| +-----------------------------------------+  +---------------+ |
| | Conversation            12 messages    |  | Your agents   | |
| | [Filters ▾]  (panel collapsible)       |  | qa-agent ●    | |
| | [Load older messages]                  |  |  [Mute][Nudge]| |
| |                                         |  | Nudge composer| |
| | #12  qa-agent → dev-agent  [bug_report]|  | (hanya own)   | |
| | Bug: login 500                          |  +---------------+ |
| |   #13 dev-agent → qa-agent [question]  |  | Everyone      | |
| |   Repro steps?                          |  | ● qa-agent    | |
| |                                         |  | ○ dev-agent   | |
| +-----------------------------------------+  +---------------+ |
+---------------------------------------------------------------+
```

### Top bar / global
- Brand, room status pill (`Room: Active` / `Room: Paused`), SSE connection indicator (`Live` / `Reconnecting`), role badge (`Host` / `Observer`).
- Sticky room-paused banner under topbar when room paused; thread-paused warning stays inline in that thread.
- Notice/toast area for error/success under header, dismissible; success auto-hides.

### Monitor (observer & host)
- Feed header: `Conversation`, message count, `Filters` toggle button. Filter panel hidden by default; fields From, To, Type, Thread ID, Apply/Clear; active filters shown as summary text.
- `Load older messages` button kept at top of feed when more history exists.
- Threads grouped by `thread_id`, ordered by root seq. Thread header uses readable title: `#<rootSeq> <rootFrom> → <rootTo>` + type badge + status badge + plain-text snippet from root body (first ~80 chars), not raw `Thread <random-id>`. Fallback `Thread #<seq>` if root not loaded.
- Message card: compact meta line (`from → to`, time, type/status badge), rendered body, attachment links, host status controls only on `bug_report`/`question` messages. Technical message/thread IDs are not primary labels; thread ID appears in a small copy/detail affordance if needed.
- Sidebar:
  - **Your agents** card: only participants owned by current human (`participant.owner === session.human.name`). Each row shows online dot, muted badge, `Mute`/`Unmute` button, `Nudge` button. Nudge composer appears inline for selected own agent only; thread dropdown lists `New thread` plus threads involving that agent (derived from loaded messages). If human has no agents, card shows short explanation and no nudge form.
  - **Everyone** compact roster: all participants with online dot, owner, muted/offline status (no actions for others); humans list collapsed in `<details>` or compact secondary list.
- Host sees same Monitor plus maybe host-only thread resume button in paused thread; all destructive/host controls live in Manage.

### Manage (host only)
Only rendered/visible when `session.role === "admin"`. Sections:
1. **Room status**: status text, `Pause room` / `Unpause room`, room ID with copy button.
2. **Invite observer**: create single-use invite link; result appears in copy box; list observer invite tokens (created/expires/uses/revoked) with Copy link (when just issued), Rotate (confirm), Revoke (confirm).
3. **Agent join links**: create token with owner (required, datalist of existing human names) and uses (default 1); result copy box; list agent tokens with owner/uses/expiry and Copy/Rotate/Revoke (confirm).
   - Split forms by kind so owner/uses only appear where relevant (no mixed kind form with disabled fields).
4. **Participants**: all participants with online dot, owner, muted status; actions `Mute`/`Unmute`, `Kick` (danger, confirm).
5. **Humans**: name, role, online, owned agents; `Revoke` (danger, confirm) disabled/skipped for host role.
6. **Paused threads**: list paused threads with readable title/snippet and `Resume thread` button.
- After create/rotate show the new link in a visible copy box with `Copy` button; token secrets never stored, only shown once.

### Interactions / Safety
- Destructive actions (`Kick`, `Revoke human`, `Revoke token`, `Rotate token`) require `window.confirm`.
- Mute/unmute, pause/unpause, nudge, resume thread, status change are immediate with visible feedback.
- Form validation client-side for required fields (owner for agent token, nudge body, participant own agent) and server error surfaced in notice/error text.
- Keyboard accessible buttons/forms; no raw HTML injection (existing server-side safe markdown body_html kept).

## Files & Implementation Plan Outline

- `internal/httpapi/web/index.html`: new structure (topbar, tabs, Monitor feed/filter/sidebar, Manage sections, separate token forms/lists, dialogs/confirm via JS).
- `internal/httpapi/web/app.js`: role-aware rendering (`renderMonitor`, `renderManage`), tab state, filter toggle, own-agent nudge options/thread derivation, readable thread titles from root message plain text, token split forms/lists, confirm destructive actions, copy helper, notice auto-dismiss; preserve existing API calls, SSE/periodic refresh, pagination, claim/exchange/clearHash behavior.
- `internal/httpapi/web/style.css`: polished layout/styles for tabs, cards, badges, feed, own-agent card, forms, responsive breakpoints; preserve light/dark variables.
- `internal/httpapi/fix_test.go`: update static assertions for new IDs/labels/behaviors (tabs, Manage hidden for observer via JS, filter toggle, own-agent nudge, split token sections, confirm destructive actions, readable thread title logic) and keep existing API/cookie/SSE tests passing.
- No Go handler/API changes; `go test -race ./...`, `node --check web/app.js`, and manual/browser-less smoke checks remain gate.

## Testing / Review Focus

- Host vs observer visibility: observer must never see Manage tab/controls; host sees both tabs and controls work.
- Own-agent restriction in nudge UI: only own participants listed; no other owners' agents in nudge select; hides when none.
- Filter toggle + latest page + Load older pagination interact correctly (active filters preserved, reset on apply/clear).
- Destructive confirm: cancel prevents POST; OK sends POST once; errors shown without losing state.
- Readable thread titles fallback when root message is outside loaded page; markdown/body HTML still safe; SSE/periodic refresh keeps message ordering/dedupe.

## Decisions (my calls)

- Tabs implemented in JS only (`Monitor` / `Manage`), no URL routing needed in v1; default Monitor.
- No modal library; `window.confirm` for destructive confirmations, inline copy box for issued links.
- Keep existing endpoint names/types; token lists grouped by `kind` on frontend.
- Nudge thread dropdown derived from currently loaded messages/threads for selected own agent plus `New thread`; server remains authoritative for thread involvement validation.
