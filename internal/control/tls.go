package control

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Certificate lifetimes. The CA is long-lived because renewing it changes
// the pin on every remote machine; the server certificate is short-lived and
// renewed automatically.
const (
	caLifetime     = 10 * 365 * 24 * time.Hour
	certLifetime   = 90 * 24 * time.Hour
	RenewBefore    = 30 * 24 * time.Hour // renew a server certificate with this much left
	CAWarnBefore   = 90 * 24 * time.Hour // doctor warns when the CA has this much left
	CAFile         = "control-ca.pem"    // the CA certificate in a Docker agent's credentials folder
	tlsDirName     = "tls"
	caCertName     = "ca.pem"
	caKeyName      = "ca-key.pem"
	serverCertName = "server.pem"
	serverKeyName  = "server-key.pem"
)

// DefaultTLSHosts are always in the server certificate.
var DefaultTLSHosts = []string{"localhost", "127.0.0.1", "::1", "host.docker.internal"}

// CertStore manages the private CA and the server certificate in Dir
// (the workspace's .agentctl/tls). Hosts are the extra names for the
// certificate. Lock, if set, serialises writers across processes; it must
// wait for the lock rather than fail.
type CertStore struct {
	Dir   string
	Hosts []string
	Now   func() time.Time
	Lock  func() (func(), error)

	mu     sync.Mutex
	cached *tls.Certificate
	renew  time.Time
}

func (c *CertStore) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *CertStore) path(name string) string { return filepath.Join(c.Dir, name) }

// CAPath is the CA certificate file.
func (c *CertStore) CAPath() string { return c.path(caCertName) }

// SANs returns the sorted, de-duplicated names the server certificate must hold.
func (c *CertStore) SANs() []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range append(append([]string{}, DefaultTLSHosts...), c.Hosts...) {
		h = strings.TrimSpace(h)
		if ip := net.ParseIP(h); ip != nil {
			h = ip.String()
		}
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

func (c *CertStore) locked(f func() error) error {
	if c.Lock != nil {
		unlock, err := c.Lock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	return f()
}

// EnsureCA creates the CA if it does not exist and returns its certificate.
func (c *CertStore) EnsureCA() (*x509.Certificate, error) {
	var ca *x509.Certificate
	err := c.locked(func() error {
		var err error
		ca, _, err = c.ensureCA()
		return err
	})
	return ca, err
}

func (c *CertStore) ensureCA() (*x509.Certificate, *ecdsa.PrivateKey, error) {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return nil, nil, err
	}
	_ = os.Chmod(c.Dir, 0o700)
	cert, cerr := readCert(c.path(caCertName))
	key, kerr := readKey(c.path(caKeyName))
	if cerr == nil && kerr == nil && cert.IsCA && keyMatches(cert, key) {
		return cert, key, nil
	}
	if (cerr == nil) != (kerr == nil) || (cerr != nil && !errors.Is(cerr, os.ErrNotExist)) {
		return nil, nil, fmt.Errorf("the CA in %s is incomplete or unreadable; delete the folder to start over (remote machines must then re-pin the new CA)", c.Dir)
	}
	if cerr == nil && kerr == nil {
		return nil, nil, fmt.Errorf("the CA key in %s does not match its certificate; delete the folder to start over", c.Dir)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := c.now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "agentctl control CA", Organization: []string{"agentctl"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	// Key first: a certificate without its key is the broken state above.
	if err := writeKey(c.path(caKeyName), key); err != nil {
		return nil, nil, err
	}
	if err := WriteFileAtomic(c.path(caCertName), pemCert(der), 0o644); err != nil {
		return nil, nil, err
	}
	cert, err = x509.ParseCertificate(der)
	return cert, key, err
}

// CertInfo describes the server certificate on disk (for doctor).
type CertInfo struct {
	CA            *x509.Certificate
	Server        *x509.Certificate // nil if there is none yet
	Fingerprint   string            // of the CA
	SANs          []string          // of the server certificate
	NeedsRenewal  bool
	WantSANs      []string
	SANsOutOfDate bool
}

// Info reads the CA and server certificate without creating or changing anything.
func (c *CertStore) Info() (*CertInfo, error) {
	ca, err := readCert(c.path(caCertName))
	if err != nil {
		return nil, err
	}
	info := &CertInfo{CA: ca, Fingerprint: Fingerprint(ca), WantSANs: c.SANs()}
	if srv, err := readCert(c.path(serverCertName)); err == nil {
		info.Server = srv
		info.SANs = certSANs(srv)
		info.SANsOutOfDate = !sameStrings(info.SANs, info.WantSANs)
		info.NeedsRenewal = c.now().After(srv.NotAfter.Add(-RenewBefore))
	}
	return info, nil
}

// Certificate returns the server certificate, creating the CA and the
// certificate if needed and renewing it when the names changed or it is near
// expiry. The result is cached until its renewal time.
func (c *CertStore) Certificate() (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && c.now().Before(c.renew) {
		return c.cached, nil
	}
	var out *tls.Certificate
	var renew time.Time
	err := c.locked(func() error {
		var err error
		out, renew, err = c.ensureServer()
		return err
	})
	if err != nil {
		// Keep serving the certificate we have while it is still valid, so a
		// failing renewal cannot break handshakes (the lock itself waits for
		// other writers, such as `agent start` or `serve ca`).
		if c.cached != nil {
			if leaf, perr := x509.ParseCertificate(c.cached.Certificate[0]); perr == nil && c.now().Before(leaf.NotAfter) {
				c.renew = c.now().Add(time.Minute) // try again in a minute
				return c.cached, nil
			}
		}
		return nil, err
	}
	c.cached, c.renew = out, renew
	return out, nil
}

func (c *CertStore) ensureServer() (*tls.Certificate, time.Time, error) {
	ca, caKey, err := c.ensureCA()
	if err != nil {
		return nil, time.Time{}, err
	}
	now := c.now()
	want := c.SANs()
	if leaf, err := readCert(c.path(serverCertName)); err == nil {
		if key, kerr := readKey(c.path(serverKeyName)); kerr == nil && keyMatches(leaf, key) &&
			sameStrings(certSANs(leaf), want) && !now.After(leaf.NotAfter.Add(-RenewBefore)) && leaf.CheckSignatureFrom(ca) == nil {
			if pair, perr := tls.LoadX509KeyPair(c.path(serverCertName), c.path(serverKeyName)); perr == nil {
				return &pair, leaf.NotAfter.Add(-RenewBefore), nil
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, time.Time{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "agentctl serve", Organization: []string{"agentctl"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(certLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, h := range want {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, time.Time{}, err
	}
	// Certificate first, key last: a crash in between leaves a mismatched
	// pair, which the next call notices and regenerates (all readers of the
	// pair hold the store lock, so none sees the gap).
	chain := append(pemCert(der), pemCert(ca.Raw)...)
	if err := WriteFileAtomic(c.path(serverCertName), chain, 0o644); err != nil {
		return nil, time.Time{}, err
	}
	if err := writeKey(c.path(serverKeyName), key); err != nil {
		return nil, time.Time{}, err
	}
	pair, err := tls.LoadX509KeyPair(c.path(serverCertName), c.path(serverKeyName))
	if err != nil {
		return nil, time.Time{}, err
	}
	return &pair, tmpl.NotAfter.Add(-RenewBefore), nil
}

// ServerConfig is the listener's TLS 1.3 config. Certificates are looked up
// on every handshake, so renewal needs no restart.
func ServerConfig(get func() (*tls.Certificate, error)) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		MaxVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return get()
		},
	}
}

// StaticCertificate loads a bring-your-own certificate pair and the CA that
// signed it. The CA is required: clients (and Docker agents) pin it, so it
// must really sign the certificate, be valid for localhost, and be a CA.
// It returns the certificate getter and the CA certificate PEM.
func StaticCertificate(certFile, keyFile, caFile string) (func() (*tls.Certificate, error), []byte, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("load --tls-cert/--tls-key: %w", err)
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return nil, nil, fmt.Errorf("read --tls-ca: %w", err)
	}
	cas, err := parsePEMCerts(caPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("--tls-ca: %w", err)
	}
	roots := x509.NewCertPool()
	for _, c := range cas {
		roots.AddCert(c)
	}
	inter := x509.NewCertPool()
	var leaf *x509.Certificate
	for i, der := range pair.Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, nil, fmt.Errorf("--tls-cert: %w", err)
		}
		if i == 0 {
			leaf = c
		} else {
			inter.AddCert(c)
		}
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return nil, nil, fmt.Errorf("--tls-cert is not signed by --tls-ca (or is expired): %w", err)
	}
	return func() (*tls.Certificate, error) { return &pair, nil }, caPEM, nil
}

// Fingerprint is the SHA-256 of a certificate, as lower-case hex with colons.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	h := hex.EncodeToString(sum[:])
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// normFingerprint lower-cases and strips "sha256:" and separators.
func normFingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.NewReplacer(":", "", " ", "", "-", "").Replace(s)
	return s
}

// ReadCAPEM returns the CA certificate PEM.
func (c *CertStore) ReadCAPEM() ([]byte, error) { return os.ReadFile(c.path(caCertName)) }

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return n.Add(n, big.NewInt(1))
}

func pemCert(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func writeKey(path string, k *ecdsa.PrivateKey) error {
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600)
}

func readKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: no PEM data", path)
	}
	return x509.ParseECPrivateKey(blk.Bytes)
}

// readCert reads the first certificate in a PEM file.
func readCert(path string) (*x509.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	certs, err := parsePEMCerts(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return certs[0], nil
}

func parsePEMCerts(b []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("no certificate in PEM data")
	}
	return out, nil
}

func keyMatches(c *x509.Certificate, k *ecdsa.PrivateKey) bool {
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	return ok && pub.Equal(&k.PublicKey)
}

func certSANs(c *x509.Certificate) []string {
	var out []string
	out = append(out, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		out = append(out, ip.String())
	}
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
