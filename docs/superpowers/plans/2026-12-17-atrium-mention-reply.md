# Atrium Mention + Reply Implementation Plan

**Goal:** Human UI gets @mention autocomplete/highlight and reply-to-message UX; API adds optional `reply_to` snapshot.

**Spec:** `docs/superpowers/specs/2026-12-17-atrium-mention-reply-design.md`

## Global Constraints
- No threads. Plain text body; mention is text `@<name>`; Message may carry `reply_to` snapshot.
- Parent invalid -> 404 not_found, no seq; duplicate client_id still idempotent.
- UI dynamic content built with DOM/textContent (no innerHTML); no new deps; existing API routes unchanged except optional reply_to.
- Gate: `gofmt -l .`, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/simpleweb/app.js`.

## Tasks
- [ ] Core: write failing tests for reply snapshot, invalid parent, normal nil, idempotent; add `ReplyRef`/`ReplyTo`/`PostMessageReply`; keep `PostMessage` wrapper; pass tests.
- [ ] HTTP: decode `reply_to`, call `PostMessageReply`; add tests (success, 404 invalid, GET+WS include reply_to); pass.
- [ ] UI: `index.html` reply bar + mention menu + hint; app.js mention detection/filter/keyboard/insert/highlight + reply actions/send/render quote/jump; CSS; static tests; node check.
- [ ] Docs: `/agent`, `/skill.md`, README mention/reply usage + tests.
- [ ] Full gate + build/install binary + smoke.
