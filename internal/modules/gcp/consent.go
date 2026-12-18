package gcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Consent to run gcloud for a configuration connection is per machine, in
// env.CacheDir/gcloud-consent.json, never in the shared agentctl.yaml. It is
// keyed by connection name and holds a hash of what runs.

const consentFile = "gcloud-consent.json"

func consentValue(conf string) string {
	sum := sha256.Sum256([]byte("gcloud auth print-access-token --configuration " + conf))
	return hex.EncodeToString(sum[:])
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

func hasConsent(env *module.Env, name, conf string) bool {
	return name != "" && readConsent(env)[name] == consentValue(conf)
}

func recordConsent(env *module.Env, name, conf string) error {
	if env.CacheDir == "" {
		return errors.New("no per-machine cache folder")
	}
	m := readConsent(env)
	m[name] = consentValue(conf)
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(env.CacheDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(env.CacheDir, ".gcloud-consent-*")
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
