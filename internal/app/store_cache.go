package app

import (
	"sync"
	"time"
)

// storeSnap is the last known state of the module store. Looking for
// accounts runs the modules' own Discover (files, and on a Google VM the
// metadata server), which can be slow, so screens never do it while drawing or
// handling a key: they read this, and a background command refreshes it.
type storeSnap struct {
	mu    sync.Mutex
	rows  []ModuleRow
	accts map[string][]Account
	have  bool
	at    time.Time
	busy  bool
	again bool // a refresh was asked for while one ran
}

// StoreSnapshot is the last known module store. have is false until the first
// RefreshStore finished. It never looks for anything.
func (a *App) StoreSnapshot() (rows []ModuleRow, accts map[string][]Account, have bool, at time.Time) {
	s := &a.snap
	s.mu.Lock()
	defer s.mu.Unlock()
	rows = append([]ModuleRow(nil), s.rows...)
	accts = map[string][]Account{}
	for k, v := range s.accts {
		accts[k] = append([]Account(nil), v...)
	}
	return rows, accts, s.have, s.at
}

// RefreshStore looks again (it can take seconds: run it in the background).
// A second call while one runs returns at once.
func (a *App) RefreshStore() {
	s := &a.snap
	s.mu.Lock()
	if s.busy {
		s.again = true // one more look when this one ends: what it read may be stale already
		s.mu.Unlock()
		return
	}
	s.busy = true
	s.mu.Unlock()
	for {
		a.refreshOnce()
		s.mu.Lock()
		if !s.again {
			s.busy = false
			s.mu.Unlock()
			return
		}
		s.again = false
		s.mu.Unlock()
	}
}

func (a *App) refreshOnce() {
	s := &a.snap
	rows := a.ModuleStore()
	accts := map[string][]Account{}
	for i, r := range rows {
		if r.Untrusted || !r.HasAccounts {
			continue
		}
		as, _ := a.Accounts(r.Name)
		accts[r.Name] = as
		if len(as) == 0 {
			if st, err := a.ConnectStep(r.Name); err == nil && st != nil {
				rows[i].None = Printable(st.Empty)
			}
		}
	}
	s.mu.Lock()
	s.rows, s.accts, s.have, s.at = rows, accts, true, time.Now()
	s.mu.Unlock()
}

// PatchStoreOn changes one module's switch in the snapshot, so the screen
// shows it at once without looking for anything.
func (a *App) PatchStoreOn(name string, on bool) {
	s := &a.snap
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].Name == name {
			s.rows[i].On = on
		}
	}
}

// CachedFound is how many accounts the last look found on this machine for
// the module (0 before the first look).
func (a *App) CachedFound(mod string) int {
	s := &a.snap
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ac := range s.accts[mod] {
		if !ac.Connected {
			n++
		}
	}
	return n
}
