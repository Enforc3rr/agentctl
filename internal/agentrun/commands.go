package agentrun

import (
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

// WriteRules stores the rules for the supervisor and the tool.
func WriteRules(dir string, r *agentcmd.Rules, mode os.FileMode) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	d, err := safefs.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.WriteFile(RulesFile, b, mode)
}

// ClearRules removes the rules file (a start with no command sets).
func ClearRules(dir string) {
	if d, err := safefs.Open(dir); err == nil {
		_ = d.Remove(RulesFile)
		d.Close()
	}
}

// ReadRules loads and validates the rules. A missing file gives (nil, nil).
func ReadRules(dir string) (*agentcmd.Rules, error) {
	d, err := safefs.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	b, cut, err := d.ReadFile(RulesFile, maxRulesFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", RulesFile, err)
	}
	if cut {
		return nil, fmt.Errorf("%s is too large", RulesFile)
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
