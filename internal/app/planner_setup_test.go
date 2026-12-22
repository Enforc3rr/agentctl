package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/workspace"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
)

const dockerReq = `{"intent":"deploy","message":"ok","modules":[],"agent":{"kind":"claude-code","runtime":"docker","instructions":"Check the VMs."}}`

// dockerWorld is a fake docker whose state the test controls: the daemon
// answers or not, the build works or not, and what it was asked to build.
type dockerWorld struct {
	dir   string
	reach int // curl's exit code of the reach check container (0: our serve answered)
}

func newDockerWorld(t *testing.T, t0 *App) *dockerWorld {
	t.Helper()
	w := &dockerWorld{dir: t.TempDir()}
	w.write("daemon", "up")
	w.write("build", "ok")
	script := `#!/bin/sh
D='` + w.dir + `'
echo "$@" >> "$D/calls"
case "$1" in
version) if [ "$(cat $D/daemon)" = up ]; then echo 27; else echo 'Cannot connect to the Docker daemon' >&2; exit 1; fi ;;
image) if [ -f "$D/built" ]; then echo "agentctl $(cat $D/built)"; else echo 'Fehler' >&2; exit 1; fi ;;
build)
  if [ "$(cat $D/build)" = ok ]; then
    echo '#1 [fetch 1/2] FROM debian'; echo '#2 [harness 2/2] RUN fetch'; echo '#1 DONE 1s'; echo '#2 DONE 2s'
    for a in "$@"; do case "$a" in io.agentctl.dockerfile-sha256=*) echo "${a#*=}" > "$D/built" ;; esac; done
  elif [ "$(cat $D/build)" = hang ]; then echo '#1 [fetch 1/2] FROM debian'; exec sleep 30
  else echo '#2 ERROR: curl: (6) Could not resolve host: registry.npmjs.org'; exit 1; fi ;;
*) exit 1 ;;
esac
`
	p := filepath.Join(w.dir, "docker")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", p)
	// the listener: a bridge address that is bindable here
	oldGW, oldHost, oldCan := dockerBridgeGateway, hostGatewayIP, canListen
	dockerBridgeGateway = func() (string, error) { return "127.0.0.1", nil }
	hostGatewayIP = func() string { return "" }
	canListen = func(string) bool { return true }
	t.Cleanup(func() { dockerBridgeGateway, hostGatewayIP, canListen = oldGW, oldHost, oldCan })
	// the reach check: a container reaches serve unless a test says otherwise
	oldProbe, oldFW, oldBr, oldPS, oldFl, oldLP := reachProbe, firewall, bridgeIface, probeServe, dockerFlavor, listenProblem
	listenProblem = func(string) string { return "" }
	dockerFlavor = func() string { return "" }
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { return w.reach, "", nil }
	firewall = func() string { return "ufw" }
	bridgeIface = func() string { return "docker0" }
	probeServe = func(*App, string) serveProbe { return serveOurs }
	ResetReachCache()
	t.Cleanup(func() {
		reachProbe, firewall, bridgeIface, probeServe, dockerFlavor, listenProblem = oldProbe, oldFW, oldBr, oldPS, oldFl, oldLP
		ResetReachCache()
	})
	return w
}

func (w *dockerWorld) write(name, v string) {
	_ = os.WriteFile(filepath.Join(w.dir, name), []byte(v), 0o644)
}
func (w *dockerWorld) builds() int {
	b, _ := os.ReadFile(filepath.Join(w.dir, "calls"))
	return strings.Count(string(b), "build --progress")
}

// dockerPlan walks a docker claude-code request to its review.
func dockerPlan(t *testing.T, a *App, be *scripted, signIn bool) Planner {
	t.Helper()
	be.answers = []string{dockerReq}
	if signIn {
		noKeys(t, a)
	}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "monitor my VMs in docker with claude code")
	if err != nil {
		t.Fatal(err)
	}
	if signIn {
		if turn.Question == nil || turn.Question.ID != SignInQuestionID {
			t.Fatalf("expected the sign-in question, got %+v", turn)
		}
		if _, err := a.SetClaudeToken("tok-secret-value"); err != nil {
			t.Fatal(err)
		}
		if turn, err = p.Answer(ctx, SignInQuestionID, SignInSubscription); err != nil {
			t.Fatal(err)
		}
	}
	if turn.Question == nil || turn.Question.ID != "agent.modules" {
		t.Fatalf("expected the modules question, got %+v", turn)
	}
	if turn, err = p.Answer(ctx, "agent.modules", "none"); err != nil || turn.Plan == nil {
		t.Fatalf("no plan: %+v %v", turn, err)
	}
	return p
}

// noKeys removes the stored provider key: a fresh workspace has none.
func noKeys(t *testing.T, a *App) {
	t.Helper()
	if err := a.WS.Update(func(st *model.State) error {
		delete(st.Secrets, model.ProviderSecret("anthropic"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func setupIDs(pl *Plan) string {
	var ids []string
	for _, s := range pl.Setup {
		ids = append(ids, s.ID)
	}
	return strings.Join(ids, ",")
}

func TestFreshWorkspaceDockerReviewHasNoErrors(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	p := dockerPlan(t, a, be, true)
	pl := p.Plan()
	if len(pl.Errors) != 0 {
		t.Fatalf("errors in a fresh workspace: %v", pl.Errors)
	}
	// docker ready, no image, no listener, a sign-in stored: three setup steps (image, listener, reach), before the agent
	if setupIDs(pl) != "image,listener,reach" {
		t.Fatalf("setup %s steps %v", setupIDs(pl), pl.Steps)
	}
	if !strings.Contains(pl.Steps[0], "Set up the agent's sandbox: Claude Code") || !strings.Contains(pl.Steps[1], "reach agentctl") || !strings.Contains(pl.Steps[2], "Check that the agent can reach") || !strings.HasPrefix(pl.Steps[3], "Create agent") {
		t.Fatalf("steps %v", pl.Steps)
	}
	if !strings.Contains(pl.Setup[0].Detail, "first time only") {
		t.Fatalf("detail %q", pl.Setup[0].Detail)
	}
	for _, e := range pl.Errors {
		if strings.Contains(e, "image build") {
			t.Fatal("the review must not tell the user to build an image")
		}
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("created before ctrl+s")
	}
}

func TestExecuteRunsSetupThenCreates(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	p := dockerPlan(t, a, be, true)
	var got []PlanProgress
	var mu sync.Mutex
	res, err := p.Execute(context.Background(), func(pp PlanProgress) { mu.Lock(); got = append(got, pp); mu.Unlock() })
	if err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if w.builds() != 1 {
		t.Fatalf("builds %d", w.builds())
	}
	if a.WS.LiveControl().Listen == "" {
		t.Fatal("listener not set")
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-code-1")
	if err != nil || ag.Runtime.Type != "docker" || !strings.HasPrefix(ag.Runtime.Image, "agentctl/claude-code:") || ag.Runtime.Image == "agentctl/claude-code:local" {
		t.Fatalf("agent %+v %v", ag, err)
	}
	// every step ran, in the order of the plan, and the build reported N of M
	order, sub := []int{}, false
	for _, pp := range got {
		if pp.State == StepRunning && pp.Total == 0 {
			order = append(order, pp.Index)
		}
		if pp.Total == 2 && pp.Done >= 1 && pp.Label != "" {
			sub = true
		}
	}
	for i := 1; i < len(order); i++ {
		if order[i] < order[i-1] {
			t.Fatalf("out of order: %v", order)
		}
	}
	if !sub {
		t.Fatalf("no sub-progress in %+v", got)
	}
	if strings.Contains(strings.Join(res.Created, "|"), "tok-secret") {
		t.Fatal("a secret in the result")
	}
}

func TestDockerStoppedStopsBeforeCreatingThenRetryCarriesOn(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	w.write("daemon", "down")
	p := dockerPlan(t, a, be, true)
	pl := p.Plan()
	if len(pl.Errors) != 0 || setupIDs(pl) != "docker,image,listener,reach" {
		t.Fatalf("plan: errors %v setup %s", pl.Errors, setupIDs(pl))
	}
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "Get Docker ready" || res.Issue == nil || res.Issue.Docker == nil || res.Issue.Docker.State != DockerStopped {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Issue.Docker.Fix.Problem == "" || res.Issue.Docker.Fix.Note == "" {
		t.Fatalf("no words for the fix: %+v", res.Issue.Docker.Fix)
	}
	if st, _ := a.Load(); len(st.Agents) != 0 || len(st.Roles) != 0 {
		t.Fatal("something was created")
	}
	// the user starts Docker; the same plan carries on, the image is built once
	w.write("daemon", "up")
	res, err = p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("retry: %+v %v", res, err)
	}
	if w.builds() != 1 {
		t.Fatalf("builds %d", w.builds())
	}
	if st, _ := a.Load(); len(st.Agents) != 1 {
		t.Fatal("no agent after the retry")
	}
}

func TestDockerMissingOffersLocalWithAWarningThatMustBeAccepted(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	t.Setenv("AGENTCTL_DOCKER", filepath.Join(t.TempDir(), "no-docker"))
	p := dockerPlan(t, a, be, true)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Issue == nil || res.Issue.Docker == nil || res.Issue.Docker.State != DockerNoBinary {
		t.Fatalf("%+v %v", res, err)
	}
	// never automatic: the runtime is still docker until the user asks
	if p.Plan().Agent.Runtime != "docker" {
		t.Fatal("switched on its own")
	}
	pl, err := p.Edit("no_docker", "true")
	if err != nil || pl.Agent.Runtime != "local" || len(pl.Setup) != 0 {
		t.Fatalf("%+v %v", pl, err)
	}
	if !strings.Contains(strings.Join(pl.Warnings, "|"), "can read what you can read") {
		t.Fatalf("warnings %v", pl.Warnings)
	}
	if _, err := p.Execute(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "accepted") {
		t.Fatalf("the warning must be accepted first: %v", err)
	}
}

func TestImageBuildFailureKeepsThePlanAndRetryDoesNotRepeatFinishedSteps(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	w.write("build", "fail")
	p := dockerPlan(t, a, be, true)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || !strings.HasPrefix(res.Failed, "Set up the agent's sandbox") || res.Err == nil || !strings.Contains(res.Err.Error(), "Could not resolve host") {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("an agent exists after a failed setup")
	}
	if p.Plan() == nil {
		t.Fatal("the plan was lost")
	}
	if a.WS.LiveControl().Listen != "" {
		t.Fatal("the listener was set before the image: the order is image first")
	}
	w.write("build", "ok")
	res, err = p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("retry %+v %v", res, err)
	}
	// a second retry-like call on a finished plan builds nothing more
	if w.builds() != 2 {
		t.Fatalf("builds %d, want 2 (one failed, one good)", w.builds())
	}
}

func TestCancellingTheBuildCreatesNothing(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	w.write("build", "hang")
	p := dockerPlan(t, a, be, true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *PlanResult, 1)
	go func() {
		res, _ := p.Execute(ctx, func(pp PlanProgress) {
			if pp.Total > 0 && pp.State == StepRunning {
				cancel()
			}
		})
		done <- res
	}()
	select {
	case res := <-done:
		if res == nil || res.Failed == "" || !strings.Contains(res.Err.Error(), "cancelled") {
			t.Fatalf("%+v", res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancel did not stop the build")
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("created after cancel")
	}
}

func TestListenerOnEveryInterfaceNeedsAYes(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	// Docker Desktop: no bridge address here, and the loopback probe fails
	dockerBridgeGateway = func() (string, error) { return "", errors.New("none") }
	oldProbe := probeLoopback
	probeLoopback = func(context.Context, string, int) bool { return false }
	t.Cleanup(func() { probeLoopback = oldProbe })
	p := dockerPlan(t, a, be, true)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Issue == nil || res.Issue.Confirm == "" || !strings.Contains(res.Issue.Confirm, "open to your network") {
		t.Fatalf("%+v %v", res, err)
	}
	if a.WS.LiveControl().Listen != "" {
		t.Fatal("the port was opened without a yes")
	}
	if _, err := p.Edit("accept_listener", "true"); err != nil {
		t.Fatal(err)
	}
	res, err = p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.HasPrefix(a.WS.LiveControl().Listen, ":") {
		t.Fatalf("listen %q", a.WS.LiveControl().Listen)
	}
}

func TestPlanFingerprintCoversSetupSteps(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	p := dockerPlan(t, a, be, true).(*planner)
	pl := clonePlan(p.plan)
	fp := p.planFP(pl)
	pl.Setup = pl.Setup[:1]
	if p.planFP(pl) == fp {
		t.Fatal("dropping a setup step did not change the fingerprint")
	}
}

func TestSignInQuestionOnlyWhenNothingIsStored(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	noKeys(t, a)
	be.answers = []string{dockerReq}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "x")
	q := turn.Question
	if q == nil || q.ID != SignInQuestionID || q.Provider != "anthropic" || len(q.Options) != 2 || q.Options[0].Value != SignInSubscription {
		t.Fatalf("%+v", q)
	}
	// answering before anything is stored does not move on
	turn, _ = p.Answer(context.Background(), SignInQuestionID, SignInSubscription)
	if turn.Question == nil || turn.Question.ID != SignInQuestionID || !strings.Contains(turn.Message, "Nothing is stored") {
		t.Fatalf("%+v", turn)
	}
	// without the claude CLI on this machine only the API key is offered
	t.Setenv("PATH", t.TempDir())
	be.answers = []string{dockerReq}
	p = newPlanner(t, a, be)
	turn, _ = p.Ask(context.Background(), "x")
	if turn.Question == nil || len(turn.Question.Options) != 1 || turn.Question.Options[0].Value != SignInAPIKey || !strings.Contains(turn.Question.Hint, "not on this machine") {
		t.Fatalf("%+v", turn.Question)
	}
	// an API key stored: no question for claude-code
	a2, be2 := plannerApp(t)
	newDockerWorld(t, a2)
	be2.answers = []string{dockerReq}
	p2 := newPlanner(t, a2, be2)
	turn, _ = p2.Ask(context.Background(), "x")
	if turn.Question == nil || turn.Question.ID != "agent.modules" {
		t.Fatalf("asked %+v", turn.Question)
	}
}

func TestClaudeTokenIsNeverInThePrompt(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	p := dockerPlan(t, a, be, true)
	sys, usr := p.Preview(context.Background())
	if strings.Contains(sys+usr, "tok-secret-value") {
		t.Fatal("the token is in the planner prompt")
	}
	for _, s := range be.sent {
		if strings.Contains(s, "tok-secret-value") {
			t.Fatal("the token was sent to the model")
		}
	}
	res, _ := p.Execute(context.Background(), nil)
	if res.Err != nil && strings.Contains(res.Err.Error(), "tok-secret-value") {
		t.Fatal("token in error")
	}
	// the audit log names steps only
	st, _ := a.Load()
	for _, e := range st.Audit {
		if strings.Contains(e.Detail+e.Target, "tok-secret-value") {
			t.Fatal("token in the audit log")
		}
	}
	if _, ok := st.Secrets[model.ClaudeTokenSecret]; !ok {
		t.Fatal("token not stored")
	}
}

func TestFinalInstructionsDoNotPasteTheQuestion(t *testing.T) {
	a, be := plannerApp(t)
	// the model adds an extra question, then writes the final task when the questions end
	be.answers = []string{
		`{"intent":"deploy","message":"ok","modules":[],"agent":{"kind":"claude-code","runtime":"local","instructions":"Watch the VMs."},"questions":[{"prompt":"How often should it look?","kind":"text"}]}`,
		`{"agent":{"instructions":"Check the VMs every 5 minutes and report their state."},"used":["x.1"]}`,
	}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "watch my vms")
	if err != nil {
		t.Fatal(err)
	}
	for turn.Question != nil {
		switch turn.Question.ID {
		case "agent.modules":
			turn, err = p.Answer(ctx, "agent.modules", "none")
		default:
			turn, err = p.Answer(ctx, turn.Question.ID, "every 5 minutes")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	in := turn.Plan.Agent.Instructions
	if in != "Check the VMs every 5 minutes and report their state." || strings.Contains(in, "How often") || strings.Contains(in, "Notes from") {
		t.Fatalf("instructions %q", in)
	}
	// the call carried the answer, as data
	if len(be.sent) != 2 || !strings.Contains(be.sent[1], "every 5 minutes") || !strings.Contains(be.sent[1], "extra questions") {
		t.Fatalf("sent %d: %q", len(be.sent), be.sent)
	}
}

func TestFinalInstructionsFallBackToPlainSentences(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{
		`{"intent":"deploy","message":"ok","modules":[],"agent":{"kind":"claude-code","runtime":"local","instructions":"Watch the VMs."},"questions":[{"prompt":"How often should it look?","kind":"text"}]}`,
		`not json at all`,
	}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "watch my vms")
	for turn.Question != nil {
		id := turn.Question.ID
		v := "every 5 minutes"
		if id == "agent.modules" {
			v = "none"
		}
		var err error
		if turn, err = p.Answer(ctx, id, v); err != nil {
			t.Fatal(err)
		}
	}
	in := turn.Plan.Agent.Instructions
	if !strings.HasPrefix(in, "Watch the VMs.") || !strings.Contains(in, "every 5 minutes") || strings.Contains(in, "How often") || strings.Contains(in, "Notes from") || strings.Contains(in, "- ") {
		t.Fatalf("instructions %q", in)
	}
}

func TestAnAnswerTheModelDidNotUseIsStillAppended(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{
		`{"intent":"deploy","message":"ok","modules":[],"agent":{"kind":"claude-code","runtime":"local","instructions":"Watch the VMs."},"questions":[{"prompt":"How often?","kind":"text"},{"prompt":"Where to report?","kind":"text"}]}`,
		`{"agent":{"instructions":"Check the VMs every 5 minutes."},"used":["x.1"]}`,
	}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "watch my vms")
	for turn.Question != nil {
		id := turn.Question.ID
		v := "every 5 minutes"
		switch id {
		case "agent.modules":
			v = "none"
		case "x.2":
			v = "in #ops"
		}
		var err error
		if turn, err = p.Answer(ctx, id, v); err != nil {
			t.Fatal(err)
		}
	}
	in := turn.Plan.Agent.Instructions
	if !strings.HasPrefix(in, "Check the VMs every 5 minutes.") || !strings.Contains(in, "also said: in #ops") || strings.Contains(in, "also said: every 5 minutes") || strings.Contains(in, "Where to report") {
		t.Fatalf("instructions %q", in)
	}
}

func putSecrets(t *testing.T, a *App, kv map[string]string) {
	t.Helper()
	if err := a.WS.Update(func(st *model.State) error {
		for k, v := range kv {
			st.Secrets[k] = v
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewNamesTheSignInAndWhoPays(t *testing.T) {
	// a subscription token only
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	noKeys(t, a)
	putSecrets(t, a, map[string]string{model.ClaudeTokenSecret: "tok-aaaaaaaaaaaaaaaaaaaa"})
	pl := dockerPlan(t, a, be, false).Plan()
	if pl.SignIn == nil || pl.SignIn.Method != SignInSubscription || !strings.Contains(pl.SignIn.Text, "Claude subscription") || len(pl.SignIn.Change) != 2 {
		t.Fatalf("%+v", pl.SignIn)
	}
	// only an API key (stored for something else): said, never silent
	a2, be2 := plannerApp(t)
	newDockerWorld(t, a2)
	putSecrets(t, a2, map[string]string{model.ProviderSecret(model.ProviderAnthropic): testKey})
	pl = dockerPlan(t, a2, be2, false).Plan()
	if pl.SignIn == nil || pl.SignIn.Method != SignInAPIKey || !strings.Contains(pl.SignIn.Text, "billed per use") {
		t.Fatalf("%+v", pl.SignIn)
	}
}

func TestBothStoredAsksOnceAndRemembers(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	putSecrets(t, a, map[string]string{model.ClaudeTokenSecret: "tok-aaaaaaaaaaaaaaaaaaaa", model.ProviderSecret(model.ProviderAnthropic): testKey})
	be.answers = []string{dockerReq}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "x")
	q := turn.Question
	if q == nil || q.ID != SignInQuestionID || len(q.Stored) != 2 || !strings.Contains(q.Hint, "paid by different people") {
		t.Fatalf("%+v", q)
	}
	// until chosen, a start would fail instead of one silently winning
	st0, _ := a.Load()
	if _, err := agentrun.ClaudeSignIn(st0.Secrets, st0.ClaudeSignIn()); err == nil {
		t.Fatal("one silently won")
	}
	turn, err := p.Answer(ctx, SignInQuestionID, SignInAPIKey)
	if err != nil || turn.Question == nil || turn.Question.ID != "agent.modules" {
		t.Fatalf("%+v %v", turn, err)
	}
	st, _ := a.Load()
	if st.ClaudeSignIn() != SignInAPIKey {
		t.Fatal("the choice was not remembered")
	}
	turn, _ = p.Answer(ctx, "agent.modules", "none")
	if turn.Plan.SignIn.Method != SignInAPIKey {
		t.Fatalf("%+v", turn.Plan.SignIn)
	}
	// a new conversation does not ask again
	be.answers = []string{dockerReq}
	turn, _ = newPlanner(t, a, be).Ask(ctx, "x")
	if turn.Question == nil || turn.Question.ID != "agent.modules" {
		t.Fatalf("asked again: %+v", turn.Question)
	}
	// changing it in the review
	pl, err := p.Edit("signin", SignInSubscription)
	if err != nil || pl.SignIn.Method != SignInSubscription {
		t.Fatalf("%+v %v", pl, err)
	}
	if st, _ = a.Load(); st.ClaudeSignIn() != SignInSubscription {
		t.Fatal("the change was not remembered")
	}
}

func TestChangingToASignInThatIsNotStoredSaysSo(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	putSecrets(t, a, map[string]string{model.ProviderSecret(model.ProviderAnthropic): testKey})
	p := dockerPlan(t, a, be, false)
	_, err := p.Edit("signin", SignInSubscription)
	var need *SignInNeeded
	if !errors.As(err, &need) || need.Method != SignInSubscription {
		t.Fatalf("%v", err)
	}
	if p.Plan().SignIn.Method != SignInAPIKey {
		t.Fatal("the plan changed")
	}
	putSecrets(t, a, map[string]string{model.ClaudeTokenSecret: "tok-aaaaaaaaaaaaaaaaaaaa"})
	if pl, err := p.Edit("signin", SignInSubscription); err != nil || pl.SignIn.Method != SignInSubscription {
		t.Fatalf("%+v %v", pl, err)
	}
}

func TestAKindChangeAfterTheImageStepBuildsTheNewImageAsASetupStep(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	// every interface: the listener step stops for a yes, after the image step
	dockerBridgeGateway = func() (string, error) { return "", errors.New("none") }
	oldProbe := probeLoopback
	probeLoopback = func(context.Context, string, int) bool { return false }
	t.Cleanup(func() { probeLoopback = oldProbe })
	putSecrets(t, a, map[string]string{model.ProviderSecret(model.ProviderOpenAI): testKey})
	p := dockerPlan(t, a, be, false)
	ctx := context.Background()
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Issue == nil || res.Issue.Confirm == "" || w.builds() != 1 {
		t.Fatalf("%+v %v builds %d", res, err, w.builds())
	}
	if _, err := p.Edit("kind", "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Edit("accept_listener", "true"); err != nil {
		t.Fatal(err)
	}
	var sub bool
	res, err = p.Execute(ctx, func(pp PlanProgress) {
		if pp.State == StepRunning && pp.Total > 0 && strings.Contains(pp.Step, "Codex") {
			sub = true
		}
	})
	if err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if w.builds() != 2 || !sub {
		t.Fatalf("the new image was not built as a setup step: builds %d, progress %v", w.builds(), sub)
	}
}

func TestEditedRoleIsNotSkippedByARetry(t *testing.T) {
	a, _ := plannerApp(t)
	p := &planner{a: a, setupDone: map[string]string{}}
	r1 := PlanRole{Name: "r", Module: "m", Spec: map[string]any{"a": 1}}
	r2 := PlanRole{Name: "r", Module: "m", Spec: map[string]any{"a": 2}}
	p.markDone("role:r", roleKey(r1))
	if !p.isDone("role:r", roleKey(r1)) || p.isDone("role:r", roleKey(r2)) {
		t.Fatal("a changed role spec must run again")
	}
}

func TestSetupComesBeforeConfigEntriesAndDockerDownWritesNothing(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	w.write("daemon", "down")
	configureModule(t, a, "flowacct", map[string]any{"region": "x"})
	before := fmt.Sprint(a.WS.ModuleConfig("flowacct"))
	be.answers = []string{`{"intent":"deploy","modules":["flowacct"],"agent":{"kind":"claude-code","runtime":"docker"},"answers":{"flowacct.level":"all"}}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "x")
	_, _ = p.Answer(ctx, "flowacct.account", "sandbox")
	_, _ = p.Answer(ctx, "flowacct.account.consent", "yes")
	turn, _ := p.Answer(ctx, "flowacct.role", "new")
	pl := turn.Plan
	if pl == nil || len(pl.Errors) != 0 || len(pl.Setup) == 0 || pl.Setup[0].ID != SetupDocker || !strings.HasPrefix(pl.Steps[len(pl.Setup)], "add account sandbox") {
		t.Fatalf("setup must come first: %+v", pl)
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Failed == "" || res.Left() != "Nothing was created. Your plan is kept." {
		t.Fatalf("%+v %v", res, err)
	}
	if after := fmt.Sprint(a.WS.ModuleConfig("flowacct")); after != before {
		t.Fatalf("settings changed although setup failed: %s", after)
	}
}

func TestLeftNamesWhatWasKept(t *testing.T) {
	r := &PlanResult{Created: []string{"Get Docker ready", "add account sandbox", "Create the aws role x"}, Failed: "Create agent a", dockerStep: "Get Docker ready"}
	got := r.Left()
	if strings.Contains(got, "Nothing was created") || !strings.Contains(got, "add account sandbox; Create the aws role x") || strings.Contains(got, "Get Docker ready") {
		t.Fatalf("%q", got)
	}
}

func TestAnotherServeProcessStopsBeforeAnythingIsCreated(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	// serve runs as another process: agentctl does not own it
	oldAns := probeServe
	answers := false
	probeServe = func(*App, string) serveProbe {
		if answers {
			return serveOurs
		}
		return serveNothing
	}
	t.Cleanup(func() { probeServe = oldAns })
	if err := os.MkdirAll(filepath.Dir(a.ControlSocket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", a.ControlSocket())
	if err != nil {
		t.Skip("no unix socket here: " + err.Error())
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	if a.ServeState().Mode != "running" {
		t.Skip("serve state is not detectable in this test setup")
	}
	p := dockerPlan(t, a, be, false)
	ctx := context.Background()
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Issue == nil || !strings.Contains(res.Issue.Restart, "Stop it and start `agentctl serve` again") || res.Failed == "" {
		t.Fatalf("%+v %v", res, err)
	}
	st, _ := a.Load()
	if len(st.Agents) != 0 {
		t.Fatal("an agent was created that could not connect")
	}
	// the address was written before it stopped: the message must say so, not "nothing was created"
	if left := res.Left(); strings.Contains(left, "Nothing was created") || !strings.Contains(left, "was saved as control.listen") {
		t.Fatalf("the message hides what was saved: %q", left)
	}
	// check again while nothing answers: the same stop
	if res, _ = p.Execute(ctx, nil); res.Issue == nil || res.Issue.Restart == "" {
		t.Fatalf("%+v", res)
	}
	// once the new address answers, it goes on
	answers = true
	if res, err = p.Execute(ctx, nil); err != nil || res.Failed != "" || len(res.Partial) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ = a.Load(); len(st.Agents) != 1 {
		t.Fatal("no agent after the restart")
	}
}

func TestListenerStepNamesThePortThatWillBeUsed(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	// 7443 is taken: freePort picks another one, and the title says which
	hold, err := net.Listen("tcp", "127.0.0.1:7443")
	if err != nil {
		t.Skip("cannot hold port 7443 here: " + err.Error())
	}
	defer hold.Close()
	p := dockerPlan(t, a, be, false)
	pl := p.Plan()
	var title string
	for _, s := range pl.Setup {
		if s.ID == SetupListener {
			title = s.Title
		}
	}
	if title == "" || strings.Contains(title, "7443") {
		t.Fatalf("title %q", title)
	}
	// and that is the port that gets set
	if res, err := p.Execute(context.Background(), nil); err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	got := strconv.Itoa(control.ListenPort(a.WS.LiveControl().Listen))
	if !strings.Contains(title, "port "+got) {
		t.Fatalf("title %q but the listener is on %s", title, got)
	}
}

func TestDockerGroupFixSaysItIsAsPowerfulAsRoot(t *testing.T) {
	f := DockerFixFor(DockerDenied, FixEnv{GOOS: "linux", User: "pat", LookPath: func(string) (string, error) { return "/bin/x", nil }, Getenv: func(string) string { return "" }})
	if !strings.Contains(f.Note, "as powerful as root") {
		t.Fatalf("%q", f.Note)
	}
}

func TestTheYesToOpenThePortIsForThePlanItWasGivenFor(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	dockerBridgeGateway = func() (string, error) { return "", errors.New("none") }
	oldProbe := probeLoopback
	probeLoopback = func(context.Context, string, int) bool { return false }
	t.Cleanup(func() { probeLoopback = oldProbe })
	p := dockerPlan(t, a, be, false)
	if _, err := p.Edit("accept_listener", "true"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Edit("name", "other-name"); err != nil {
		t.Fatal(err)
	}
	accept(t, p)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Issue == nil || res.Issue.Confirm == "" {
		t.Fatalf("the earlier yes still counted: %+v %v", res, err)
	}
}

func TestTheSignInChoiceIsNotASecret(t *testing.T) {
	a, _ := plannerApp(t)
	putSecrets(t, a, map[string]string{model.ClaudeTokenSecret: "tok-aaaaaaaaaaaaaaaaaaaa"})
	if err := a.SetClaudeSignIn(SignInSubscription); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	// every value in Secrets is redacted everywhere: the words of the choice must not be one
	for k, v := range st.Secrets {
		if v == SignInSubscription || v == SignInAPIKey {
			t.Fatalf("the sign-in choice is in Secrets[%q]", k)
		}
	}
	if got := Redact("use subscription or apikey for it", a.secretValues(st)); got != "use subscription or apikey for it" {
		t.Fatalf("the choice words are redacted: %q", got)
	}
	if st.FormatVersion() != 7 {
		t.Fatalf("format %d: an older build must refuse a state that records who pays", st.FormatVersion())
	}
	// it survives a save and a load
	if got := loadState(t, a).ClaudeSignIn(); got != SignInSubscription {
		t.Fatalf("after reload: %q", got)
	}
}

func TestWhoPaysIsRecordedFirstAndNeverChangesSilently(t *testing.T) {
	a, be := plannerApp(t)
	noKeys(t, a)
	var notes []string
	a.Notice = func(m string) { notes = append(notes, m) }
	newDockerWorld(t, a)
	if _, err := a.SetClaudeToken("tok-aaaaaaaaaaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if got := loadState(t, a).ClaudeSignIn(); got != SignInSubscription {
		t.Fatalf("first credential stored: choice %q", got)
	}
	// a key stored later does not take over, and it says so
	if _, err := a.SetProviderKey("anthropic", testKey); err != nil {
		t.Fatal(err)
	}
	if got := loadState(t, a).ClaudeSignIn(); got != SignInSubscription {
		t.Fatalf("a second credential changed who pays: %q", got)
	}
	if len(notes) == 0 || !strings.Contains(notes[len(notes)-1], "keep signing in with your Claude subscription") {
		t.Fatalf("notes %q", notes)
	}
	// removing the chosen one keeps the choice and says what happens next
	notes = nil
	if err := a.RemoveClaudeToken(); err != nil {
		t.Fatal(err)
	}
	st := loadState(t, a)
	if st.ClaudeSignIn() != SignInSubscription {
		t.Fatal("removing the credential changed the choice")
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "will not start until") || !strings.Contains(notes[0], "is stored but is not used unless you switch") {
		t.Fatalf("notes %q", notes)
	}
	// a start fails clearly, instead of the key being billed
	if _, err := agentrun.DockerKey(model.KindClaudeCode, model.ManagedSpec{}, st.Secrets, st.ClaudeSignIn()); err == nil || !strings.Contains(err.Error(), "claude token set") {
		t.Fatalf("%v", err)
	}
	// and the panel asks again, naming what happened
	be.answers = []string{dockerReq}
	turn, _ := newPlanner(t, a, be).Ask(context.Background(), "x")
	if turn.Question == nil || turn.Question.ID != SignInQuestionID || !strings.Contains(turn.Question.Hint, "not stored any more") || len(turn.Question.Stored) != 1 || turn.Question.Stored[0] != SignInAPIKey {
		t.Fatalf("%+v", turn.Question)
	}
	// removing the other one (not chosen) says nothing about agents
	notes = nil
	if _, err := a.SetClaudeToken("tok-bbbbbbbbbbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}
	notes = nil
	if err := a.RemoveProviderKey("anthropic"); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("removing the credential that is not used said %q", notes)
	}
}

func finalPlanner(t *testing.T, instr string, final bool, answers map[string]string) *planner {
	t.Helper()
	a, be := plannerApp(t)
	p := newPlanner(t, a, be).(*planner)
	p.instr, p.instrFinal = instr, final
	p.answers = map[string]string{}
	for id, v := range answers {
		p.extras = append(p.extras, extraQ{ID: id, Prompt: "Q " + id + "?"})
		p.answers[id] = v
	}
	sort.Slice(p.extras, func(i, j int) bool { return p.extras[i].ID < p.extras[j].ID })
	return p
}

func TestAnAnswerCountsAsUsedOnlyIfItsWordsAreInTheTask(t *testing.T) {
	// the model may claim anything: only the text counts
	p := finalPlanner(t, "Check the VMs and report.", true, map[string]string{"x.1": "every 5 minutes"})
	if got := p.finalInstructions(); !strings.Contains(got, "also said: every 5 minutes") {
		t.Fatalf("an answer missing from the final text was dropped: %q", got)
	}
	// case, spacing and punctuation do not matter
	p = finalPlanner(t, "Look at the VMs EVERY  5-minutes, then report.", true, map[string]string{"x.1": "every 5 minutes"})
	if got := p.finalInstructions(); strings.Contains(got, "also said") {
		t.Fatalf("an answer that is in the text was appended again: %q", got)
	}
	// a draft that happens to contain the words is not a final text
	p = finalPlanner(t, "Check daily.", false, map[string]string{"x.1": "daily"})
	if got := p.finalInstructions(); !strings.Contains(got, "also said: daily") {
		t.Fatalf("%q", got)
	}
}

func TestTruncationNeverCutsAnAnswer(t *testing.T) {
	long := strings.Repeat("Check the machines and write a careful report about each of them. ", model.MaxTask/60)
	// the answer is worked in at the very end of a text that is too long
	p := finalPlanner(t, long+"Do it every 5 minutes.", true, map[string]string{"x.1": "every 5 minutes", "x.2": "in #ops"})
	got := p.finalInstructions()
	if len(got) > model.MaxTask+3 {
		t.Fatalf("too long: %d", len(got))
	}
	// the one in the cut-off end is appended; the other was never in the text
	if !strings.Contains(got, "also said: every 5 minutes") || !strings.Contains(got, "also said: in #ops") {
		t.Fatalf("an answer was cut off: ...%q", got[max(0, len(got)-300):])
	}
}

func TestProbeServeProvesItIsOurServe(t *testing.T) {
	a, _ := plannerApp(t)
	// our serve: a TLS listener with the workspace's own certificate
	cs := a.CertStore()
	if _, err := cs.Certificate(); err != nil {
		t.Fatal(err)
	}
	tl, err := tls.Listen("tcp", "127.0.0.1:0", control.ServerConfig(cs.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	go func() {
		for {
			c, err := tl.Accept()
			if err != nil {
				return
			}
			go func() { _ = c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	if got := probeServe(a, tl.Addr().String()); got != serveOurs {
		t.Fatalf("our serve: %v", got)
	}
	// a TLS server with another certificate is another program
	other := &control.CertStore{Dir: t.TempDir()}
	ol, err := tls.Listen("tcp", "127.0.0.1:0", control.ServerConfig(other.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	defer ol.Close()
	go func() {
		for {
			c, err := ol.Accept()
			if err != nil {
				return
			}
			go func() { _ = c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	if got := probeServe(a, ol.Addr().String()); got != serveOther {
		t.Fatalf("a certificate from another CA: %v", got)
	}
	// a plain program (say, a web server) on the port
	pl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pl.Close()
	go func() {
		for {
			c, err := pl.Accept()
			if err != nil {
				return
			}
			go func() {
				c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
				time.Sleep(50 * time.Millisecond)
				c.Close()
			}()
		}
	}()
	if got := probeServe(a, pl.Addr().String()); got != serveOther {
		t.Fatalf("a plain program: %v", got)
	}
	// nothing at all
	addr := pl.Addr().String()
	pl.Close()
	if got := probeServe(a, addr); got != serveNothing {
		t.Fatalf("closed port: %v", got)
	}
}

func TestAnotherProgramOnThePortIsNamedAsSuch(t *testing.T) {
	a, be := plannerApp(t)
	newDockerWorld(t, a)
	old := probeServe
	probeServe = func(*App, string) serveProbe { return serveOther }
	t.Cleanup(func() { probeServe = old })
	p := dockerPlan(t, a, be, false).(*planner)
	// the port the plan chose (7443 may be taken on the machine running the test)
	addr := "127.0.0.1:" + strconv.Itoa(p.listenPort)
	if p.listenPort == 0 {
		t.Fatal("the plan chose no listener port")
	}
	p.serveWait = addr // a serve restart was asked for
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = addr; return nil }); err != nil {
		t.Fatal(err)
	}
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Issue == nil || !strings.Contains(res.Issue.Restart, "taken by another program") {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("an agent was created")
	}
}

// A workspace from before the choice was recorded has only an API key: adding a
// token does not move its agents to the subscription.
func TestOlderWorkspaceKeepsItsPayerWhenATokenIsAdded(t *testing.T) {
	a, _ := plannerApp(t)
	noKeys(t, a)
	putSecrets(t, a, map[string]string{model.ProviderSecret(model.ProviderAnthropic): testKey})
	if got := loadState(t, a).ClaudeSignIn(); got != "" {
		t.Fatalf("setup: choice %q", got)
	}
	if _, err := a.SetClaudeToken("tok-aaaaaaaaaaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if got := loadState(t, a).ClaudeSignIn(); got != SignInAPIKey {
		t.Fatalf("the agents moved to %q", got)
	}
}
