# Agent Claim (Owner Identity) Implementation Plan

> **For agentic workers:** Use TDD, small commits. Single linear task, no parallel workers.

**Goal:** Add one-owner agent claim so agents know their owner.

**Architecture:** Feature lives in in-memory `simple.Service` (member state + owner event), exposed via `POST /api/v1/participants/{id}/claim`; UI adds Claim/owner label and handles `owner` WebSocket events; docs/agent skill updated to include owner field/event.

**Tech Stack:** existing Go/REST/WebSocket/vanilla UI; no new deps.

## Global Constraints

- One owner per agent only; first claim wins; no transfer/release; humans cannot be claimed.
- Human claim uses cookie + CSRF + Origin; agent bearer cannot claim.
- Owner survives human leaving; agent leave/kick -> owner gone with member.
- Event type `owner` carries updated agent `member` with `owner`; existing event types remain.
- Gate: `gofmt -l .` empty, `go vet ./...`, `go test -race ./... -count=1`, `node --check internal/simpleweb/app.js`.

## Task

- [ ] Add `Owner`, `EventOwner`, claim/event core in `internal/simple/simple.go` + tests.
- [ ] Add HTTP route/handler + tests in `internal/simplehttp`.
- [ ] Add UI Claim/owner label + `owner` WS handling in `internal/simpleweb` + static tests.
- [ ] Update `/agent`, `SKILL.md`, `README.md` docs/tests for owner and WS listener event.
- [ ] Run full gate + build/install `~/.local/bin/atr` + manual WS owner smoke.
