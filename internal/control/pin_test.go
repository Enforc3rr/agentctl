package control

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func chainOf(t *testing.T, cs *CertStore) (der [][]byte, leaf, ca *x509.Certificate) {
	t.Helper()
	pair, err := cs.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ = x509.ParseCertificate(pair.Certificate[0])
	ca, _ = x509.ParseCertificate(pair.Certificate[1])
	return pair.Certificate, leaf, ca
}

func TestPinVerify(t *testing.T) {
	real := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
	forgedStore := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
	realChain, realLeaf, realCA := chainOf(t, real)
	forgedChain, forgedLeaf, _ := chainOf(t, forgedStore)
	now := time.Now()
	fpLeaf, fpCA := normFingerprint(Fingerprint(realLeaf)), normFingerprint(Fingerprint(realCA))
	_ = forgedLeaf

	good := Pin{}
	cases := []struct {
		name  string
		pin   Pin
		chain [][]byte
		host  string
		at    time.Time
		ok    bool
	}{
		{"CA pem, real chain", Pin{CAs: []*x509.Certificate{realCA}}, realChain, "localhost", now, true},
		{"CA fingerprint, real chain", Pin{Fingerprint: fpCA}, realChain, "127.0.0.1", now, true},
		{"leaf fingerprint, real chain", Pin{Fingerprint: fpLeaf}, realChain, "localhost", now, true},
		{"leaf fingerprint, leaf only", Pin{Fingerprint: fpLeaf}, realChain[:1], "localhost", now, true},
		{"leaf pem, leaf only", Pin{CAs: []*x509.Certificate{realLeaf}}, realChain[:1], "localhost", now, true},
		{"leaf pin, wrong host", Pin{Fingerprint: fpLeaf}, realChain, "other.example", now, false},
		{"leaf pin, expired", Pin{Fingerprint: fpLeaf}, realChain, "localhost", now.Add(100 * 24 * time.Hour), false},
		{"leaf pin, not yet valid", Pin{Fingerprint: fpLeaf}, realChain, "localhost", now.Add(-48 * time.Hour), false},
		{"CA pin, wrong host", Pin{Fingerprint: fpCA}, realChain, "other.example", now, false},
		// forged leaf from another CA, with the real CA (or real leaf) appended
		{"forged leaf + real CA, CA pem", Pin{CAs: []*x509.Certificate{realCA}}, [][]byte{forgedChain[0], realChain[1]}, "localhost", now, false},
		{"forged leaf + real CA, CA fingerprint", Pin{Fingerprint: fpCA}, [][]byte{forgedChain[0], realChain[1]}, "localhost", now, false},
		{"forged leaf + real leaf, leaf fingerprint", Pin{Fingerprint: fpLeaf}, [][]byte{forgedChain[0], realChain[0]}, "localhost", now, false},
		{"forged leaf + real leaf and CA, leaf fingerprint", Pin{Fingerprint: fpLeaf}, [][]byte{forgedChain[0], realChain[0], realChain[1]}, "localhost", now, false},
		{"forged chain entirely", Pin{Fingerprint: fpCA}, forgedChain, "localhost", now, false},
		{"fingerprint of nothing in the chain", Pin{Fingerprint: strings.Repeat("0", 64)}, realChain, "localhost", now, false},
		{"pem and a fingerprint that disagree", Pin{CAs: []*x509.Certificate{realCA}, Fingerprint: fpLeaf}, realChain, "localhost", now, false},
	}
	_ = good
	for _, c := range cases {
		err := c.pin.verify(c.chain, c.host, c.at)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestLeafFingerprintHandshake(t *testing.T) {
	f := startTLS(t)
	pair, _ := f.cs.Certificate()
	leaf, _ := x509.ParseCertificate(pair.Certificate[0])
	t.Setenv(CAPinEnv, Fingerprint(leaf))
	if err := f.hb(); err != nil {
		t.Fatalf("leaf fingerprint pin: %v", err)
	}
}

func TestStaticCertificateNeedsCA(t *testing.T) {
	dir := shortDir(t)
	cs := &CertStore{Dir: filepath.Join(dir, "tls")}
	if _, err := cs.Certificate(); err != nil {
		t.Fatal(err)
	}
	other := &CertStore{Dir: filepath.Join(dir, "other")}
	if _, err := other.EnsureCA(); err != nil {
		t.Fatal(err)
	}
	get, caPEM, err := StaticCertificate(cs.path(serverCertName), cs.path(serverKeyName), cs.CAPath())
	if err != nil || get == nil || !strings.Contains(string(caPEM), "BEGIN CERTIFICATE") {
		t.Fatalf("matching CA refused: %v", err)
	}
	if _, _, err := StaticCertificate(cs.path(serverCertName), cs.path(serverKeyName), other.CAPath()); err == nil {
		t.Fatal("a CA that did not sign the certificate was accepted")
	}
	if _, _, err := StaticCertificate(cs.path(serverCertName), cs.path(serverKeyName), filepath.Join(dir, "missing.pem")); err == nil {
		t.Fatal("missing CA file accepted")
	}
}

// Many handshakes while the certificate is being renewed by several stores
// (as `serve`, `agent start` and `serve ca` are) never fail.
func TestConcurrentRenewalHandshakes(t *testing.T) {
	dir := filepath.Join(shortDir(t), "tls")
	var lmu sync.Mutex // stands in for the cross-process lock: it waits
	lock := func() (func(), error) { lmu.Lock(); return lmu.Unlock, nil }
	var cmu sync.Mutex
	clock := time.Now().Add(-70 * 24 * time.Hour) // renewal falls due after the third step, with certificates that are valid now
	now := func() time.Time { cmu.Lock(); defer cmu.Unlock(); return clock }
	mk := func() *CertStore { return &CertStore{Dir: dir, Now: now, Lock: lock} }
	server := mk()
	tl, err := tls.Listen("tcp", "127.0.0.1:0", ServerConfig(server.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	go func() {
		for {
			c, err := tl.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _ = c.(*tls.Conn).Handshake() }()
		}
	}()
	if _, err := server.Certificate(); err != nil {
		t.Fatal(err)
	}
	caPEM, _ := os.ReadFile(server.CAPath())
	cas, _ := parsePEMCerts(caPEM)
	pin := Pin{CAs: cas}

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	stop := make(chan struct{})
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, err := tls.Dial("tcp", tl.Addr().String(), pin.TLSConfig("localhost"))
				if err != nil {
					errs <- err
					return
				}
				c.Close()
			}
		}()
	}
	// Other stores (agent start, serve ca) keep touching the files, and time
	// passes beyond the renewal point so the certificate is regenerated.
	for i := 0; i < 3; i++ {
		cmu.Lock()
		clock = clock.Add(20 * 24 * time.Hour)
		cmu.Unlock()
		other := mk()
		other.Hosts = []string{"extra" + string(rune('a'+i)) + ".example"} // rewrites the files
		_, _ = other.Certificate()
		_, _ = mk().EnsureCA()
		time.Sleep(150 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatalf("handshake failed during renewal: %v", err)
	default:
	}
}

func TestCertificateKeepsServingWhenLockFails(t *testing.T) {
	cs := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
	now := time.Now()
	cs.Now = func() time.Time { return now }
	first, err := cs.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	cs.Lock = func() (func(), error) { return nil, os.ErrPermission }
	now = now.Add(70 * 24 * time.Hour) // past renewal, but not expired
	got, err := cs.Certificate()
	if err != nil || string(got.Certificate[0]) != string(first.Certificate[0]) {
		t.Fatalf("did not keep the valid certificate: %v", err)
	}
}
