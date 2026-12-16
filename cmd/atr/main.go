package main

import (
	"os"

	"atrium/assets"
	"atrium/internal/cli"
	"atrium/internal/server"
)

func main() {
	cli.ServeHook = server.Run
	cli.SkillText = assets.Skill
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
