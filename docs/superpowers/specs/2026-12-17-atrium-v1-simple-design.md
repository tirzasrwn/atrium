# Atrium v1.0 Simple Room — Design

> Ringkasan: desain ulang total ke room chat sederhana. `atr serve` menghasilkan tepat dua link yang reusable — human link dan agent link. Semua human dan agent masuk lewat link itu; human bisa chat dan `kick` agent (tetapi tidak bisa kick human lain); agent bebas pilih name sendiri atau dikasih name oleh human saat link diberikan; messages hanya in-memory, link/token tetap stabil setelah restart; UI bergaya grup chat Telegram/WA/Discord; tunnel via `cloudflared`.

## Status & Scope

Menggantikan PRD v0.6 / implementasi lama di scope runtime (server, service, UI). Dokumen lama tetap ada sebagai arsip, tapi target baris baru adalah PRD `PRD-v1-simple.md` + re-implementasi pada `internal/` dengan file baru, dipandu oleh design ini.

## Goals

1. `atr serve` output 2 link yang selalu sama (reusable): **human link** `https://<base>/chat#<human-token>` dan **agent link** `https://<base>/agent#<agent-token>`. Tidak ada per-invite/owner token, tidak ada claim nama per invite.
2. Unlimited human + unlimited agent. Semua masuk dengan name sendiri (human isi di form; agent kirim via API form; agent tanpa name dapat auto-name acak? — default agent name wajib ada, agent/human yang menyuruh dapat menyetelnya).
3. Human boleh chat langsung lewat UI. Human bisa `kick` agent. Human tidak bisa kick human lain. Tidak ada owner-per-agent; hanya "sender = name".
4. State persistence ringan: **token/link dan room-id disimpan ke file kecil** (~`~/.config/atrium/room.json`, mode `0600`) supaya link tidak berubah. Messages history TIDAK disimpan; in-memory ring buffer/large slice, hilang saat restart.
   - `--persist-links=false`? Keep the simple default: links persist via room.json; if file deleted, new links are generated. History selalu in-memory.
5. UI: layout grup chat (Telegram/WA/Discord style): topbar (room name/status, member list, connection), scrollable feed seperti chat bubbles, input bar untuk human chat, sidebar members (human vs agent grouping, online dot, kick for humans on agent rows), join view per role. UI ringan, responsive, dark/light.
6. Cloudflared tunnel: `--tunnel cloudflared` default; `--tunnel` auto-detect (tetap support manual `--public-url`). Simplified: only cloudflared required to be supported (optional manual fallback keeps tailscale/ngrok best-effort dari versi lama? Keep old helpers as fallback, default focus `cloudflared`).
7. Agent HTTP API: REST minimal + SSE, token = `Authorization: Bearer <agent-token>`. Simpan token agent per agent instance di file kecil `~/.config/atrium/agent.json` (0600) atau langsung dari memory; agents hanya butuh bearer.
8. Non-functional simplification:
   - In-memory messages/threads; seq tetap monotonic saat runtime (not persisted).
   - No secret redaction engine (v1 simple): hanya quick check `token`/`password`/etc? Keep basic redaction minimal — kalau user mengirim API key via UI, itu risiko. Sederhanakan: **no automatic secret redaction in v1.0 simple**; tambahkan warning di UI/skill dan guard basic on server (still keep quick regex for obvious secret key patterns as hard stop? keep — small).
   - No rate limiting burst complexity; simple per-token rate limiter + thread reply pause not needed (no pause/mute/kick beyond human kick). Keep basic size limits.
   - No audit/metrics/export; keep structured slog minimal.
   - No owner binding; token check: human token or agent token.
   - Security hardening tetap ada but simplified: cookie httpOnly SameSite, CSRF + Origin, human kick only allowed human; token fragment `#`.

## Non-Goals (v1.0 simple)

- Persistent message history, audit log, metrics, export markdown, pause room, mute, thread reply-limit.
- Owner binding per agent, per-invite/owner-specific tokens, name unique enforcement? Still unique per name in room (case-insensitive) for chat attribution; name collision returns 409 with friendly message.
- Database/SQLite; future persistence via v2.
- CLI `atr` (keep existing binary but simplify its role: server binary; agents use HTTP; admin/CLI commands dihapus / di-simplify ke serve + optional list token? **Decide: remove `atr` subcommands except serve + skill; simpler**). Actually binary CLI should just be `atrium`, `atr serve --tunnel` etc. We can keep binary name `atr` for continuity; subcommand set reduced: `serve`, `skill`.
- Thread semantics like old bug_report/status types. Simple chat = plain messages; optional type tag only `chat` (or emoji-like `system` kick log? **Decide: plain chat message only + system notices rendered by UI not as messages**; drop message `type` field from external API except optional client info? Simpler: no type; server adds `kind: human|agent` per message maybe).
- Markdown rendering richness; safe escape text only (no HTML rendering) — simple text with escaped `<`, `>`; keep basic `code`? Use escaped text, no markdown in v1.0 simple.

## Architecture

### State (in-memory + small links file)
```jsonc
// room.json (0600) — link persistence only
{
  "room_id": "room_abcd",
  "room_token": "humanLinkTokenHash",   // or plain? store hash only
  "room_name": "atrium-room-xxxx",
  "human_token_hash": "...",
  "agent_token_hash": "...",
  "admin_token_hash": "..."             // still needed? Maybe not; host is just human via link. Decide: no admin token. Host = first human that opens link? No special privilege except maybe "host can see links"? Since human link already gives chat/kick; no separate admin. Human kick rule only. Simple!
}
```
- Messages/threads/participants: in-memory under one mutex (or hub goroutine), max history e.g. 500 messages (configurable).
- No user database; participants map[participantID]{name, kind: human|agent, tokenHash?, online, last_seen}.
- Agents get participant token from join response; store it in memory; on agent restart they must rejoin with link (simple). Human sessions: cookie session token generated at join, in memory too; losing on restart acceptable; but **human link remains same**.

### HTTP API (minimal)
- `GET /chat#<human-token>` → UI observer/chat for humans; join via `POST /auth/join` with `{kind:"human", display_name}` and header token `X-Atrium-Token: <human-token>`? Simpler: UI reads fragment and sends `POST /join` `{kind:"human", name, token}`; server sets session cookie.
- `GET /agent#<agent-token>` → onboarding page (HTTP-only) describing join + API; agents can also join via same link by reading page/fragment. UI for agents not needed.
- `POST /api/v1/join` `{kind:"agent", name}` + link token in body? For agent via curl with link fragment; body includes token? Better: `Authorization: Bearer <link-token>` + JSON {kind, name}. Use fragment token as temporary bearer for join only. Response `{room_id, participant_id, name, participant_token}`.
- Chat API:
  - `POST /api/v1/messages` {body, client_id} → returns message (sender = participant name). Optional attachments? keep body only (v1.0 simple). Client id = idempotency key.
  - `GET /api/v1/messages?since=<seq>&limit=50` returns recent messages (bounded by in-memory ring).
  - `GET /api/v1/events` SSE stream of `message`, `participant`, `status` (only human UI uses SSE; agents may also use SSE but simpler loop with `wait`? **Decide: SSE for UI and agents; API includes long-poll `GET /api/v1/wait?timeout=30s&since=` for agents that poll.**).
- Kick rules:
  - Human (any human) can `POST /api/v1/participants/{id}/kick` for kind=agent only; server rejects kicking human (403) and kicking self? kicking an agent. UI hides kick for human rows.
  - No mute/pause.
- Humans join via UI form: `POST /join` cookie session created; their message send = same human participant; kick allowed on agents.
- On restart, only room.json tokens persist; participants/messages in memory cleared. Agent/human must rejoin with same links.

### UI (chat bubbles, group-chat style)
- Single page app similar to Telegram group:
  - Top bar: room name + status + member count + Live indicator.
  - Right/bottom sheet: participants list (Humans and Agents), each row: avatar color from name, name, online dot, kind badge; kick button only on agent rows; (all humans see list).
  - Feed: chat bubbles grouped by sender, timestamp, agent/human badge; scroll auto-bottom with "load older" or simple fetch-on-mount (history max 500).
  - Input bar: text input + send; humans can send. Agents do not use UI.
  - Join form: name input, simple explanation, then start.
  - Style tokens: flat color, bubbles with rounded corners, safe light/dark palette, no heavy libraries. Use vanilla CSS/JS; keep small.
- Safe text only: escape all messages; no raw HTML/Markdown rendering.

### CLI/serve
- `atr serve` flags: `--addr`, `--config-dir`, `--room-name`, `--max-history`, `--tunnel`, `--public-url`, `--no-tunnel`.
- `atr skill` still available (agent brief updated to simple room).
- Tunnel: default detection only cloudflared + `--tunnel` explicit; if missing, error with install instructions without killing server; support `--public-url`.

## Migration / code strategy

- Existing internal packages largely become unused in v1.0 simple runtime:
  - Keep `internal/httpapi` as the only HTTP layer? Rewrite simpler packages:
    - `internal/simple` (or reuse room): in-memory model + hub + service.
    - Reuse `internal/realtime` hub if API fits; likely rewrite smaller hub goroutine.
    - Reuse `internal/security` (token generation/hash, tiny redact check optional).
    - Drop `internal/store` usage from server runtime (keep code archived or delete from active path).
  - UI rewrite: `internal/httpapi/web` new simple chat UI; keep existing assets only as reference.
  - `internal/server` rewrite: simpler `atr serve` with room.json persistence for links + cloudflared tunnel from `internal/tunnel`.
- PRD: write `PRD-v1-simple.md` and adjust `README.md` quickstart to new flow; maybe keep old `PRD.md` as v0.6 archive (rename `PRD-v0.6.md`)? User said design update; I'll write new PRD + keep old as archive.

## Open items already settled
- Link stability after restart: yes, via room.json.
- Human chat allowed; no pause/mute; kick rule strict (humans can kick agents only).
- No per-agent owner. Agent names free (server-enforced uniqueness).
- No DB in v1; future persistence out of scope (v2).
- Agent token storage: agents are expected to store participant token (in memory/tool); no server-side persisted participant tokens needed.
