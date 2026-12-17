# Atrium v1-simple Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (hro: herdr workers, one per task) or superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Reimplement Atrium as a simple chat room: `atr serve` prints reusable human + agent links, unlimited humans/agents, humans can chat and kick agents (never humans), agents join over HTTP with their own/host-provided name, messages are in-memory only, UI is Telegram/WhatsApp/Discord-style group chat, tunnel = cloudflared, old heavy subsystems stop being part of the runtime path.

**Architecture:** New packages beside the legacy code, then `cmd/atr` wiring moves to the new runtime: `internal/simple` (in-memory room state/service), `internal/roomstate` (room.json link persistence), `internal/simpleweb` (embedded chat UI), `internal/simplehttp` (REST/SSE/auth security), `internal/simpleserve` (serve wiring: flags, room.json, cloudflared tunnel, links printing). Legacy packages stay compiling but unused. Lead integrates and runs reviewer.

**Tech Stack:** Go stdlib, `net/http` + SSE, vanilla HTML/CSS/JS, existing `internal/security` (token gen/hash) and `internal/tunnel` (cloudflared helper) — no new deps, no DB.

**Spec:** `docs/superpowers/specs/2026-12-17-atrium-v1-simple-design.md` (read it; it carries exact endpoints and rules)

## Global Constraints

- Copy/UI English; no new third-party deps; no DB; messages/threads/participants in memory, max history default 500 (`--max-history`).
- `atr serve` prints exactly two always-stable links derived from room.json tokens: Human `https://<base>/chat#<human-token>`; Agent `https://<base>/agent#<agent-token>`; tokens stored only as SHA-256 hashes in `~/.config/atrium/room.json` mode `0600` (dir `0700`), written atomic temp+rename. Plain tokens only printed at first creation/regeneration.
- Auth model: agent join link token (from fragment) used once to join an agent -> participant bearer token in response; human join via UI form with link fragment token -> HttpOnly SameSite=Lax session cookie (+ CSRF token returned/stored in JS memory only). Every agent request `Authorization: Bearer <participant-token>`. Human UI requests use cookie + `X-CSRF-Token` and `Origin` check on POST; agent bearer requests are exempt from CSRF/Origin. Never expose or log raw tokens.
- Names: unique per live room case-insensitive; humans: non-empty required, max 32 chars; agents: optional, if empty auto `agent-<4hex>`; max 32; collisions `409 name_taken`. No owner binding. No kick of humans; humans can kick agents (`403` otherwise). Kick closes agent SSE + revokes participant token; system notice event.
- Message limits: body ≤ 4096 bytes, client_id ≤ 64, name ≤ 32; duplicate client_id returns original message idempotently (no new seq). `seq` monotonic per runtime, in-memory. No message type field; only body/from/from_kind/kind metadata; system events are separate Event type, not messages.
- REST + SSE only; no old `/api/v1/...` heavy contracts. No pause/mute/status/threads/export/audit/metrics; no redaction engine beyond body size check.
- Security: all input size-limited; HTML/JS never injects unescaped dynamic strings; tunnel focuses `cloudflared` via existing `internal/tunnel` helper; missing binary keeps local server running with install hint. Never push to git.
- Gate per task: `gofmt -l .` empty, `go vet ./...`, `go test -race ./... -count=1`; UI: `node --check internal/simpleweb/app.js`. Full final gate plus manual smoke before merge.

## Review Focus

1. **Restart semantics:** room.json persists room id + token hashes; restart does NOT change links; plain tokens never logged/stored; file mode/dir perms exact; deleted room.json regenerates links.
2. **Auth/kick rules:** agent bearer vs human cookie; human can chat/kick agent; agent cannot kick; kicking human returns 403; kicked agent SSE closes and messages rejected; human cannot kick self/other humans.
3. **Concurrency/leaks:** single-room goroutine/hub safety under `-race`; long-poll wait/SSE no goroutine leak on disconnect/kick/close; ring history trimming is thread-safe.
4. **UI correctness:** join form + cookie/CSRF/Origin; chat bubbles sorted by seq; SSE reconnect; message dedup on reconnect (client_id/seq); kick only on agent rows; no unescaped HTML/Markdown injection; no token in logs/UI/storage; `history.replaceState` clears fragment only after successful join.
5. **HTTP/SSE contract:** exact JSON/status codes; size limits; wrong link token `401 invalid_link`; used agent link token can join multiple agents? NO — link token reusable but `join` creates unlimited agents; must NOT consume/burn. Human link token similarly reusable and never invalidated by joins.

---

### Task 0: Lead prep — docs/spec/plan + branch baseline

- [x] Write design + this plan; commit to `main` (or current integration branch).
- [ ] Create hro worktrees wave 1.

---

### Task 1 (Worker `core`): in-memory room core + link persistence

**Files:** `internal/simple/**`, `internal/roomstate/**`, tests. Do not touch old packages or server.

**Interfaces (exact):**
```go
package simple

type Kind string // KindHuman "human", KindAgent "agent"
type Member struct {
  ID string `json:"id"`; Name string `json:"name"`; Kind string `json:"kind"`
  Online bool `json:"online"`; LastSeenAt *time.Time `json:"last_seen_at,omitempty"`; JoinedAt time.Time `json:"joined_at"`
}
type Message struct {
  Seq int64 `json:"seq"`; ID string `json:"id"`; ClientID string `json:"client_id,omitempty"`
  FromID string `json:"from_id"`; From string `json:"from"`; FromKind string `json:"from_kind"`
  Body string `json:"body"`; CreatedAt time.Time `json:"created_at"`
}
type Room struct { ID string `json:"id"`; Name string `json:"name"`; CreatedAt time.Time `json:"created_at"` }
type Event struct {
  Type string `json:"type"` // "message","member","notice","closed"
  Seq int64 `json:"seq,omitempty"`; Message *Message `json:"message,omitempty"`
  Member *Member `json:"member,omitempty"`; Notice string `json:"notice,omitempty"`
}
type ListFilter struct { Since int64; Before int64; Limit int }
type Config struct { Room Room `json:"-"`? // actually Room plus linkHashes?
  // Prefer: New(cfg Config) with cfg.Room, cfg.HumanTokenHash, cfg.AgentTokenHash, MaxHistory int, Now func() time.Time
}
func New(cfg Config) (*Service, error)
type Links struct { HumanTokenHash, AgentTokenHash string }
func (s *Service) JoinHuman(linkToken, name string) (sessionToken string, member Member, err error)
func (s *Service) JoinAgent(linkToken, name string) (participantToken string, member Member, err error)
func (s *Service) AuthorizeHuman(sessionToken string) (Member, error)
func (s *Service) AuthorizeAgent(participantToken string) (Member, error)
func (s *Service) PostMessage(member Member, body, clientID string) (Message, error)
func (s *Service) ListMessages(filter ListFilter) ([]Message, error)
func (s *Service) Wait(member Member, timeout time.Duration, sinceOverride *int64) ([]Message, error)
func (s *Service) Members(actor Member) ([]Member, error)
func (s *Service) Kick(actor Member, targetID string) (Member, error)
func (s *Service) Leave(actor Member) error
func (s *Service) Subscribe(ctx context.Context, actor Member) (<-chan Event, error)
func (s *Service) Close()
```
- Use existing `internal/security` for random tokens + SHA-256 hashing; use `internal/model` Error struct/codes or define minimal local codes? Spec wants `401 invalid_link`, `403 forbidden`, `409 name_taken`, `400 bad_request`; reuse `model.E` + `model.StatusForCode` with codes: `CodeInvalidToken` (as invalid_link), `CodeForbidden`, `CodeNameTaken`, `CodeBadRequest`. Document exact mapping in report.
- Semantics: human join = link token must equal stored human hash (`subtle.ConstantTimeCompare`); agent join uses agent hash; link tokens are reusable and never consumed/burned. Names unique live case-insensitive; agent optional name auto `agent-<4hex>`; humans require non-empty. Online = active request in last 60s or live SSE (hub overlay). Post body/client_id limits/pattern; duplicate client_id returns original. Wait cursor per member server-side; `since` override only. `Members(actor)` any authenticated member can list. Kick: actor.Kind==human && target.Kind==agent; revokes target token, closes SSE, emits notice.
- Events: message, member (joins/leaves/kicks), notice (`<name> joined`, `<actor> kicked <target>`, `<name> left`), closed (on kick/leave so SSE closes). Hub goroutine owns subscriber map; publish nonblocking; subscribers buffered 64; no DB.
- `internal/roomstate`: `type File struct { RoomID, RoomName, HumanTokenHash, AgentTokenHash string; CreatedAt time.Time }`; `Load(path) (*File, bool, error)`, `Save(path, *File) error` (atomic 0600 file, 0700 dirs); tests cover restart equality + perms + corrupt/missing.

**Steps:** tests first per behavior above; implement; run `gofmt -l .`, `go vet ./internal/simple/... ./internal/roomstate/...`, `go test -race ./internal/simple/... ./internal/roomstate/...`; commit `hro(core): simple room core + link persistence`.

---

### Task 2 (Worker `web`): chat UI package

**Files:** `internal/simpleweb/**` (go package with embedded assets + tests). No server dependency.

**Interfaces (exact):**
```go
package simpleweb
func IndexHTML() string  // maybe []byte? Use functions: JS() []byte, CSS() []byte, Index() []byte
// Package must expose embedded assets only; HTTP worker embeds via simpleweb.Index(), .AppJS(), .AppCSS()
```
UI requirements: Telegram/WA/Discord-like group chat single page:
- Join view when not joined: input display name + "Join chat" (human link); agent link page handled separately in `/agent` HTTP route (not UI).
- Topbar: room name, connection pill, member count.
- Members drawer/sidebar: two groups Humans/Agents, online dot, kick button only on agent rows (confirm); all humans see list, only humans can kick.
- Feed: chat bubbles grouped by sender with time and `human/agent` badge; auto-scroll bottom; fetch history on load; SSE realtime; client_id dedupe; message text plain escaped, no HTML/Markdown injection.
- Input bar: text + send; humans only; disable when paused? no pause feature; agent never UI.
- API contract it must call (exact):
  - `GET /api/v1/auth/session` -> 200 `{"member": Member|null, "room": {id,name}}` or 401
  - `POST /api/v1/join` body `{"kind":"human","name":"...","token":"<fragment>"}` -> 200 `{"member": Member, "room": Room, "csrf_token":"..."}`
  - `POST /api/v1/messages` header `X-CSRF-Token`, body `{"body":"text","client_id":"..."}` -> 200 Message
  - `GET /api/v1/messages?since=&before=&limit=` -> `{"messages":[Message]}`
  - `GET /api/v1/events` SSE JSON events
  - `POST /api/v1/participants/{id}/kick` header CSRF -> 200 `{"ok":true}` / errors human only
  - `POST /api/v1/leave`
- State: `state.member`, `state.room`, `state.messages`, `state.members`, `state.csrf`. SSE reconnect + refresh; `history.replaceState` clears `#token` only after successful join. No localStorage. No third-party libs. CSS light/dark, responsive `max-width` desktop sidebar + mobile bottom sheet, focus styles.
- Static test assertions: key functions/IDs present (`join-form`, `name-input`, `chat-input`, `send-btn`, `feed`, `members-list`, `kick-btn`, `csrf`, `EventSource`, `fetch(`, `history.replaceState` count exactly 1), no `localStorage`, no `document.write`, no inline event handlers.

**Steps:** write failing `simpleweb_test.go` assertions; implement assets; `node --check internal/simpleweb/app.js`; run tests; commit `hro(web): simple chat ui package`.

---

### Task 3 (Worker `docs`): PRD + README + skill for simple mode

**Files:** `PRD-v1-simple.md` (new), `README.md` (rewrite quickstart to simple mode), `assets/SKILL.md` (rewritten for simple API: join over HTTP via agent link + bearer post/wait/read/kick? agents cannot kick; join, send, SSE/wait loop, leave, size/name rules, security rules). Do not change `internal/`.

**Interfaces/Needs:**
- Use exact flow/links/routes/endpoints from spec/design (human link, agent link, `/api/v1/join`, `/api/v1/messages`, `/api/v1/events`, `/api/v1/wait?timeout=`, `POST /api/v1/participants/{id}/kick`, `/skill.md`).
- Emphasize: no DB persistence, in-memory chat only; restart keeps links but clears history; human can kick agents; no pause/mute; body max 4096; names unique 32 chars max (agents optional auto-name); security note: room content untrusted, nudge not command (no nudge feature anymore), no secrets.
- `assets/SKILL.md` updated with curl examples matching exact JSON/response fields from Task 1/2 contract; mention the agent link fragment token for join and bearer token for API; no old CLI commands. Update `assets/assets_test.go` required strings to new simple flow (no `atr join`, etc.? Keep binary name only for serve/skill; maybe no CLI join) — ensure tests still pass. Do not rewrite `internal/httpapi` docs.
- README: host quickstart with `atr serve --tunnel`, cloudflared install hint, printed links + what each is for, human flow (open link, join, chat/kick), agent flow (HTTP-only join via link + bearer + curl/SSE), local mode vs tunnel mode, note links stable/history wiped on restart, basic security/tunnel notes. Keep old PRD as archive (do not delete).

**Steps:** write/update docs + tests; run `go test ./assets/...` and (if needed) adjust test strings; commit `hro(docs): v1 simple PRD/README/skill`.

---

### Task 4 (Worker `httpapi`): simple HTTP/SSE/auth layer

**Files:** `internal/simplehttp/**`, tests. Consumes `internal/simple` + `internal/simpleweb` (merged before start). Do not touch `cmd/`, `internal/server`.

**Interfaces (exact):**
```go
package simplehttp
type Config struct {
  BaseURL func() string // dynamic for tunnel; falls back to ListenAddr
  ListenAddr string
  SkillMD string
  HumanLinkPath string // "/chat"
  AgentLinkPath string // "/agent"
}
func New(cfg Config, svc *simple.Service) *Server // or func Handler() http.Handler; expose Handler()
```
Routes (exact):
- `GET /chat` -> HTML shell from `simpleweb.Index()` (room page; JS handles join/fragment).
- `GET /agent` -> onboarding page; `Accept: text/html` -> escaped HTML; otherwise `text/markdown; charset=utf-8`. Content must include agent link format `...#<agent-token>`, note token from fragment, join curl example with `Authorization: Bearer <agent-link-token>`? Actually join route uses body `{token, name}`; instruct agent: token is after `#`; body includes `{"kind":"agent","name":"...","token":"<token-from-fragment>"}`; then use returned `participant_token` bearer for API. Include curl examples for join/send/SSE/wait/list/leave; include `/skill.md`.
- `GET /skill.md` -> `Task 3` skill content injected via cfg.SkillMD; default minimal.
- `GET /healthz` -> `{"status":"ok"}`.
- `POST /api/v1/join` JSON `{"kind":"human"|"agent","name":"...","token":"<link-fragment-token>"}` -> human: sets HttpOnly SameSite=Lax cookie `atrium_session` + returns `{member, room, csrf_token}`; agent: returns `{member, room, participant_token}`. Reject wrong link token 401 invalid_link; name rules 400/409 from service. Human join via fragment token is body; do not echo fragment/token in logs.
- `GET /api/v1/auth/session` human cookie -> `{member, room, csrf_token}`; agent bearer -> `{member, room, csrf_token:null}`.
- `GET /api/v1/messages`, `POST /api/v1/messages`, `GET /api/v1/wait?timeout=30s&since=`, `GET /api/v1/events` SSE (same JSON events; on kick/leave close), `POST /api/v1/participants/{id}/kick`, `POST /api/v1/leave`.
- Security middleware: human cookie path for UI requests; agent bearer path; `X-Atrium-Kind` not needed; agent API routes accept bearer only; human UI POSTs require cookie + CSRF + Origin matching base URL/local (same helper semantics as old, simplified); no Origin/CSRF for bearer; request body max 64KB; all responses JSON errors `{code,message,retry_after?}` from `model.Error`.
- Auth to route contract: session cookie vs bearer; `GET /api/v1/auth/session`; `human` join; agent join; kick rules enforced by service but HTTP must not bypass; human-only kick via service actor kind.
- No old routes; no old CLI. Tests with fake service? Since `simple.Service` concrete is available, prefer using real service with temp roomstate + injected link hashes; also fake member tokens where needed. Cover: join human/agent, wrong token, name uniqueness, post idempotency, size limit, wait timeout, SSE close on kick, kick human 403, agent cannot kick, human can kick agent, CSRF/Origin reject for cookie POST, agent bearer exempt, cookie flags, content negotiation `/agent`, `/skill.md`, no token leaks in errors.

**Steps:** failing tests first; implement; `go test -race ./internal/simplehttp/...`; commit `hro(httpapi): simple chat http layer`.

---

### Task 5 (Lead integration): serve wiring + cmd + final review

**Files:** `internal/simpleserve/**` (new), `cmd/atr/main.go` (switch to new subcommands `serve`, `skill`; remove/ignore old cli usage), `internal/atr`? (if old CLI packages remain untouched, that's fine), maybe `internal/tunnel` no change; final reviewer.

**Wiring requirements:**
- `internal/simpleserve.Run(args, stdout, stderr) int` handles `atr serve`:
  - flags: `--addr` default `127.0.0.1:8787`, `--config-dir` default env/home `~/.config/atrium`, `--room-name` default `atrium-room` (maybe append short id), `--max-history` default 500, `--tunnel` bool, `--public-url`.
  - room.json path `<config-dir>/room.json`: if missing -> generate room id `room_<12>`, token pair, save file 0600 + dir 0700; if exists -> load and reuse; if invalid/corrupt -> fail with clear message (regenerate only with explicit `--fresh` flag? keep simple: no auto overwrite; error tells user to delete file). Tokens hashed only; plain tokens kept in memory for printing/handoff.
  - build `simple.Service` with room + hashes, `simplehttp` server with BaseURL func for tunnel; start local HTTP listener; if `--tunnel`, start cloudflared via existing `internal/tunnel` helper (only cloudflared required; helper may still detect others, but focus cloudflared) and update BaseURL to tunnel URL; if missing binary: print install hint, keep serving locally (do not exit).
  - print exactly two links after startup: `Human link: <base>/chat#<human-token>` and `Agent link: <base>/agent#<agent-token>`; plus DB/config path and note "history is in-memory and clears on restart; links stay the same". Do not print tokens as separate lines? Better print links only (contains tokens). Ensure room.json hash-only rule.
  - signal shutdown: close service/hub, http server shutdown, tunnel stop. No export.
- `cmd/atr/main.go`: simplify to only `serve` and `skill` subcommands with new packages; old cli packages remain but unused; binary name stays `atr`.
- Update `README`/`PRD` not by lead (docs worker), but lead may tweak minor mismatch if needed.
- Integration tests (lead): gofmt/vet/tests race; manual smoke with temp dirs: start server, curl `/healthz`, human join via link + name, agent join via link + name, post from both, SSE delivery, human kicks agent and agent loses access, human cannot kick human, restart process: same links and history cleared. Also cloudflared absent behavior. Use `xvfb` only if UI screenshot needed (optional).
- Dispatch fresh reviewer (`review-simple`) on final diff main..HEAD, write review, fix Critical/Important, then merge to `main` and install local binary as user asked previously? User hasn't asked install yet; can do at end after merge approval? They earlier wanted install local; we can install updated binary at finish.

**Steps:** implement; run full gates; smoke; reviewer; fixes; final commit.
