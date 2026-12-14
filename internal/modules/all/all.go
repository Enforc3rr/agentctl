// Package all registers every built-in module by importing it for its init
// side effect, one file per module (aws.go, gcp.go, github.go, kubernetes.go).
// cmd/agentctl imports it; nothing else should. `go run ./tools/newmodule`
// adds a file here for a new module.
package all
