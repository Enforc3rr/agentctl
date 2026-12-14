// Command agentctl manages AI agents, their sandboxes and their permissions.
// main only wires the pieces: it blank-imports internal/modules/all, hands the
// TUI to the CLI and exits with cli.Execute's code. Keep logic out of it.
package main

import (
	"os"

	"github.com/Enforc3rr/agentctl/internal/cli"
	_ "github.com/Enforc3rr/agentctl/internal/modules/all" // built-in modules
	"github.com/Enforc3rr/agentctl/internal/tui"
)

func main() {
	cli.TUIFunc = tui.Run
	cli.TUISetupFunc = tui.RunSetup
	os.Exit(cli.Execute())
}
