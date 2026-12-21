package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func startedBot(t *testing.T, name string) (*App, *model.Agent, *time.Time) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	clock := time.Now()
	a.Clock = func() time.Time { return clock }
	if _, err := a.CreateAgent(CreateAgentOpts{Name: name, Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}}); err != nil {
		t.Fatal(err)
	}
	ag, err := a.StartAgent(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent(name) })
	return a, ag, &clock
}

func tokenOf(t *testing.T, a *App, ag *model.Agent) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func auditActions(t *testing.T, a *App, action string) []model.AuditEntry {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []model.AuditEntry
	for _, e := range st.Audit {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func TestRotateTokenGrace(t *testing.T) {
	a, ag, clock := startedBot(t, "bot")
	old := tokenOf(t, a, ag)
	ok, err := a.RotateAgentToken("bot", 0)
	if err != nil || !ok {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	cur := tokenOf(t, a, ag)
	if cur == old {
		t.Fatal("token unchanged")
	}
	tk := a.ControlTokens()
	if id, ok := tk.Verify(cur); !ok || id != ag.ID {
		t.Fatal("new token does not work at once")
	}
	if _, ok := tk.Verify(old); !ok {
		t.Fatal("old token should work during the grace period")
	}
	*clock = clock.Add(time.Minute)
	if ok, err := a.RotateAgentToken("bot", time.Minute); err != nil || !ok { // a second rotation inside the grace
		t.Fatal(ok, err)
	}
	mid := cur
	cur = tokenOf(t, a, ag)
	if _, ok := tk.Verify(mid); !ok {
		t.Fatal("the first rotated-out token should work for the shorter grace")
	}
	*clock = clock.Add(control.DefaultGrace - time.Minute - time.Second)
	if _, ok := tk.Verify(mid); ok {
		t.Fatal("the shorter grace must not be lengthened by the earlier one")
	}
	if _, ok := tk.Verify(old); !ok {
		t.Fatal("old token should still work just before the grace ends")
	}
	*clock = clock.Add(2 * time.Second)
	if _, ok := tk.Verify(old); ok {
		t.Fatal("old token works after the grace period")
	}
	if _, ok := tk.Verify(cur); !ok {
		t.Fatal("new token stopped working")
	}
	// the expiry is stored, so a later process drops the old hash too
	if err := tk.Prune(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	if strings.Contains(string(raw), control.HashToken(old)) || strings.Contains(string(raw), old) || strings.Contains(string(raw), cur) {
		t.Fatalf("expired hash or a token in the store: %s", raw)
	}
	if st, _ := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); goruntime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestRotateAudit(t *testing.T) {
	a, ag, _ := startedBot(t, "bot")
	seen := []string{tokenOf(t, a, ag)}
	if ok, err := a.RotateAgentToken("bot", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	seen = append(seen, tokenOf(t, a, ag))
	// refresh rotates too, one audit entry per agent
	res, rotated, err := a.RefreshRunning(true)
	if err != nil || res["bot"] != nil || len(rotated) != 1 {
		t.Fatalf("refresh: %v %v %v", res, rotated, err)
	}
	seen = append(seen, tokenOf(t, a, ag))
	if n := len(auditActions(t, a, "agent.token.rotate")); n != 2 {
		t.Fatalf("want 2 rotate entries, got %d", n)
	}
	st, _ := a.Load()
	for _, e := range st.Audit { // every entry, the refresh one included
		for _, tok := range seen {
			if strings.Contains(e.Detail+e.Target+e.Actor+e.Action, tok) || strings.Contains(e.Detail, control.HashToken(tok)) {
				t.Fatalf("token in audit: %+v", e)
			}
		}
	}
	// --no-rotate
	before := tokenOf(t, a, ag)
	if _, rotated, err := a.RefreshRunning(false); err != nil || len(rotated) != 0 || tokenOf(t, a, ag) != before {
		t.Fatalf("no-rotate rotated: %v %v", rotated, err)
	}
}

func storeHas(t *testing.T, a *App, id string) bool {
	t.Helper()
	raw, err := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	if err != nil {
		return false
	}
	var f struct {
		Agents map[string]json.RawMessage `json:"agents"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	_, ok := f.Agents[id]
	return ok
}

func TestRotateStoppedAgent(t *testing.T) {
	a, ag, _ := startedBot(t, "bot")
	old := tokenOf(t, a, ag)
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	ok, err := a.RotateAgentToken("bot", 0)
	if err != nil || ok {
		t.Fatalf("stopped agent rotated: %v %v", ok, err)
	}
	if n := len(auditActions(t, a, "agent.token.rotate")); n != 0 {
		t.Fatalf("audit for a stopped agent: %d", n)
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); err == nil {
		t.Fatal("token file recreated")
	}
	if storeHas(t, a, ag.ID) {
		t.Fatal("a stopped agent has a hash in the store")
	}
	if _, ok := a.ControlTokens().Verify(old); ok {
		t.Fatal("old token valid after stop")
	}
	// the rotation must also not create an entry when called with a stale agent
	if rotated, err := a.RotateToken(ag, 0); err != nil || rotated || storeHas(t, a, ag.ID) {
		t.Fatalf("stale rotate: %v %v", rotated, err)
	}
}

func TestSilenceEpisodes(t *testing.T) {
	a, ag, clock := startedBot(t, "bot")
	other, _ := a.CreateAgent(CreateAgentOpts{Name: "idle", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	_ = other // stopped and never clocked in
	hb := a.HeartbeatStore()
	start := *clock
	if _, err := hb.Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	iv := a.WS.HeartbeatInterval()
	check := func() {
		t.Helper()
		if err := a.CheckSilence(); err != nil {
			t.Fatal(err)
		}
	}
	check()
	*clock = start.Add(2 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 0 {
		t.Fatalf("silent too early: %d", n)
	}
	*clock = start.Add(4 * iv)
	check()
	check()
	// a restarted serve is a fresh App over the same workspace
	b := &App{WS: a.WS, Ctx: a.Ctx, Clock: a.Clock}
	if err := b.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	*clock = start.Add(5 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 1 {
		t.Fatalf("want 1 silent entry, got %d", n)
	}
	if n := len(auditActions(t, a, "agent.back")); n != 0 {
		t.Fatal("back before it reported")
	}
	*clock = start.Add(6 * iv)
	if _, err := hb.Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	check()
	check()
	back := auditActions(t, a, "agent.back")
	if len(back) != 1 || !strings.Contains(back[0].Detail, control.Age(6*iv)) {
		t.Fatalf("back = %+v", back)
	}
	// a second episode is logged again
	*clock = start.Add(20 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 2 {
		t.Fatalf("second episode: %d", n)
	}
	// stopping ends the episode without a back entry; stopped agents are skipped
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	check()
	*clock = start.Add(40 * iv)
	check()
	if len(auditActions(t, a, "agent.silent")) != 2 || len(auditActions(t, a, "agent.back")) != 1 {
		t.Fatal("stopped agent produced silence entries")
	}
}

func TestRotateVsStop(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		ag, err := a.StartAgent("bot")
		if err != nil {
			t.Fatal(err)
		}
		old := tokenOf(t, a, ag)
		var wg sync.WaitGroup
		var rotErr, stopErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, rotErr = a.RotateAgentToken("bot", 0) }()
		go func() { defer wg.Done(); stopErr = a.StopAgent("bot") }()
		wg.Wait()
		if storeHas(t, a, ag.ID) {
			t.Fatalf("round %d: a stopped agent kept a hash (rotate: %v, stop: %v)", i, rotErr, stopErr)
		}
		if _, ok := a.ControlTokens().Verify(old); ok {
			t.Fatalf("round %d: old token valid after stop", i)
		}
		if _, err := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); err == nil {
			t.Fatalf("round %d: token file survived stop", i)
		}
	}
}

func TestRotateVsRotate(t *testing.T) {
	a, ag, clock := startedBot(t, "bot")
	first := tokenOf(t, a, ag)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = a.RotateAgentToken("bot", time.Minute) }()
	}
	wg.Wait()
	cur := tokenOf(t, a, ag)
	if id, ok := a.ControlTokens().Verify(cur); !ok || id != ag.ID || cur == first {
		t.Fatalf("the file token must be the valid current one (ok=%v)", ok)
	}
	raw, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	var f struct {
		Agents map[string]struct {
			Old []json.RawMessage `json:"old"`
		} `json:"agents"`
	}
	_ = json.Unmarshal(raw, &f)
	if n := len(f.Agents[ag.ID].Old); n > 5 {
		t.Fatalf("old hashes not capped: %d", n)
	}
	*clock = clock.Add(2 * time.Minute)
	if _, ok := a.ControlTokens().Verify(first); ok {
		t.Fatal("older token still valid after its grace")
	}
	if _, ok := a.ControlTokens().Verify(cur); !ok {
		t.Fatal("current token invalid")
	}
}

func TestRotateDuringStart(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("bot")
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = a.RotateAgentToken("bot", 0)
			}
		}
	}()
	_, err = a.StartAgent("bot")
	close(stop)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	cur := tokenOf(t, a, ag)
	if id, ok := a.ControlTokens().Verify(cur); !ok || id != ag.ID {
		t.Fatal("after a rotation racing a start the file token is not the valid one")
	}
}

func silentSetup(t *testing.T) (*App, *model.Agent, *time.Time, time.Duration) {
	a, ag, clock := startedBot(t, "bot")
	if _, err := a.HeartbeatStore().Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	return a, ag, clock, a.WS.HeartbeatInterval()
}

func TestSilenceStoppedAgentFiltered(t *testing.T) {
	a, ag, clock, iv := silentSetup(t)
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	// stop cleared the heartbeat; put an old one back so only the running filter protects it
	if _, err := a.HeartbeatStore().Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(10 * iv)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	if n := len(auditActions(t, a, "agent.silent")); n != 0 {
		t.Fatalf("stopped agent reported silent: %d", n)
	}
	if b, _ := os.ReadFile(a.WS.LocalPath("silence.json")); strings.Contains(string(b), ag.ID) {
		t.Fatalf("stopped agent in silence.json: %s", b)
	}
}

func TestSilenceFileTracksEpisodes(t *testing.T) {
	a, ag, clock, iv := silentSetup(t)
	*clock = clock.Add(4 * iv)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(a.WS.LocalPath("silence.json"))
	if !strings.Contains(string(b), ag.ID) || strings.Contains(string(b), "pending") {
		t.Fatalf("open episode should be recorded and settled: %s", b)
	}
	if _, err := a.HeartbeatStore().Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(a.WS.LocalPath("silence.json"))
	if strings.Contains(string(b), ag.ID) {
		t.Fatalf("closed episode still recorded: %s", b)
	}
}

func TestSilenceAfterServeOutage(t *testing.T) {
	a, _, clock, iv := silentSetup(t)
	*clock = clock.Add(100 * iv) // serve was down for a long time
	a.ServeStart = *clock
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(2 * iv)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	if n := len(auditActions(t, a, "agent.silent")); n != 0 {
		t.Fatalf("silence declared during the grace after serve start: %d", n)
	}
	*clock = clock.Add(2 * iv)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	if n := len(auditActions(t, a, "agent.silent")); n != 1 {
		t.Fatalf("want 1 after 3 intervals of serve, got %d", n)
	}
}

func TestSilencePendingEpisodes(t *testing.T) {
	a, ag, clock, iv := silentSetup(t)
	*clock = clock.Add(4 * iv)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	hbs, _ := a.HeartbeatStore().All()
	pend := func(p string) {
		b, _ := json.Marshal(map[string]control.Episode{ag.ID: {Since: hbs[ag.ID].Time, Pending: p}})
		if err := os.WriteFile(a.WS.LocalPath("silence.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// killed after the audit write, before the episode was settled: no duplicate
	pend(control.PendingSilent)
	if err := a.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	if n := len(auditActions(t, a, "agent.silent")); n != 1 {
		t.Fatalf("pending episode with an audit entry was logged again: %d", n)
	}
	// killed after marking pending, before the audit write: logged once
	st, _ := a.Load()
	_ = st
	a2, ag2, clock2, iv2 := silentSetup(t)
	*clock2 = clock2.Add(4 * iv2)
	hbs2, _ := a2.HeartbeatStore().All()
	b, _ := json.Marshal(map[string]control.Episode{ag2.ID: {Since: hbs2[ag2.ID].Time, Pending: control.PendingSilent}})
	_ = os.WriteFile(a2.WS.LocalPath("silence.json"), b, 0o600)
	if err := a2.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	if n := len(auditActions(t, a2, "agent.silent")); n != 1 {
		t.Fatalf("pending episode without an entry: %d", n)
	}
}

func TestSilenceSaveFailureBacksOff(t *testing.T) {
	a, _, clock, iv := silentSetup(t)
	*clock = clock.Add(4 * iv)
	if err := os.MkdirAll(a.WS.LocalPath("silence.json", "x"), 0o700); err != nil { // a directory blocks the save
		t.Fatal(err)
	}
	if err := a.CheckSilence(); err == nil {
		t.Fatal("expected a save error")
	}
	for i := 0; i < 3; i++ {
		*clock = clock.Add(iv)
		if err := a.CheckSilence(); err != nil {
			t.Fatalf("during the back-off: %v", err)
		}
	}
	if n := len(auditActions(t, a, "agent.silent")); n != 0 {
		t.Fatalf("logged without a saved episode: %d", n)
	}
}

// A stop must not touch the credentials folder while the control lock is held
// (a rotation writes the token file under it): it waits, then removes the
// folder with whatever the rotation left. This is the deterministic form of
// TestRotateVsStop, which relied on the scheduler to interleave them.
func TestStopWaitsForControlLock(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}}); err != nil {
		t.Fatal(err)
	}
	ag, err := a.StartAgent("bot")
	if err != nil {
		t.Fatal(err)
	}
	credDir := a.WS.LocalPath("agents", ag.ID, "credentials")
	stopped := make(chan error, 1)
	err = a.ControlTokens().Do(func(x *control.Tx) error {
		go func() { stopped <- a.StopAgent("bot") }()
		select {
		case err := <-stopped:
			t.Errorf("stop finished while the control lock was held (%v)", err)
			stopped <- err
		case <-time.After(300 * time.Millisecond):
		}
		if _, err := os.Stat(credDir); err != nil {
			t.Errorf("the credentials folder was removed while the lock was held: %v", err)
		}
		// What a rotation does under the lock: write the token file.
		return os.WriteFile(filepath.Join(credDir, "late-token"), []byte("x"), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(credDir); err == nil {
		t.Fatal("the credentials folder survived the stop")
	}
}
