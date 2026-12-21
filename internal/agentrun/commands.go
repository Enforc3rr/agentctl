package agentrun

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/safefs"
)

// RulesFile is where `agent start` leaves the resolved command rules in the
// agent's folder. The agent folder is hostile (see safefs), but a managed
// agent at read or edit access has no way to write outside its working
// folder, and every start rewrites (or removes) the file from the state.
const RulesFile = "commands.json"

const maxRulesFile = 1 << 20

// RulesHashEnv is the supervisor's environment variable holding the SHA-256
// (hex) of commands.json as the host wrote it. The host sets it when it starts
// the supervisor; the agent runs as a child of the supervisor, so it can read
// neither change nor replace the supervisor's environment, nor the arguments
// the supervisor gives the tool server (the process arguments of a running
// process are fixed at start). The file itself is only a copy to check.
const RulesHashEnv = "AGENTCTL_RULES_SHA256"

// WriteRules stores the rules for the supervisor and the tool and returns the
// SHA-256 (hex) of the bytes written, for the host to pass on out of the
// agent's reach.
func WriteRules(dir string, r *agentcmd.Rules, mode os.FileMode) (string, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	d, err := safefs.Open(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := d.WriteFile(RulesFile, b, mode); err != nil {
		return "", err
	}
	return HashRules(b), nil
}

// HashRules is the SHA-256 (hex) of the rules file's bytes.
func HashRules(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ClearRules removes the rules file (a start with no command sets).
func ClearRules(dir string) {
	if d, err := safefs.Open(dir); err == nil {
		_ = d.Remove(RulesFile)
		d.Close()
	}
}

// ReadRules reads the rules file once, checks it against the hash the host
// computed at start and validates it. The caller keeps the result in memory
// and never reads the file again. No hash and no file gives (nil, nil): the
// agent has no command rules. Any other mismatch is an error, so that a file
// the agent changed, planted or deleted switches every command off:
//   - a hash and a different (or missing) file
//   - a file and no hash
func ReadRules(dir, wantHash string) (*agentcmd.Rules, error) {
	d, err := safefs.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	b, cut, err := d.ReadFile(RulesFile, maxRulesFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if wantHash == "" {
				return nil, nil
			}
			return nil, fmt.Errorf("%s is missing: the command rules do not match what agentctl started with, so every command is refused", RulesFile)
		}
		return nil, fmt.Errorf("%s: %w", RulesFile, err)
	}
	if cut {
		return nil, fmt.Errorf("%s is too large", RulesFile)
	}
	got := HashRules(b)
	if wantHash == "" || subtle.ConstantTimeCompare([]byte(got), []byte(wantHash)) != 1 {
		return nil, fmt.Errorf("%s does not match the rules agentctl started with (hash check failed): every command is refused", RulesFile)
	}
	var r agentcmd.Rules
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", RulesFile, err)
	}
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", RulesFile, err)
	}
	return &r, nil
}
