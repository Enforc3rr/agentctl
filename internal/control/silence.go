package control

import (
	"encoding/json"
	"os"
	"sort"
	"time"
)

// SilenceStore keeps the agents currently in a silence episode, so a serve
// restart does not log the same silence again. The value is the time of the
// last heartbeat before the silence.
type SilenceStore struct{ Path string }

// Load reads the episodes (an absent or unreadable file means none).
func (s *SilenceStore) Load() map[string]time.Time {
	m := map[string]time.Time{}
	if data, err := os.ReadFile(s.Path); err == nil {
		if json.Unmarshal(data, &m) != nil || m == nil {
			m = map[string]time.Time{}
		}
	}
	return m
}

// Save writes the episodes.
func (s *SilenceStore) Save(m map[string]time.Time) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(s.Path, data, 0o600)
}

// SilenceEvent is one change to report: an agent went silent, or came back
// after Silent (the time between its last heartbeat before the gap and the
// first one after).
type SilenceEvent struct {
	AgentID string
	Back    bool
	Silent  time.Duration // for Back: how long it was silent
	Since   time.Time     // last heartbeat before the silence
}

// DetectSilence compares running agents' heartbeats with the open episodes.
// running holds the ids of agents that are running; an agent without a
// heartbeat (never clocked in, or just restarted) is not silent. It returns
// the events in id order and the new episode set.
func DetectSilence(hbs map[string]Heartbeat, running map[string]bool, open map[string]time.Time, now time.Time, interval time.Duration) ([]SilenceEvent, map[string]time.Time) {
	next := map[string]time.Time{}
	var ev []SilenceEvent
	ids := make([]string, 0, len(hbs))
	for id := range hbs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		h := hbs[id]
		if !running[id] {
			continue
		}
		since, inEpisode := open[id]
		if Describe(h, now, interval).Silent {
			if !inEpisode {
				ev = append(ev, SilenceEvent{AgentID: id, Since: h.Time})
				since = h.Time
			}
			next[id] = since
		} else if inEpisode && !h.FirstSeen.After(since) && h.Time.After(since) { // a later FirstSeen is a new run
			ev = append(ev, SilenceEvent{AgentID: id, Back: true, Silent: h.Time.Sub(since), Since: since})
		}
	}
	return ev, next
}
