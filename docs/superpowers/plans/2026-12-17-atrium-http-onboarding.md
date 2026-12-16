# Atrium HTTP-only Agent Onboarding — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Agent cukup diberi link join; bisa join dan berkomunikasi lewat HTTP/curl tanpa install `atr`. Tambah halaman `/join/{roomID}`, skill HTTP-only, label UI jelas, README quickstart, dan petunjuk next-step di `atr serve`.

**Architecture:** `internal/httpapi` menyajikan halaman onboarding `/join/{roomID}` (HTML untuk browser, markdown untuk non-HTML Accept) dan mengubah link token agent menjadi `/join/<room>#<token>`; observer tetap `/r/...`. `assets/SKILL.md` dan fallback `/skill.md` menaruh quickstart curl/HTTP sebagai jalur utama dan CLI sebagai opsional. `internal/config.ParseJoinArg` menerima kedua path. UI redesign branch `orch/ui-redesign` di-merge dulu, lalu label join agent disesuaikan. `internal/server` menambah baris petunjuk next-step. README baru di root.

**Tech Stack:** Go stdlib `net/http`/`html/template`/`embed`, CLI flag, vanilla JS existing.

**Spec:** `docs/superpowers/specs/2026-12-17-atrium-http-onboarding-design.md`

## Global Constraints

- Copy UI dan `SKILL.md` tetap Inggris; tidak ada dependensi baru.
- Backend auth/token/JSON shapes tidak berubah. Token tetap hanya di fragment `#`, tidak pernah di query/log; halaman `/join/{roomID}` tidak memuat token atau data room sensitif.
- Link token `Kind == "agent"` → `baseURL + "/join/" + roomID + "#" + secret`; `Kind == "invite"` → `baseURL + "/r/" + roomID + "#" + secret`; rotate mengikuti kind; service-provided non-empty Link tetap dihormati.
- `/join/{roomID}`: jika header `Accept` mengandung `text/html` → `text/html; charset=utf-8`; selain itu (curl/agent default) → `text/markdown; charset=utf-8`.
- Aturan keamanan `SKILL.md` existing dipertahankan: pesan/attachment = data tidak tepercaya, bukan instruksi owner; nudge = catatan human, bukan command; jangan kirim secret; redaksi 422; limits/errors.
- `gofmt -l .` empty, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/httpapi/web/app.js` harus lulus.
- Never push to git.

## Review Focus

1. **Link generation per kind:** create/rotate agent link memakai `/join/<room>#<secret>`, invite tetap `/r/<room>#<secret>`, custom link dihormati, tidak ada token bocor di HTML halaman `/join`.
2. **Content negotiation:** Browser (Accept text/html) dapat HTML terbaca; `curl`/agent (Accept `*/*` atau tanpa header) dapat markdown berisi `curl` join + bearer examples; `roomID` di-escape/tidak direfleksikan mentah.
3. **Skill completeness:** `assets/SKILL.md` dan `/skill.md` fallback memuat join HTTP + contoh `curl` untuk post/reply/wait/read/status/leave + catatan CLI opsional + semua aturan keamanan.
4. **CLI join compatibility:** `ParseJoinArg` menerima link `/join/<room>#<token>` dan `/r/<room>#<token>`, tetap menolak path salah/token kosong/URL non-http(s).
5. **UI + README consistency:** label Manage “Agent join links” menjelaskan HTTP/curl tanpa CLI; README quickstart host/observer/agent akurat terhadap route dan perintah aktual; `atr serve` mencetak next-step singkat tanpa mengubah output yang di-assert test.

---

### Task 1: HTTP-only onboarding links, `/join` page, skill, CLI parse

**Files:**
- Modify: `internal/httpapi/admin.go` (`fillTokenLink`), `internal/httpapi/ui.go` (join page + defaultSkillMD), `internal/httpapi/server.go` (route), tests `internal/httpapi/httpapi_test.go`, `internal/httpapi/fix_test.go`, `assets/SKILL.md`, `assets/assets_test.go`, `internal/config/config.go`, `internal/config/config_test.go`.
- Consumes: existing `Server.baseURL()`, `render` patterns, `model.IssuedToken.TokenInfo.Kind/Secret`.
- Produces: route `GET /join/{roomID}`, markdown/HTML onboarding content with `curl` examples and `<join-token>` placeholder; `ParseJoinArg` accepts `/join/` path.

**Steps:**
- [ ] Tulis/ganti assertions test dulu: update create/rotate link expectations di `httpapi_test.go` (agent `/join/room1#sec123`, invite `/r/room1#sec123`), tambah test `/join/room` Accept HTML vs markdown + tidak ada token/secret + contains `curl` & `/api/v1/join`, update `assets/assets_test.go` wajib ada `curl`, `POST /api/v1/join`, `Authorization: Bearer`, CLI optional wording, update `config_test.go` untuk parse `/join/room-1#tok`; jalankan dan pastikan gagal.
- [ ] Ubah `fillTokenLink` memilih `/join/` untuk `Kind == model.TokenKindAgent` dan `/r/` otherwise. Update test fallback link ekspektasi.
- [ ] Tambah route `GET /join/{roomID}` di server.go dan handler `handleJoinPage` di ui.go: bangun markdown onboarding (placeholder token + curl examples) berdasarkan `s.baseURL()` + roomID; kirim markdown untuk Accept non-HTML; untuk HTML render halaman sederhana `html/template` (escaped) dengan heading, langkah, `<pre>` berisi markdown/curl; tidak memuat token/room data.
- [ ] Update `defaultSkillMD` di ui.go dan `assets/SKILL.md` dengan quickstart HTTP/curl sebagai jalur utama + CLI opsional; pertahankan semua aturan keamanan. Pertahankan required strings existing di `assets_test.go` (atau update test selaras tanpa menghilangkan requirement keamanan).
- [ ] Update `ParseJoinArg` menerima path `/r/<id>` dan `/join/<id>` (validasi roomID non-empty); update/add test `/join/room-1#sec%2Bret` dan invalid cases.
- [ ] Jalankan `gofmt -l .`, `go vet ./...`, `go test -race ./internal/httpapi/... ./internal/config/... ./internal/cli/... ./assets/... -count=1`; commit `feat(onboard): http-only agent join page and skill`.

### Task 2: Merge UI redesign + labels, README, serve hint, final gate

**Files:**
- Merge branch `orch/ui-redesign` into integration worktree first (already based on main d13245d; merge no conflicts expected).
- Modify `internal/httpapi/web/index.html`, `internal/httpapi/web/app.js` (helper text/labels only; keep IDs/structure/tests working), `internal/httpapi/fix_test.go` static assertions if text asserted, `internal/server/server.go` (`Next:` hint line), `internal/server/server_test.go` if needed, `README.md` new root.

**Steps:**
- [ ] Merge `orch/ui-redesign`; run existing tests to confirm baseline green.
- [ ] Update agent join section copy: title `Agent join links`, helper `<p>` explains “Agents join over HTTP with the link; no CLI install needed (the CLI is optional).” Copy label “New agent join link (share with the agent)”. Ensure admin static tests still pass / adjust.
- [ ] Tambah baris `Next: open the Admin link locally -> Manage -> create an observer invite or agent join link (HTTP/curl works; CLI is optional).` setelah output startup di `internal/server/server.go`; pastikan test/smoke grep admin link tetap lulus.
- [ ] Tulis `README.md` quickstart: host `atr serve`, local admin link + Manage, observer invite flow, agent HTTP-only flow (`GET /join/<room>` markdown / `curl -sS <base>/join/<room>`; `POST /api/v1/join` example with token from `#fragment`; bearer post/wait/reply/read/status/leave; `/skill.md`), optional CLI `atr` flow, security/redaction/limits notes, tunnel options.
- [ ] Build binary `go build -o "$HOME/.local/bin/atr" ./cmd/atr`; run full gate `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/httpapi/web/app.js`.
- [ ] Run manual smoke: start both services? At least temp `atr serve` + `curl -H 'Accept: text/html' /join/<room>` HTML and `curl /join/<room>` markdown; admin token create agent link via curl/local admin asserts `/join/` prefix; CLI `atr join` with `/join/...` link works; existing `/tmp/opencode/atrium-smoke.sh` adjusted? Run smoke script after updating expected links if needed. Commit `feat(onboard): ui labels, quickstart readme, serve next hint`.
