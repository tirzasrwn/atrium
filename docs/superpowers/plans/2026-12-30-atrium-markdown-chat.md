# Atrium Markdown Chat Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Render every chat message in the Atrium Web UI as safe Markdown (subset) using a custom DOM renderer, keeping mentions, Mermaid, and the no-`innerHTML` security posture.

**Architecture:** `app.js` gets a small synchronous Markdown parser that builds DOM nodes with `createElement`/`createTextNode` (no `innerHTML`). `renderMessageBody` keeps splitting ```mermaid``` fences first, then hands remaining text to the Markdown renderer. Mentions are highlighted through a shared text-appending helper; `app.css` styles Markdown elements; `index.html` hint and docs advertise Markdown; server/API stays unchanged.

**Tech Stack:** Vanilla JS in `internal/simpleweb/app.js`, CSS in `app.css`, HTML in `index.html`, Node fake-DOM harness in `internal/simpleweb/testdata/app_harness.js`, Go asset/HTTP tests.

**Spec:** `docs/superpowers/specs/2026-12-30-atrium-markdown-chat-design.md`

## Global Constraints

- No `innerHTML`, `insertAdjacentHTML`, `document.write`, `eval(`, `new Function`, inline event handlers, `localStorage`/`sessionStorage`, or third-party CDN references (enforced by `TestNoForbiddenPatterns` / `TestNoThirdPartyCDN`).
- No new embedded asset files or external libraries; keep `simpleweb.go` embed list unchanged.
- Server/API unchanged: `body` stored plain text; max body 16384 bytes unchanged.
- Allowed link schemes only `http:`, `https:`, `mailto:` (case-insensitive, trimmed); links get `target="_blank"` and `rel="noopener noreferrer nofollow"`.
- Raw HTML in messages always displays as literal text; image syntax is not rendered.
- Mention highlight keeps existing boundary rule and must not apply inside inline code, fenced code blocks, or URLs.
- Mermaid ```mermaid``` fence behavior and `parseMermaidSegments` stay intact.
- Go gate: `gofmt -l .`, `go vet ./...`, `go test ./...`; JS harness runs via `node internal/simpleweb/testdata/app_harness.js <app.js-path>` or `go test ./internal/simpleweb`.

## Review Focus

- A message made only of markdown punctuation (`**`, `` ` ``, `#`, `>`) or an unclosed ``` fence must render as safe literal text, never crash or swallow subsequent messages.
- A very long unbroken line or wide code block must scroll inside the bubble, not create page-level horizontal overflow.
- `@name` at line start / next to punctuation still highlights, and `@name` inside inline/fenced code or a link URL does not.
- Mixed-case or whitespace-padded unsafe link schemes (`JaVaScRiPt:`, ` data:...`) must render as text, never as `<a>`.
- Markdown text before/after a ```mermaid``` block renders as Markdown while the diagram keeps the existing render/source/zoom behavior.

---

### Task 1: Block Markdown renderer + renderMessageBody integration

**Files:**
- Modify: `internal/simpleweb/app.js`
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes existing `el(tag, cls, text)`, `parseMermaidSegments(body)`, `state.members`.
- Produces:
  - `renderMarkdown(container, body)` — parse block + inline markdown and append nodes to `container`.
  - `appendTextWithMentions(parent, text)` — append text + mention spans (wraps existing mention logic; `appendBodyWithMentions(container, body)` calls it).
  - `renderInline(parent, text, opts)` — inline renderer (may initially only handle text/line breaks in this task; inline marks in Task 2).
  - `renderMessageBody(container, body)` — mermaid segments still special; non-mermaid segments go through `renderMarkdown`; returns `true` iff any mermaid segment exists.

- [ ] **Step 1: Add harness helper + failing block tests**

In `internal/simpleweb/testdata/app_harness.js`, add a small tree helper near `textOf`, e.g. `findNodes(root, predicate)` / `tagNames(node)` that walks `.children`, and add tests:
- `MD-block: paragraphs and line breaks` — emit a message `"line one\nline two\n\npara two"`; assert `.msg-body` contains `P` elements, text includes both lines, and line break renders as `BR` (or `P` split); exact assertion: first `P` text is `line one` + `line two` with a `BR` child between.
- `MD-block: headings lists blockquote hr` — emit `"# Title\n\n- a\n- b\n\n1. one\n2. two\n\n> quoted\n\n---"`; assert `H1` text `Title`, `UL` with two `LI` (`a`,`b`), `OL` with two `LI` (`one`,`two`), `BLOCKQUOTE` text `quoted`, `HR`.
- `MD-block: fenced code block and unclosed fence` — emit `"```js\nconst x = 1;\n```\n\n```\nunclosed"`; assert first `PRE`/`CODE` text contains `const x = 1;`, and `unclosed` appears as plain text (no crash, second fence not turned into code block silently dropping text).
- `MD-block: punctuation-only message is literal text` — emit `"**"` and `"> "` and assert feed text contains them without throwing.

- [ ] **Step 2: Run JS harness to verify RED**

Run: `go test ./internal/simpleweb -run TestAppJSBehaviorWithNode -v`
Expected: FAIL — new MD tests fail because feed still renders plain text (no `P`/`H1`/`UL`/`PRE`).

- [ ] **Step 3: Implement block parser + DOM rendering in `app.js`**

Add before `renderMessageBody`:
- `renderInline(parent, text, opts)` minimal text version appending via `appendTextWithMentions(parent, text)` (splitting `\n` into `BR`).
- `renderMarkdownBlocks(container, body)`:
  - blank lines separate paragraphs;
  - ATX heading `^(#{1,6})\s+(.*)$` → `h1`–`h6`;
  - unordered list `^\s*[-*+]\s+(.*)$` → `ul/li`; ordered `^\s*\d+[.)]\s+(.*)$` → `ol/li`; contiguous list lines grouped;
  - blockquote `^\s*>\s?(.*)$` consecutive lines → `blockquote`;
  - horizontal rule `^\s*(---+|\*\*\*+|___+)\s*$` → `hr`;
  - fenced code `^```\s*([A-Za-z0-9_+-]*)\s*$` until closing `^```\s*$` → `pre > code` with raw text; unterminated fence falls back to paragraph text (opening fence line included literally);
  - paragraph lines joined with `BR` between lines inside a `p`.
- `renderMarkdown(container, body)` = block parser.
- `appendTextWithMentions(parent, text)` extracted from current `appendBodyWithMentions`; keep `appendBodyWithMentions(container, body)` calling it.
- Update `renderMessageBody`: when no mermaid, call `renderMarkdown(container, body)` and return `false`; when mermaid exists, for each text segment create `div.msg-text` and call `renderMarkdown(textDiv, seg.text)` (or pass text segment), mermaid segment unchanged; return `true`.

- [ ] **Step 4: Run JS harness + full test to verify GREEN**

Run: `go test ./internal/simpleweb -v` and `go test ./...`
Expected: PASS, no forbidden-pattern failures.

- [ ] **Step 5: Commit**

```bash
git add internal/simpleweb/app.js internal/simpleweb/testdata/app_harness.js
git commit -m "feat(web): render chat messages as safe markdown blocks"
```

---

### Task 2: Inline Markdown, safe links, and mention integration

**Files:**
- Modify: `internal/simpleweb/app.js`
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes Task 1 `renderInline(parent, text, opts)`, `appendTextWithMentions(parent, text)`, `renderMarkdown`.
- Produces: inline parser handling backslash escapes, `**`/`__` bold, `*`/`_` italic, `~~` strike, `` ` `` inline code, `[text](url)` links; `appendTextWithMentions` used only for plain non-code text.

- [ ] **Step 1: Write failing inline/security/mention tests**

Add harness tests:
- `MD-inline: emphasis code strike` — body `"**bold** *ital* ~~gone~~ \`code\`"`; assert `STRONG` text `bold`, `EM` text `ital`, `DEL` text `gone`, `CODE` text `code`, no literal `**` in feed text.
- `MD-inline: raw html is text` — body `"<script>alert(1)</script> <img src=x onerror=alert(1)>"`; assert no `SCRIPT`/`IMG` elements in feed, feed text contains `<script>alert(1)</script>` literally.
- `MD-inline: safe and unsafe links` — body `"[good](https://example.com/a?b=1) [bad](javascript:alert(1)) [weird](  JaVaScRiPt:x ) [mail](mailto:a@b.c)"`; assert exactly two `A` nodes: href `https://example.com/a?b=1` and `mailto:a@b.c`, both have `target="_blank"` and `rel="noopener noreferrer nofollow"`; bad/weird appear as text and no `A` with javascript scheme.
- `MD-inline: mention highlight outside code, not inside` — create app with participants `[{id:"hum_b",name:"Bob",kind:"human"}]`; emit body `"@Bob hi \`@Bob\` [@Bob](https://example.com/@Bob)\n\n```\n@Bob\n```"`; assert top-level mention `SPAN.mention` text `@Bob` exists, and no `SPAN.mention` inside `CODE`/`PRE`; bodyMentions/mention badge still triggers (existing mention alert path).
- `MD-inline: escapes` — body `"\\*not italic\\*"` renders literal `*not italic*` with no `EM`.

- [ ] **Step 2: Run harness to verify RED**

Run: `go test ./internal/simpleweb -run TestAppJSBehaviorWithNode -v`
Expected: FAIL on new inline tests (no `STRONG`/`EM`/`DEL`/`A`, mention inside code still handled by plain text path or missing).

- [ ] **Step 3: Implement inline parser in `app.js`**

Extend `renderInline(parent, text, opts)`:
- scan left-to-right, honoring backslash escapes for `* _ ~ \` [ ] \`;
- inline code span `` `...` `` → `code` with `textContent` raw (no mention/markdown inside);
- links `[label](url)`: trim/validate URL against `/^(https?:|mailto:)/i`; valid → `a` with `href`, `target="_blank"`, `rel="noopener noreferrer nofollow"`, label rendered inline with mentions but `opts.allowLinks=false`; invalid → render literal `[label](url)` as text;
- emphasis `**`/`__` (bold), single `*`/`_` (italic), `~~` (strike) — minimal non-nested pairing, unmatched markers stay literal text;
- plain text runs go through `appendTextWithMentions` (mentions highlighted outside code/URL).
- Ensure mention spans are never inserted inside `code`/`pre`/`a[href]`.

- [ ] **Step 4: Run harness + full Go tests to verify GREEN**

Run: `go test ./internal/simpleweb -v && go test ./...`
Expected: PASS; `TestNoForbiddenPatterns` still passes.

- [ ] **Step 5: Commit**

```bash
git add internal/simpleweb/app.js internal/simpleweb/testdata/app_harness.js
git commit -m "feat(web): inline markdown with safe links and mention highlighting"
```

---

### Task 3: Mermaid + markdown integration regression

**Files:**
- Modify: `internal/simpleweb/app.js` (only if integration gaps found)
- Test: `internal/simpleweb/testdata/app_harness.js`

**Interfaces:**
- Consumes Task 1 `renderMessageBody`, `renderMarkdown`, existing mermaid path.

- [ ] **Step 1: Add failing integration tests**

Add tests:
- `MD-mermaid: mixed markdown and mermaid` — emit body `"**before**\n\n```mermaid\nflowchart LR\n  A-->B\n```\n\n- after"`; assert `STRONG` `before` present, mermaid block/figure exists (or `.mermaid-block` node in tree), `LI`/text `after` present, `.msg-mermaid` class on message wrap.
- `MD-mermaid: markdown around mermaid still renders mention` — body `"@Bob **hi**\n\n```mermaid\nflowchart LR\n  A-->B\n```"` with Bob in participants; assert mention span in text before diagram.

- [ ] **Step 2: Run harness to verify RED or confirm gap**

Run: `go test ./internal/simpleweb -run TestAppJSBehaviorWithNode -v`
Expected: if Task 1 wiring already passes, adjust test to assert actual missing piece (e.g., `.msg-mermaid` / mermaid-block class) and verify it fails before fixing.

- [ ] **Step 3: Fix integration if needed**

Ensure `renderMessageBody` applies markdown to every non-mermaid segment (including the case with no surrounding blank lines) and keeps existing `.msg-mermaid`/`has-mermaid` classes and mermaid `figure` creation untouched.

- [ ] **Step 4: Run harness + full tests to verify GREEN**

Run: `go test ./internal/simpleweb -v && go test ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/simpleweb/app.js internal/simpleweb/testdata/app_harness.js
git commit -m "test(web): cover markdown + mermaid message integration"
```

---

### Task 4: Markdown styles in app.css

**Files:**
- Modify: `internal/simpleweb/app.css`
- Test: `internal/simpleweb/simpleweb_test.go`

**Interfaces:**
- Consumes rendered element classes/tags from Tasks 1-2; uses existing theme CSS variables.

- [ ] **Step 1: Write failing CSS presence test**

In `simpleweb_test.go` `TestAppCSSLayoutAndTheme` required strings, add expectations for markdown element selectors, e.g. `.msg-body p`, `.msg-body a`, `.msg-body pre`, `.msg-body code`, `.msg-body blockquote`, `.msg-body ul`, `.msg-body ol`, `.msg-body hr`, `.msg-body h1` (exact selector strings chosen to match implementation).

- [ ] **Step 2: Run Go web tests to verify RED**

Run: `go test ./internal/simpleweb -run TestAppCSSLayoutAndTheme -v`
Expected: FAIL missing selectors.

- [ ] **Step 3: Add styles in `app.css`**

Style inside `.msg-body`: compact paragraph margins; heading sizes; list padding/markers; blockquote border-left + muted color; inline code background/padding; `pre`/code block background, padding, `overflow-x: auto`, max-width 100%; link accent color + hover/focus underline; `hr` border; `strong`/`em`/`del`; ensure `pre` scrolls internally (no page horizontal overflow) and both light/dark themes use existing variables.

- [ ] **Step 4: Run Go tests to verify GREEN**

Run: `go test ./internal/simpleweb -v && go test ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/simpleweb/app.css internal/simpleweb/simpleweb_test.go
git commit -m "style(web): style markdown elements in chat bubbles"
```

---

### Task 5: Hint, docs, and agent-facing text updates

**Files:**
- Modify: `internal/simpleweb/index.html`
- Modify: `internal/simpleweb/simpleweb_test.go`
- Modify: `assets/SKILL.md`
- Modify: `internal/simplehttp/pages.go`
- Modify: `README.md`
- Test: `internal/simpleweb/simpleweb_test.go`, `assets/assets_test.go`, `internal/simplehttp/simplehttp_test.go`

**Interfaces:**
- Consumes nothing new; updates copy only.

- [ ] **Step 1: Update expected strings first (RED)**

Update tests to expect new hint text (replace `plain text only` with e.g. `Markdown supported · ...` consistent across `index.html` and `simpleweb_test.go`), and add checks that `assets/SKILL.md` + `/agent` mention Markdown rendering while API stays raw text. Run `go test ./internal/simpleweb ./assets ./internal/simplehttp` — expect failures on old hint/docs copy.

- [ ] **Step 2: Update copy in `index.html`, `assets/SKILL.md`, `internal/simplehttp/pages.go`, `README.md`**

- `index.html` hint: mention `Markdown supported` and keep `Type @ to mention`, `Enter to send`, `max 16384 bytes` (update test expectation accordingly).
- `assets/SKILL.md`: note human Web UI renders messages as Markdown (including Mermaid fences), but API/history stay raw text; mention remains plain `@<name>`; security rules unchanged.
- `internal/simplehttp/pages.go` agentDoc: same note consistent with SKILL.md.
- `README.md`: room rules/UI notes mention Markdown rendering (and Mermaid still supported).
- Do not change server API behavior.

- [ ] **Step 3: Run tests to verify GREEN**

Run: `go test ./internal/simpleweb ./assets ./internal/simplehttp && go test ./...`
Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add internal/simpleweb/index.html internal/simpleweb/simpleweb_test.go assets/SKILL.md internal/simplehttp/pages.go README.md
git commit -m "docs(agent): mention markdown chat rendering in UI copy and docs"
```

---

### Task 6: Final verification gate

**Files:**
- Verify only.

- [ ] **Step 1: Run full gate**

```bash
gofmt -l .
go vet ./...
go test -race ./... -count=1
node internal/simpleweb/testdata/app_harness.js internal/simpleweb/app.js
```
Expected: gofmt prints nothing; vet/tests pass; harness prints `all N tests passed`.

- [ ] **Step 2: Browser smoke check (if browser tooling available) under headless**

Check light/dark + narrow width: markdown renders, code block scrolls inside bubble, unsafe link/HTML inert, mention badge works, mermaid still renders; no console errors. If no browser tooling, record that limitation in the report.

- [ ] **Step 3: Confirm no forbidden patterns / no new asset embeds**

Run `grep -n "innerHTML\|insertAdjacentHTML\|eval(\|new Function\|localStorage" internal/simpleweb/index.html internal/simpleweb/app.js internal/simpleweb/app.css` → no output; `git diff --stat` shows no new files in `internal/simpleweb/`.

- [ ] **Step 4: Report completion evidence** (commands + output) before claiming done, per `verification-before-completion`.
