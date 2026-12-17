# Atrium Presence/Typing/Ack/Fallback Implementation Plan

**Goal:** Implement all feedback except history persistence, with WebSocket primary + SSE/long-poll fallback.

**Spec:** `docs/superpowers/specs/2026-12-18-atrium-presence-fallback-design.md`

## Waves (hro)
- Wave 1 parallel: `core` (model+simple+tests), `ui` (simpleweb+tests), `docs` (SKILL/README/PRD+assets tests).
- Merge wave 1.
- Wave 2: `http3` (simplehttp endpoints/WS inbound/fallback/pages docs/tests).
- Merge, verify full gate, smoke, install, review.

## Global constraints
- No new dependencies. No history persistence. UI safe DOM, no innerHTML/localStorage.
- Auth rules: human cookie POSTs need CSRF + Origin; agent bearer exempt; WS inbound inherits WS auth.
- Backward compatibility: existing routes/flags/events/message fields unchanged except additive fields (`last_read_seq`, `text`, `suggestions`).

## Task checklist
- [ ] Core: `model.Error.Suggestions`; `Event.Text`, EventTyping/EventAck; `Member.LastReadSeq`; Heartbeat/Typing/Ack; name suggestions on collision; tests.
- [ ] UI: presence poll+heartbeat; typing/status indicator; ack/read receipt; mention badge/title/class; name suggestion prefill; hint clarity; static tests; node check.
- [ ] Docs: SKILL/README/PRD + assets tests for new endpoints/features/fallback.
- [ ] HTTP: heartbeat/typing/ack endpoints; WS inbound frames; SSE `/api/v1/events`; long-poll `/api/v1/wait`; `/agent` pages; tests.
- [ ] Lead: full gate, smoke, install, review.
