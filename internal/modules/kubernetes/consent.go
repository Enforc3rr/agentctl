package kubernetes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Consent to run a kubeconfig user's exec plugin is per machine. It lives in
// env.CacheDir/exec-consent.json, never in agentctl.yaml (which is shared and
// committed), and is tied to what runs: a sha256 of the exec spec (apiVersion,
// command, args, env), keyed by connection name and absolute kubeconfig path.
// Change the command and the consent no longer applies.

const (
	nameKey     = "\x00name"
	consentFile = "exec-consent.json"
)

func execHash(e *execSpec) string {
	b, _ := json.Marshal(struct {
		APIVersion string   `json:"apiVersion"`
		Command    string   `json:"command"`
		Args       []string `json:"args"`
		Env        []string `json:"env"`
	}{e.APIVersion, e.Command, e.Args, e.envList()})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func consentKey(name, kubeconfig string) string {
	abs, err := filepath.Abs(kubeconfig)
	if err != nil {
		abs = kubeconfig
	}
	return name + "\x00" + abs
}

func readConsent(env *module.Env) map[string]string {
	m := map[string]string{}
	if env.CacheDir == "" {
		return m
	}
	if b, err := os.ReadFile(filepath.Join(env.CacheDir, consentFile)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// hasConsent reports whether this machine agreed to run exactly this plugin
// for this connection and kubeconfig.
func hasConsent(env *module.Env, name, kubeconfig string, e *execSpec) bool {
	if name == "" || e == nil {
		return false
	}
	return readConsent(env)[consentKey(name, kubeconfig)] == execHash(e)
}

// recordConsent stores the consent atomically with mode 0600.
func recordConsent(env *module.Env, name, kubeconfig string, kc *kubeconfig, user string) error {
	if env.CacheDir == "" {
		return errors.New("no per-machine cache folder")
	}
	var e *execSpec
	for _, u := range kc.Users {
		if u.Name == user {
			e = u.User.Exec
		}
	}
	if e == nil {
		return nil
	}
	m := readConsent(env)
	m[consentKey(name, kubeconfig)] = execHash(e)
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(env.CacheDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(env.CacheDir, ".exec-consent-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(env.CacheDir, consentFile))
}
