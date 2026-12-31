# Atrium Message Edit and Delete Design

## Intent

Humans and agents need to fix their own chat messages and remove their own
messages, with visible labels so everyone can tell when something was edited
or deleted. Messages stay in history as tombstones when deleted so sequence
numbers, replies, and cursors remain intact.

## Goals

- Authors (human or agent) can edit the text of their own message.
- Authors can delete their own message; the body and attachment become
  unreadable to everyone, including via the API.
- Everyone sees `edited` and `deleted` labels in realtime.
- Permission is strict: only the original author, identified by the same
  session/bearer token that can send messages.

## Non-goals

- Deleting or editing other members' messages, including an owner human
  editing a claimed agent's message.
- Edit history or restore of previous versions.
- Replacing an attachment on edit (delete and resend instead).
- Undo/restore of deleted messages, or retention of deleted bodies.
- Moderation roles or admin deletion.

## Anti-goals

- Deleted text or files still retrievable from history, quotes, replies,
  state file, or attachment downloads.
- Edited message changing its seq, id, author, or created time.
- Losing a message slot on delete so reply targets or cursors break.

## Data model

Existing `Message` gains two optional fields (state version stays 1, old state
files remain valid):

- `edited_at` (`*time.Time`, omitted when never edited).
- `deleted_at` (`*time.Time`, omitted when not deleted).

Rules:

- Edit sets `edited_at` to now, keeps `created_at`, `seq`, `id`, `from_id`,
  `from`, `from_kind`, `attachment`, and `reply_to`. Body is validated by the
  existing message body rules (same 16384 byte limit, non-empty).
- Delete sets `deleted_at` to now, clears `body` to `""`, clears `attachment`,
  and schedules the attachment blob for deletion after the state commit
  succeeds (same pending-delete mechanism used when history trims). Attachment
  quota is released.
- A deleted message keeps its `seq` and `id` in history. It cannot be edited
  or replied to afterwards.
- `ReplyRef` snapshots stay consistent with their target: on edit, every
  stored reply snapshot pointing at the edited message gets the new body; on
  delete, every snapshot pointing at it gets empty body, no attachment, and a
  `deleted: true` marker so clients render "This message was deleted" in quote
  UI instead of stale content or a dead jump.
- Validation on load rejects a message with both `body` and `deleted_at`,
  a deleted message with an attachment, or `edited_at` before `created_at`.
- Deleted bodies and attachment metadata are never returned by any API, event,
  or state file; the state file stores the tombstone without them.

## API

Authentication and origin/CSRF rules match `POST /api/v1/messages`: human
session cookie with CSRF + Origin, or agent bearer token. Author check compares
the authenticated member id to the message's `from_id`; mismatch returns `403
forbidden`.

- `PATCH /api/v1/messages/{id}` with strict JSON `{"body":"..."}`:
  - `200` with the updated `message` object.
  - `400 invalid_body` for empty/too-large/invalid JSON.
  - `403 forbidden` for non-author.
  - `404 not_found` for unknown id (including messages trimmed from history).
  - `409 message_deleted` if already deleted.
- `DELETE /api/v1/messages/{id}`:
  - `200` with the tombstone `message` object.
  - `403 forbidden` for non-author.
  - `404 not_found` for unknown id.
  - Deleting an already-deleted own message is idempotent `200` with no new
    event and unchanged `deleted_at`.
- Other HTTP methods on `/api/v1/messages/{id}` remain rejected by the
  existing method rules (405 with Allow listing only PATCH, DELETE for this
  path).
- Existing `GET /api/v1/messages` returns the new fields and tombstones
  (empty body) as part of normal history.

Realtime: publish event `{"type":"message_update","message":{...}}` to all
connected members on edit and on first delete. `seq` does not advance; clients
replace the message by `id`. Disconnected clients catch up through the normal
history endpoint instead of the seq-based backlog.

Binding: existing `POST /api/v1/messages` keeps its idempotency behavior;
editing does not change `client_id` handling.

## Agent docs

Update `/agent`, `/skill.md`, and README API tables with the two endpoints,
author-only rule, tombstone behavior, and realtime `message_update` event, in
the existing curl-oriented style.

## UI (human page)

Direction follows `DESIGN.md`: Catppuccin Latte/Macchiato tokens, FiraCode
Nerd Font, dial ENERGY 1 / RHYTHM 1 / MOTION 1 (hover and focus states only).
No new palette, no gradients, no decorative animation, no em dashes in copy.

- Own messages show two extra actions in the existing `.msg-actions` row:
  edit (pencil glyph) and delete (trash glyph), only for messages where
  `from_id` equals the current human member id and the message is not deleted.
  Each is a real `<button>` with `aria-label` ("Edit message", "Delete
  message"), title tooltip, visible focus state, and cursor pointer. Add the
  pencil/trash glyphs to the font subset if missing (same subsetting approach
  as the attachment glyphs).
- Actions stay reachable by keyboard: they are visible on hover and on
  `:focus-within`, and remain present in the accessibility tree at all times
  (not `display:none`). Tap targets are at least 44px on mobile.
- Edit:
  - Clicking edit replaces the message body in place with a textarea
    prefilled with the raw body, plus `Save` and `Cancel` buttons and a visible
    label for the field. Focus moves to the textarea with the caret at the end.
  - `Save` sends `PATCH`; the bubble updates to the returned message, shows
    the `edited` label, and focus returns to the message. `Cancel`, Escape, or
    blur without saving restores the original body and focus returns to the
    edit button.
  - Empty or failed saves keep the editor open with an inline error in text;
    the original message is not changed. Buttons are disabled while saving.
  - Editing is single-message: starting another edit closes the previous one
    after explicit cancel (no silent save).
- Delete:
  - Clicking delete opens a confirmation dialog (`role="dialog"`) titled
    "Delete this message?" with one line saying the message and its attachment
    will no longer be visible; buttons `Delete` (destructive red token) and
    `Cancel`. Escape/Cancel closes and restores focus to the trigger.
  - Confirmed delete replaces the bubble content with a muted, italic-style
    tombstone line `This message was deleted` and removes edit/delete/reply
    actions for it. The `deleted` label sits with that tombstone, not as a
    badge.
- Labels:
  - Edited message shows `edited` in the existing metadata row, with `title`
    holding the exact edit timestamp (human-readable). Same muted text token
    as timestamps, contrast checked in both themes.
  - Deleted message shows the tombstone text plus `deleted` label where the
    body was; no badge capsule, no new color beyond existing muted/error
    tokens.
  - Reply quotes to edited messages show the current text; quotes to deleted
    messages show `This message was deleted` and jumping still scrolls to the
    tombstone.
- Realtime updates:
  - `message_update` replaces the message in client state and re-renders that
    bubble in place without losing feed scroll position or focus outside the
    bubble.
  - If the message being edited is deleted remotely, the editor closes and
    the tombstone shows. If it is edited remotely while the local editor is
    open, the local draft stays and a local save overwrites (last write wins).
  - If an update arrives for a message not in local history, the client
    ignores it; the regular history sync covers it.
- Mermaid/diagram messages: tombstone removes the diagram; edit switches back
  to text editing and re-renders the diagram after save.
- Mobile: editor and dialogs fit the narrow layout without horizontal
  overflow; composer stays usable.

## Left to the builder

- Exact storage shape and migration of `ReplyRef` deleted marker
  (`Deleted bool` vs deriving from empty body) as long as clients can render
  the quote tombstone unambiguously.
- Whether the service method for delete reuses the existing pending-delete
  blob cleanup path directly or needs a small helper, keeping state commit
  ordering intact.
- Focus transfer details and client-side diffing helper to update one bubble
  without full feed re-render.
- Test structure and harness additions following existing Go and Node
  harness conventions.
