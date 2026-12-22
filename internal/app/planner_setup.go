package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Setup steps of a plan (plan 0048). A docker agent needs Docker, an image
// and the listener. The review never shows an error for what agentctl can set
// up: each becomes a step that runs after ctrl+s, before any role or agent is
// created.

// checkDockerFn is CheckDocker; tests replace it.
var checkDockerFn = CheckDocker

// sandboxLabel names the harness and tools of an image in plain words.
func sandboxLabel(s images.Spec) string {
	n := "Claude Code"
	if s.Kind == model.KindCodex {
		n = "Codex"
	}
	parts := []string{n}
	for _, t := range s.Tools {
		for _, k := range images.Tools() {
			if k.ID == t {
				parts = append(parts, k.Label)
			}
		}
	}
	return strings.Join(parts, ", ")
}

// approxImageMB is a rough size for the "first time only" line.
func approxImageMB(s images.Spec) int {
	mb := 800
	if s.Kind == model.KindCodex {
		mb = 700
	}
	for _, t := range s.Tools {
		if t == "gcloud" {
			mb += 400
		}
	}
	return mb
}

func sizeText(mb int) string {
	if mb >= 1000 {
		return fmt.Sprintf("%.1f GB", float64(mb)/1000)
	}
	return fmt.Sprintf("%d MB", (mb+50)/100*100)
}

// listenerStepTitle is the plan text of the listener step.
func (p *planner) listenerStepTitle(ctx context.Context) string {
	port := control.ListenPort(p.a.WS.LiveControl().Listen)
	if port == 0 {
		if p.listenPort == 0 {
			p.listenPort = control.ListenPort(p.a.PlanListenerSetup(ctx, "").Listen)
		}
		port = p.listenPort
	}
	if port == 0 {
		port = DefaultDockerPort
	}
	return fmt.Sprintf("Let containers on this machine reach agentctl (port %d)", port)
}

// dockerSetup works out the setup steps a docker agent needs and the key
// problem, if any. It builds nothing and changes nothing.
func (p *planner) dockerSetup(ctx context.Context, kind string, spec model.ManagedSpec, secrets map[string]string) (steps []SetupStep, err error) {
	ds := checkDockerFn(ctx)
	_, b, err := p.a.ManagedImage(kind, "", spec.Commands)
	if err != nil {
		return nil, err
	}
	var needs ManagedNeeds
	if ds.State == DockerReady {
		if _, _, needs, err = p.a.preflightManaged(kind, "docker", "", spec, secrets, false); err != nil {
			return nil, err
		}
	} else {
		// Docker is not usable: the image and listener cannot be checked, so
		// they are listed as they will probably be needed. The key is still checked.
		needs.Image = b
		needs.Listener = control.ListenPort(p.a.WS.LiveControl().Listen) == 0
		if _, err := agentrun.DockerKey(kind, spec, secrets, p.a.claudeChoice()); err != nil {
			return nil, err
		}
	}
	if ds.State != DockerReady || p.sticky(SetupDocker) {
		steps = append(steps, SetupStep{ID: SetupDocker, Title: "Get Docker ready", Detail: DockerProblemText(ds.State)})
		if ds.State == DockerReady {
			steps[0].Detail = "Docker is ready"
		}
	}
	if needs.Image != nil || p.sticky(SetupImage) {
		if b != nil {
			steps = append(steps, SetupStep{ID: SetupImage, Title: "Set up the agent's sandbox: " + sandboxLabel(b.Spec),
				Detail: "first time only, about " + sizeText(approxImageMB(b.Spec)) + "; built on this machine"})
		}
	}
	if needs.Listener || p.sticky(SetupListener) {
		steps = append(steps, SetupStep{ID: SetupListener, Title: p.listenerStepTitle(ctx),
			Detail: "so the agent in the container can talk to this machine"})
	}
	if b != nil && (p.sticky(SetupReach) || !p.reachKnownOK(b.Tag)) {
		steps = append(steps, SetupStep{ID: SetupReach, Title: reachStepTitle,
			Detail: "a short test container connects to agentctl, so a firewall that blocks it is found now"})
	}
	// A step the user has seen keeps the words they saw: a retry after a fix
	// is the same plan (its fingerprint is unchanged).
	for i, st := range steps {
		if d, ok := p.detailSeen[st.ID]; ok && p.setupSeen[st.ID] {
			steps[i].Detail = d
		}
	}
	return steps, nil
}

// reachStepTitle is the plan text of the reach check.
const reachStepTitle = "Check that the agent can reach agentctl"

// reachKnownOK is whether a recent check for this listener and image passed.
func (p *planner) reachKnownOK(image string) bool {
	r, ok := p.a.CachedReach(image)
	return ok && r.State == ReachOK
}

// runSetup performs one setup step. It returns what to tell the user when it
// stopped for something they can do.
func (p *planner) runSetup(ctx context.Context, s SetupStep, kind string, spec model.ManagedSpec, report func(done, total int, label string)) (*SetupIssue, error) {
	if isAccountStep(s.ID) {
		return p.runAccountStep(strings.TrimPrefix(s.ID, "account:"))
	}
	switch s.ID {
	case SetupDocker:
		ds := checkDockerFn(ctx)
		if ds.State == DockerReady {
			return nil, nil
		}
		fix := DockerFixFor(ds.State, SystemFixEnv())
		return &SetupIssue{StepID: s.ID, Docker: &DockerIssue{State: ds.State, Detail: ds.Detail, Fix: fix}}, errors.New(fix.Problem)
	case SetupImage:
		_, b, err := p.a.ManagedImage(kind, "", spec.Commands)
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, nil
		}
		res, err := p.a.EnsureImage(ctx, b, func(ip ImageProgress) { report(ip.Done, ip.Total, ip.Label) })
		if err != nil {
			iss := &SetupIssue{StepID: s.ID, BuildLog: BuildLogPath(), Plain: "Setting up the sandbox did not finish. The setup log has the details."}
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				iss.Plain = "Setting up the sandbox was stopped."
			}
			if ds := checkDockerFn(ctx); ds.State != DockerReady && ctx.Err() == nil {
				iss.Docker = &DockerIssue{State: ds.State, Detail: ds.Detail, Fix: DockerFixFor(ds.State, SystemFixEnv())}
			}
			return iss, err
		}
		p.probeImage = res.Tag
		return nil, nil
	case SetupReach:
		if p.noChat {
			return nil, nil
		}
		_, b, err := p.a.ManagedImage(kind, "", spec.Commands)
		if err != nil || b == nil {
			return nil, nil
		}
		r := p.a.CheckReach(ctx, b.Tag, true)
		switch r.State {
		case ReachBlocked:
			return &SetupIssue{StepID: s.ID, Fix: r.Fix}, errors.New(r.Problem)
		case ReachNoServe, ReachProblem:
			return &SetupIssue{StepID: s.ID, Restart: r.Problem}, errors.New(r.Problem)
		}
		return nil, nil
	case SetupListener:
		if cur := p.a.WS.LiveControl().Listen; control.ListenPort(cur) != 0 {
			if p.serveWait == "" {
				return nil, nil
			}
			// serve was asked to restart (or could not): carry on only when
			// the new address really answers
			if p.a.HasBuiltinServe() {
				if _, err := p.a.RestartBuiltinServe(nil); err != nil {
					return nil, fmt.Errorf("the address %s is saved, but serve could not restart on it: %w", p.serveWait, err)
				}
			}
			switch probeServe(p.a, p.serveWait) {
			case serveOther:
				msg := portTakenText(p.serveWait)
				return &SetupIssue{StepID: s.ID, Restart: msg}, errors.New(msg)
			case serveNothing:
				return &SetupIssue{StepID: s.ID, Restart: restartText(p.serveWait)}, errors.New(restartText(p.serveWait))
			}
			p.serveWait, p.partial = "", nil
			return nil, nil
		}
		ls := p.a.PlanListenerSetup(ctx, p.probeImage)
		// the review named a port: use that one when it is still free, so the
		// words the user saw stay true
		if h, pt, err := net.SplitHostPort(ls.Listen); err == nil && p.listenPort != 0 && strconv.Itoa(p.listenPort) != pt && canListen(net.JoinHostPort(h, strconv.Itoa(p.listenPort))) {
			ls.Note = strings.ReplaceAll(ls.Note, "port "+pt, "port "+strconv.Itoa(p.listenPort))
			ls.Listen = net.JoinHostPort(h, strconv.Itoa(p.listenPort))
		}
		if ls.NeedsConfirm && !p.listenerOK {
			return &SetupIssue{StepID: s.ID, Confirm: ls.Note}, errors.New("this needs your yes: it opens a port to your network")
		}
		r, err := p.a.ApplyListenerSetup(ls, p.listenerOK, nil)
		if r.Listen != "" && (err != nil || r.OtherServe) {
			// control.listen was written before this stopped: say so, and make
			// a retry restart serve and check it instead of calling it done
			p.serveWait = r.Listen
			p.partial = append(p.partial, "The address "+r.Listen+" was saved as control.listen.")
		}
		if err != nil {
			return nil, err
		}
		if r.OtherServe {
			// stop here: an agent started now could not connect
			p.serveWait = r.Listen
			return &SetupIssue{StepID: s.ID, Restart: restartText(r.Listen)}, errors.New(restartText(r.Listen))
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unknown setup step %q", s.ID)
}

// runSetupSteps runs the plan's setup steps in order; done ones are skipped.
// idx is the plan index of the first one. It returns false and fills res when
// one stops.
func (p *planner) runSetupSteps(ctx context.Context, pl *Plan, kind string, spec model.ManagedSpec, progress func(PlanProgress), res *PlanResult, step func(string) error, ok func(string) error, failed func(string, error) (*PlanResult, error)) (*PlanResult, error, bool) {
	for _, s := range pl.Setup {
		text := s.Title
		if p.isDone(s.ID, p.setupKey(s.ID, kind, spec)) {
			progress(PlanProgress{Index: s.Step, Step: text, State: StepDone})
			continue
		}
		if err := step(text); err != nil {
			r, e := failed(text, err)
			return r, e, false
		}
		start := time.Now()
		progress(PlanProgress{Index: s.Step, Step: text, State: StepRunning})
		var lastD, lastT int
		var lastL string
		iss, err := p.runSetup(ctx, s, kind, spec, func(done, total int, label string) {
			if done == lastD && total == lastT && label == lastL {
				return // nothing new
			}
			lastD, lastT, lastL = done, total, label
			progress(PlanProgress{Index: s.Step, Step: text, State: StepRunning, Done: done, Total: total, Label: label, Elapsed: time.Since(start)})
		})
		if err != nil {
			progress(PlanProgress{Index: s.Step, Step: text, State: StepFailed, Elapsed: time.Since(start)})
			r, e := failed(text, err)
			if r != nil {
				r.Issue = iss
			}
			return r, e, false
		}
		p.markDone(s.ID, p.setupKey(s.ID, kind, spec))
		progress(PlanProgress{Index: s.Step, Step: text, State: StepDone, Elapsed: time.Since(start)})
		if err := ok(text); err != nil {
			r, e := failed(text, err)
			return r, e, false
		}
	}
	return nil, nil, true
}

// sticky is whether a setup step stays in the plan once it was shown or done:
// a retry after a fix must run the same plan the user reviewed.
func (p *planner) sticky(id string) bool {
	_, done := p.setupDone[id]
	return done || p.setupSeen[id]
}

// setupKey is what a setup step is for right now: a finished step counts as
// done only while this is unchanged (the agent kind or tools give another image
// tag, another listen address means the listener must be looked at again).
func (p *planner) setupKey(id, kind string, spec model.ManagedSpec) string {
	switch id {
	case SetupImage:
		if _, b, err := p.a.ManagedImage(kind, "", spec.Commands); err == nil && b != nil {
			return b.Tag
		}
		return "none"
	case SetupListener:
		return p.a.WS.LiveControl().Listen
	case SetupReach:
		if _, b, err := p.a.ManagedImage(kind, "", spec.Commands); err == nil && b != nil {
			return p.a.WS.LiveControl().Listen + "|" + b.Tag
		}
	}
	return id
}

// serveProbe is what answers on a control.listen address.
type serveProbe int

const (
	serveNothing serveProbe = iota // nothing accepts connections
	serveOurs                      // agentctl serve: the TLS handshake is verified against this workspace's CA
	serveOther                     // something else is on the port
)

// probeServe tells whether it is our serve that answers: it connects, then
// does a TLS 1.3 handshake verified against the CA that agents pin (the
// client code of internal/control), with a short timeout. A bare ":port" is
// this machine. Tests replace it.
var probeServe = func(a *App, listen string) serveProbe {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return serveNothing
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 2*time.Second)
	if err != nil {
		return serveNothing
	}
	defer c.Close()
	ca, err := a.ControlCAPEM("")
	if err != nil {
		return serveOther
	}
	f, err := os.CreateTemp("", "ca-*.pem")
	if err != nil {
		return serveOther
	}
	defer os.Remove(f.Name())
	_, _ = f.Write(ca)
	f.Close()
	pin, err := control.NewPin(f.Name(), "")
	if err != nil {
		return serveOther
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	// no name check: the chain must come from our CA, whatever address it is reached by
	tc := tls.Client(c, pin.TLSConfig(""))
	if err := tc.Handshake(); err != nil {
		return serveOther
	}
	return serveOurs
}

// restartText is the one sentence for a serve process agentctl does not own.
func restartText(listen string) string {
	return "Another `agentctl serve` is running. Stop it and start `agentctl serve` again so it listens on " + listen + ", then check again."
}

// portTakenText is for a port that something other than agentctl serve holds.
func portTakenText(listen string) string {
	return "The port in " + listen + " is taken by another program, not by agentctl serve. Stop that program, or choose another address with `agentctl config set control.listen ADDRESS`, then check again."
}
