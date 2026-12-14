package app

import (
	"fmt"
	"strings"

	"filippo.io/age"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// TeamList returns the members who can decrypt the workspace.
func (a *App) TeamList() []workspace.Recipient {
	return append([]workspace.Recipient(nil), a.WS.Config.Recipients...)
}

// TeamAdd adds a member and re-encrypts the state to them.
func (a *App) TeamAdd(name, key string) error {
	name, key = strings.TrimSpace(name), strings.TrimSpace(key)
	if name == "" {
		return fmt.Errorf("a name is required")
	}
	if _, err := age.ParseX25519Recipient(key); err != nil {
		return fmt.Errorf("not an age public key: %w", err)
	}
	return a.WS.UpdateConfigState(func(cfg *workspace.Config, st *model.State) error {
		for _, r := range cfg.Recipients {
			if r.Name == name || r.Key == key {
				return fmt.Errorf("%s is already a member", r.Name)
			}
		}
		cfg.Recipients = append(cfg.Recipients, workspace.Recipient{Name: name, Key: key})
		st.Log(a.Actor(), "team.add", name, key)
		return nil
	})
}

// TeamRemove removes a member and re-encrypts without them. It returns the
// secret names they could read (to rotate) and whether it was you.
func (a *App) TeamRemove(name string) (secrets []string, self bool, err error) {
	err = a.WS.UpdateConfigState(func(cfg *workspace.Config, st *model.State) error {
		var keep []workspace.Recipient
		found := false
		for _, r := range cfg.Recipients {
			if r.Name == name {
				found = true
				self = r.Key == a.WS.PublicKey() && len(cfg.Recipients) > 1
				continue
			}
			keep = append(keep, r)
		}
		if !found {
			return fmt.Errorf("no member %q", name)
		}
		if len(keep) == 0 {
			return fmt.Errorf("cannot remove the last member")
		}
		cfg.Recipients = keep
		st.Log(a.Actor(), "team.remove", name, "")
		secrets = st.SecretNames()
		return nil
	})
	return secrets, self, err
}
