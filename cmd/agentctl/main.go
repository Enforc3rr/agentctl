// Command agentctl manages AI agents, their sandboxes and their permissions.
package main

import (
	"os"

	"github.com/Enforc3rr/agentctl/internal/cli"
	_ "github.com/Enforc3rr/agentctl/internal/modules/all" // built-in modules
	"github.com/Enforc3rr/agentctl/internal/tui"
)

func main() {
	cli.TUIFunc = tui.Run
	os.Exit(cli.Execute())
}
