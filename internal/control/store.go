package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Heartbeat states.
const (
	StateIdle    = "idle"
	StateWorking = "working"
	StateBlocked = "blocked"
)

const maxTask = 200

// ValidState reports whether s is an accepted heartbeat state.
func ValidState(s string) bool {
	return s == StateIdle || s == StateWorking || s == StateBlocked
}

// CleanTask strips control characters and truncates to 200 characters.
func CleanTask(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxTask {
		s = string(r[:maxTask])
	}
	return strings.TrimSpace(s)
}

// Heartbeat is the last thing an agent reported.
type Heartbeat struct {
	State     string    `json:"state"`
	Task      string    `json:"task,omitempty"`
	Time      time.Time `json:"time"`
	FirstSeen time.Time `json:"first_seen"`
}

// Store holds the last heartbeat per agent id in one per-machine file.
type Store struct {
	Path string
	Now  func() time.Time // injectable clock; nil means time.Now
	// Lock, if set, serialises writers across processes.
	Lock func() (func(), error)
	mu   sync.Mutex
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// All reads every agent's last heartbeat (an absent file means none).
func (s *Store) All() (map[string]Heartbeat, error) {
	m := map[string]Heartbeat{}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.Path, err)
	}
	return m, nil
}

// Record stores a heartbeat and reports whether it is the agent's first.
// The caller has already validated state and cleaned task.
func (s *Store) Record(agentID, state, task string) (first bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Lock != nil {
		unlock, err := s.Lock()
		if err != nil {
			return false, err
		}
		defer unlock()
	}
	m, err := s.All()
	if err != nil {
		m = map[string]Heartbeat{} // a corrupt file must not stop clock-in
	}
	now := s.now()
	prev, seen := m[agentID]
	h := Heartbeat{State: state, Task: task, Time: now, FirstSeen: now}
	if seen {
		h.FirstSeen = prev.FirstSeen
	}
	m[agentID] = h
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return false, err
	}
	if err := atomicWrite(s.Path, data, 0o600); err != nil {
		return false, err
	}
	return !seen, nil
}

// Activity is a heartbeat as shown to the operator.
type Activity struct {
	State    string    `json:"state"`
	Task     string    `json:"task,omitempty"`
	LastSeen time.Time `json:"last_seen"`
	Silent   bool      `json:"silent"`
}

// Describe computes an agent's activity. It is silent when the last
// heartbeat is older than 3 times the expected interval.
func Describe(h Heartbeat, now time.Time, interval time.Duration) Activity {
	return Activity{State: h.State, Task: h.Task, LastSeen: h.Time, Silent: now.Sub(h.Time) > 3*interval}
}

// Short renders a table cell: "working 2m ago", "silent 15m".
func (a Activity) Short(now time.Time) string {
	age := Age(now.Sub(a.LastSeen))
	if a.Silent {
		return "silent " + age
	}
	return a.State + " " + age + " ago"
}

// Age renders a duration compactly: 20s, 5m, 3h, 2d.
func Age(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
