package app

import (
	"os"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// NetworkInfo is the per-machine network listener setting and the CA
// fingerprint remote clients pin.
type NetworkInfo struct {
	Listen                 string
	TLSHosts               []string
	TLSCert, TLSKey, TLSCA string
	// Fingerprint is "sha256:..." of the CA, or "" until it exists (the
	// generated CA is created the first time serve starts with a listener).
	Fingerprint string
}

// Network reads the listener settings (control.json) and the CA fingerprint.
// It creates nothing.
func (a *App) Network() NetworkInfo {
	c := a.WS.LiveControl()
	n := NetworkInfo{Listen: c.Listen, TLSHosts: c.TLSHosts, TLSCert: c.TLSCert, TLSKey: c.TLSKey, TLSCA: c.TLSCA}
	if c.Listen == "" {
		return n
	}
	if c.TLSCert != "" {
		if b, err := os.ReadFile(c.TLSCA); err == nil {
			if cas, err := control.ParseCerts(b); err == nil && len(cas) > 0 {
				n.Fingerprint = "sha256:" + control.Fingerprint(cas[0])
			}
		}
		return n
	}
	if info, err := a.CertStore().Info(); err == nil {
		n.Fingerprint = "sha256:" + info.Fingerprint
	}
	return n
}

// RestartBuiltinServe stops the in-process serve (if any) and starts it again,
// so a changed listener setting takes effect. It reports false when serve is
// not the built-in one (a separate `agentctl serve` must be restarted by hand).
func (a *App) RestartBuiltinServe(logf func(format string, args ...any)) (bool, error) {
	if !a.HasBuiltinServe() {
		return false, nil
	}
	a.StopBuiltinServe()
	_, err := a.StartBuiltinServe(logf)
	return true, err
}
