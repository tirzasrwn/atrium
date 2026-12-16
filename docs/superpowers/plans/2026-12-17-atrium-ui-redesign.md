# Atrium Web UI/UX Redesign Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Rombak Web UI Atrium ke pendekatan role-based dua layar (observer = Monitor; host = Monitor + Manage) tanpa mengubah backend/API dan tetap berbahasa Inggris.

**Architecture:** Hanya mengubah aset embedded `internal/httpapi/web/{index.html,app.js,style.css}` dan penyesuaian test statis `internal/httpapi/fix_test.go`. `app.js` menjadi role-aware: tab Monitor/Manage, feed thread dengan judul dari root message, filter collapsible, sidebar "Your agents" untuk nudge/mute milik sendiri, dan panel Manage khusus admin untuk room control, token/invite terpisah, peserta/human, dan thread paused. Tidak ada endpoint/skema baru.

**Tech Stack:** Go `html/template` + `embed`, vanilla HTML/CSS/JS (ES5-ish functions), existing SSE/fetch API.

**Spec:** `docs/superpowers/specs/2026-12-17-atrium-ui-redesign-design.md`

## Global Constraints

- Copy UI tetap Inggris; tidak ada dependensi/CDN/JS framework baru.
- Observer tidak boleh melihat tab/panel Manage atau aksi host; host melihat Monitor + Manage.
- Tidak mengubah `internal/httpapi/*.go` selain test statis bila perlu; tidak mengubah `internal/model`, `store`, `room`, `cli`, `server`.
- Pertahankan perilaku yang ada: `/auth/exchange` fragment handling + `clearHash()` setelah sukses, CSRF header `X-CSRF-Token`, SSE `/api/v1/ui/events`, periodic refresh 5s + visibility refresh, filter query `limit=200&order=desc&before=`, attachments link, server-rendered `body_html` (innerHTML hanya untuk body_html), token create/rotate/revoke, nudge API, pause/unpause, mute/unmute, kick, revoke human, thread resume, status update.
- Aksi destruktif (Kick, Revoke human, Revoke token, Rotate token) wajib `window.confirm`; cancel tidak mengirim POST.
- `node --check internal/httpapi/web/app.js`, `gofmt -l .` empty, `go vet ./...`, `go test -race ./... -count=1` wajib lulus sebelum selesai.
- Never push to git.

## Review Focus

1. **Observer/host isolation:** observer tidak punya akses DOM/JS ke Manage; host bisa pindah tab tanpa kehilangan state/SSE.
2. **Own-agent nudge restriction:** hanya participant `owner === session.human.name` yang muncul di nudge selector/composer; jika tidak punya agent, tidak ada form nudge yang bisa dikirim.
3. **Pagination + filters:** filter panel collapsible; Apply/Clear reset state; Load older memakai `before` dengan filter aktif; SSE merge tidak menghapus pesan lama.
4. **Destructive confirm/cancel:** semua tombol bahaya pakai confirm; cancel tidak POST; OK POST sekali; error tampil di notice.
5. **Readable thread title fallback:** judul dari root message (seq/from/to/type/snippet) tetap aman saat root belum ter-load; ID teknis tidak dominan; tidak ada XSS baru (snippet textContent, body_html hanya dari server).

---

### Task 1: Struktur HTML + CSS role-based

**Files:**
- Modify: `internal/httpapi/web/index.html`, `internal/httpapi/web/style.css`
- Test: `internal/httpapi/fix_test.go` (static assertions)

**Interfaces:**
- Produces elemen ID yang dipakai `app.js`: topbar (`room-status-pill`, `connection`, `role-badge`), tab buttons `tab-monitor`/`tab-manage`, containers `monitor-view`/`manage-view`, feed `feed`, `feed-count`, filter toggle `filter-toggle` + `filter-panel`, `filter-form` fields existing, `load-older-btn`, sidebar `own-agents-card`/`own-agents-list`/`nudge-composer` + `nudge-form`, roster `participants-list`/`humans-list`, Manage sections `manage-room`, `manage-invites` (`invite-form`, `invite-list`, `invite-link`...), `manage-agent-tokens` (`agent-token-form`, `agent-token-list`, `agent-token-link`...), `manage-participants` (`manage-participants-list`), `manage-humans` (`manage-humans-list`), `manage-threads` (`paused-threads-list`), copy helper button IDs, `notice`.

**Steps:**
- [ ] Tulis assertions statis baru di `fix_test.go` untuk ID/label struktur baru (tabs, Manage sections, own agents, filter toggle, separate token forms, confirm hooks), jalankan dan pastikan gagal.
- [ ] Rombak `index.html` ke struktur A; pisahkan form invite observer vs agent join; hapus kartu "Admin" dummy dan kontrol host inline; tambah tab/topbar/notice.
- [ ] Tulis ulang/tambah CSS untuk topbar pill, tabs, collapsible filter, feed/thread/message readable, own-agents card, manage grid/cards, copy box, responsive; pertahankan light/dark variables.
- [ ] Jalankan `go test ./internal/httpapi/...` (akan gagal pada assertions JS sampai Task 2–3 selesai); commit struktur/CSS setelah assertions sesuai.

---

### Task 2: JS Monitor (role-aware feed, filter toggle, readable thread, own-agent nudge)

**Files:**
- Modify: `internal/httpapi/web/app.js`
- Test: `internal/httpapi/fix_test.go` (static assertions)

**Interfaces:**
- `state.role/isAdmin()`, `state.activeTab` ("monitor"/"manage"), `showTab(name)`, `renderTopbar()`, `threadTitle(threadId, messages)`, `plainSnippet(markdown, maxLen)`, `renderOwnAgents()`, `renderNudgeComposer()`, `toggleFilters()`, `confirmAction(message)` helper.
- Pertahankan `exchange/loadSession/loadRoom/loadParticipants/loadHumans/loadThreads/loadMessages/loadOlderMessages/handleEvent/refreshPresence/openEvents/start/bindEvents/clearHash/boot`.

**Steps:**
- [ ] Update assertions statis untuk `showTab`, `tab-monitor`/`tab-manage`, observer tidak menampilkan Manage, `filter-toggle`, `plainSnippet`/judul thread readable, `renderOwnAgents`/own-agent nudge filter, `confirmAction`/destructive confirm, split token forms.
- [ ] Implement topbar role/status/connection, tabs (observer default Monitor tanpa Manage; host Monitor default), render feed dengan judul thread dari root (fallback), meta ringkas, filter panel hidden default + toggle, own agents card + nudge hanya own participant (thread dropdown melibatkan target dari loaded messages), roster Everyone + humans `<details>`, status controls host, thread resume host di paused card.
- [ ] Pastikan SSE/periodic refresh/pagination/filter reset/attachment links/body_html tetap jalan; `node --check internal/httpapi/web/app.js`.
- [ ] Commit `feat(ui): role-based monitor feed and own-agent sidebar`.

---

### Task 3: JS Manage + konfirmasi + copy link + verifikasi penuh

**Files:**
- Modify: `internal/httpapi/web/app.js`, `internal/httpapi/fix_test.go`

**Steps:**
- [ ] Implement render Manage khusus admin: room control pause/unpause + room id copy; invite observer create + list + copy/rotate/revoke (confirm); agent join token form owner+datalist humans+uses + list + copy/rotate/revoke (confirm); participants manage list mute/unmute/kick (confirm); humans reparent list revoke (confirm, host disabled); paused threads resume; metrics optional simple numbers if easy.
- [ ] Pisahkan `renderTokens`/list per kind; issued link copy box per section; `confirmAction` untuk destructive; error/success notice auto-hide; tombol disabled selama request.
- [ ] Update `TestUIStaticAssertions` final; jalankan `node --check internal/httpapi/web/app.js`, `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`.
- [ ] Build/install ulang binary lokal `go build -o "$HOME/.local/bin/atr" ./cmd/atr`; smoke manual singkat `/healthz`, `/assets/app.js`, `/admin`, `/r/<room>` (dan smoke script yang ada bila relevan); commit `feat(ui): role-based manage tab and safer controls`.
