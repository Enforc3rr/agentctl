package control

import (
	"net"
	"sync"
	"time"
)

// Failed-auth throttling for the network listener: maxFails failures from one
// IP inside failWindow block that IP for blockFor. Blocked connections are
// closed at accept, before any TLS work.
const (
	maxFails   = 10
	failWindow = time.Minute
	blockFor   = time.Minute
	maxTracked = 4096
)

type ipState struct {
	fails   []time.Time
	blocked time.Time // zero, or when the block ends
}

type authThrottle struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*ipState
}

func newThrottle(now func() time.Time) *authThrottle {
	if now == nil {
		now = time.Now
	}
	return &authThrottle{now: now, m: map[string]*ipState{}}
}

// remoteIP is the IP part of a connection's remote address.
func remoteIP(c net.Conn) string {
	h, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return h
}

// blockedNow reports whether new connections from ip are being refused.
func (t *authThrottle) blockedNow(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.m[ip]
	if s == nil {
		return false
	}
	if now := t.now(); now.Before(s.blocked) {
		return true
	}
	return false
}

// fail records a failed authentication. It returns true when this failure
// starts a block, so the caller logs one summary line.
func (t *authThrottle) fail(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.m[ip]
	if s == nil {
		if len(t.m) >= maxTracked {
			t.prune(now)
			if len(t.m) >= maxTracked {
				return false // table full of live entries: do not grow it
			}
		}
		s = &ipState{}
		t.m[ip] = s
	}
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

func (t *authThrottle) prune(now time.Time) {
	for ip, s := range t.m {
		live := now.Before(s.blocked)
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
