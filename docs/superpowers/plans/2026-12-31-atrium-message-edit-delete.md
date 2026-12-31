# Atrium Message Edit and Delete Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let human and agent authors edit or delete their own messages, with `edited`/`deleted` labels, scrubbed deleted content, realtime `message_update` events, and inline edit/delete UI.

**Architecture:** `simple.Message` gains `edited_at`/`deleted_at`; `simple.Service` adds author-checked `EditMessage`/`DeleteMessage` that scrub reply snapshots and schedule attachment blob deletion. HTTP adds `PATCH`/`DELETE /api/v1/messages/{id}`; WebSocket/SSE already forward generic `Event` frames. The human UI renders inline edit, delete confirmation dialog, tombstone, and in-place updates.

**Tech Stack:** Go stdlib, existing `internal/simple`, `internal/simplehttp`, `internal/simpleweb`, Node behavior harness.

**Spec:** `docs/superpowers/specs/2026-12-31-atrium-message-edit-delete-design.md`

## Global Constraints

- Author-only: authenticated member id must equal message `from_id`; non-author `403 forbidden`.
- Edit validates body with existing message rules (trimmed, non-empty, max 16384 bytes); keeps id/seq/author/created_at.
- Delete leaves a tombstone in history with same id/seq, empty body, no attachment, `deleted_at`; blob deletion happens after state commit.
- Delete scrubs matching reply snapshots (`body=""`, attachment nil, `Deleted=true`); edit updates matching reply snapshot bodies.
- Error codes: `message_deleted` (409), existing `forbidden`/`not_found`/`bad_request`; unknown id `404 not_found`.
- Realtime event: `{"type":"message_update","message":{...}}`; `seq` does not advance; second delete is idempotent with no new event.
- UI copy uses no em dashes; dial ENERGY 1 / RHYTHM 1 / MOTION 1; existing Catppuccin tokens only.

## Review Focus

- A deleted message's body or attachment must not leak through history, reply quotes, state file, or file download (test in Task 1 and Task 2).
- Editing or deleting another author's message must fail even when the actor is the human who claimed that agent (test in Task 1 and Task 3).
- Reply quotes must stop showing stale text after the target is edited or deleted (test in Task 1).
- A remote update arriving while editing must not crash or corrupt the editor; remote delete closes the editor and shows the tombstone (test in Task 5).
- Editing/deleting a message with a Mermaid diagram or attachment must re-render/remove correctly and return focus to a usable control (test in Task 5).

---

### Task 1: Message fields, validation, and service methods

**Files:**
- Modify: `internal/simple/simple.go` (`Message`, `ReplyRef`, event constants, new methods), `internal/simple/state.go` (`validateMessage`, `copyMessage`)
- Modify: `internal/model/errors.go` (`CodeMessageDeleted = "message_deleted"`, status 409)
- Test: `internal/simple/edit_test.go` / `state_test.go`

**Interfaces:**
- Consumes: existing `PostMessageReply`, `replySnapshotLocked`, `trimHistoryLocked`, `pendingDeletes`, `flushState`, `publishLocked`.
- Produces:
  - `Message.EditedAt *time.Time \`json:"edited_at,omitempty"\``, `Message.DeletedAt *time.Time \`json:"deleted_at,omitempty"\``, `ReplyRef.Deleted bool \`json:"deleted,omitempty"\``.
  - `EventMessageUpdate = "message_update"`.
  - `func (s *Service) EditMessage(actor Member, id, body string) (Message, error)`
  - `func (s *Service) DeleteMessage(actor Member, id string) (Message, error)`

- [ ] **Step 1: Write failing tests**: `TestEditMessageUpdatesBodyAndEditedAt` (author human/agent can edit; seq/id/created_at/from unchanged; edited_at set; old body gone from `ListMessages` and state snapshot); `TestEditMessageRejectsNonAuthorDeletedUnknownEmpty` (other member incl. claimed owner -> `forbidden`; deleted -> `message_deleted`; unknown -> `not_found`; empty/too large -> `bad_request`); `TestEditMessageUpdatesReplySnapshots` (reply quote body updated, attachment kept); `TestDeleteMessageTombstoneAndScrubs` (body cleared, attachment nil, deleted_at set, blob pending delete and removed after flush, reply snapshot body empty/Deleted true/attachment nil, quota accepts new file after delete); `TestDeleteMessageIdempotentNonAuthorUnknown` (second own delete returns same deleted_at, no second event; non-author forbidden; unknown not_found); `TestEditDeletePersistRoundTrip` (reload state validates new fields; invalid deleted-with-body/attachment/edited-before-created rejected by `validateMessage`); `TestPostReplyToDeletedRejected` (replying to deleted -> `not_found` or `bad_request` per existing reply rule; choose `not_found`).
- [ ] **Step 2: Run** `go test ./internal/simple -run 'TestEdit|TestDelete|TestPostReplyToDeleted'` — expect FAIL.
- [ ] **Step 3: Implement model + validation**: add fields; `validateMessage` reject deleted messages with non-empty body or attachment, `edited_at` before `created_at`, `deleted_at` before `created_at`; `copyMessage` copies new pointer fields and ReplyRef.Deleted; update any `Message` literal copies as needed.
- [ ] **Step 4: Implement `EditMessage`**: trim/validate body (same error text as `PostMessageReply`); under `s.mu` check closed, actor member exists, find history message by id (scan `s.history`), author check (`m.FromID != actor.ID` -> `forbidden`), deleted check; set body, `EditedAt = s.now()`, update every history message `ReplyTo` whose `ID == id` (body only), publish `Event{Type: EventMessageUpdate, Message: &copy}`, mark dirty, flush outside lock. Return copy.
- [ ] **Step 5: Implement `DeleteMessage`**: same lookup/author/closed checks; if already deleted return current copy with no event/no dirty; set `DeletedAt = s.now()`, clear `Body`, if `Attachment != nil` append ID to `pendingDeletes` and nil attachment; scrub every `ReplyRef` referencing id (`Body=""`, `Attachment=nil`, `Deleted=true`); publish `message_update`; mark dirty; flush outside lock so blob deletion runs. `replySnapshotLocked` rejects target with `DeletedAt != nil` with `not_found`.
- [ ] **Step 6: Run** `go test ./internal/simple` — expect PASS.
- [ ] **Step 7: Commit** `feat(simple): add edit and delete message methods`.

### Task 2: State persistence and file deletion path

**Files:**
- Modify: `internal/simple/files.go` (reply snapshot behavior, quota as needed), `internal/simple/state.go` (validation/load)
- Test: `internal/simple/files_test.go` or `edit_test.go`

**Interfaces:**
- Consumes: Task 1 methods.
- Produces: verified tombstone persistence and blob cleanup.

- [ ] **Step 1: Write failing tests**: `TestDeletedAttachmentBlobUnreadable` (`OpenAttachment` after delete returns not_found; file removed only after successful state commit, retained if `writeStateFileFunc` fails then removed on next successful flush); `TestDeletedMessageRoundTripHasNoBodyOrBlob` (write state, read JSON, assert deleted body string and attachment id absent); `TestQuotaReleasedAfterDelete` (delete 5 MiB attachment then upload another succeeds).
- [ ] **Step 2: Run** targeted tests — expect FAIL if gaps remain.
- [ ] **Step 3: Fix** `OpenAttachment`/quota/pendingDeletes ordering if tests expose gaps (no new API).
- [ ] **Step 4: Run** `go test ./internal/simple` — expect PASS.
- [ ] **Step 5: Commit** `test(simple): cover deleted attachment cleanup` (or fold fixes into Task 1 commit if no code change).

### Task 3: HTTP `PATCH`/`DELETE /api/v1/messages/{id}`

**Files:**
- Create: `internal/simplehttp/edit.go`
- Modify: `internal/simplehttp/server.go` (routes)
- Test: `internal/simplehttp/edit_test.go`, `internal/simplehttp/methods_test.go`

**Interfaces:**
- Consumes: `authenticate`, `checkUIWrite`, `decodeJSON`, `limits.allowErr`, `s.svc.EditMessage/DeleteMessage`.
- Produces: routes `PATCH /api/v1/messages/{id}`, `DELETE /api/v1/messages/{id}`.

- [ ] **Step 1: Write failing tests**: human cookie edit own text returns 200 updated message with `edited_at` and history updated; agent bearer edit own works; human edit agent message -> 403; missing CSRF/Origin -> existing errors; invalid body 400; deleted 409 `message_deleted`; unknown 404; DELETE returns tombstone 200 and second delete idempotent 200; GET/PUT `/api/v1/messages/{id}` -> 405 with Allow `PATCH, DELETE`; WS subscriber gets `message_update` frame for edit and delete.
- [ ] **Step 2: Run** `go test ./internal/simplehttp -run 'Edit|Delete'` — expect FAIL.
- [ ] **Step 3: Implement `edit.go`**: `type editMessageRequest struct { Body string \`json:"body"\` }`; `handleEditMessage` and `handleDeleteMessage` with auth -> `checkUIWrite` -> `limits.allowErr("message", q.member.ID)` -> `r.PathValue("id")` -> service call -> `writeJSON(w, 200, msg)`. Register routes before catch-all; ensure `handleNotFound` method matching lists both methods for that path.
- [ ] **Step 4: Update** `methods_test.go` expectations for `/api/v1/messages/{id}` methods/Allow.
- [ ] **Step 5: Run** `go test ./internal/simplehttp` — expect PASS.
- [ ] **Step 6: Commit** `feat(http): add edit and delete message endpoints`.

### Task 4: Agent docs and README

**Files:**
- Modify: `internal/simplehttp/pages.go` (`/agent` markdown + `/skill.md` content strings), `assets/SKILL.md`, `README.md`
- Test: `internal/simplehttp/pages_test.go` (existing assertions/update)

**Interfaces:**
- Consumes: Task 3 endpoints and event.
- Produces: agent-facing docs with curl examples.

- [ ] **Step 1:** Add to `/agent` and `assets/SKILL.md`: `PATCH /api/v1/messages/<id>` body `{"body":"..."}` example with bearer; `DELETE /api/v1/messages/<id>`; author-only rule; tombstones show empty body and cannot be edited/replied; realtime `message_update` event replaces message by id.
- [ ] **Step 2:** Update README API table and WebSocket event list.
- [ ] **Step 3: Run** `go test ./internal/simplehttp -run Page` / `go test ./internal/simplehttp` — expect PASS; update `pages_test.go` expectations if exact text asserted.
- [ ] **Step 4: Commit** `docs: document message edit and delete`.

### Task 5: Human UI edit/delete, labels, realtime updates

**Files:**
- Modify: `internal/simpleweb/index.html` (delete confirm dialog), `internal/simpleweb/app.js`, `internal/simpleweb/app.css`
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes: `PATCH/DELETE /api/v1/messages/{id}`, `edited_at`/`deleted_at`/`reply_to.deleted` fields, `message_update` event.
- Produces: `state.editingId`, `state.confirmDelete`, helper `upsertMessage(m)`/`replaceMessage(m)`, labels, actions.

- [ ] **Step 1: Add failing Node harness tests**: own human message shows Edit/Delete buttons with aria-labels; other/agent message does not; click Edit shows labelled textarea prefilled + Save/Cancel, Escape/Cancel restores focus to edit button; Save PATCHes with CSRF, renders `edited` label with title timestamp, returns focus; failed save keeps editor open with inline error; click Delete opens dialog; Cancel/Escape closes; confirm DELETE replaces body with `This message was deleted` + `deleted` label and removes actions; reply quote to deleted shows tombstone text and jump still works; incoming `message_update` edit updates bubble in place without scroll jump; incoming delete while editing closes editor and shows tombstone; editing message with Mermaid re-renders after save; deleted message has no attachment card.
- [ ] **Step 2: Run** `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` — expect FAIL.
- [ ] **Step 3: Implement markup/CSS**: add `#delete-modal` dialog (`role="dialog" aria-modal="true"`, title "Delete this message?", one-line consequence text, destructive `Delete` + `Cancel`, Escape closes, focus trap/restore); add `.msg-actions` edit/delete buttons styling (visible on hover/focus-within, remain in accessibility tree, min 44px mobile target); `.msg-edited`, `.msg-deleted` muted text styles using existing tokens; `.edit-form` textarea/buttons responsive; add pencil/trash glyphs to font subset if missing (check `fc-query`, subset same way as attachment glyphs; document command in commit message/README).
- [ ] **Step 4: Implement JS**: `isOwnMessage(m)` = `m && state.member && m.from_id === state.member.id`; `messageBubble` render tombstone when `m.deleted_at`, else body/attachment plus `edited` label when `m.edited_at`; add edit/delete buttons in `.msg-actions`; edit form with `state.editingId`, textarea `.edit-input`, Save/Cancel handlers calling `api(API.messages + "/" + encodeURIComponent(m.id), {method:"PATCH", headers:..., body: JSON.stringify({body})})`; delete modal state + confirm calling DELETE; helper `applyMessageUpdate(m)` updates `state.messages`/`state.items` preserving order, cancels edit if deleted, re-renders feed preserving scroll/focus; handle `message_update` event; `replySnippet`/quote render `This message was deleted` when `rep.deleted`; teardown resets editing/confirm state. No em dashes in copy.
- [ ] **Step 5: Run** Node harness and `go test ./internal/simpleweb` — expect PASS.
- [ ] **Step 6: Commit** `feat(web): add message edit, delete, and labels`.

### Task 6: Final verification

**Files:** none new.

- [ ] **Step 1:** Run full gate from repo root:
  - `gofmt -l .` (empty)
  - `go vet ./...` (exit 0)
  - `go test -race -count=1 ./...` (all pass)
  - `node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js` (all pass)
- [ ] **Step 2: Commit** any test/gofmt fixups.
