package main

import (
	"fmt"
	"os"

	"atrium/internal/simpleserve"
)

const usage = `Usage:
  atr serve [--addr 127.0.0.1:8787] [--config-dir <dir>] [--room-name <name>]
            [--max-history 500] [--tunnel [cloudflared|tunnelmole|pinggy]] [--public-url https://<host>]
  atr skill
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
