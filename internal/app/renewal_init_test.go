package app

// The test binary must never be started as `agentctl agent-creds`: tests that
// start agents with roles get a renewal process that does nothing, and the
// renewal tests drive RunRenewal themselves.
func init() {
	SpawnRenewer = func(*App, string, string, string) error { return nil }
}
