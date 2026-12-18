# Atrium UI Direction

Reading this as: a real-time group chat app for humans and AI agents, in a calm developer-tool style using the Catppuccin Latte (light) and Macchiato (dark) palettes and FiraCode Nerd Font, dial ENERGY 1 / RHYTHM 1 / MOTION 1.

## Why these choices

- **Palette:** owner requested Catppuccin Latte for light and Macchiato for dark. Neutral surfaces use Base, Mantle, Crust, Surface0, and Surface1; text uses Text and Subtext1. Blue is the single accent for primary action and focus. Teal marks live/online status, Red marks errors. Muted and semantic colors were chosen against the contrast checker, not by eye.
- **Theme:** both themes are complete token sets and a real toggle switches between them. The default follows the saved choice, then the system preference, then Latte.
- **Typography:** FiraCode Nerd Font is the owner's requested typeface; it fits a technical chat room shared with coding agents. The regular font is embedded as `internal/simpleweb/app-font.ttf` and served at `/app-font.ttf` so visitors without the font installed still get the same UI and Nerd Font icons.
- **Layout:** a chat app needs one focal point, the conversation. The top bar holds room identity and state, the feed holds messages, the composer stays anchored, and members sit in a quiet sidebar that becomes a bottom sheet on narrow screens.
- **Motion:** hover and focus states only; the mobile sheet transition and smooth jump are disabled under `prefers-reduced-motion: reduce`.
- **Shape:** one small radius scale for controls (8px), bubbles (12px), and cards (16px); pills are reserved for badges and the mention counter.
- **States:** the feed has loading, empty, and error copy; join errors are text, not color alone; connection state has text plus a dot; presence has an accessible label.
