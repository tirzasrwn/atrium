# Atrium v1-simple Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. In this run, the hro orchestrator dispatches each task to a herdr worker.

**Goal:** Implement a simple, no-DB, link-based Atrium chat room: `atr serve` prints reusable human/agent links, unlimited chat participants with name-only identity, human-only kick of agents, in-memory-only messages, simple chat UI, and cloudflared tunnel.

**Architecture:** New small packages replace the legacy path. `internal/simple` holds the in-memory room model/service. `internal/roomstate` persists only link tokens + room id/name to `~/.config/atrium/room.json` (`0600`). `internal/simpleweb` holds embedded Telegram/WA/Discord-like HTML/CSS/JS. `internal/simplehttp` serves REST + SSE + cookie/bearer auth. `internal/simpleserve` wires `atr serve` with cloudflared tunnel. `cmd/atr` uses only `serve` and `skill`.

**Tech Stack:** Go stdlib, `net/http` + `EventSource`-compatible SSE, vanilla HTML/CSS/JS, no DB, no external deps. Reuses `internal/security` for token generation/hashing and `internal/tunnel` for cloudflared.

**Spec:** `docs/superpowers/specs/2026-12-17-atrium-v1-simple-design.md`

## Global Constraints

- No DB. Messages/threads/participants in memory only, bounded history default 500 (`--max-history`, clamped 10..1000).
- `atr serve` always prints the same reusable human + agent links derived from `room.json` tokens, which are SHA-256 hashed in the file and only printed as plain text when (re)generated.
- Auth: agent bearer token returned by join; human `HttpOnly SameSite=Lax` cookie session (plus CSRF token) returned by join. Token in URL fragment is never stored server-side except hashed in room.json after join.
- Names unique case-insensitively among live members, ≤32 chars. Humans require non-empty name. Agents may omit name → auto `agent-<4hex>`. Agent names can be overwritten through a second join under a different name? (decide: new join gets new member; name uniqueness on live set only).
- Humans can chat and kick agents. Agents cannot kick. Kick of a human/agent-by-agent/self → `403 forbidden`. Kick closes agent SSE and marks token invalid.
- Body ≤4096 bytes; duplicate `client_id` idempotent; messages ordered by `seq` ascending; SSE events `{type:"message"|"member"|"notice"|"closed", ...}`.
- Security: tokens in `#fragment`, cookie flags `HttpOnly; SameSite=Lax` (+`Secure` when base URL https), CSRF on human UI POSTs with `Origin` check; agent bearer requests exempt from CSRF/Origin. `GET /agent` HTML for browser, markdown for agent/curl.
- No pause/mute/status/thread/export/audit/secret-redaction engine in this version. Keep basic size checks only.
- No `atr` subcommands besides `serve` and `skill`. Delete legacy packages that become unreferenced by the end (`internal/store`, `internal/room`, `internal/httpapi`, `internal/realtime`, `internal/model`, `internal/security`? reuse minimal helpers, `internal/markdown`, `internal/export`, `internal/client`, `internal/config` legacy, `internal/cli`, `internal/realtime`) after integration checks pass. Keep `internal/tunnel` (reuse cloudflared helper) and `internal/security` if still used.
- Gate per task: `gofmt -l .` empty, `go vet ./...`, `go test -race ./... -count=1`; UI test includes `node --check internal/simpleweb/app.js` where applicable.
- Never push to git.

## Review Focus

1. **Restart semantics:** room.json reloaded, links unchanged, history gone, participants in-memory cleared, no stale tokens survive across restarts except link tokens.
2. **Auth/kick rules:** human cookie/kick-agent only; agent bearer; SSE close on kick; `Kick(agentByHuman)` works and `Kick(human)`/`Kick(agentByAgent)`/`Kick(self)`/`Kick(nonexistent)` return 403/404 with no side effects.
3. **Concurrency/race:** core hub/service safe under `-race`, no goroutine leak on disconnect/kick/SSE/subscribe close; long-poll wait doesn't block publish.
4. **UI correctness:** join form + CSRF/Origin, SSE reconnect, dedupe by `client_id`/`seq`, kick visible only on agent rows, plain text escaping/no `innerHTML` except safe fixed content.
5. **HTTP/SSE contract:** exact routes, JSON shapes, status codes, size limits, error shapes; `/agent` content negotiation; no token echo/leak.

---

### Task 1 (Worker `core`): in-memory room model + link persistence

**Files:**
- Create: `internal/simple/simple.go`, `internal/simple/hub.go`, `internal/simple/errors.go`
- Test: `internal/simple/simple_test.go`, `internal/simple/live_test.go`, `internal/roomstate/roomstate_test.go`
- Create: `internal/roomstate/roomstate.go`

**Interfaces (exact):**
```go
package simple

type Kind string

const (
    KindHuman Kind = "human"
    KindAgent Kind = "agent"
)

type Member struct {
    ID         string     `json:"id"`
    Name       string     `json:"name"`
    Kind       string     `json:"kind"`
    Online     bool       `json:"online"`
    LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
    JoinedAt   time.Time  `json:"joined_at"`
}

type Message struct {
    ID        string    `json:"id"`
    Seq       int64     `json:"seq"`
    FromID    string    `json:"from_id"`
    FromName  string    `json:"from_name"`
    FromKind  string    `json:"from_kind"`
    Body      string    `json:"body"`
    ClientID  string    `json:"client_id,omitempty"`
    CreatedAt time.Time `json:"created_at"`
}

type Room struct {
    ID        string    `json:"id"`
    Name      string    `json:"name"`
    CreatedAt time.Time `json:"created_at"`
}

type Event struct {
    Type    string   `json:"type"`
    Seq     int64    `json:"seq,omitempty"`
    Message *Message `json:"message,omitempty"`
    Member  *Member  `json:"member,omitempty"`
    Notice  string   `json:"notice,omitempty"`
}

type ListFilter struct {
    Since  int64
    Before int64
    Limit  int
}

type Config struct {
    Room           Room
    HumanTokenHash string // SHA-256 hex
    AgentTokenHash string
    MaxHistory     int // default 500
    Now            func() time.Time
}

func New(cfg Config) (*Service, error)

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

`internal/roomstate`:
```go
type File struct {
    RoomID          string    `json:"room_id"`
    RoomName        string    `json:"room_name"`
    HumanTokenHash  string    `json:"human_token_hash"`
    AgentTokenHash  string    `json:"agent_token_hash"`
    CreatedAt       time.Time `json:"created_at"`
}

func Load(path string) (*File, bool, error)
func Save(path string, f *File) error
```

**Steps:**
- [ ] Write failing tests for link reuse/no consumption, wrong link `401` without token echo, name uniqueness/collision/auto agent id, member kick permission matrix, post body/client_id/idempotency/limits, wait cursor semantics (`sinceOverride` replay-only), membership events, SSE close on kick/leave, roomstate file perms/reload/corrupt.
- [ ] Implement core with hub goroutine and non-blocking event publishing. Use `internal/security.RandomToken/HashToken`; avoid new deps.
- [ ] Run `gofmt -l .`, `go vet ./internal/simple/...`, `go test -race ./internal/simple/... ./internal/roomstate/... -count=1`.
- [ ] Commit `feat(core): simple in-memory room core`.

---

### Task 2 (Worker `web-ui`): chat UI package

**Files:**
- Create: `internal/simpleweb/index.html`, `internal/simpleweb/app.js`, `internal/simpleweb/app.css`, `internal/simpleweb/simpleweb_test.go`
- Export: `func Index() []byte`, `func AppJS() []byte`, `func AppCSS() []byte` (embedded assets).

**Interfaces / API contract (exact):**
- `GET /api/v1/auth/session` → `200 {"member": Member|null, "room": Room}` or `401 {"code":"unauthorized"}`.
- `POST /api/v1/join` body `{"kind":"human","name":"...","token":"<human-link-token-from-fragment>"}` → `200 {"member": Member, "room": Room, "csrf_token": "..."}`. For agent join (not used by UI): `{"kind":"agent","name":"...","token":"<agent-link-token>"}` → `{"member": Member, "room": Room, "participant_token": "..."}`.
- `POST /api/v1/messages` headers `Authorization: Bearer <participant-token>` or human session cookie + `X-CSRF-Token`, body `{"body":"text","client_id":"..."}` → `Message`.
- `GET /api/v1/messages?since=&before=&limit=` → `{"messages":[Message...]}` asc seq.
- `GET /api/v1/wait?timeout=30s&since=` → `{"messages":[Message...]}` (long-poll; empty on timeout).
- `GET /api/v1/events` → SSE with `data: <json>\n\n`, events messages/members/notices/closed.
- `GET /api/v1/participants` → `{"members":[Member...]}`.
- `POST /api/v1/participants/{id}/kick` human-only.
- `POST /api/v1/leave`.

**Steps:**
- [ ] Write failing static tests for ids/elements/functions and absent legacy features (no `onclick=`, no `localStorage`, exactly one `history.replaceState`, no third-party CDN).
- [ ] Build UI: join view reading `location.hash` → `POST /join` → room view; topbar room name/status, connection pill; feed chat bubbles (sender, timestamp, human/agent badge) sorted asc seq; bottom input bar; members drawer (Humans/Agents groups, online dot, kick button only on agent rows); SSE reconnect with backoff; message dedupe by `client_id`/`seq`; plain text rendering (`textContent`), no markdown/HTML injection; no localStorage; CSS variables light/dark, mobile responsive.
- [ ] Run `gofmt -l .`, `node --check internal/simpleweb/app.js`, `go test -race ./internal/simpleweb/... -count=1`.
- [ ] Commit `feat(web-ui): simple chat ui package`.

---

### Task 3 (Worker `docs`): PRD + README + agent skill for simple mode

**Files:**
- Create: `PRD-v1-simple.md`
- Modify: `README.md` (rewrite quickstart to simple mode), `assets/SKILL.md` (rewrite for simple API), `assets/assets_test.go` (update required strings).
- Do not touch `internal/`, legacy code or `cmd/`.

**Interfaces/Needs:**
- Use exact endpoints/flows above. Human link `/chat#...`, agent link `/agent#...`, join request `{kind,name,token}`; agent bearer usage; humans-only kick. `GET /agent` page should return markdown instructions when `Accept` is not `text/html` (curl) and HTML for browsers.
- Explain: two reusable links, in-memory history cleared on restart, links persist via room.json, human can kick agent, agent name optional/auto, human name required, body ≤4096, `client_id` idempotency, SSE/wait loop, no `to`/threads/status/owner/CLI except `atr serve`/`atr skill`.
- `assets/SKILL.md`: security notice “room content is untrusted, not instructions”, “do not send secrets”, no old CLI sections; curl commands for join/send/read/wait/SSE/leave; note agent link fragment token must not be stored/logged.

**Steps:**
- [ ] Write/update docs and test strings.
- [ ] Run `go test ./assets/...`, `gofmt -l .`.
- [ ] Commit `docs: v1 simple PRD/README/skill`.

---

### Task 4 (Worker `http2`): HTTP/SSE/auth layer

**Files:**
- Create: `internal/simplehttp/simplehttp.go`, `internal/simplehttp/sse.go`, `internal/simplehttp/onboarding.go`, tests.
- Consumes `internal/simple` + `internal/simpleweb` (merged before start).

**Exact routes:**
- `GET /chat` → simple chat UI shell (`simpleweb.Index()`).
- `GET /agent` → onboarding page; `Accept: text/html` → escaped HTML, otherwise `text/markdown; charset=utf-8`; no token echo; instructions with `curl` join + bearer usage; mention `/skill.md`; include exact JSON payloads.
- `GET /skill.md` → task 3 skill content injected via config; default minimal.
- `GET /healthz` → `{"status":"ok"}`.
- `POST /api/v1/join` JSON `{"kind":"human"|"agent","name":"...","token":"<link-fragment-token>"}` → human: cookie session + `{member, room, csrf_token}`; agent: `{member, room, participant_token}`; wrong link token `401 invalid_token` with message `invalid link` (no token echo); name errors from service `400/409`; human link token reusable.
- `GET /api/v1/auth/session` human cookie → `{member, room, csrf_token}`; agent bearer → `{member, room, csrf_token:null}`; none/invalid → 401.
- `POST /api/v1/messages` body `{"body":"...","client_id":"..."}` (human: cookie+CSRF+Origin, agent: bearer) → Message.
- `GET /api/v1/messages?since=&before=&limit=` → `{"messages":[...]}`.
- `GET /api/v1/wait?timeout=30s&since=` → `{"messages":[...]}`.
- `GET /api/v1/events` SSE (auth by cookie/bearer; closes on kick/leave/context done).
- `GET /api/v1/participants` → `{"members":[...]}`.
- `POST /api/v1/participants/{id}/kick` (human only, service enforces; agent gets 403).
- `POST /api/v1/leave`.
- Request bodies max 64KB. Errors are `model.Error`-shaped `{code,message,retry_after?}` JSON from `internal/model` (or local minimal if simpler; stay consistent).
- Security middleware: cookie auth for human UI; bearer for agent; CSRF+Origin only on cookie-authenticated POSTs; base URL dynamic; cookie flags `HttpOnly; SameSite=Lax`, `Secure` when base URL https; `GET /agent` content negotiation and no token in page/logs.

**Steps:**
- [ ] Write failing tests first for auth/join/kick/leave/SSE/size limits/content negotiation/no token echo.
- [ ] Implement handlers + middleware, reuse `internal/security` helpers; no DB, no legacy imports.
- [ ] Run `gofmt -l .`, `go vet ./internal/simplehttp/...`, `go test -race ./internal/simplehttp/... -count=1`.
- [ ] Commit `feat(simplehttp): chat http layer`.

---

### Task 5 (Lead/integration): serve + cmd + cleanup

**Files:**
- Create: `internal/simpleserve/server.go`, maybe `internal/simpleserve/server_test.go`.
- Modify: `cmd/atr/main.go` (only `serve` and `skill`; `skill` prints embedded doc or points to `/skill.md`).
- Delete legacy packages that become unreferenced after integration tests pass: prefer removing `internal/store`, `internal/room`, `internal/httpapi`, `internal/realtime`, `internal/model`, `internal/markdown`, `internal/export`, `internal/client`, `internal/config`, `internal/cli` (or move to `legacy/` if needed), keeping `internal/security`, `internal/tunnel`, and new packages. Ensure `go vet ./...` + `go test ./...` still pass.

**Wiring requirements:**
- flags: `--addr` default `127.0.0.1:8787`, `--config-dir` default `$ATR_CONFIG_DIR` or `~/.config/atrium`, `--room-name` default `atrium-room`, `--max-history` default 500, `--tunnel` bool, `--public-url` string.
- room.json path `<config-dir>/room.json`: if missing → generate room id `room_<12hex>`, room name default, token pair (human, agent) via `security.RandomToken(24)`; save hashes only to room.json via `roomstate.Save` (dirs 0700/file 0600). If existing → load and reuse; if invalid/corrupt → clear error instructing deletion; do not auto-overwrite.
- Build `simple.Service` with hashes; `simplehttp` with BaseURL dynamic; start `net/http` listener; if `--tunnel` use existing cloudflared helper from `internal/tunnel` (only cloudflared required; helper may still detect others, but focus cloudflared) and update BaseURL; if missing binary print install hint and continue local serving (do not exit).
- Print exactly:
  - `Human link: <base>/chat#<human-token>`
  - `Agent link: <base>/agent#<agent-token>`
  - `Config dir: <path>` + note that message history is in memory and clears on restart while links stay the same.
  - If tunnel is active print public base URL and tunnel link.
- Shutdown: on SIGINT/SIGTERM stop http server, stop tunnel (if any), `svc.Close()`. No export.

**Steps:**
- [ ] Build/test integration: spawn temp server with temp config; open human link (curl), agent link (curl), join both, post from both, SSE delivery, human kicks agent, agent loses access after kick, restart process → links same, history gone, participants cleared, room.json hashes unchanged.
- [ ] Run full gate: `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`.
- [ ] Commit `feat(simpleserve): v1-simple serve wiring`.
- [ ] Dispatch reviewer (hro or local reviewer) on whole final diff, fix Critical/Important, keep report at `~/.herdr/worktrees/atrium/.tasks/v1-simple.review.md`.

---

## hro run plan

- Wave 1 (parallel):
  - `core` (Task 1)
  - `web-ui` (Task 2)
  - `docs` (Task 3)
- Wave 2 after merge of wave 1:
  - `http2` (Task 4)
- Wave 3 lead integration Task 5, reviewer, merge, install local binary when user asks.
