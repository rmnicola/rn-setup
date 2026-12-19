// Command rn-setup is a single Go binary providing a human TUI and a
// non-interactive agent CLI over the same setup step engine.
package main

import (
	"os"

	"github.com/rmnicola/rn-setup/internal/cli"
	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/tui"
)

// version is overridden at build time with -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	app := cli.NewApp(version, func(eng *engine.Engine) error {
		return tui.Launch(eng, version)
	})
	os.Exit(app.Run(os.Args[1:]))
}
