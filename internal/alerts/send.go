package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Delivery limits.
const (
	Timeout      = 10 * time.Second // one attempt
	Tries        = 3
	maxRetryWait = 60 * time.Second
	maxURL       = 2048
)

// Target is where one message goes. The URL is a credential: nothing in this
// package prints it, and no error carries it.
type Target struct {
	URL          string
	AllowPrivate bool
}

// DeliveryError says why a send failed, in words that never contain the URL.
type DeliveryError struct {
	Reason string
	Status int // HTTP status, 0 if none
}

func (e *DeliveryError) Error() string { return e.Reason }

// Refused reports an error that is a policy decision (a private address, a
// redirect), not a failure of the other side.
func Refused(err error) bool {
	var de *DeliveryError
	return errors.As(err, &de) && strings.HasPrefix(de.Reason, "refused")
}

func refuse(format string, a ...any) *DeliveryError {
	return &DeliveryError{Reason: "refused: " + fmt.Sprintf(format, a...)}
}

// ValidateURL checks a webhook URL without echoing it: https, a host, no user
// name or password, no fragment. http is accepted only for a loopback host and
// only when the webhook allows private addresses (tests, a local relay).
func ValidateURL(raw string, allowPrivate bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("the URL is empty")
	}
	if len(raw) > maxURL {
		return errors.New("the URL is too long")
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("the URL contains spaces or control characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("that is not a URL (use https://host/path)")
	}
	if u.User != nil {
		return errors.New("the URL must not contain a user name or password")
	}
	host := u.Hostname()
	switch u.Scheme {
	case "https":
	case "http":
		if !(allowPrivate && isLoopbackHost(host)) {
			return errors.New("the URL must use https (http only for a loopback address, with --allow-private)")
		}
	default:
		return errors.New("the URL must use https")
	}
	if host == "" {
		return errors.New("the URL has no host")
	}
	return nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.Unmap().IsLoopback()
}

var blocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"fc00::/7", "2001:db8::/32", "100::/64",
		"2001::/32",      // Teredo: the IPv4 inside is obfuscated, so the whole range is refused
		"64:ff9b:1::/48", // local-use NAT64: not the public well-known prefix, so not judged by the IPv4 inside
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// BlockedAddr reports an address a webhook must not reach by default: loopback,
// private, link-local (which holds the cloud metadata address 169.254.169.254),
// multicast, unspecified and reserved ranges. IPv4 inside IPv6 (mapped, NAT64,
// 6to4) is judged by the IPv4 address inside it.
func BlockedAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if emb, ok := embeddedV4(ip); ok {
		return BlockedAddr(emb)
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func embeddedV4(ip netip.Addr) (netip.Addr, bool) {
	if !ip.Is6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	switch {
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && allZero(b[4:12]): // 64:ff9b::/96
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case b[0] == 0x20 && b[1] == 0x02: // 2002::/16, 6to4
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	case allZero(b[:12]) && !ip.IsUnspecified() && ip != netip.IPv6Loopback(): // ::a.b.c.d, deprecated IPv4-compatible
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	}
	return netip.Addr{}, false
}

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// Sender delivers a body to a Target. The zero value works; the fields are for
// tests.
type Sender struct {
	// Resolve looks a host up (default: the system resolver).
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Sleep waits between tries (default: a timer that ends with ctx).
	Sleep func(ctx context.Context, d time.Duration)
	// TLS replaces the TLS settings (tests trust their own certificate).
	TLS *tls.Config
	// Dial replaces the network dial (tests); the address check still runs first.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (s *Sender) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if s.Resolve != nil {
		return s.Resolve(ctx, host)
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return ips, err
}

func (s *Sender) sleep(ctx context.Context, d time.Duration) {
	if s.Sleep != nil {
		s.Sleep(ctx, d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// dialContext resolves the host itself, refuses blocked addresses (unless the
// webhook allows them) and connects to the address it checked, so the answer
// cannot change between the check and the connection.
func (s *Sender) dialContext(allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, refuse("bad address")
		}
		var ips []netip.Addr
		if ip, err := netip.ParseAddr(host); err == nil {
			ips = []netip.Addr{ip}
		} else if ips, err = s.resolve(ctx, host); err != nil || len(ips) == 0 {
			return nil, &DeliveryError{Reason: "the host name could not be resolved"}
		}
		var lastErr error = refuse("the address is private, loopback or link-local (allow it for this webhook if it is meant)")
		for _, ip := range ips {
			if !allowPrivate && BlockedAddr(ip) {
				continue
			}
			var c net.Conn
			var derr error
			target := net.JoinHostPort(ip.Unmap().String(), port)
			if s.Dial != nil {
				c, derr = s.Dial(ctx, network, target)
			} else {
				d := net.Dialer{Timeout: Timeout}
				c, derr = d.DialContext(ctx, network, target)
			}
			if derr == nil {
				return c, nil
			}
			lastErr = &DeliveryError{Reason: "could not connect"}
		}
		return nil, lastErr
	}
}

func (s *Sender) client(t Target) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil, // a proxy would make the connection, and the address check would not see it
		DialContext:           s.dialContext(t.AllowPrivate),
		TLSClientConfig:       s.TLS,
		TLSHandshakeTimeout:   Timeout,
		ResponseHeaderTimeout: Timeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Send posts body (JSON) to the target: at most 3 tries with a growing pause
// that honours Retry-After, no redirects, 10 seconds per try. The error never
// carries the URL.
func (s *Sender) Send(ctx context.Context, t Target, body []byte) error {
	if err := ValidateURL(t.URL, t.AllowPrivate); err != nil {
		return refuse("%v", err)
	}
	cl := s.client(t)
	defer cl.CloseIdleConnections()
	wait := time.Second
	var last error
	for try := 1; try <= Tries; try++ {
		retryAfter, err := s.once(ctx, cl, t, body)
		if err == nil {
			return nil
		}
		last = err
		if ctx.Err() != nil || Refused(err) || !retryable(err) || try == Tries {
			break
		}
		d := wait
		if retryAfter > 0 {
			d = min(retryAfter, maxRetryWait)
		}
		s.sleep(ctx, d)
		wait *= 2
	}
	return last
}

func retryable(err error) bool {
	var de *DeliveryError
	if !errors.As(err, &de) {
		return true
	}
	return de.Status == 0 || de.Status == 429 || de.Status >= 500
}

func (s *Sender) once(ctx context.Context, cl *http.Client, t Target, body []byte) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(t.URL), bytes.NewReader(body))
	if err != nil {
		return 0, refuse("not a usable URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "agentctl-alerts")
	resp, err := cl.Do(req)
	if err != nil {
		return 0, scrub(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return 0, nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return 0, &DeliveryError{Reason: fmt.Sprintf("refused: the server answered HTTP %d, a redirect (redirects are not followed)", resp.StatusCode), Status: resp.StatusCode}
	}
	return retryAfter(resp.Header.Get("Retry-After")), &DeliveryError{Reason: fmt.Sprintf("the server answered HTTP %d", resp.StatusCode), Status: resp.StatusCode}
}

func retryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if n, err := strconv.Atoi(h); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// scrub turns a transport error into a category. The text of a net/http error
// includes the URL, so none of it is passed on.
func scrub(err error) error {
	var de *DeliveryError
	if errors.As(err, &de) {
		return de
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return &DeliveryError{Reason: "timed out"}
	case errors.Is(err, context.Canceled):
		return &DeliveryError{Reason: "cancelled"}
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "certificate"), strings.Contains(msg, "tls"), strings.Contains(msg, "x509"):
		return &DeliveryError{Reason: "the TLS certificate was not accepted"}
	}
	return &DeliveryError{Reason: "could not connect"}
}
