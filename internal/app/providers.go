package app

import (
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"os/exec"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// ProviderKeyStatus says whether a provider's API key is stored. It never
// carries any part of the key.
type ProviderKeyStatus struct {
	Name  string     `json:"name"`
	Set   bool       `json:"set"`
	SetAt *time.Time `json:"set_at,omitempty"`
}

// ProviderKeys lists every provider with whether its key is set and when it
// was last set or rotated (from the audit log).
func (a *App) ProviderKeys() ([]ProviderKeyStatus, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	return ProviderKeysIn(st), nil
}

// ProviderKeysIn is ProviderKeys for a state that is already loaded.
func ProviderKeysIn(st *model.State) []ProviderKeyStatus {
	var out []ProviderKeyStatus
	for _, p := range model.Providers {
		r := ProviderKeyStatus{Name: p}
		if _, ok := st.Secrets[model.ProviderSecret(p)]; ok {
			r.Set = true
			for _, e := range st.Audit { // the last set or rotate
				if e.Target == p && (e.Action == "provider.set" || e.Action == "provider.rotate") {
					t := e.Time
					r.SetAt = &t
				}
			}
		}
		out = append(out, r)
	}
	return out
}

// ValidateKey trims an API key and rejects an empty one or one with spaces
// or control characters.
func ValidateKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", errors.New("empty key")
	}
	if strings.IndexFunc(key, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return "", errors.New("a key is one word: this one contains spaces or control characters")
	}
	return key, nil
}

func checkProvider(name string) error {
	if !model.ValidProvider(name) {
		return fmt.Errorf("unknown provider %q (use %s)", name, strings.Join(model.Providers, ", "))
	}
	return nil
}

// SetProviderKey stores (or rotates) a provider's API key in the encrypted
// state. The audit entry names the provider only.
func (a *App) SetProviderKey(name, key string) (rotated bool, err error) {
	if err := checkProvider(name); err != nil {
		return false, err
	}
	if key, err = ValidateKey(key); err != nil {
		return false, err
	}
	err = a.WS.Update(func(st *model.State) error {
		sec := model.ProviderSecret(name)
		_, rotated = st.Secrets[sec]
		st.Secrets[sec] = key
		if name == model.ProviderAnthropic {
			recordFirstSignIn(st, agentrun.SignInAPIKey)
		}
		action := "provider.set"
		if rotated {
			action = "provider.rotate"
		}
		st.Log(a.Actor(), action, name, "")
		return nil
	})
	if err == nil && name == model.ProviderAnthropic {
		a.signInNote(agentrun.SignInAPIKey, false)
	}
	return rotated, err
}

// recordFirstSignIn records the way Claude Code agents in Docker sign in when
// the first credential is stored. It never changes a recorded choice: who pays
// changes only on purpose (`claude token use`, or the review's i).
func recordFirstSignIn(st *model.State, method string) {
	if st.ClaudeSignIn() != "" {
		return
	}
	// a workspace from before the choice was recorded: agents already use the
	// credential that was there, and keep it
	if method == agentrun.SignInSubscription && st.Secrets[model.ProviderSecret(model.ProviderAnthropic)] != "" {
		method = agentrun.SignInAPIKey
	}
	st.Claude = &model.ClaudeSettings{SignIn: method}
}

// signInNote tells, through the notice channel, what the agents will do next
// after a credential for Claude Code was stored or removed. It says nothing
// when nothing changes for them.
func (a *App) signInNote(method string, removed bool) {
	st, err := a.Load()
	if err != nil {
		return
	}
	name := map[string]string{agentrun.SignInSubscription: "your Claude subscription", agentrun.SignInAPIKey: "your Anthropic API key"}
	other := agentrun.SignInSubscription
	if method == agentrun.SignInSubscription {
		other = agentrun.SignInAPIKey
	}
	cur := st.ClaudeSignIn()
	switch {
	case removed && cur == method:
		msg := "Claude Code agents in Docker are set to sign in with " + name[method] + ", which is gone now: they will not start until you store it again or switch with `agentctl claude token use " + other + "`."
		if _, err := agentrun.ClaudeSignIn(st.Secrets, other); err == nil {
			msg += " " + name[other] + " is stored but is not used unless you switch."
		}
		a.notice(msg)
	case !removed && cur != "" && cur != method:
		a.notice("Claude Code agents in Docker keep signing in with " + name[cur] + ". To use " + name[method] + " instead: `agentctl claude token use " + method + "`.")
	}
}

// RemoveProviderKey deletes a provider's API key.
func (a *App) RemoveProviderKey(name string) error {
	if err := checkProvider(name); err != nil {
		return err
	}
	err := a.WS.Update(func(st *model.State) error {
		sec := model.ProviderSecret(name)
		if _, ok := st.Secrets[sec]; !ok {
			return fmt.Errorf("no %s key is stored", name)
		}
		delete(st.Secrets, sec)
		st.Log(a.Actor(), "provider.remove", name, "")
		return nil
	})
	if err == nil && name == model.ProviderAnthropic {
		a.signInNote(agentrun.SignInAPIKey, true)
	}
	return err
}

// SetClaudeToken stores (or replaces) the Claude subscription token that
// claude-code agents in Docker sign in with. The audit entry holds no part of it.
func (a *App) SetClaudeToken(token string) (replaced bool, err error) {
	if token, err = ValidateKey(token); err != nil {
		return false, err
	}
	err = a.WS.Update(func(st *model.State) error {
		_, replaced = st.Secrets[model.ClaudeTokenSecret]
		st.Secrets[model.ClaudeTokenSecret] = token
		recordFirstSignIn(st, agentrun.SignInSubscription)
		st.Log(a.Actor(), "claude.token.set", "claude", "")
		return nil
	})
	if err == nil {
		a.signInNote(agentrun.SignInSubscription, false)
	}
	return replaced, err
}

// RemoveClaudeToken deletes the stored token.
func (a *App) RemoveClaudeToken() error {
	err := a.WS.Update(func(st *model.State) error {
		if _, ok := st.Secrets[model.ClaudeTokenSecret]; !ok {
			return errors.New("no Claude token is stored")
		}
		delete(st.Secrets, model.ClaudeTokenSecret) // the recorded choice stays
		st.Log(a.Actor(), "claude.token.remove", "claude", "")
		return nil
	})
	if err == nil {
		a.signInNote(agentrun.SignInSubscription, true)
	}
	return err
}

// ClaudeTokenSet says whether a token is stored.
func (a *App) ClaudeTokenSet() (bool, error) {
	st, err := a.Load()
	if err != nil {
		return false, err
	}
	return st.Secrets[model.ClaudeTokenSecret] != "", nil
}

// ClaudeSignInStored is whether claude-code agents in Docker have a way to sign
// in: the recorded one is stored, or only one of the two is.
func ClaudeSignInStored(st *model.State) bool {
	m, err := agentrun.ClaudeSignIn(st.Secrets, st.ClaudeSignIn())
	return err == nil && m != ""
}

// ClaudeCLIOnHost is whether `claude` is on PATH, so `claude setup-token` can
// be offered; without it only an API key is.
func ClaudeCLIOnHost() bool {
	_, err := exec.LookPath("claude")
	return err == nil
}

// SetClaudeSignIn remembers which stored credential Claude Code agents in
// Docker use ("subscription" or "apikey") when both are stored. The one picked
// must be stored.
func (a *App) SetClaudeSignIn(method string) error {
	return a.WS.Update(func(st *model.State) error {
		switch method {
		case agentrun.SignInSubscription:
			if st.Secrets[model.ClaudeTokenSecret] == "" {
				return &SignInNeeded{Method: method, Provider: model.ProviderAnthropic}
			}
		case agentrun.SignInAPIKey:
			if st.Secrets[model.ProviderSecret(model.ProviderAnthropic)] == "" {
				return &SignInNeeded{Method: method, Provider: model.ProviderAnthropic}
			}
		default:
			return errors.New(`the sign-in is "subscription" or "apikey"`)
		}
		st.Claude = &model.ClaudeSettings{SignIn: method}
		st.Log(a.Actor(), "claude.signin.set", "claude", method)
		return nil
	})
}

// SignInNeeded is returned when the way to sign in that was asked for is not
// stored yet: store it (the TUI asks for it in a hidden field), then ask again.
type SignInNeeded struct {
	Method   string // "subscription" or "apikey"
	Provider string
}

func (e *SignInNeeded) Error() string {
	if e.Method == SignInSubscription {
		return "no Claude token is stored yet: run `agentctl claude token set`"
	}
	return "no " + e.Provider + " API key is stored yet: run `agentctl provider set " + e.Provider + "`"
}

// claudeChoice is the recorded sign-in of Claude Code agents in Docker.
func (a *App) claudeChoice() string {
	st, err := a.Load()
	if err != nil {
		return ""
	}
	return st.ClaudeSignIn()
}
