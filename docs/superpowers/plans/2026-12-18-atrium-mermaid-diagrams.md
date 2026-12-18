# Atrium Mermaid Diagrams Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Render fenced `mermaid` blocks in Atrium chat messages as theme-aware inline diagrams in the human Web UI, with fullscreen zoom/source modal and safe fallback, using an embedded client-side Mermaid asset.

**Architecture:** Server embeds a pinned Mermaid IIFE bundle (`app-mermaid.js`) and serves it at `/app-mermaid.js`; message bodies remain plain text (limit raised to 16384 bytes). The Web UI parses fenced mermaid blocks, lazy-loads the library on first use, renders SVG via `mermaid.render` with Catppuccin theme variables, caches by theme+source, inserts SVG with `DOMParser`/`importNode`, and opens a `<dialog>` with zoom/source controls. No export, no server-side rendering.

**Tech Stack:** Go `embed` + `net/http`, vanilla JS/CSS/HTML, Mermaid 11.12.2 `dist/mermaid.min.js` (global `mermaid`), Go tests, Node VM harness, headless Chromium verification.

**Spec:** `docs/superpowers/specs/2026-12-18-atrium-mermaid-diagrams-design.md`

## Global Constraints

- Single Go binary; no CDN/external URLs in HTML/CSS/JS; no new Go dependencies.
- `app.js` must not use `innerHTML`, `eval`, `new Function`, inline event handlers, or localStorage/sessionStorage (existing tests enforce).
- Keep existing plain-text + mention rendering unchanged for messages without mermaid fences.
- Body limit changes from 4096 to 16384 bytes everywhere (server, UI hint/maxlength, docs, tests).
- Mermaid config: `startOnLoad: false`, `securityLevel: "strict"`, no click/link callbacks; `htmlLabels: false` where applicable.
- Both Catppuccin themes (Latte light, Macchiato dark) must render readable diagrams; re-render on theme toggle.
- No export controls; source view is read-only.

## Review Focus

- Fence parsing edge cases: multiple diagrams in one message, text/mentions around diagrams, unclosed fence stays text, case-insensitive `mermaid` fence.
- Fallback when Mermaid load/parse/render fails: original code visible, no unhandled rejection, rest of message still readable.
- Modal accessibility/state: Escape closes, focus returns to trigger, zoom clamps and resets, theme switch updates an open modal, mobile has no horizontal overflow.
- Security: no raw HTML insertion from message content in `app.js`; Mermaid strict mode; only same-origin script asset.
- 16384-byte limit exact boundary (16384 passes, 16385 fails) and docs/hint/agent contract consistent.

---

### Task 1: Embed Mermaid asset, route, and raise message body limit

**Files:**
- Create: `internal/simpleweb/app-mermaid.js` (copy pinned Mermaid 11.12.2 `dist/mermaid.min.js`)
- Create: `internal/simpleweb/app-mermaid-LICENSE.txt` (MIT license from Mermaid package)
- Modify: `internal/simpleweb/simpleweb.go` (`AppMermaid()`)
- Modify: `internal/simplehttp/pages.go`, `internal/simplehttp/server.go` (`GET /app-mermaid.js`)
- Modify: `internal/simple/simple.go` (`maxBodyBytes = 16384`)
- Test: `internal/simpleweb/simpleweb_test.go`, `internal/simplehttp/simplehttp_test.go`, `internal/simple/simple_test.go`

**Interfaces:**
- Produces: `simpleweb.AppMermaid() []byte`; route `GET /app-mermaid.js`; body limit constant 16384.

- [ ] **Step 1: Write failing tests** for `AppMermaid()` non-empty/on-disk match, `/app-mermaid.js` route + content type, and body boundary 16384 pass / 16385 fail (simple + HTTP).
- [ ] **Step 2: Run tests to verify they fail** (`go test ./internal/simpleweb ./internal/simplehttp ./internal/simple -run '...' -count=1`).
- [ ] **Step 3: Copy Mermaid asset + license**, add embed getter, handler/route, raise `maxBodyBytes`.
- [ ] **Step 4: Run tests to verify pass**; `gofmt`, `go vet`.
- [ ] **Step 5: Commit** `feat(mermaid): embed Mermaid asset and raise message limit to 16KB`.

### Task 2: Web UI mermaid rendering, modal, theme, fallback

**Files:**
- Modify: `internal/simpleweb/index.html` (dialog modal markup; update hint/maxlength to 16384 bytes)
- Modify: `internal/simpleweb/app.css` (mermaid block, diagram, fallback, source, dialog/zoom, theme-aware styles)
- Modify: `internal/simpleweb/app.js` (fence parser, lazy loader, theme variables, cache, render/fallback, modal zoom/source/focus, theme toggle rerender)
- Test: `internal/simpleweb/testdata/app_harness.js`, `internal/simpleweb/simpleweb_test.go`

**Interfaces:**
- Consumes: `/app-mermaid.js` global `window.mermaid`; existing theme state (`currentTheme`).
- Produces: DOM `.mermaid-block`, `.mermaid-diagram`, `.mermaid-source`, `.mermaid-fallback`, `#diagram-modal` controls.

- [ ] **Step 1: Write failing tests** in `app_harness.js`: parse multiple/segmented mermaid blocks with surrounding text/mentions; unclosed fence stays text; mocked mermaid success inserts SVG via fake DOMParser and caches per theme; mocked failure shows fallback code + error; theme toggle triggers re-render; modal open/zoom/source/Escape/focus restore; update static tests for hint/maxlength 16384 and required modal/asset strings.
- [ ] **Step 2: Run tests to verify they fail** (`node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js`; `go test ./internal/simpleweb/... -count=1`).
- [ ] **Step 3: Implement HTML/CSS/JS** per spec: fence parser + text segments using existing `appendBodyWithMentions`; lazy load script; `mermaid.initialize` with Catppuccin Latte/Macchiato theme variables and strict security; `mermaid.render` + `DOMParser`/`importNode`; cache by `theme + source`; fallback UI; click diagram opens `<dialog>` with zoom +/-/reset, source toggle, close; Escape closes and restores focus; theme toggle rerenders feed/modal; CSS responsive/no overflow.
- [ ] **Step 4: Run tests to verify pass**; `node --check internal/simpleweb/app.js`, `go test ./internal/simpleweb/... -count=1`.
- [ ] **Step 5: Commit** `feat(ui): render Mermaid diagrams with zoom/source modal`.

### Task 3: Docs, agent contract, and final verification

**Files:**
- Modify: `assets/SKILL.md`, `internal/simplehttp/pages.go` (`/agent`), `README.md`, `PRD-v1-simple.md`, `DESIGN.md`
- Test: `assets/assets_test.go`, `internal/simplehttp/simplehttp_test.go`

**Interfaces:**
- Consumes: mermaid fence syntax, 16384-byte limit, `/app-mermaid.js` asset.

- [ ] **Step 1: Update tests first** (`assets_test.go`, `simplehttp_test.go`) for mermaid syntax mention, 16384 limit, and removed 4096 references.
- [ ] **Step 2: Update docs** in SKILL, `/agent`, README, PRD: ```` ```mermaid ```` support (human sees diagram, agent reads source), no export, body max 16384 bytes; DESIGN.md notes Mermaid asset/theme mapping.
- [ ] **Step 3: Run full gate**: `gofmt -l .`, `go vet ./...`, `node --check internal/simpleweb/app.js`, `go test -race ./... -count=1`.
- [ ] **Step 4: Browser verification** (headless Chromium, light/dark/mobile): diagram renders, theme toggle rerenders, modal zoom/source/Escape/focus, invalid diagram fallback, no horizontal overflow, no unexpected console errors.
- [ ] **Step 5: Commit** `docs(agent): document Mermaid diagrams and 16KB message limit`.
