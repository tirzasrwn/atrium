# Atrium File Sharing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Chat messages can carry one ≤ 5 MiB attachment uploaded via multipart, stored as a disk blob per room, with 100 MiB room quota, authenticated download-only access, and human UI + agent API support.

**Architecture:** `internal/simple` owns attachment metadata, blob storage under a room-specific dir, quota, blob GC, and state JSON stays metadata-only. `internal/simplehttp` adds multipart handling to `POST /api/v1/messages` and `GET /api/v1/files/{id}`. `internal/simpleweb` adds composer attach/chip/FormData send and attachment cards in bubbles. Docs/agent skill updated.

**Tech Stack:** Go (`internal/simple`, `internal/simplehttp`), vanilla JS/CSS/HTML (`internal/simpleweb`), Node fake-DOM harness.

**Spec:** `docs/superpowers/specs/2026-12-30-atrium-file-sharing-design.md`

## Global Constraints

- Max file 5 MiB (`5 << 20`), total room file quota 100 MiB (`100 << 20`), body caption ≤ 16384 bytes, client_id ≤ 64, reply_to ≤ 128; 0-byte file rejected.
- Attachment JSON: `{id,name,size,mime}` on `Message.Attachment` (`omitempty`) and `ReplyRef.Attachment`.
- Blob dir: `<state-dir>/<room-id>-files` when StatePath set, else temp dir `atrium-files/<room-id>`; dir `0700`, blob `0600`, blob filename = attachment id.
- Upload: `POST /api/v1/messages` multipart fields `file` (required), `body`, `client_id`, `reply_to`; JSON text path unchanged; MIME server-sniffed; oversize → 413 `payload_too_large`.
- Download: `GET /api/v1/files/{id}` requires auth (cookie or bearer); headers `Content-Type` metadata MIME (fallback `application/octet-stream`), `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`.
- No inline preview/rendering of attachments; blob deleted when message leaves history ring; orphan blob cleanup on `New`.
- UI keeps forbidden-pattern rules (no `innerHTML`, etc.) and existing mention/Markdown/Mermaid behavior.
- Go gate: `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`; JS harness direct `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js`.

## Review Focus

- Filename with path traversal / control chars (`../../etc/passwd`, `a\x00b`) must never influence blob path and must download with a safe display name.
- Oversize upload (5 MiB + 1 byte, and multipart request overhead just over limit) must return 413 without leaving partial blob files behind.
- Quota accounting must count current history attachments only and reject uploads that would exceed 100 MiB.
- Download without auth / with wrong id / after eviction must 401/404, and response must never allow inline HTML/SVG execution.
- File-only message (empty caption) still renders card + reply quote, and `client_id` replay must not duplicate blob files or messages.

---

### Task 1: Service attachment model, blob storage, quota, GC

**Files:**
- Create: `internal/simple/files.go`
- Create: `internal/simple/files_test.go`
- Modify: `internal/simple/simple.go`
- Modify: `internal/simple/state.go` (only if needed for cleanup call)

**Interfaces:**
- Consumes `newID`, `s.mu`, `s.history`, `s.trimHistoryLocked`, `s.saveStateLocked`, `model.E/CodePayloadTooLarge/CodeBadRequest/CodeNotFound/CodeInternal`.
- Produces:
  - `const MaxFileBytes = 5 << 20`, `const DefaultMaxRoomFileBytes = 100 << 20`
  - `type Attachment struct { ID, Name string; Size int64; MIME string }` (json tags `id,name,size,mime`)
  - `Message.Attachment *Attachment`, `ReplyRef.Attachment *Attachment`
  - `Config.MaxRoomFileBytes int` (0 → default)
  - `func (s *Service) PostFileMessage(member Member, body, clientID, replyTo, fileName string, data []byte) (Message, error)`
  - `func (s *Service) OpenAttachment(member Member, id string) (Attachment, *os.File, error)`
  - `func sanitizeFileName(name string) string`

- [ ] **Step 1: Write failing service tests** in `internal/simple/files_test.go` (package `simple`):
  - upload jpeg/png bytes + caption: message has `Attachment{Name, Size, MIME}` non-empty `f_` id; blob file exists under service blob dir with exact bytes, mode 0600.
  - empty caption + file allowed; file-less message still requires body; 0-byte file rejected `400`; > `MaxFileBytes` rejected `CodePayloadTooLarge`.
  - filename `"../../etc/passwd"` saves as display name `passwd`, and blob filename is attachment id (no `..` in blob path).
  - idempotent replay same member+client_id returns same message and blob count/file count unchanged.
  - quota: config `MaxRoomFileBytes` small (e.g. 10 bytes), upload 6-byte file then second 6-byte file → `CodePayloadTooLarge`; trimming old message frees quota.
  - trim history: `MaxHistory=1`, post file msg then text msg → old blob file removed.
  - persistence: service with `StatePath` in temp dir + `MaxHistory=10`, post file, Close, New same config → history message has attachment metadata, `OpenAttachment` returns exact bytes; state JSON has no base64 body (size small).
  - orphan cleanup: create stray regular file in blobDir before New/restart, ensure removed after New, symlink ignored/not followed.
  - reply snapshot: reply to file-only message → `ReplyTo.Attachment` present with same id/name.

- [ ] **Step 2: Run RED**: `go test -count=1 ./internal/simple -run 'TestFile|TestAttachment'` → FAIL compile/functions missing.

- [ ] **Step 3: Implement in `internal/simple/files.go` + `simple.go`**:
  - Add fields to `Service`: `blobDir string`, `maxRoomFileBytes int`; set in `New` from `cfg.MaxRoomFileBytes` (default `DefaultMaxRoomFileBytes`) and statePath/room id per spec; call `s.cleanupOrphanBlobsLocked()` after loadState when blobDir exists.
  - `PostFileMessage`: mirror `PostMessageReply` validation (trim body, allow empty only with file, caption max, client_id, reply_to), reject 0-byte/>MaxFileBytes (`CodePayloadTooLarge` for >limit), sanitize filename, sniff MIME with `http.DetectContentType(data)`, lock, closed/member/idempotency check, reply snapshot incl. attachment, quota sum of `m.Attachment.Size` in history, write blob atomically-ish (`os.OpenFile(O_CREATE|O_EXCL|O_WRONLY, 0600)` after `MkdirAll(blobDir,0700)` + chmod), build Message with attachment, append/trim/idempotency/publish/saveState same as PostMessageReply.
  - `OpenAttachment`: lock, closed/member check, find attachment in `s.history` by id, open `blobPath(id)`; return metadata + `*os.File`; missing → `CodeNotFound`.
  - `trimHistoryLocked`: remove blob for dropped messages with attachment even when `ClientID == ""`.
  - `PostMessageReply`: copy `parent.Attachment` into `ReplyRef`.
  - `cleanupOrphanBlobsLocked`: read blobDir if exists; remove regular non-symlink files not referenced by history attachment ids.

- [ ] **Step 4: Run GREEN**: `go test -count=1 ./internal/simple ./...` → PASS.

- [ ] **Step 5: Commit**:
```bash
git add internal/simple/files.go internal/simple/files_test.go internal/simple/simple.go internal/simple/state.go
git commit -m "feat(room): store file attachments with quota and gc"
```

---

### Task 2: HTTP multipart upload + authenticated file download

**Files:**
- Create: `internal/simplehttp/files.go`
- Create: `internal/simplehttp/files_test.go`
- Modify: `internal/simplehttp/api.go` (branch `handlePostMessage`)
- Modify: `internal/simplehttp/server.go` (route `GET /api/v1/files/{id}`)

**Interfaces:**
- Consumes Task 1 `PostFileMessage`, `OpenAttachment`, `MaxFileBytes`, existing `authenticate`, `checkUIWrite`, `writeError`, `writeJSON`, `decodeJSON`.
- Produces:
  - `handlePostMessage` dispatches multipart to `handlePostMultipartMessage`
  - `func (s *Server) handlePostMultipartMessage(w http.ResponseWriter, r *http.Request, q authQuery?)` (adapt to actual `authenticate` return type)
  - `func (s *Server) handleGetFile(w http.ResponseWriter, r *http.Request)`

- [ ] **Step 1: Write failing HTTP tests** in `internal/simplehttp/files_test.go`:
  - human session join (existing helper/pattern) uploads multipart `file` + `body` with CSRF/Origin → 200 message JSON with `attachment` metadata, `body` caption; history list includes attachment; download with session cookie returns 200 exact bytes, `Content-Disposition` starts `attachment;`, contains filename, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`, content-type sniffed.
  - agent join bearer uploads multipart without CSRF → 200; agent download with bearer 200; download without auth → 401.
  - missing `file` part → 400; 0-byte file → 400; file `MaxFileBytes+1` bytes → 413 `payload_too_large`; request body over max multipart limit → 413.
  - file-only (empty body) upload works; text JSON `POST /api/v1/messages` still works unchanged.
  - reply to attachment message includes `reply_to.attachment`.
  - filename `"../../etc/passwd"` stored display name safe and blob path not traversal; download id missing → 404.
  - oversize rejection leaves no partial blob files (check service blob dir file count unchanged or download dir empty).

- [ ] **Step 2: Run RED**: `go test -count=1 ./internal/simplehttp -run 'TestFile|TestMultipart'` → FAIL.

- [ ] **Step 3: Implement `internal/simplehttp/files.go` + wire handlers**:
  - multipart branch: `strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data")`; set `r.Body = http.MaxBytesReader(w, r.Body, simple.MaxFileBytes+(1<<20))`; `ParseMultipartForm(256 << 10)`; `defer r.MultipartForm.RemoveAll()`; detect `*http.MaxBytesError` → 413; `FormFile("file")` missing → 400; read with `io.LimitReader(file, simple.MaxFileBytes+1)`; len > MaxFileBytes → 413; fields body/client_id/reply_to from `FormValue`; call `svc.PostFileMessage`.
  - `handleGetFile`: path value id; `authenticate(r)`; `svc.OpenAttachment(q.member, id)`; set headers per constraints; `mime.FormatMediaType("attachment", map[string]string{"filename": att.Name})` fallback `attachment`; `http.ServeContent(w, r, att.Name, time.Time{}, f)` with `defer f.Close()`.
  - register route in `server.go`.

- [ ] **Step 4: Run GREEN**: `go test -count=1 ./internal/simplehttp ./...` → PASS.

- [ ] **Step 5: Commit**:
```bash
git add internal/simplehttp/files.go internal/simplehttp/files_test.go internal/simplehttp/api.go internal/simplehttp/server.go
git commit -m "feat(http): multipart file upload and authenticated download"
```

---

### Task 3: UI attachment card rendering + reply snippet + CSS

**Files:**
- Modify: `internal/simpleweb/app.js`
- Modify: `internal/simpleweb/app.css`
- Modify: `internal/simpleweb/testdata/app_harness.js`
- Modify: `internal/simpleweb/simpleweb_test.go` (CSS selector expectations)

**Interfaces:**
- Consumes `el`, `snippet`, `renderMessageBody`, `messageBubble`, `setReplyTo`, `reply_to` snapshot shape.
- Produces:
  - `formatFileSize(bytes)` (e.g. `512 B`, `1.5 KiB`, `5.0 MiB`)
  - `attachmentCard(att)` → DOM node `.attachment` with filename, size, download link `href="/api/v1/files/"+encodeURIComponent(att.id)`, `download` attr, accessible label.
  - message bubble renders card inside `.msg-body` when `m.attachment`; reply snippet uses body or `📎 name` from `reply_to.attachment`.

- [ ] **Step 1: Write failing harness tests** in `app_harness.js`:
  - history message with `attachment:{id:"f_1",name:"photo.png",size:1536,mime:"image/png"}` renders `.attachment` card with filename, formatted size, link href `/api/v1/files/f_1`, `download` attribute, and accessible label.
  - file-only message (empty body) renders card and no crash; body with caption renders Markdown + card.
  - reply quote to attachment message with empty body shows `📎 photo.png` snippet.
  - update `simpleweb_test.go` CSS required selectors for `.attachment` card.

- [ ] **Step 2: Run RED**: `go test -count=1 ./internal/simpleweb -run 'TestAppJSBehaviorWithNode|TestAppCSSLayoutAndTheme'` → FAIL (harness assertion + CSS missing).

- [ ] **Step 3: Implement** `formatFileSize`, `attachmentCard`, wire in `messageBubble` (card after rendered body; mark `wrap.classList.add("msg-file")` if helper needed), update `setReplyTo`/reply quote snippet helper to fall back to attachment name; add CSS `.attachment`, `.attachment-name`, `.attachment-size`, `.attachment-download` using theme vars with `overflow-wrap:anywhere`.

- [ ] **Step 4: Run GREEN**: `go test -count=1 ./internal/simpleweb ./...` and direct node harness → PASS.

- [ ] **Step 5: Commit**:
```bash
git add internal/simpleweb/app.js internal/simpleweb/app.css internal/simpleweb/testdata/app_harness.js internal/simpleweb/simpleweb_test.go
git commit -m "feat(web): render attachment cards in chat bubbles"
```

---

### Task 4: Composer file picker, validation, and multipart send

**Files:**
- Modify: `internal/simpleweb/index.html`
- Modify: `internal/simpleweb/app.js`
- Modify: `internal/simpleweb/testdata/app_harness.js`
- Modify: `internal/simpleweb/simpleweb_test.go`

**Interfaces:**
- Consumes `sendMessage`, `api`, `el`, state, existing CSRF header pattern.
- Produces: `state.pendingFile`, functions `setPendingFile(file)`, `clearPendingFile()`, `renderFileChip()`; `sendMessage` uses `FormData` when pending file exists; `index.html` elements `#attach-btn`, `#file-input`, `#file-chip`, `#file-name`, `#file-size`, `#file-clear`; hint mentions `files ≤ 5 MiB`.

- [ ] **Step 1: Write failing harness + static tests**:
  - `index.html` shell test expects new ids and hint text `... · files ≤ 5 MiB`.
  - harness fake DOM: add minimal `FormData` support in context (or feature-detect Node's FormData), add tests:
    - selecting file > 5 MiB is rejected (pending file stays null, notice/status shown);
    - selecting valid file sets chip visible with name+size, clear button clears;
    - with pending file, submit sends POST `/api/v1/messages` with `FormData` containing `file`, `body` (caption may be empty), `client_id`, `reply_to`, has `X-CSRF-Token`, and does NOT set JSON Content-Type; on success chip cleared; on failure file restored.
    - text-only send still uses JSON path unchanged.

- [ ] **Step 2: Run RED**: `go test -count=1 ./internal/simpleweb -run TestAppJSBehaviorWithNode -v` (note: use `-count=1`) and `go test -count=1 ./internal/simpleweb -run TestIndexHTMLShell` → FAIL.

- [ ] **Step 3: Implement** markup in `index.html` (hidden file input, attach button paperclip icon, file chip), JS wiring in `wireRoom`/helpers (`MAX_FILE_BYTES = 5*1024*1024`, validate size, chip rendering, clear on leave/send success), modify `sendMessage` to allow empty body with pending file and use FormData with CSRF header, preserve error restore; update hint string; ensure agent/read-only composer stays hidden/disabled as before.

- [ ] **Step 4: Run GREEN**: `go test -count=1 ./internal/simpleweb ./...` and direct node harness → PASS; forbidden-pattern check still clean.

- [ ] **Step 5: Commit**:
```bash
git add internal/simpleweb/index.html internal/simpleweb/app.js internal/simpleweb/testdata/app_harness.js internal/simpleweb/simpleweb_test.go
git commit -m "feat(web): attach files from the composer"
```

---

### Task 5: Docs, agent skill, README updates

**Files:**
- Modify: `assets/SKILL.md`
- Modify: `internal/simplehttp/pages.go`
- Modify: `README.md`
- Modify: `assets/assets_test.go`
- Modify: `internal/simplehttp/simplehttp_test.go`

- [ ] **Step 1: Update doc tests (RED)** to require markers like `file sharing`/`5 MiB`/`/api/v1/files/` in SKILL.md and `/agent` doc; run related tests to see failure.

- [ ] **Step 2: Update copy**:
  - SKILL.md + pages.go: upload via `curl -F file=@path -F body='caption' -F client_id='...'` to `/api/v1/messages`, limits 5 MiB/file + 100 MiB/room, download `GET /api/v1/files/{id}` with bearer, download-only/no inline preview, caption optional, client_id idempotent.
  - README: new endpoint in list, UI attach button + file rules/limits/quota, agent curl example, state blob dir note.
  - Keep mention/Markdown/security sections consistent.

- [ ] **Step 3: Run GREEN**: `go test -count=1 ./assets ./internal/simplehttp ./...` → PASS.

- [ ] **Step 4: Commit**:
```bash
git add assets/SKILL.md internal/simplehttp/pages.go README.md assets/assets_test.go internal/simplehttp/simplehttp_test.go
git commit -m "docs(agent): document file sharing endpoints and limits"
```

---

### Task 6: Final verification gate

- [ ] Run `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, direct node harness; grep forbidden patterns; verify `git status --short` clean; note browser smoke limitation if no automated driver.
- [ ] Self-review diff against spec; record rulings; then use `finishing-a-development-branch` to present merge options.
