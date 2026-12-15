package app

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// SecretNames lists the stored secret names (never values).
func (a *App) SecretNames() ([]string, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	return st.SecretNames(), nil
}

// SetSecret stores or replaces a secret. LLM provider keys have their own
// command. It returns whether the secret existed (a rotation).
func (a *App) SetSecret(name, value string) (rotated bool, err error) {
	if strings.HasPrefix(name, "provider/") {
		return false, fmt.Errorf("%s is an LLM provider key: use `agentctl provider set %s`", name, strings.TrimPrefix(name, "provider/"))
	}
	value = strings.TrimRight(value, "\r\n")
	if strings.TrimSpace(name) == "" {
		return false, fmt.Errorf("a secret name is required")
	}
	if value == "" {
		return false, fmt.Errorf("empty secret")
	}
	err = a.WS.Update(func(st *model.State) error {
		_, rotated = st.Secrets[name]
		st.Secrets[name] = value
		action := "secret.set"
		if rotated {
			action = "secret.rotate"
		}
		st.Log(a.Actor(), action, name, "")
		return nil
	})
	return rotated, err
}

// RemoveSecret deletes a secret.
func (a *App) RemoveSecret(name string) error {
	return a.WS.Update(func(st *model.State) error {
		if _, ok := st.Secrets[name]; !ok {
			return fmt.Errorf("no secret %q", name)
		}
		delete(st.Secrets, name)
		st.Log(a.Actor(), "secret.remove", name, "")
		return nil
	})
}
