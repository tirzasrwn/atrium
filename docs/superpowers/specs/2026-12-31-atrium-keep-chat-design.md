# Atrium Keep Chat Design

## Intent

A chat that runs `atr serve` keeps its runtime state under `/tmp/atrium` and
loses it on reboot or `/tmp` cleanup. The human wants to keep several named
chats permanently, pick one later, and continue the same conversation with the
same history, members, links, and attachments.

The action is called **Keep**. Pressing it keeps the chat that already exists
and every message that comes after it, with no second click. Turning it off
returns the chat to ephemeral storage.

## Goals

- One action from ephemeral to permanently kept, covering all existing state
  and all future messages and attachments automatically.
- Multiple kept chats can coexist and be listed from the CLI.
- Opening a kept chat restores history, members, tokens, claims, read cursors,
  `csrf_secret`, links, and attachment files exactly.
- Unkeep returns the running chat to ephemeral storage and removes the
  permanent copy, with an explicit confirmation first.
- One canonical storage location per chat at any time; no divergence between
  `/tmp` and the permanent copy.

## Non-goals

- Versioned snapshots or undo of Keep/Unkeep.
- Sync or export to external services.
- Changing how named rooms are created (`--room-name`) or the 14-day GC rule
  for random rooms that were never kept.
- Keeping from an agent token; only humans control persistence.

## Anti-goals

- Two live copies of one chat that can drift apart.
- Silent data loss on Unkeep.
- Keeping that requires repeating after every message.

## Terminology

- **Ephemeral**: current behavior, state at `<state-dir>/<room-id>.json` and
  blobs at `<state-dir>/<room-id>-files/` (default `/tmp/atrium`).
- **Kept**: permanent chat directory under the data dir.
- **Unkeep**: return a kept chat to ephemeral storage and delete the permanent
  copy after confirmation.

## Approaches considered

1. **Move named-room state out of `/tmp`** (automatic permanence for every
   named room). Small, but only one behavior per room name and no explicit
   choice or list of kept chats.
2. **Manual checkpoint snapshots** (Save copies a frozen snapshot; live chat
   keeps running). Supports old versions, but the human must click Save again
   after every new conversation and risks stale snapshots.
3. **Keep toggle with automatic persistence** (chosen). Keep moves the chat
   from ephemeral storage to a permanent directory and the server writes every
   later change there; Unkeep reverts and deletes the permanent copy.

## Storage

Root: `${XDG_DATA_HOME:-$HOME/.local/share}/atrium/chats/<slug>/`.

`<slug>` rules: 1 to 48 lowercase ASCII letters, digits, or hyphens; starts
and ends with a letter or digit. Duplicate slug is rejected.

Each kept chat directory contains:

```text
room.json              room link tokens and room id/name (same format as
                       <config-dir>/rooms/<room-id>.json)
state.json             runtime state snapshot (existing persistedState format)
<room-id>-files/       attachment blobs
```

Directory permissions `0700`, files `0600` (matching existing state files).
The single-writer lock stays `<config-dir>/rooms/<room-id>.lock` so two
processes can never run the same room, kept or ephemeral.

## Behavior

| Action | Result |
|---|---|
| Keep on ephemeral chat | Validate slug; snapshot current state and blobs plus the room link file into `chats/<slug>/`; switch the running service to state path `chats/<slug>/state.json`; remove the ephemeral state file, blob dir, and room link file from their old locations; all later messages/attachments persist in the chat directory automatically |
| Keep on already kept chat | Rejected (already kept) |
| Unkeep | Requires confirmation; switch the running service back to the ephemeral state path under `--state-dir`; move `room.json` back to `<config-dir>/rooms/<room-id>.json`; write a fresh ephemeral state; delete the kept chat directory; chat keeps running in memory and persists to `/tmp` if non-empty |
| Unkeep with `--state-dir ""` | Allowed; chat returns to the existing in-memory/no-persistence mode and the kept directory is deleted |
| `atr serve --chat <slug>` | Loads `room.json`, `state.json`, and blobs from `chats/<slug>/`; refuses if the chat directory is missing or malformed; same links and room identity resume |
| `atr chats` | Lists kept chats from disk: slug, message count, last state write time; empty message when none |

`--chat` and `--room-name` are mutually exclusive (exit 2 with a clear error).
Kept chats are never auto-deleted by GC. A kept chat never has an ephemeral
copy left behind after a successful Keep, and an ephemeral chat never has a
kept directory after a successful Unkeep.

### Failure safety

Keep and Unkeep write new state atomically (temp file + fsync + rename) before
switching the service's active path, and delete old copies only after the new
location is committed. On failure the request returns an error and the chat
stays on its previous storage location with previous kept state intact. A
crash between commit and cleanup leaves the new location authoritative; on
startup `--chat` uses the kept directory, and the CLI `atr keep`-free UI path
shows the kept status from the running room. Old orphan artifacts follow the
existing GC rules.

## HTTP API and realtime

- `POST /api/v1/keep` with strict JSON `{"name":"<slug>"}`; human session +
  CSRF + Origin required; agent bearer token gets `403 forbidden`. Responses:
  `200 {"kept_as":"<slug>"}`; `400 invalid_name`; `409 name_taken` or
  `409 already_kept`.
- `DELETE /api/v1/keep` with human session + CSRF + Origin; agent token gets
  `403 forbidden`; `200` on success, `409 not_kept` if ephemeral.
- Room session/auth payload includes `kept_as` (string, omitted when
  ephemeral) so a page reload knows the status.
- Realtime event `keep`: `{"type":"keep","kept_as":"<slug>"}` on Keep and
  `{"type":"keep","kept_as":""}` on Unkeep, broadcast to all members so every
  open UI updates its header.
- Startup output for `--chat <slug>` prints the chat directory instead of the
  `/tmp` state file, and keeps printing the same local/public URLs and links.

## UI (human page)

Direction follows `DESIGN.md`: Catppuccin Latte/Macchiato tokens, FiraCode
Nerd Font, dial ENERGY 1 / RHYTHM 1 / MOTION 1 (hover and focus states only).
No new colors, no new visual motif, no decorative animation.

- A single control in the room header, next to the existing room identity:
  a pin icon with text label `Keep` when ephemeral, `Kept` when kept. Icon is
  a decorative glyph with `aria-hidden="true"`; the button has an accessible
  name that states the current status and action. Minimum 44px tap target on
  mobile; text label may collapse to the icon only on narrow widths while
  keeping the accessible name. Hover, active, focus-visible, and disabled
  states use existing tokens.
- Click `Keep`: opens a small modal dialog (`role="dialog"`, labelled title
  "Keep this chat", visible name label, text input with slug hint, `Keep`
  submit and `Cancel`). Escape and Cancel close it and return focus to the
  trigger. Inline validation shows an error for invalid or duplicate names;
  server errors stay in the dialog as text (not color alone). On success the
  dialog closes, the header shows `Kept`, and the kept slug is visible (title
  tooltip or short text) so the human knows which chat this is.
- Click `Kept`: opens a confirmation dialog "Stop keeping this chat?" with one
  plain line that the permanent copy will be deleted and the chat will only
  live in `/tmp` again; buttons `Unkeep` (destructive styling from existing
  red token) and `Cancel`. Confirmation is required; no click-outside
  accidental execution.
- When another member toggles Keep/Unkeep, the header updates in place from
  the realtime event, keeping focus where it was.
- Kept status uses existing tokens only; contrast checked for both themes.

## CLI

- `atr serve --chat <slug>`: open a kept chat.
- `atr chats`: list kept chats (slug, message count, last saved time), one per
  line; print a short empty message when there are none.
- No `atr keep` command in this scope: keeping requires the running server, so
  it is done from the UI or `POST /api/v1/keep`.

## Left to the builder

- Exact package boundaries for moving state paths inside `internal/simple`
  (state path and blob dir switch under `persistMu`/`s.mu`) and the atomic
  commit ordering between `room.json`, `state.json`, and blob moves.
- How `atr chats` reads metadata safely without taking the room lock (read-only
  parse is acceptable; malformed directories are skipped with a warning).
- Whether a kept chat's UI room label shows the original room name, the kept
  slug, or both, as long as the kept slug is discoverable via tooltip/label.
- Test structure and helpers, following existing test conventions.
