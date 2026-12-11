package module

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// CheckEndpoint rejects a config URL that would send credentials over plain
// http to a non-loopback host.
func CheckEndpoint(key, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s %q is not a valid URL", key, raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" || net.ParseIP(h).IsLoopback() {
			return nil
		}
		return fmt.Errorf("%s %q uses plain http to a non-loopback host; use https", key, raw)
	}
	return fmt.Errorf("%s %q: scheme must be https (http only for localhost)", key, raw)
}

// CheckEnvName requires an env var name read from shared config to start with
// AGENTCTL_ or be in the allowlist, so a committed config cannot make agentctl
// read arbitrary variables (cloud credentials, other secrets).
func CheckEnvName(key, name string, allow ...string) error {
	if name == "" || strings.HasPrefix(name, "AGENTCTL_") {
		return nil
	}
	for _, a := range allow {
		if name == a {
			return nil
		}
	}
	return fmt.Errorf("%s %q: env var name must start with AGENTCTL_ (or be one of %s)", key, name, strings.Join(allow, ", "))
}
