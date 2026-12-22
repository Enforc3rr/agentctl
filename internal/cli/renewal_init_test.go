package cli

import "github.com/Enforc3rr/agentctl/internal/app"

// The test binary must never be started as `agentctl agent-creds`.
func init() {
	app.SpawnRenewer = func(*app.App, string, string, string) error { return nil }
}
