package control

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment variables that pin the CA for tls:// control URLs.
const (
	CAEnv       = "AGENTCTL_CONTROL_CA"        // path of a PEM file with the CA certificate
	CAPinEnv    = "AGENTCTL_CONTROL_CA_SHA256" // SHA-256 fingerprint of the CA certificate
	defaultPort = "7443"
)

// ErrNoPin is returned for a tls:// URL when no CA is pinned.
var ErrNoPin = errors.New("no pinned CA for tls:// control URL: set AGENTCTL_CONTROL_CA (a PEM file) or AGENTCTL_CONTROL_CA_SHA256 (the CA fingerprint; `agentctl serve ca` prints both)")

// Endpoint is a parsed control URL.
type Endpoint struct {
	Network string // "unix" or "tcp"
	Addr    string // socket path, or host:port
	Host    string // tls only: the name to verify
	TLS     bool
}

// ParseURL parses unix:///path or tls://host[:port].
func ParseURL(raw string) (Endpoint, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Endpoint{}, fmt.Errorf("unsupported control URL %q", raw)
	}
	switch u.Scheme {
	case "unix":
		sock, err := SocketFromURL(raw)
		if err != nil {
			return Endpoint{}, err
		}
		return Endpoint{Network: "unix", Addr: sock}, nil
	case "tls":
		host, port := u.Hostname(), u.Port()
		if host == "" || (u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Endpoint{}, fmt.Errorf("unsupported control URL %q (want tls://host:port)", raw)
		}
		if port == "" {
			port = defaultPort
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return Endpoint{}, fmt.Errorf("unsupported control URL %q: bad port", raw)
		}
		return Endpoint{Network: "tcp", Addr: net.JoinHostPort(host, port), Host: host, TLS: true}, nil
	}
	return Endpoint{}, fmt.Errorf("unsupported control URL %q (want unix:///absolute/path/control.sock or tls://host:port)", raw)
}

// Pin is the client's trust for a tls:// URL: the certificates from a PEM
// file (normally the CA) and/or a SHA-256 fingerprint of the CA certificate
// or of the server's own certificate. System roots are never used.
type Pin struct {
	CAs         []*x509.Certificate
	Fingerprint string // normalised hex, "" if not set
	// Verified, if set, is called with the server's chain once it passed the
	// pin (`agentctl join` keeps the pinned CA this way).
	Verified func(chain []*x509.Certificate)
}

// PinFromEnv reads AGENTCTL_CONTROL_CA and AGENTCTL_CONTROL_CA_SHA256.
func PinFromEnv() (Pin, error) {
	p, err := NewPin(os.Getenv(CAEnv), os.Getenv(CAPinEnv))
	if errors.Is(err, ErrNoPin) {
		return p, err
	}
	if err != nil {
		// name the variable the bad value came from
		if os.Getenv(CAEnv) != "" && strings.Contains(err.Error(), "CA file") {
			return p, fmt.Errorf("%s: %w", CAEnv, err)
		}
		return p, fmt.Errorf("%s: %w", CAPinEnv, err)
	}
	return p, nil
}

// NewPin builds a pin from a PEM file path and/or a fingerprint (either may
// be empty, not both).
func NewPin(caFile, fingerprint string) (Pin, error) {
	var p Pin
	if caFile != "" {
		b, err := os.ReadFile(caFile)
		if err != nil {
			return p, fmt.Errorf("cannot read the CA file: %w", err)
		}
		if p.CAs, err = parsePEMCerts(b); err != nil {
			return p, fmt.Errorf("CA file %s: %w", caFile, err)
		}
	}
	if fingerprint != "" {
		p.Fingerprint = normFingerprint(fingerprint)
		if len(p.Fingerprint) != 64 || strings.Trim(p.Fingerprint, "0123456789abcdef") != "" {
			return p, errors.New("not a SHA-256 fingerprint (64 hex digits)")
		}
	}
	if len(p.CAs) == 0 && p.Fingerprint == "" {
		return p, ErrNoPin
	}
	return p, nil
}

// TLSConfig is the client config for host: TLS 1.3 only, no system roots,
// the server's chain verified against the pin by hand.
func (p Pin) TLSConfig(host string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		MaxVersion: tls.VersionTLS13,
		// Verification is done in VerifyPeerCertificate (the only way to pin
		// by fingerprint); this switch only turns off the default, system-root check.
		InsecureSkipVerify: true, //nolint:gosec
		ServerName:         host,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			return p.verify(raw, host, time.Now())
		},
	}
}

func (p Pin) verify(raw [][]byte, host string, now time.Time) error {
	if len(raw) == 0 {
		return errors.New("tls: server sent no certificate")
	}
	var chain []*x509.Certificate
	for _, r := range raw {
		c, err := x509.ParseCertificate(r)
		if err != nil {
			return fmt.Errorf("tls: bad server certificate: %w", err)
		}
		chain = append(chain, c)
	}
	// Trust anchors. A PEM pin gives them; a fingerprint-only pin picks them
	// from the chain the server sent. Either way, with a fingerprint set only
	// certificates with that SHA-256 qualify, so the fingerprint may name the
	// CA or the server's own (leaf) certificate. A leaf pin means the exact
	// leaf, which must still be in its validity period and valid for host
	// (Verify checks both for a leaf that is its own root).
	anchors := p.CAs
	if len(anchors) == 0 {
		anchors = chain
	}
	roots := x509.NewCertPool()
	n := 0
	for _, a := range anchors {
		if p.Fingerprint != "" && normFingerprint(Fingerprint(a)) != p.Fingerprint {
			continue
		}
		roots.AddCert(a)
		n++
	}
	if n == 0 {
		return errors.New("tls: the server's certificate is not from the pinned CA")
	}
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{
		DNSName: host, Roots: roots, Intermediates: inter, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return fmt.Errorf("tls: the server's certificate is not valid for %s from the pinned CA: %w", host, err)
	}
	if p.Verified != nil {
		p.Verified(chain)
	}
	return nil
}

// dial connects to ep. For tls it completes the handshake, so a trust
// failure is reported as such rather than as a later read error.
func dial(ctx context.Context, ep Endpoint, timeout time.Duration, pin func() (Pin, error)) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	if !ep.TLS {
		c, err := d.DialContext(ctx, "unix", ep.Addr)
		if err != nil {
			return nil, fmt.Errorf("cannot reach agentctl serve at %s (is `agentctl serve` running?): %w", ep.Addr, err)
		}
		return c, nil
	}
	p, err := pin()
	if err != nil {
		return nil, err
	}
	raw, err := d.DialContext(ctx, "tcp", ep.Addr)
	if err != nil {
		return nil, fmt.Errorf("cannot reach agentctl serve at %s (is it running with --listen, and is the port open?): %w", ep.Addr, err)
	}
	c := tls.Client(raw, p.TLSConfig(ep.Host))
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := c.HandshakeContext(hctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("tls handshake with %s failed: %w", ep.Addr, err)
	}
	return c, nil
}

// CheckListenAddr validates a --listen / control.listen value (host:port or
// :port; port 0 is allowed only for tests and cannot be used by Docker agents).
func CheckListenAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q is not host:port (for example :7443)", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("%q has a bad port", addr)
	}
	return nil
}

// ListenPort returns the port of a listen address, or 0 when it is unusable
// for agents (empty or port 0).
func ListenPort(addr string) int {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(port)
	return n
}

// LoopbackOnly reports whether addr binds only the loopback interface.
func LoopbackOnly(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil || h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ParseCerts parses the certificates in PEM data.
func ParseCerts(pem []byte) ([]*x509.Certificate, error) { return parsePEMCerts(pem) }

// Unspecified reports whether addr binds every interface (":7443", 0.0.0.0, ::).
func Unspecified(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsUnspecified()
}
