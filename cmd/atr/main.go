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
  skill   Print the agent skill document (same content served at /skill.md).
  help    Show this help. Also available as -h or --help.

Serve flags (see also: atr serve --help):
  --addr <host:port>       Listen address (default 127.0.0.1:8787).
  --config-dir <dir>       Room/link config directory (default $ATR_CONFIG_DIR
                           or ~/.config/atrium; created/chmodded 0700).
  --room-name <name>       Create or resume this named room with the same links
                           and state. Empty (default) starts a new random room
                           (atrium-room-<4hex>) with new links on every start.
  --max-history <n>        Number of messages kept in history, clamped to
                           10..1000 (default 500).
  --state-dir <dir>        Runtime state directory (default /tmp/atrium;
                           state is <dir>/<room-id>.json, file mode 0600).
                           Empty string disables runtime-state persistence:
                           history/members/claims stay in memory, while
                           attachment temp blobs use temporary storage during
                           the run and are cleaned on shutdown.
  --tunnel [helper]        Expose through a tunnel helper: tailscale (default
                           when no helper is given) or cloudflared. If the
                           helper is unavailable the server keeps serving
                           locally and prints an install hint.
  --public-url <origin>    Bare HTTPS origin (https://host[:port], no path,
                           query, fragment, or userinfo) for generated links
                           and Origin checks; overrides --tunnel.
  --local                  Diagnostic: force local-only serving and ignore
                           --tunnel and --public-url.

Environment:
  ATR_CONFIG_DIR           Default for --config-dir when the flag is unset.

Examples:
  atr serve
  atr serve --room-name team-room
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
  Startup prints the Human and Agent links containing plaintext link tokens, so
  protect server stdout. Participant bearer/session tokens are never logged.

Exit status:
  0  Clean shutdown or successful command (skill/help).
  1  Runtime/IO error.
  2  Usage error (unknown command, missing command, or invalid flags).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		os.Exit(simpleserve.Run(os.Args[2:], os.Stdout, os.Stderr))
	case "skill":
		os.Exit(simpleserve.Skill(os.Stdout))
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}
