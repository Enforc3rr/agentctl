package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// ScheduleChange is a change to an agent's schedule; nil fields stay as they
// are. Setting Every clears At and Days, and the other way round.
type ScheduleChange struct {
	Every, At, Days, Session *string
	Pause, Resume, Off       bool
}

func (a *App) agentDir(id string) string { return a.WS.LocalPath("agents", id) }

// managedAgent finds a managed agent's id and folder.
func (a *App) managedAgent(st *model.State, ref string) (*model.Agent, string, error) {
	ag, err := st.Agent(ref)
	if err != nil {
		return nil, "", err
	}
	if ag.Managed == nil {
		return nil, "", fmt.Errorf("agent %s is not a managed agent (schedules and transcripts belong to launched agents)", ag.Name)
	}
	return ag, a.agentDir(ag.ID), nil
}

// controlMode is the mode of the files a running supervisor reads: a
// container's user is not the one writing them.
func controlMode(ag *model.Agent) os.FileMode {
	if ag.Runtime.Type == "docker" {
		return 0o644
	}
	return 0o600
}

// SetSchedule changes the schedule of a managed agent, records it in the audit
// log and tells a running supervisor at once (no restart). It returns the new
// schedule (nil when off).
func (a *App) SetSchedule(ref string, c ScheduleChange) (*model.Schedule, error) {
	var out *model.Schedule
	var ag *model.Agent
	err := a.WS.Update(func(st *model.State) error {
		var err error
		if ag, _, err = a.managedAgent(st, ref); err != nil {
			return err
		}
		m := ag.Managed
		if c.Off {
			if m.Schedule == nil {
				return errors.New("the agent has no schedule")
			}
			m.Schedule, out = nil, nil
			st.Log(a.Actor(), "agent.schedule", ag.Name, "off")
			return nil
		}
		s := model.Schedule{Session: model.SessionFresh}
		if m.Schedule != nil {
			s = *m.Schedule
			s.Days = append([]string(nil), s.Days...)
		}
		if c.Every != nil {
			s.Every, s.At, s.Days = *c.Every, "", nil
		}
		if c.At != nil {
			s.At, s.Every = *c.At, ""
		}
		if c.Days != nil {
			d, err := model.ParseDays(*c.Days)
			if err != nil {
				return err
			}
			s.Days = d
		}
		if c.Session != nil {
			s.Session = *c.Session
		}
		if c.Pause || c.Resume {
			if m.Schedule == nil && c.Every == nil && c.At == nil {
				return errors.New("the agent has no schedule to pause or resume")
			}
			s.Paused = c.Pause
		}
		if m.Schedule == nil && c.Every == nil && c.At == nil {
			return errors.New("give --every or --at to schedule the agent")
		}
		s.Normalize()
		if strings.TrimSpace(m.Task) == "" {
			return errors.New("a schedule needs a task: what should the agent do on each run? (the agent has none)")
		}
		if err := s.Validate(); err != nil {
			return err
		}
		m.Schedule, out = &s, &s
		st.Log(a.Actor(), "agent.schedule", ag.Name, s.Describe()+", session "+s.Session)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ag.Status == model.StatusRunning {
		if werr := agentrun.WriteScheduleFile(a.agentDir(ag.ID), out, controlMode(ag)); werr != nil {
			return out, fmt.Errorf("saved, but the running agent was not told (restart it to apply): %w", werr)
		}
	}
	return out, nil
}

// ScheduleInfo describes an agent's schedule and, if it is running, when the
// next run is due.
type ScheduleInfo struct {
	Schedule *model.Schedule  `json:"schedule"`
	Task     string           `json:"task"`
	Running  bool             `json:"running"`
	Next     time.Time        `json:"next,omitzero"`
	Last     *transcript.Meta `json:"last,omitempty"`
	// Dir is the agent's folder (its transcripts are in Dir/transcripts).
	Dir string `json:"dir"`
}

// ScheduleInfo returns the schedule of an agent.
func (a *App) ScheduleInfo(ref string) (*ScheduleInfo, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, dir, err := a.managedAgent(st, ref)
	if err != nil {
		return nil, err
	}
	info := &ScheduleInfo{Schedule: ag.Managed.Schedule, Task: ag.Managed.Task, Running: ag.Status == model.StatusRunning, Dir: dir}
	if m, ok := transcript.Latest(dir); ok {
		info.Last = &m
	}
	if s := info.Schedule; s != nil && info.Running && !s.Paused {
		now := a.now()
		if info.Next = s.NextAfter(now, agentrun.ReadLastStart(dir), agentrun.ReadLastOccurrence(dir)); info.Next.Before(now) {
			info.Next = now
		}
	}
	return info, nil
}

// ListRuns returns the newest runs of an agent first (all if limit <= 0).
func (a *App) ListRuns(ref string, limit int) ([]transcript.Meta, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	_, dir, err := a.managedAgent(st, ref)
	if err != nil {
		return nil, err
	}
	return transcript.List(dir, limit), nil
}

// RunView is one run to read: its entry, events and the neighbouring run ids.
type RunView struct {
	Meta       transcript.Meta    `json:"run"`
	Events     []transcript.Event `json:"events"`
	Prev, Next string             `json:"-"`
}

// ReadRun reads a run by id or "last". The id is validated; nothing outside
// the agent's transcripts folder can be read.
func (a *App) ReadRun(ref, run string) (*RunView, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	_, dir, err := a.managedAgent(st, ref)
	if err != nil {
		return nil, err
	}
	id, err := transcript.Resolve(dir, run)
	if err != nil {
		if errors.Is(err, transcript.ErrNoRun) && (run == "" || run == "last") {
			return nil, errors.New("the agent has no runs yet")
		}
		return nil, err
	}
	m, evs, err := transcript.Read(dir, id)
	if err != nil {
		return nil, err
	}
	return &RunView{Meta: m, Events: evs, Prev: transcript.Neighbour(dir, id, -1), Next: transcript.Neighbour(dir, id, 1)}, nil
}

// CountRuns is how many runs are kept for the agent (0 for an agent that is
// not managed).
func (a *App) CountRuns(ref string) int {
	st, err := a.Load()
	if err != nil {
		return 0
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return 0
	}
	return transcript.Count(a.agentDir(ag.ID))
}

// DeleteRuns deletes one run (id) or every run ("all") and says so in the audit
// log. It returns how many were deleted.
func (a *App) DeleteRuns(ref, run string) (int, error) {
	st, err := a.Load()
	if err != nil {
		return 0, err
	}
	ag, dir, err := a.managedAgent(st, ref)
	if err != nil {
		return 0, err
	}
	n := 0
	if run == "all" {
		if n, err = transcript.DeleteAll(dir); err != nil {
			return n, err
		}
	} else {
		id, err := transcript.Resolve(dir, run)
		if err != nil {
			return 0, err
		}
		if err := transcript.Delete(dir, id); err != nil {
			return 0, err
		}
		n = 1
	}
	_ = a.WS.Update(func(st *model.State) error {
		st.Log(a.Actor(), "agent.runs.delete", ag.Name, fmt.Sprintf("%d run(s): %s", n, run))
		return nil
	})
	return n, nil
}

// RunNow asks the running supervisor for one scheduled run, now. It works
// while the schedule is paused.
func (a *App) RunNow(ref string) error {
	var ag *model.Agent
	var dir string
	err := a.WS.Update(func(st *model.State) error {
		var err error
		if ag, dir, err = a.managedAgent(st, ref); err != nil {
			return err
		}
		if ag.Managed.Schedule == nil {
			return errors.New("the agent has no schedule: set one with `agentctl agent schedule " + ag.Name + " --every 5m`")
		}
		if ag.Status != model.StatusRunning {
			return fmt.Errorf("agent %s is not running: start it with `agentctl agent start %s`", ag.Name, ag.Name)
		}
		st.Log(a.Actor(), "agent.run-now", ag.Name, "")
		return nil
	})
	if err != nil {
		return err
	}
	return agentrun.RequestRunNow(dir, controlMode(ag))
}

// LatestRuns maps agent ids to their newest run, for the agent list.
func (a *App) LatestRuns(st *model.State) map[string]transcript.Meta {
	out := map[string]transcript.Meta{}
	for _, ag := range st.Agents {
		if ag.Managed == nil {
			continue
		}
		if l := transcript.Recent(a.agentDir(ag.ID), 1); len(l) > 0 {
			out[ag.ID] = l[0]
		}
	}
	return out
}

// NextRuns says when each running, scheduled, unpaused agent runs next (for the
// agents list: it reads two small files per agent, not the state).
func (a *App) NextRuns(st *model.State) map[string]time.Time {
	out := map[string]time.Time{}
	now := a.now()
	for _, ag := range st.Agents {
		if ag.Managed == nil || ag.Managed.Schedule == nil || ag.Managed.Schedule.Paused || ag.Status != model.StatusRunning {
			continue
		}
		dir := a.agentDir(ag.ID)
		next := ag.Managed.Schedule.NextAfter(now, agentrun.ReadLastStart(dir), agentrun.ReadLastOccurrence(dir))
		if next.Before(now) {
			next = now
		}
		out[ag.ID] = next
	}
	return out
}
