package control

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

// Network-listener limits.
//
// Failed-auth throttle: maxFails failures from one source inside failWindow
// block that source for blockFor. A blocked source is not cut off: it still
// gets one short, single-request connection at a time, so a client that
// authenticates keeps working (on Docker Desktop and behind any NAT every
// container shares one source address, and a flood of bad requests from one
// of them must not lock out the others). Only unauthenticated attempts are
// cheap to refuse; an authenticated connection is never refused.
//
// Pre-auth concurrency: a source may hold at most maxPreAuthPerIP connections
// that have not yet authenticated (maxPreAuthBlocked once blocked), and the
// network listener has its own connection cap (maxRemoteConns), so it can
// never use up the slots of the local socket.
const (
	maxFails          = 10
	failWindow        = time.Minute
	blockFor          = time.Minute
	maxTracked        = 4096
	maxRemoteConns    = 32
	maxPreAuthPerIP   = 8
	maxPreAuthBlocked = 2
	pruneEvery        = 30 * time.Second
)

type ipState struct {
	fails   []time.Time
	blocked time.Time // zero, or when the block ends
	pre     int       // connections not yet authenticated
	last    time.Time // last activity, for eviction
}

type authThrottle struct {
	mu          sync.Mutex
	now         func() time.Time
	m           map[string]*ipState
	maxPreAuth  int
	maxTracked  int
	maxPreBlock int
}

func newThrottle(now func() time.Time) *authThrottle {
	if now == nil {
		now = time.Now
	}
	return &authThrottle{now: now, m: map[string]*ipState{}, maxPreAuth: maxPreAuthPerIP, maxTracked: maxTracked, maxPreBlock: maxPreAuthBlocked}
}

// throttleKey is the identity a source is throttled under: an IPv4 address
// (IPv4-mapped IPv6 normalised to it) or the /64 of an IPv6 address, because
// one host usually owns a whole /64.
func throttleKey(host string) string {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// remoteIP is the throttle key of a connection's remote address.
func remoteIP(c net.Conn) string {
	h, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return throttleKey(c.RemoteAddr().String())
	}
	return throttleKey(h)
}

func (t *authThrottle) state(ip string, now time.Time) *ipState {
	s := t.m[ip]
	if s == nil {
		if len(t.m) >= t.maxTracked {
			t.evict()
		}
		s = &ipState{}
		t.m[ip] = s
	}
	s.last = now
	return s
}

// evict makes room: the least recently active entry with no open pre-auth
// connection and no block goes first; failing that, the block ending soonest.
func (t *authThrottle) evict() {
	var victim string
	var oldest time.Time
	for ip, s := range t.m {
		if s.pre == 0 && s.blocked.IsZero() && (victim == "" || s.last.Before(oldest)) {
			victim, oldest = ip, s.last
		}
	}
	if victim == "" {
		var soonest time.Time
		for ip, s := range t.m {
			if s.pre == 0 && (victim == "" || s.blocked.Before(soonest)) {
				victim, soonest = ip, s.blocked
			}
		}
	}
	if victim != "" {
		delete(t.m, victim)
	}
}

// begin registers a new unauthenticated connection from ip. ok is false when
// the source holds too many already; restricted is true while it is blocked
// (the caller gives it a short deadline and a single request).
func (t *authThrottle) begin(ip string) (ok, restricted bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.state(ip, now)
	restricted = now.Before(s.blocked)
	limit := t.maxPreAuth
	if restricted {
		limit = t.maxPreBlock
	}
	if s.pre >= limit {
		return false, restricted
	}
	s.pre++
	return true, restricted
}

// release ends the pre-auth state of one connection (it authenticated or closed).
func (t *authThrottle) release(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.m[ip]; s != nil && s.pre > 0 {
		s.pre--
	}
}

// blockedNow reports whether ip is blocked.
func (t *authThrottle) blockedNow(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.m[ip]
	return s != nil && t.now().Before(s.blocked)
}

// fail records a failed authentication (a bad token, a failed handshake, a
// timeout or a hang-up before authenticating). It returns true when this
// failure starts a block, so the caller logs one summary line.
func (t *authThrottle) fail(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.state(ip, now)
	if now.Before(s.blocked) {
		return false
	}
	keep := s.fails[:0]
	for _, f := range s.fails {
		if now.Sub(f) < failWindow {
			keep = append(keep, f)
		}
	}
	s.fails = append(keep, now)
	if len(s.fails) >= maxFails {
		s.blocked = now.Add(blockFor)
		s.fails = nil
		return true
	}
	return false
}

// prune drops entries with nothing left to remember. It runs on a timer.
func (t *authThrottle) prune() {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for ip, s := range t.m {
		live := s.pre > 0 || now.Before(s.blocked)
		for _, f := range s.fails {
			if now.Sub(f) < failWindow {
				live = true
			}
		}
		if !live {
			delete(t.m, ip)
		}
	}
}
