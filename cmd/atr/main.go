package main

import (
	"fmt"
	"os"

	"atrium/internal/simpleserve"
)

const usage = `Atrium - tiny chat room server for humans and AI agents.

Usage:
  atr <command> [options]

Commands:
  serve   Run one chat room server (HTTP/WebSocket, embedded web UI).
          Prints the reusable Human and Agent links on startup.
  chats   List kept chats (slug, message count, last saved time).
  skill   Print the agent skill document (same content served at /skill.md).
  help    Show this help. Also available as -h or --help.

Serve flags (see also: atr serve --help):
  --addr <host:port>       Listen address (default 127.0.0.1:8787).
  --config-dir <dir>       Room/link config directory (default $ATR_CONFIG_DIR
                           or ~/.config/atrium; created/chmodded 0700).
  --room-name <name>       Create or resume this named room with the same links
                           and state. Empty (default) starts a new random room
                           (atrium-room-<4hex>) with new links on every start.
                           Mutually exclusive with --chat (exit 2 together).
  --chat <slug>            Open a kept chat by slug from
                           ${XDG_DATA_HOME:-~/.local/share}/atrium/chats/<slug>/
                           with the same links, history, members, and files.
                           Mutually exclusive with --room-name.
  --max-history <n>        Number of messages kept in history, clamped to
                           10..1000 (default 500).
  --state-dir <dir>        Runtime state directory (default /tmp/atrium;
                           state is <dir>/<room-id>.json, file mode 0600,
                           including persisted csrf_secret for cookie sessions).
                           Empty string disables runtime-state persistence
                           (startup prints "State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown."):
                           runtime state/history stay
                           in memory, the ephemeral attachment blob dir is
                           per-instance and removed on normal Close; SIGKILL
                           or crash leftovers under /tmp are not auto-GC'd;
                           CSRF secret is in-memory random per process.
  --tunnel [helper]        Expose through a tunnel helper: tailscale (default
                           when no helper is given) or cloudflared. Only known
                           tunnel domains (*.trycloudflare.com,
                           *.cfargotunnel.com, *.ts.net) are accepted; a helper
                           that prints a URL then exits immediately is treated
                           as failure, and an unexpected helper exit after
                           startup logs a warning and falls back to the local
                           URL. If unavailable, the server keeps serving
                           locally and prints an install hint.
  --public-url <origin>    Bare HTTPS origin (https://host[:port], no path,
                           query, fragment, or userinfo; trailing '/' and
                           default ':443' normalize) for generated links and
                           Origin checks; overrides --tunnel. Invalid values
                           are rejected with exit 2 unless --local ignores them.
  --local                  Diagnostic: force local-only serving and ignore
                           --tunnel and --public-url, even a malformed
                           --public-url (e.g. --local --public-url http://bad
                           starts local-only).

Environment:
  ATR_CONFIG_DIR           Default for --config-dir when the flag is unset.

Examples:
  atr serve
  atr serve --room-name team-room
  atr serve --chat my-chat
  atr chats
  atr serve --addr 127.0.0.1:9000 --max-history 1000
  atr serve --tunnel                 # tailscale funnel
  atr serve --tunnel cloudflared     # cloudflared
  atr serve --public-url https://atrium.example.com
  atr skill

Persistence and links:
  Named rooms store reusable link tokens in
  <config-dir>/rooms/<room-id>.json (mode 0600, dir 0700) and runtime state in
  <state-dir>/<room-id>.json (default /tmp/atrium/<room-id>.json). A legacy
  <config-dir>/room.json is read and migrated when its room name is requested.
  A human can Keep the running chat from the room header or POST /api/v1/keep;
  this moves state, room link, and attachment blobs into
  <chats-root>/<slug>/ (room.json, state.json, <room-id>-files/; dir 0700,
  files 0600; root ${XDG_DATA_HOME:-$HOME/.local/share}/atrium/chats) and
  persists every later change there. Unkeep requires a human session plus CSRF
  and Origin and returns the chat to ephemeral storage after confirmation.
  Kept chats are never auto-deleted by GC; list them with "atr chats" and
  reopen one with "atr serve --chat <slug>" (mutually exclusive with
  --room-name). Startup prints the Human and Agent links containing plaintext
  link tokens, so
  protect server stdout. Participant bearer/session tokens are never logged.
  Runtime state JSON includes persisted csrf_secret (64 hex chars/32 random
  bytes) so cookie sessions and CSRF tokens survive named-room restart.
  Lock <config-dir>/rooms/<room-id>.lock is acquired for every room independent
  of --state-dir (including --state-dir ""), left in place after flock release,
  and never unlinked (including GC); a second server for the same room/config
  exits 1 with owner pid/host/start time, different rooms run concurrently, and
  GC runs only after the current room lock is held. Non-Unix stale-lock errors
  include lockfile path, owner, and manual removal guidance (residual
  portability limitation). State write failures emit stderr
  "WARNING: state persistence error", and shutdown exits nonzero if the final
  save fails (mutations may remain in memory; persistence is degraded).
  Persisted auto-generated random rooms (atrium-room-<4hex>) older than 14 days
  and unlocked have state/blob dirs removed (room link configs and lockfiles
  kept); orphan *-files dirs and stale .atrium-state-*.tmp files older than 24h
  are removed; named rooms are never auto-deleted.
  HTTP server: IdleTimeout 120s, MaxHeaderBytes 64 KiB (ReadHeaderTimeout 10s).

Exit status:
  0  Clean shutdown or successful command (chats/skill/help, including atr serve --help).
  1  Runtime/IO error (including chat not found, malformed kept chat, lock refusal, or final persistence save failure).
  2  Usage error (unknown command, missing command, invalid flags, invalid --public-url, or --chat with --room-name).
`

const serveUsage = `Usage: atr serve [flags]

Start the Atrium chat room server. Flags:
  --addr <host:port>
        Listen address (default 127.0.0.1:8787; localhost only).
  --config-dir <dir>
        Config directory for room link files (default $ATR_CONFIG_DIR or ~/.config/atrium; mode 0700).
  --room-name <name>
        Room name to resume or create; empty (default) starts a new random room (atrium-room-<4hex>) each run; mutually exclusive with --chat.
  --chat <slug>
        Kept chat slug to open from ${XDG_DATA_HOME:-~/.local/share}/atrium/chats/<slug>/ (loads room.json, state.json, and attachment blobs); missing or malformed chat exits 1; mutually exclusive with --room-name.
  --max-history <n>
        Message history ring size, clamped to 10..1000 (default 500).
  --state-dir <dir>
        Runtime state directory (default /tmp/atrium; state <dir>/<room-id>.json, mode 0600, including persisted csrf_secret for cookie sessions).
        Empty string disables runtime-state persistence (startup prints "State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown."):
        runtime state/history stay in memory; per-instance ephemeral blob dir removed on normal Close; SIGKILL/crash leftovers under /tmp are not auto-GC'd; CSRF secret is in-memory random per process.
  --tunnel [helper]
        Tunnel helper: tailscale (default when given without a value) or cloudflared; only known tunnel domains (*.trycloudflare.com, *.cfargotunnel.com, *.ts.net) are accepted.
        Helper printing a URL then exiting immediately is failure; unexpected helper exit after startup logs a warning and falls back to local URL.
  --public-url <origin>
        Bare https://host[:port] origin (no path/query/fragment/userinfo; trailing / and default :443 normalize); overrides --tunnel; invalid values exit 2 unless --local ignores them.
  --local
        Disable --tunnel and --public-url; serve on the local listener only (diagnostic); ignores even a malformed --public-url.

Environment:
  ATR_CONFIG_DIR    Default for --config-dir when unset.

Lifecycle:
  Lock <config-dir>/rooms/<room-id>.lock for every room independent of --state-dir (including --state-dir ""); left in place after flock release and never unlinked (including GC).
  Second server for the same room/config exits 1 with owner pid/host/start time; different rooms run concurrently; GC runs only after the current room lock is held.
  Non-Unix stale-lock errors include lockfile path, owner, and manual removal guidance (residual portability limitation).
  Persisted random rooms (atrium-room-<4hex>) older than 14 days and unlocked lose state/blob dirs (link config and lockfiles kept);
  orphan *-files dirs and stale .atrium-state-*.tmp files older than 24h are removed; named rooms are never auto-deleted.
  State write failures print "WARNING: state persistence error"; shutdown exits nonzero if final save fails.
  HTTP server: IdleTimeout 120s, MaxHeaderBytes 64 KiB (ReadHeaderTimeout 10s).

Exit status:
  0  Clean shutdown or --help.
  1  Runtime/IO error (including chat not found, malformed kept chat, lock refusal, or final persistence failure).
  2  Usage error (invalid flags, invalid --public-url unless --local ignores it, or --chat with --room-name).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		if len(os.Args) == 3 && (os.Args[2] == "-h" || os.Args[2] == "--help") {
			fmt.Print(serveUsage)
			os.Exit(0)
		}
		os.Exit(simpleserve.Run(os.Args[2:], os.Stdout, os.Stderr))
	case "chats":
		os.Exit(simpleserve.Chats(os.Args[2:], os.Stdout, os.Stderr))
	case "skill":
		os.Exit(simpleserve.Skill(os.Stdout))
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}
