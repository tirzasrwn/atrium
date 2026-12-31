# Atrium Browser Notifications Design

## Intent

The human wants a system notification when a new chat message arrives while the
room is not the active tab/window. Notifications come from the browser
Notification API in the human web UI, with no backend change.

## Goals

- Notify on new live messages from other members when the room tab/window is
  not active.
- Three user-selectable modes in the room header: `Off` (default),
  `Mentions` (only messages that mention the current member), `All` (all
  messages from other members).
- First enable asks browser permission; a denied/blocked state is visible and
  explained, never loops permission prompts.
- Clicking a notification focuses the window, jumps to that message, and
  closes the notification.
- Notifications never fire for the member's own messages, history loads,
  edits/deletes, or messages received while the tab/window is active.

## Non-goals

- OS-level notifications from `atr serve` (`notify-send`), push notifications
  when the browser/tab is fully closed, service workers, per-room mute lists.
- Sound, vibration, or badge counts beyond the existing unread mention alert.

## Anti-goals

- Blocking the chat UI when Notification API is unavailable or permission is
  denied.
- Notification spam or duplicate notifications for the same message id.
- Prompting for permission without a user click.

## Constraints

- Notification API requires a secure context: `https://` (tailscale/cloudflared
  tunnels) or `http://localhost`/`http://127.0.0.1`; plain LAN HTTP simply
  reports unsupported/blocked without breaking chat.
- Vanilla JS only, no CDN/dependency, no `innerHTML`; existing forbidden
  pattern tests and em dash asset check must keep passing.
- UI follows `DESIGN.md` and antislop mode DURING: Catppuccin tokens only, dial
  ENERGY 1 / RHYTHM 1 / MOTION 1, accessible name, real states, keyboard
  reachable, 44px mobile tap target, no em dashes in new copy.
- Notification preference stored in a same-site `atrium_notify_mode` cookie
  (`"off" | "mentions" | "all"`) because the project's asset test forbids
  `localStorage`; cookie access failures fall back to in-memory state.

## Approaches considered

1. **OS notifications via `atr serve` + `notify-send`**: works with browser
   closed, but only on the machine running the server and needs display/DBus.
   Rejected by the human in favour of browser notifications.
2. **Browser Notification API in the human web UI** (chosen): works anywhere
   the UI is served over a secure context, no backend change, click can focus
   and jump to the message.
3. **Both**: more moving parts; rejected unless requested later.

## Behavior

- Header gains a bell button next to the existing header controls:
  - Hidden entirely when `Notification` is unsupported.
  - Shows bell glyph + visible text label `Off`, `Mentions`, `All`, or
    `Blocked`; on narrow widths the text collapses while the accessible name
    still includes mode and action. Tap target at least 44px on mobile.
  - Click cycles `Off -> Mentions -> All -> Off` once permission is granted.
    Clicking while mode is `Off` and permission is `default` calls
    `Notification.requestPermission()`; on grant mode becomes `Mentions`; on
    denial mode stays `Off` and the label shows `Blocked` with a title/aria
    explanation to allow notifications in browser settings.
  - Persisted mode is restored on load; if permission is no longer granted,
    the effective state shows `Blocked` and notifications stay off.
- A message triggers a notification only when all hold:
  - live arrival from WebSocket/SSE or long-poll delivery (not history
    merge/initial load),
  - sender is not the current member,
  - message is not deleted,
  - mode matches (`Mentions` requires the existing mention detection for the
    current member; `All` accepts any other sender),
  - browser permission is `granted`,
  - the page is not active (`document.visibilityState === "hidden"` or
    `document.hasFocus()` exists and returns false).
- Notification content: title `<sender> in <room name>`, body = trimmed
  whitespace-collapsed raw body snippet (max 140 characters) or
  `Attached file: <name>` when the body is empty and an attachment exists.
  `tag = message id` prevents duplicates.
- Notification click calls `window.focus()`, jumps to the message using the
  existing jump helper, and closes the notification. Active notifications are
  closed when the tab becomes visible/focused.
- Failed `new Notification(...)` (unsupported context/permission race) is
  caught and ignored without affecting chat.

## Left to the builder

- Exact helper names and local-storage read/write helpers, style class names,
  and harness fake `Notification`/`localStorage` shape.
- How the bell glyph is added to the embedded FiraCode Nerd Font subset
  (`U+F0F3`) when the source font and `uvx --from "fonttools[woff]"
  pyftsubset` are available; otherwise document the fallback.
