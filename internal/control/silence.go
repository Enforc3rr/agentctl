package control

import (
	"encoding/json"
	"os"
	"sort"
	"time"
)

// Pending values of an Episode: the audit entry is about to be (or may have
// been) written, but is not confirmed.
const (
	PendingSilent = "silent"
	PendingBack   = "back"
)

// Episode is one agent's open silence episode.
type Episode struct {
	Since   time.Time `json:"since"`             // last heartbeat before the silence
	Pending string    `json:"pending,omitempty"` // an audit entry for this change is not confirmed
}

// SilenceStore keeps the agents currently in a silence episode, so a serve
// restart does not log the same silence again.
type SilenceStore struct{ Path string }

// Load reads the episodes (an absent or unreadable file means none).
func (s *SilenceStore) Load() map[string]Episode {
	m := map[string]Episode{}
	if data, err := os.ReadFile(s.Path); err == nil {
		if json.Unmarshal(data, &m) != nil || m == nil {
			m = map[string]Episode{}
		}
	}
	return m
}

// Save writes the episodes.
func (s *SilenceStore) Save(m map[string]Episode) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.Path, data, 0o600)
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
// heartbeat (never clocked in, or just restarted) is not silent. Heartbeats
// cannot arrive while serve is down, so silence is measured from the later of
// the last heartbeat and serveStart. It returns the events in id order and
// the new episode set; new episodes carry a Pending mark that the caller
// clears once the audit entry is written.
func DetectSilence(hbs map[string]Heartbeat, running map[string]bool, open map[string]Episode, now time.Time, interval time.Duration, serveStart time.Time) ([]SilenceEvent, map[string]Episode) {
	next := map[string]Episode{}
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
		ep, inEpisode := open[id]
		last := h.Time
		if last.Before(serveStart) {
			last = serveStart
		}
		silent := now.Sub(last) > 3*interval
		if inEpisode && !h.Time.After(ep.Since) {
			silent = true // still no news since the episode began, whatever the outage
		}
		switch {
		case silent && !inEpisode:
			ev = append(ev, SilenceEvent{AgentID: id, Since: h.Time})
			next[id] = Episode{Since: h.Time, Pending: PendingSilent}
		case silent:
			next[id] = ep
		case inEpisode && !h.FirstSeen.After(ep.Since) && h.Time.After(ep.Since):
			ev = append(ev, SilenceEvent{AgentID: id, Back: true, Silent: h.Time.Sub(ep.Since), Since: ep.Since})
			next[id] = Episode{Since: ep.Since, Pending: PendingBack}
		} // else: a later FirstSeen is a new run, so the episode ends quietly
	}
	return ev, next
}
