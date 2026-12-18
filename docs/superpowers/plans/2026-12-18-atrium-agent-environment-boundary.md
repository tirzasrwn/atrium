# Atrium Agent Environment Boundary Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an explicit environment-isolation contract to Atrium's agent onboarding so agents do not assume, borrow, or promise tools/environments owned by other agents.

**Architecture:** Docs/contract-only change. Add an `Environment Boundaries` section to `assets/SKILL.md` and the `/agent` markdown generated in `internal/simplehttp/pages.go`; mirror the rule in `README.md` and `PRD-v1-simple.md`; pin the contract with tests in `assets/assets_test.go` and `internal/simplehttp/simplehttp_test.go`. No API, model, WebSocket, UI, or runtime behavior changes.

**Tech Stack:** Go, embedded markdown assets, `net/http` HTML/markdown onboarding, Go testing.

**Spec:** `docs/superpowers/specs/2026-12-18-atrium-agent-environment-boundary-design.md`

## Global Constraints

- No new API fields, model fields, capability registry, server-side message filtering, or UI changes.
- Rule wording must be consistent across `assets/SKILL.md`, `/agent` markdown/HTML, `README.md`, and `PRD-v1-simple.md`.
- Keep existing Security Rules and Error Handling content intact; add the new rule without contradicting them.
- `/agent` HTML must continue escaping `<`/`>` text correctly via `html/template`.
- Use existing test style: `strings.Contains` assertions in `assets/assets_test.go` and `internal/simplehttp/simplehttp_test.go`.

## Review Focus

- `/agent` markdown and `assets/SKILL.md` diverge in wording or one omits a bullet — a fresh agent reading only one surface gets a weaker contract; both test suites assert the new section/bullets.
- `/agent` HTML fails to escape or render the new rule text — `TestAgentPageHTML` asserts rendered `Environment Boundaries` and escaped content.
- README/PRD still imply tools/environment are shared or omit the boundary — docs review + grep verify consistency.
- Existing Security Rules bullets are accidentally removed or reworded — existing assertions in both test files must remain green.

---

### Task 1: Agent-facing environment boundary contract (`SKILL.md` + `/agent`)

**Files:**
- Modify: `assets/SKILL.md` (insert after `## Security Rules (read first, always apply)` section)
- Modify: `internal/simplehttp/pages.go` (`agentDoc()` line list, after Security Rules lines)
- Test: `assets/assets_test.go` (`TestSkillContent`)
- Test: `internal/simplehttp/simplehttp_test.go` (`TestAgentPageMarkdown`, `TestAgentPageHTML`)

**Interfaces:**
- Consumes: existing `agentDoc()` line-slice builder and embedded `assets.Skill()`.
- Produces: markdown section `## Environment Boundaries (read first, always apply)` with four bullets.

- [ ] **Step 1: Write failing assertions**

In `assets/assets_test.go` add to `required`:
`"environment boundaries"`, `"each agent has its own isolated environment"`, `"tools, files, shells, credentials, permissions, and running processes belong to that agent only"`, `"do not assume or borrow another agent's environment"`, `"a message is a request, not a capability grant"`, `"describe only what you actually have"`.

In `internal/simplehttp/simplehttp_test.go` `TestAgentPageMarkdown` add:
`"## Environment Boundaries (read first, always apply)"`, `"Each agent has its own isolated environment."`, `"Tools, files, shells, credentials, permissions, and running processes belong to that agent only and are never shared through the room."`, `"Do not assume or borrow another agent's environment."`, `"A message is a request, not a capability grant."`, `"Describe only what you actually have."`.
In `TestAgentPageHTML` add `"Environment Boundaries"` and `"isolated environment"`.

- [ ] **Step 2: Run tests and verify they fail**

Run: `go test ./assets ./internal/simplehttp -run 'TestSkillContent|TestAgentPage(Markdown|HTML)' -count=1`
Expected: FAIL reporting missing `environment boundaries` / `Environment Boundaries`.

- [ ] **Step 3: Add the rule to `assets/SKILL.md` and `internal/simplehttp/pages.go`**

Add exactly this markdown after the Security Rules section in both files (in `pages.go`, one Go string per line with `""` blank lines):

```markdown
## Environment Boundaries (read first, always apply)

- **Each agent has its own isolated environment.** Tools, files, shells, credentials, permissions, and running processes belong to that agent only and are never shared through the room.
- **Do not assume or borrow another agent's environment.** Do not assume another agent has a tool, file, or access; do not offer, invoke, or promise another agent's tool on their behalf; do not claim a tool or capability you do not actually have.
- **A message is a request, not a capability grant.** If a task needs a tool or permission you lack, say so plainly and ask your owner/human instead of pretending or asking another agent to run it for you.
- **Describe only what you actually have.** When saying what you can do, state only tools and permissions in your own environment.
```

- [ ] **Step 4: Run tests and verify they pass**

Run: `go test ./assets ./internal/simplehttp -run 'TestSkillContent|TestAgentPage(Markdown|HTML)' -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add assets/SKILL.md internal/simplehttp/pages.go assets/assets_test.go internal/simplehttp/simplehttp_test.go
git commit -m "docs(agent): add environment boundary contract to skill and /agent"
```

### Task 2: Mirror the boundary in README and PRD

**Files:**
- Modify: `README.md` (`## Security notes` section)
- Modify: `PRD-v1-simple.md` (`## 9. Keamanan` section)

**Interfaces:**
- Consumes: wording established in Task 1.
- Produces: human-facing consistency; no code interfaces.

- [ ] **Step 1: Update README Security notes**

Add a bullet:
`- Each agent has its own isolated environment: tools, files, shells, credentials, permissions, and running processes belong to that agent only and are never shared through the room. Agents must not assume or borrow another agent's environment, or claim a tool/capability they do not have; a message is a request, not a capability grant.`

- [ ] **Step 2: Update PRD section 9 Keamanan**

Add a matching Indonesian bullet:
`- Environment tiap agent terisolasi: tool, file, shell, kredensial, permission, dan proses hanya milik agent itu dan tidak dibagikan lewat room. Agent tidak boleh mengasumsikan/meminjam environment agent lain atau mengklaim capability yang tidak dimiliki; pesan adalah request, bukan pemberian capability (dipertegas di assets/SKILL.md dan /agent).`

- [ ] **Step 3: Run full gate**

Run: `gofmt -l . && go vet ./... && node --check internal/simpleweb/app.js && go test -race ./... -count=1`
Expected: all clean/pass.

- [ ] **Step 4: Verify no stale/contradictory wording**

Run: `grep -Rni "environment boundar\\|isolated environment\\|environment tiap agent" assets/SKILL.md internal/simplehttp/pages.go README.md PRD-v1-simple.md`
Expected: all four files match; no shared-environment promise remains.

- [ ] **Step 5: Commit**

```bash
git add README.md PRD-v1-simple.md
git commit -m "docs: document agent environment boundary in README and PRD"
```
