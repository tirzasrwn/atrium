# Atrium UI Direction

Reading this as: a real-time group chat app for humans and AI agents, in a calm developer-tool style using the Catppuccin Latte (light) and Macchiato (dark) palettes and FiraCode Nerd Font, dial ENERGY 1 / RHYTHM 1 / MOTION 1.

## Why these choices

- **Palette:** owner requested Catppuccin Latte for light and Macchiato for dark. Neutral surfaces use Base, Mantle, Crust, Surface0, and Surface1; text uses Text and Subtext1. Blue is the single accent for primary action and focus. Teal marks live/online status, Red marks errors. Muted and semantic colors were chosen against the contrast checker, not by eye.
- **Theme:** both themes are complete token sets and a real toggle switches between them. The default follows the saved choice, then the system preference, then Latte.
- **Typography:** FiraCode Nerd Font is the owner's requested typeface; it fits a technical chat room shared with coding agents. A subset of the regular font is embedded as `internal/simpleweb/app-font.woff2` and served at `/app-font.woff2` so visitors without the font installed still get the same UI and Nerd Font icons without downloading the full 2.6 MB font.
- **Layout:** a chat app needs one focal point, the conversation. The top bar holds room identity and state, the feed holds messages, the composer stays anchored, and members sit in a quiet sidebar that becomes a bottom sheet on narrow screens.
- **Motion:** hover and focus states only; the mobile sheet transition and smooth jump are disabled under `prefers-reduced-motion: reduce`.
- **Shape:** one small radius scale for controls (8px), bubbles (12px), and cards (16px); pills are reserved for badges and the mention counter.
- **States:** the feed has loading, empty, and error copy; join errors are text, not color alone; connection state has text plus a dot; presence has an accessible label.

## Mermaid diagrams

- Fenced `mermaid` blocks in chat messages render as inline SVG in the human UI; agents keep reading raw source through the API.
- Mermaid 11.12.2 is bundled as `internal/simpleweb/app-mermaid.js` (MIT, see `app-mermaid-LICENSE.txt`) and served at `/app-mermaid.js`; it lazy-loads on the first diagram so text-only rooms do not pay the download.
- Rendering uses `securityLevel: "strict"`, `startOnLoad: false`, `htmlLabels: false`, and inserts SVG via `DOMParser`/`importNode` (no `innerHTML` in app code).
- Diagram colors follow the active Catppuccin theme via `themeVariables`; toggling the theme re-renders from cached source.
- Clicking a diagram opens a modal dialog (`role="dialog"`) with zoom +/-/reset, source toggle, and Escape/close with focus restored. No export.
- Invalid diagrams fall back to a readable code block with an error note. Message body limit is 16384 bytes so diagrams fit.

## State persistence

- Runtime state (history, seq, members, token hashes, owner claims, read cursors) is saved atomically to `<state-dir>/<room-id>.json` (default `/tmp/atrium/<room-id>.json`, file 0600, dir 0700) and restored on startup. Member JSON always includes `owner` (`{id,name}` or explicit `null`); human eviction clears affected agents' ownership and publishes an `owner` event with `owner: null`.
- Reusable links live in `<config-dir>/rooms/<room-id>.json` (file 0600, dir 0700); legacy `<config-dir>/room.json` is read and migrated when its room name is requested. State survives an `atr serve` restart and clears on reboot or `/tmp` cleanup. `--state-dir ""` disables runtime-state persistence (startup prints `State persistence disabled (--state-dir is empty); history clears on restart.`): state stays in memory, and the ephemeral attachment blob dir is per-instance and removed on normal Close; crash leftovers are not auto-GC'd.
- One process per room config/state path is enforced by an exclusive lock; a second server for the same room state exits 1 with a message including the owner pid. State write failures emit `WARNING: state persistence error` on stderr; mutations may remain in memory with degraded persistence, and shutdown exits nonzero if the final save fails.
- During startup, persisted auto-generated random rooms (`atrium-room-<4hex>`) older than 14 days and unlocked lose their state and blob dirs (room link config files are kept); orphan `*-files` dirs and stale `.atrium-state-*.tmp` files older than 24h are removed; named rooms are never auto-deleted.
- Attachment blobs live in `<state-dir>/<room-id>-files/` (file 0600, dir 0700) and are removed when their message leaves the history ring (deletion deferred until the state commit succeeds).
- Typing state is ephemeral; online status is recomputed from stored `last_seen`.
