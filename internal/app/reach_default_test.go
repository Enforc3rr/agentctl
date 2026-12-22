package app

import "context"

// Tests never start a real check container: unless a test installs its own
// probe (reach_test.go, newDockerWorld), a container reaches serve.
func init() {
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { return 0, "", nil }
}
