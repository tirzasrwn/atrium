# Atrium Keep Chat Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a human-only Keep/Unkeep toggle that moves a running chat between ephemeral `/tmp` storage and a permanent `~/.local/share/atrium/chats/<slug>/` directory, with `atr chats` and `atr serve --chat <slug>`.

**Architecture:** `internal/chats` owns the kept-chat directory layout, slug validation, and listing. `simple.Service.RehomeState` switches a live service between state file + blob directory locations atomically under `persistMu`. `internal/keep.Manager` orchestrates Keep/Unkeep across `roomstate`, chat directories, and `RehomeState`, and `simplehttp` exposes it as authenticated endpoints plus realtime `keep` events.

**Tech Stack:** Go stdlib (`encoding/json`, `os`, `net/http`), existing `internal/simple`, `internal/roomstate`, `internal/simplehttp`, `internal/simpleweb`, `internal/simpleserve`, Node behavior harness.

**Spec:** `docs/superpowers/specs/2026-12-31-atrium-keep-chat-design.md`

## Global Constraints

- Kept chat root: `${XDG_DATA_HOME:-$HOME/.local/share}/atrium/chats/<slug>/`; dir `0700`, files `0600`.
- Slug: 1 to 48 chars, `^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$`; duplicates rejected.
- Kept dir contains `room.json`, `state.json`, `<room-id>-files/`.
- Lock stays `<config-dir>/rooms/<room-id>.lock`; kept chats are never auto-deleted by GC.
- `Keep`/`Unkeep` are human-only (`403 forbidden` for agent bearer); CSRF + Origin required on both.
- Error codes: `invalid_name` (400), `already_kept` (409), `not_kept` (409), `name_taken` (existing 409).
- UI copy uses no em dashes; dial ENERGY 1 / RHYTHM 1 / MOTION 1; existing Catppuccin tokens only.

## Review Focus

- Keeping a room with existing attachments must move the blobs so downloads keep working after Keep and after `--chat` restart (test in Task 3 and Task 5).
- Failed Keep (duplicate name, write error, invalid slug) must leave the chat ephemeral with its old state and blobs intact (test in Task 3 and Task 4).
- Two processes must not run the same kept room under two different paths/locks (test in Task 5).
- `--chat` with a missing/corrupt chat dir or with `--room-name` together must exit with a clear error, not start a new random room (test in Task 5).
- Unkeep on a chat started with `--chat` must leave it runnable in `/tmp` with the same room id/links and the kept dir gone (test in Task 3 and Task 5).

---

### Task 1: Keep model errors and `internal/chats` store

**Files:**
- Modify: `internal/model/errors.go`
- Create: `internal/chats/chats.go`
- Test: `internal/chats/chats_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `model.CodeInvalidName = "invalid_name"`, `model.CodeAlreadyKept = "already_kept"`, `model.CodeNotKept = "not_kept"` (400/409/409 in `StatusForCode`).
  - `chats.DefaultRoot() (string, error)` using `$XDG_DATA_HOME/atrium/chats`, else `os.UserHomeDir()` + `/.local/share/atrium/chats`.
  - `chats.ValidName(name string) bool`.
  - `chats.Dir(root, name string) string` = `filepath.Join(root, name)`.
  - `type chats.Info struct { Name string; Messages int; Updated time.Time }`.
  - `chats.List(root string) ([]Info, error)` sorted by name; missing root returns empty slice, non-dir entries skipped, invalid/malformed chat dirs skipped.

- [ ] **Step 1: Write failing tests** in `internal/chats/chats_test.go`: `TestValidName` (accepts `a`, `refactor-auth`, 48-char slug; rejects empty, `A`, `-a`, `a-`, `a_b`, 49 chars), `TestDefaultRootXDG` (`t.Setenv("XDG_DATA_HOME", ...)`), `TestListReadsMetadata` (two dirs with valid `state.json` histories + one invalid dir skipped, sorted, message count + mtime).
- [ ] **Step 2: Run** `go test ./internal/chats ./internal/model` — expect FAIL (undefined symbols).
- [ ] **Step 3: Implement** error constants + `StatusForCode` mappings and `internal/chats/chats.go`. `List` reads `<dir>/state.json` with `persistedState`-shaped struct `{History []json.RawMessage \`json:"history"\`}` (local type, no import of `simple`) and uses dir mtime for `Updated`.
- [ ] **Step 4: Run** `go test ./internal/chats ./internal/model` — expect PASS.
- [ ] **Step 5: Commit** `feat(chats): add kept chat directory store`.

### Task 2: `Service.RehomeState` and `keep` event

**Files:**
- Modify: `internal/simple/simple.go` (`Event` gains `KeptAs string \`json:"kept_as,omitempty"\``; add `EventKeep = "keep"`)
- Modify: `internal/simple/state.go`
- Test: `internal/simple/state_test.go` (or new `internal/simple/rehome_test.go`)

**Interfaces:**
- Consumes: existing `Service.statePath`, `Service.blobDir`, `flushState`, `writeStateFileFunc`.
- Produces:
  - `func (s *Service) RehomeState(newStatePath string) error`
  - `func (s *Service) PublishKeepEvent(keptAs string)`

- [ ] **Step 1: Write failing tests**: `TestRehomeStateMovesStateAndBlobs` (ephemeral `t.TempDir()/old.json` with one attachment message and blob file -> `RehomeState(newDir/state.json)`; new state file exists with same seq/history, blob readable at new blob dir, old state file and old blob dir absent; next `PostMessage` persists to new path); `TestRehomeStateEmptyDisablesPersistence` (new path `""` -> no state write, blobs moved to in-memory per-instance blob dir, new messages do not create a file); `TestRehomeStateFailureKeepsOldPath` (inject `writeStateFileFunc` failure -> old state path/blob dir still active, error returned); `TestPublishKeepEvent` (subscriber receives `{type:"keep", kept_as:"name"}`, and empty keptAs clears).
- [ ] **Step 2: Run** `go test ./internal/simple -run 'TestRehomeState|TestPublishKeepEvent'` — expect FAIL.
- [ ] **Step 3: Implement `RehomeState`**: acquire `persistMu`; under `s.mu` snapshots state and computes old/new blob dirs (`newStatePath == ""` uses `filepath.Join(os.TempDir(), "atrium-files", roomID, newID("inst_"))`); write new state atomically via `writeStateFileFunc` when non-empty; copy/rename all regular blob files present in old dir into new dir (create `0700`, files `0600`); only after success update `s.statePath` and `s.blobDir` under `s.mu`, clear dirty state, then remove old state file and old blob dir (unless same path). On any error leave fields untouched and old files in place, report via `reportPersistenceError`.
- [ ] **Step 4: Add `PublishKeepEvent`** that locks `s.mu`, publishes `Event{Type: EventKeep, KeptAs: keptAs}`, unlocks.
- [ ] **Step 5: Run** `go test ./internal/simple` — expect PASS.
- [ ] **Step 6: Commit** `feat(simple): support state rehome and keep events`.

### Task 3: Keep manager

**Files:**
- Create: `internal/keep/keep.go`
- Test: `internal/keep/keep_test.go`

**Interfaces:**
- Consumes: `chats`, `simple.Service.RehomeState/PublishKeepEvent`, `roomstate.Load/Save`, `simple.TryLockFile` not needed here.
- Produces:
  - `type Manager struct { Svc *simple.Service; Root string; ConfigDir string; StateDir string; RoomFile *roomstate.File; RoomConfigPath string; mu sync.Mutex; keptAs string }`
  - `func (m *Manager) KeptAs() string`
  - `func (m *Manager) Keep(name string) (string, error)` returning slug or `model.E` codes `invalid_name`/`already_kept`/`name_taken`.
  - `func (m *Manager) Unkeep() error` (`not_kept` when ephemeral).

- [ ] **Step 1: Write failing tests** with a real `simple.Service` (`simple.New` with temp state path, one attachment via `PostFileMessage` needed? use existing helper patterns; a plain message is enough for base test, add attachment case with `PostFileMessage`): `TestKeepMovesRoomAndPersistsFutureMessages` (after Keep, dir has `room.json`, `state.json`, blobs; old `<state-dir>/<room-id>.json` and `rooms/<room-id>.json` gone; `KeptAs()` returns name; new message appears in kept `state.json`); `TestKeepRejectsInvalidDuplicateAndAlreadyKept`; `TestUnkeepRestoresEphemeral` (kept dir gone, `rooms/<room-id>.json` back, new state in `--state-dir`, `KeptAs()==""`); `TestUnkeepWithEmptyStateDir` (`StateDir ""` keeps service running with no file); `TestKeepFailureLeavesEphemeral` (pre-create target state write failure path via read-only parent or hook; `KeptAs` unchanged and old state still present).
- [ ] **Step 2: Run** `go test ./internal/keep` — expect FAIL.
- [ ] **Step 3: Implement Keep**: lock `m.mu`; check `keptAs == ""`, `chats.ValidName`, target dir not exists (`os.Lstat`); create target dir `0700` (or staging inside root then rename); write `room.json` from `m.RoomFile`; call `Svc.RehomeState(filepath.Join(target, "state.json"))`; remove old `RoomConfigPath` (unless already inside target); set `m.keptAs = name`; call `Svc.PublishKeepEvent(name)`. On failure remove partial target and return error, leaving source untouched.
- [ ] **Step 4: Implement Unkeep**: lock; require kept; compute ephemeral state path via same rule as `simpleserve.stateFilePath(StateDir, RoomID)` replicated locally (`filepath.Join(StateDir, roomID+".json")` or `""`); call `Svc.RehomeState(ephemeral)`; move `room.json` back to `RoomConfigPath` via `roomstate.Save`; remove kept dir; clear `keptAs`; `PublishKeepEvent("")`. On RehomeState failure leave kept state untouched and return error.
- [ ] **Step 5: Run** `go test ./internal/keep ./internal/simple` — expect PASS.
- [ ] **Step 6: Commit** `feat(keep): orchestrate keep and unkeep transitions`.

### Task 4: HTTP endpoints and session field

**Files:**
- Modify: `internal/simplehttp/server.go` (Config `Keep *keep.Manager` or `KeepService` interface; routes), `internal/simplehttp/api.go` (`joinResponse`/`sessionResponse` `KeptAs string \`json:"kept_as,omitempty"\``)
- Create: `internal/simplehttp/keep.go`
- Test: `internal/simplehttp/keep_test.go` (reuse test app helper patterns)

**Interfaces:**
- Consumes: `keep.Manager` methods, `authenticate`, `checkUIWrite`, `decodeJSON`, `limits.allowErr`.
- Produces routes `POST /api/v1/keep`, `DELETE /api/v1/keep`; `sessionResponse.KeptAs` and `joinResponse.KeptAs`; Config field `Keep *keep.Manager`.

- [ ] **Step 1: Write failing tests**: human Keep returns `200 {"kept_as":"my-chat"}`, later `GET /api/v1/auth/session` includes `kept_as`; duplicate returns `409 name_taken`, second Keep returns `409 already_kept`, invalid returns `400 invalid_name`; agent bearer Keep/Unkeep returns `403 forbidden`; human without CSRF/Origin returns existing CSRF/Origin errors; `DELETE /api/v1/keep` returns 200 then second `409 not_kept`; WebSocket human receives `{"type":"keep","kept_as":"my-chat"}` and unkeep `{"type":"keep"}`.
- [ ] **Step 2: Run** `go test ./internal/simplehttp -run Keep` — expect FAIL.
- [ ] **Step 3: Implement `keep.go` handlers**: `handleKeep` (POST: auth, `checkUIWrite`, `q.member.Kind == simple.KindHuman` else `403 forbidden`, `limits.allowErr("keep", q.member.ID)`, decode `{Name string}`, call `s.cfg.Keep.Keep(name)`, return `{"kept_as": slug}`); `handleUnkeep` (DELETE: same auth/human/limit checks, `Unkeep()`, return `{"ok":true}`). Add routes and method rules. Fill `KeptAs` in join/session responses from `s.cfg.Keep.KeptAs()` when `Keep != nil`.
- [ ] **Step 4: Run** `go test ./internal/simplehttp` — expect PASS (update `methods_test.go` expected routes for new paths).
- [ ] **Step 5: Commit** `feat(http): add keep and unkeep endpoints`.

### Task 5: CLI `--chat`, `atr chats`, and startup wiring

**Files:**
- Modify: `internal/simpleserve/server.go` (flags, resolve kept chat, Manager creation, Config.Keep, startup output), `cmd/atr/main.go` (usage + `chats` subcommand)
- Test: `internal/simpleserve/server_test.go` / new `keep_test.go`

**Interfaces:**
- Consumes: `chats`, `keep.Manager`, existing `resolveRoom`, `stateFilePath`, `roomLockPath`.
- Produces: `--chat <slug>` flag; `--chat` + `--room-name` exits 2; `simpleserve.Chats(args []string, stdout, stderr io.Writer) int` (or `ListChats`) printing `<slug>\t<messages> messages\t<updated>` per line and a short message when empty; `cmd/atr` `chats` case.

- [ ] **Step 1: Write failing tests**: `TestResolveKeptChat` (with a valid kept dir, `--chat` starts loading its state and link tokens and prints `Chat dir:` + same links; missing dir exits 1 with "chat not found"; malformed `room.json` exits 1); `TestChatAndRoomNameConflict` exits 2; `TestUnkeepFromChatStart` (start `--chat`, keep manager unkeep, state moves to configured state dir, room config returns, server still answers `/healthz`); `TestChatsCommandLists` (creates kept dirs, `Chats` output lines; empty message).
- [ ] **Step 2: Run** `go test ./internal/simpleserve` — expect FAIL.
- [ ] **Step 3: Implement**: add `--chat` flag, data root via `chats.DefaultRoot()`, mutual exclusion check before resolve, load `room.json` from chat dir via `roomstate.Load`, set state path `<chatDir>/state.json`, lock path `roomLockPath(configDir, RoomID)`, construct `keep.Manager{Svc, Root, ConfigDir, StateDir: *stateDir, RoomFile, RoomConfigPath: roomConfigPathForNewRoom}` and pass to `simplehttp.Config{Keep: mgr}`. For `--chat`, `RoomConfigPath` is `<configDir>/rooms/<room-id>.json` (where unkeep returns it). Startup output: for kept chat print `Chat dir: <chatDir>` and `Resume this kept chat later with: atr serve --chat <slug>`, still print links; existing `atr serve --room-name` output unchanged. Add the `chats` command and usage docs in `usage`/`serveUsage`.
- [ ] **Step 4: Run** `go test ./internal/simpleserve ./cmd/atr` — expect PASS.
- [ ] **Step 5: Commit** `feat(cli): add --chat and chats for kept rooms`.

### Task 6: Keep UI and realtime

**Files:**
- Modify: `internal/simpleweb/index.html` (header `#keep-btn`, keep modal, unkeep confirm dialog), `internal/simpleweb/app.js`, `internal/simpleweb/app.css`
- Test: `internal/simpleweb/testdata/app_harness.js`, `internal/simpleweb/simpleweb_test.go` (forbidden patterns / static checks if any)

**Interfaces:**
- Consumes: `kept_as` from session/join, WS `keep` event, `POST/DELETE /api/v1/keep`.
- Produces: `state.keptAs`, header label `Keep`/`Kept`, dialog flows, realtime update.

- [ ] **Step 1: Add failing Node harness tests**: session with `kept_as:"my-chat"` renders `Kept` on `#keep-btn` with accessible name/title; ephemeral renders `Keep`; clicking opens modal with labelled input; invalid name shows inline error and does not POST; valid submit POSTs `{name}` with CSRF, closes modal, header `Kept` and focuses button; clicking `Kept` opens confirm dialog, Cancel leaves state, confirm sends DELETE and header returns `Keep`; incoming `keep` event updates header without stealing focus; mobile CSS class/label behavior if present.
- [ ] **Step 2: Run** `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` — expect FAIL.
- [ ] **Step 3: Implement markup + CSS** following DESIGN.md: pin glyph (`&#xf276` or add `U+F276` pin glyph to font subset if missing via `fc-query` check + `pyftsubset` as in README/prior notes; if font lacks glyph pick existing glyph and update docs), `.keep-btn` ghost button with text span, `#keep-modal`/`#unkeep-modal` using `.diagram-overlay`-like backdrop? Use a shared modal pattern with `role="dialog" aria-modal="true"`, visible label, `Cancel`/primary buttons, destructive red token for Unkeep; focus trap/return, Escape closes. Keep existing tokens and radius scale; 44px mobile target.
- [ ] **Step 4: Implement JS**: `API.keep = "/api/v1/keep"`; apply session `kept_as`; `renderKeep()` updates button label/text/aria-label/title and header slug text; state `keepDialog`; modal open/close with focus restore; submit handler `POST`/`DELETE` with CSRF and error text; `handleEvent` `ev.type === "keep"` sets `state.keptAs = typeof ev.kept_as === "string" ? ev.kept_as : ""` and calls `renderKeep`; `teardownSession` resets it; no em dashes in copy.
- [ ] **Step 5: Run** `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` and `go test ./internal/simpleweb` — expect PASS.
- [ ] **Step 6: Commit** `feat(web): add keep toggle and dialogs`.

### Task 7: Docs and final verification

**Files:**
- Modify: `README.md`, `DESIGN.md` (state persistence section note about kept chats), `internal/simplehttp/pages.go` (human/agent docs mention chat dirs/CLI if relevant)
- Test: `go test -race -count=1 ./...`, Node harness, `gofmt -l .`, `go vet ./...`

- [ ] **Step 1:** Document `atr chats`, `atr serve --chat <slug>`, Keep/Unkeep behavior, storage path, and human-only API in README and DESIGN.md.
- [ ] **Step 2:** Run full gate from repo root:
  - `gofmt -l .` (must print nothing)
  - `go vet ./...` (exit 0)
  - `go test -race -count=1 ./...` (all pass)
  - `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` (all pass)
- [ ] **Step 3: Commit** `docs: document kept chats`.
