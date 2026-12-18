# Atrium /tmp State Persistence Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Persist Atrium runtime chat state to `/tmp/atrium/<room-id>.json` and reload it on `atr serve` restart.

**Architecture:** `internal/simple.Service` gains optional `Config.StatePath`; `New` restores a versioned JSON snapshot; mutation methods atomically save it. `simpleserve` wires `--state-dir` (default `/tmp/atrium`, empty disables). Docs describe `/tmp` lifecycle.

**Spec:** `docs/superpowers/specs/2026-12-18-atrium-state-tmp-design.md`

## Global Constraints

- File mode 0600, directory 0700, atomic temp+rename, reject symlink; no new Go deps.
- Preserve existing room/link behavior; `room.json` unchanged.
- Missing state file starts fresh; corrupt/mismatched room ID returns a startup error.
- Do not persist typing state; rebuild names/tokens/idempotency from snapshot.

## Task 1: Core snapshot persistence (`internal/simple`)

**Files:** Create `internal/simple/state.go`; modify `internal/simple/simple.go`; test `internal/simple/state_test.go`.

- [ ] Write failing tests: restart restores history/seq/member/token/owner/last_read_seq/idempotency; leave/kick persisted; file/dir perms 0600/0700; missing file fresh; corrupt/wrong room error.
- [ ] Implement snapshot structs, `loadStateLocked`, `saveLocked`, hooks in join/post/kick/leave/claim/ack/Close; trim/validate on load; rebuild maps/idempotency.
- [ ] Run `go test ./internal/simple/... -race -count=1`; commit.

## Task 2: Wire `simpleserve` + docs

**Files:** Modify `internal/simpleserve/server.go`; tests `internal/simpleserve/server_test.go`; docs `README.md`, `PRD-v1-simple.md`, `assets/SKILL.md`, `internal/simplehttp/pages.go`, `assets/assets_test.go`, `internal/simplehttp/simplehttp_test.go`, `DESIGN.md`.

- [ ] Add `--state-dir` flag default `/tmp/atrium`; set `StatePath` (empty disables); update startup message; test path helper/default.
- [ ] Update docs/agent contract: state persisted in `/tmp/atrium/<room-id>.json`; survives `atr serve` restart; cleared on reboot/`/tmp` cleanup; `--state-dir ""` ephemeral.
- [ ] Run full gate + browser smoke (restart server and verify history/member/theme still there); commit.
