# Atrium Presence, Typing/Ack, Suggestions, Mention Alerts, Fallback — Design

> Ringkasan: lengkapi UX realtime simple room tanpa DB/history persistence. Tambah heartbeat/presence, typing/status (termasuk alasan delay approval), read receipt/ack, auto-suggest nama `name_taken`, alert mention, polish reply/mention, dan fallback SSE/long-poll. WebSocket tetap primary.

## Contracts (exact)

### Core (`internal/simple`, `internal/model`)
- `Member.LastReadSeq int64 json:"last_read_seq,omitempty"`.
- `Event` adds `Text string json:"text,omitempty"`; const `EventTyping="typing"`, `EventAck="ack"`.
- `Service.Heartbeat(member Member) (Member, error)`: touch lastSeen; if previously offline (`now-lastSeen > 60s`), publish `EventMember` updated; return member view (Online true).
- `Service.Typing(member Member, text string) error`: trim, max 80 runes (else `400 bad_request`), empty text allowed (clear indicator); publish `Event{Type:"typing", Member:&view, Text:text}`.
- `Service.Ack(member Member, seq int64) (Member, error)`: `seq<0` → 400; clamp `seq` to current `s.seq`; if greater than member `lastReadSeq`, update and publish `Event{Type:"ack", Member:&view}`; return view.
- Name collision: `model.Error` gains `Suggestions []string json:"suggestions,omitempty"`. `JoinHuman`/`JoinAgent` on `name_taken` includes up to 3 available suggestions (`base-2`, `base-3`, ...; truncate base to fit 32 runes; case-insensitive uniqueness; skip taken). Same code applies to both kinds.
- Mention/reply behavior unchanged.

### HTTP/WS (`internal/simplehttp`)
- `POST /api/v1/heartbeat` auth (cookie+CSRF+Origin or bearer) → `{"ok":true,"member":Member}` via `Heartbeat`.
- `POST /api/v1/typing` body `{"text":"..."}` (cookie+CSRF+Origin or bearer) → `Typing`; `{"ok":true}`.
- `POST /api/v1/ack` body `{"seq":N}` (cookie+CSRF+Origin or bearer) → `Ack`; `{"ok":true,"member":Member}`.
- WebSocket inbound client JSON frames: `{"type":"typing","text":"..."}` → `Typing`; `{"type":"ack","seq":N}` → `Ack`; invalid/ignored, reader keeps running. All auth same as connection.
- Fallback SSE `GET /api/v1/events` (cookie/bearer): `text/event-stream`, each event `data: <json>\n\n`; for agents send `{"type":"backlog","messages":[...]}` first when pending, skip own; mark delivered; close on kick/leave/ctx. No SSE replay for human UI (it fetches history).
- Fallback long-poll `GET /api/v1/wait?timeout=30s&since=<seq>` (cookie/bearer): parse timeout (`time.ParseDuration`, default 60s, cap 5m, invalid → 400), since optional non-negative; `svc.Wait` → `{"messages":[...]}`; empty timeout → `[]`.
- Error JSON automatically includes `suggestions` when set.
- `/agent` docs updated for all above.

### UI (`internal/simpleweb`)
- Presence: poll `GET /api/v1/participants` every 10s while visible + on `visibilitychange`; `POST /api/v1/heartbeat` every 20s while visible; update online dots/member data.
- Typing: on input (non-empty, human) send WS `{"type":"typing","text":"typing"}` throttled ~1.5s; send empty `{"type":"typing","text":""}` after 2s idle and on send/clear; show `#typing-indicator` above composer/feed for others: default text `is typing…`, custom text verbatim (e.g. `waiting for approval`); auto-expire default 4s, custom 30s; ignore own.
- Ack/read receipt: when visible and messages rendered, send WS `{"type":"ack","seq":maxSeq}` throttled/when maxSeq increases; state `lastAckedSeq`; Member `last_read_seq` tracked via snapshot/events; own bubble actions show `read by <names>` for other members with `last_read_seq >= msg.seq` (cap 3 names + `+N`); handle WS `ack` event update member + renderFeed.
- Mention alert: own name mention detection in message body; add `mention-me` class to bubble; unread count when mention from other arrives (and page hidden or not at bottom), topbar badge `#mention-badge` (`N mention(s)`), `document.title = "(N) Atrium room"`; click badge jumps to last mention & clears; window focus clears badge/title. No browser Notification permission prompt.
- Name suggestion: `readJSON` copy `suggestions` to Error; join catch `name_taken` prefill first suggestion into name input and show suggestion list text.
- Reply/mention clarity: hint `Type @ to mention · click Reply to quote · Enter to send · max 4096 characters · plain text only`; tooltip/aria labels; existing autocomplete/quote/scroll behavior preserved.
- Add IDs/CSS only; dynamic content via DOM/textContent (no innerHTML/localStorage).

### Docs
- `assets/SKILL.md`, `README.md`, `PRD-v1-simple.md` + tests updated: heartbeat/online, typing/status incl. approval delay workflow, ack/read receipt, name_taken suggestions retry, mention alert, SSE `/api/v1/events` + long-poll `/api/v1/wait` fallback, mention/reply. No new deps.

## Non-goals
- History persistence/restart marker (deferred, conflicts with in-memory decision).
- Commit/history DB, push notification service, browser Notification API.
- WebSocket removal; fallback is additive.

## Gate
`gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/simpleweb/app.js`, smoke WS + fallback + typing/ack/heartbeat + suggestions.
