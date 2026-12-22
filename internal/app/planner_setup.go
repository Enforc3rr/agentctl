package app

import (
	"context"
	"errors"
	"fmt"
	"net"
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
		if _, err := agentrun.DockerKey(kind, spec, secrets); err != nil {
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
	// A step the user has seen keeps the words they saw: a retry after a fix
	// is the same plan (its fingerprint is unchanged).
	for i, st := range steps {
		if d, ok := p.detailSeen[st.ID]; ok && p.setupSeen[st.ID] {
			steps[i].Detail = d
		}
	}
	return steps, nil
}

// runSetup performs one setup step. It returns what to tell the user when it
// stopped for something they can do.
func (p *planner) runSetup(ctx context.Context, s SetupStep, kind string, spec model.ManagedSpec, report func(done, total int, label string)) (*SetupIssue, error) {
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
	case SetupListener:
		if cur := p.a.WS.LiveControl().Listen; control.ListenPort(cur) != 0 {
			if p.serveWait == "" {
				return nil, nil
			}
			// another serve process was asked to restart: carry on only when
			// the new address really answers
			if !serveAnswers(p.serveWait) {
				return &SetupIssue{StepID: s.ID, Restart: restartText(p.serveWait)}, errors.New(restartText(p.serveWait))
			}
			p.serveWait = ""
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
	}
	return id
}

// serveAnswers is whether something accepts connections on a control.listen
// address (a bare ":port" is this machine). Tests replace it.
var serveAnswers = func(listen string) bool {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// restartText is the one sentence for a serve process agentctl does not own.
func restartText(listen string) string {
	return "Another `agentctl serve` is running. Stop it and start `agentctl serve` again so it listens on " + listen + ", then check again."
}
