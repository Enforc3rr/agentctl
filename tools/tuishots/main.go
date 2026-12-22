// Command tuishots writes the screens and animations of the TUI to files, from
// in-memory sample data, so the look can be judged without a terminal:
//
//	go run ./tools/tuishots -out DIR            settled frames: DIR/NAME-120x36.ansi, DIR/NAME-80x24.ansi
//	go run ./tools/tuishots -out DIR -frames    every animation frame: DIR/anim-NAME/0001.ansi, one per 33ms
//
// It builds a throwaway workspace in a temp folder with a temp identity (the
// settings screens read the config); the agents, roles and audit log are made
// up and never saved. It is a tool, so it does not ship in the binary. View
// the files with `cat`, or turn them into images with any ANSI renderer.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/keep"
	"github.com/Enforc3rr/agentctl/internal/model"
	_ "github.com/Enforc3rr/agentctl/internal/modules/all" // the modules the new-agent wizard lists
	"github.com/Enforc3rr/agentctl/internal/tui"
)

type size struct{ w, h int }

var sizes = []size{{120, 36}, {80, 24}, {160, 40}}

// agentCount is -agents: how many sample agents the frames show (0 means none,
// 3 is the stock sample, more are made up by padAgents).
var agentCount = 3

// parseSizes reads "220x60,160x45" into sizes.
func parseSizes(v string) ([]size, error) {
	var out []size
	for _, f := range strings.Split(v, ",") {
		var s size
		if _, err := fmt.Sscanf(f, "%dx%d", &s.w, &s.h); err != nil {
			return nil, fmt.Errorf("bad size %q (want WxH)", f)
		}
		out = append(out, s)
	}
	return out, nil
}

// padAgents makes the sample state hold n agents (n 0 empties it).
func padAgents(st *model.State, n int) *model.State {
	if n <= len(st.Agents) {
		st.Agents = st.Agents[:n]
		return st
	}
	kinds := []string{"claude-code", "codex", "custom"}
	stat := []string{model.StatusRunning, model.StatusStopped, model.StatusExited}
	for i := len(st.Agents); i < n; i++ {
		st.Agents = append(st.Agents, &model.Agent{ID: fmt.Sprintf("ag_%06d", i), Name: fmt.Sprintf("agent-%02d", i+1), Kind: kinds[i%3], Status: stat[i%3],
			Runtime: model.Runtime{Type: "docker", Image: "node:22"}, CreatedAt: st.Agents[0].CreatedAt.AddDate(0, 0, -i), CreatedBy: "prateek"})
	}
	return st
}

var lightBG bool

func main() {
	out := flag.String("out", "", "folder to write into (required)")
	frames := flag.Bool("frames", false, "write animation frames instead of settled screens")
	sz := flag.String("sizes", "", "comma list of WxH to render instead of the defaults, e.g. 220x60,160x45")
	flag.IntVar(&agentCount, "agents", 3, "how many sample agents to show (0 for the empty state)")
	flag.BoolVar(&lightBG, "light", false, "render for a terminal with a light background")
	flag.Parse()
	if *sz != "" {
		v, err := parseSizes(*sz)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(2)
		}
		sizes = v
	}
	if *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*out, *frames); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(out string, frames bool) error {
	tmp, err := os.MkdirTemp("", "tuishots")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, k := range []string{"AGENTCTL_IDENTITY", "AGENTCTL_WORKSPACE", "AGENTCTL_NO_ANIMATION", "NO_COLOR"} {
		os.Unsetenv(k)
	}
	os.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(tmp, "id.txt"))
	os.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(tmp, "cache"))
	os.Setenv("AGENTCTL_USER", "prateek")
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(!lightBG)
	// A sample AWS config for the connections screens, and a default.
	if err := writeAWSSample(tmp); err != nil {
		return err
	}
	res, err := app.CreateWorkspace(context.Background(), app.NewWorkspaceOpts{Dir: filepath.Join(tmp, "acme"), Name: "acme", Member: "prateek"})
	if err != nil {
		return err
	}
	// Two modules set up, so the new-agent wizard has something to pick.
	res.App.WS.Config.Modules = map[string]map[string]any{
		"aws": {"region": "eu-west-1", "role_prefix": "agentctl-", "accounts": []any{
			map[string]any{"name": "prod", "id": "111111111111", "profile": "prod-admin"},
			map[string]any{"name": "dev", "id": "222222222222", "profile": "dev"},
			map[string]any{"name": "sandbox", "id": "444444444444", "admin_role_arn": "arn:aws:iam::444444444444:role/OrganizationAccountAccessRole"},
		}},
		"github": {"owner": "acme"},
	}
	if err := res.App.SetDefaultConnection("aws", "prod"); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	now := time.Date(2026, 12, 16, 9, 30, 0, 0, time.Local)
	fresh := func(s size) *tui.Model {
		return tui.NewPreview(res.App, padAgents(tui.SampleState(now), agentCount), s.w, s.h)
	}
	if frames {
		return writeFrames(out, fresh)
	}
	return writeShots(out, res.App, now, fresh)
}

func write(path, s string) error {
	return os.WriteFile(path, []byte(s+"\x1b[0m\n"), 0o644)
}

type shot struct {
	name string
	set  func(m *tui.Model)
}

func writeShots(out string, a *app.App, now time.Time, fresh func(size) *tui.Model) error {
	shots := []shot{
		{"agents", func(m *tui.Model) {}},
		{"detail", func(m *tui.Model) { m.PreviewDetail("ag_7f3k2q", tui.SamplePerms()) }},
		{"agent-keep-running", func(m *tui.Model) {
			m.PreviewDetail("ag_7f3k2q", tui.SamplePerms())
			m.PreviewKeep(&app.KeepStatus{On: true, Wished: true, State: "running", History: []keep.Record{{At: time.Now().Add(-26 * time.Hour), Reason: "server reboot", After: "40s", OK: true}}})
		}},
		{"roles", func(m *tui.Model) { m.PreviewKey("R") }},
		{"audit", func(m *tui.Model) { m.PreviewKey("a") }},
		{"settings", func(m *tui.Model) { m.PreviewKey("S") }},
		{"modules", func(m *tui.Model) { m.PreviewModules() }},
		{"module-aws", func(m *tui.Model) { m.PreviewModulePage("aws") }},
		{"connect-aws", func(m *tui.Model) {
			m.PreviewConnect("aws")
			m.PreviewKey("down")
			m.PreviewKey(" ")
		}},
		{"secrets", func(m *tui.Model) { m.PreviewKey("K") }},
		{"team", func(m *tui.Model) { m.PreviewKey("T") }},
		{"sync", func(m *tui.Model) { m.PreviewKey("Y") }},
		{"role-new-noai", func(m *tui.Model) { m.PreviewNewRole("aws", false, "") }},
		{"role-new-chat", func(m *tui.Model) { m.PreviewNewRole("aws", true, "chat") }},
		{"role-new-picker", func(m *tui.Model) { m.PreviewNewRole("aws", false, "picker") }},
		{"new-agent", func(m *tui.Model) { m.PreviewKey("n") }},
		{"new-agent-modules", func(m *tui.Model) {
			m.PreviewKey("n")
			for _, k := range []string{"tab", "tab", "tab", " ", "right", "right", " "} { // modules: AWS and GitHub
				m.PreviewKey(k)
			}
		}},
		{"new-agent-permissions", func(m *tui.Model) {
			m.PreviewKey("n")
			for _, k := range []string{"tab", "tab", "tab", " ", "right", "right", " ", "ctrl+s", "down", "down", " "} {
				m.PreviewKey(k)
			}
		}},
		{"delete-confirm", func(m *tui.Model) { m.PreviewDeleteConfirm("triage-bot") }},
		{"help", func(m *tui.Model) { m.PreviewKey("?") }},
		{"palette", func(m *tui.Model) { m.PreviewKey(":") }},
		{"toast", func(m *tui.Model) {
			m.PreviewFlash(true, "Started reviewer.")
			m.PreviewAdvance(400 * time.Millisecond)
		}},
		{"error", func(m *tui.Model) { m.PreviewFlash(false, "docker is not running: start Docker and try again") }},
	}
	shots = append(shots, aiShots()...)
	base := shots
	for _, s := range sizes {
		shots = base
		if s.w >= 160 {
			shots = append(append([]shot{}, base...), aiWideShots()...)
		}
		for _, sh := range shots {
			m := fresh(s)
			sh.set(m)
			m.PreviewSettleKeepToast()
			if err := write(filepath.Join(out, fmt.Sprintf("%s-%dx%d.ansi", sh.name, s.w, s.h)), m.View()); err != nil {
				return err
			}
		}
		// the schedule screens (agents list with Schedule and Last run, Runs, transcript)
		for _, sh := range []struct {
			name string
			view bool
			keys []string
		}{{"agents-schedule", false, nil}, {"runs", true, []string{"t"}}, {"transcript", true, []string{"t", "enter"}}} {
			st, last, runs, info, view := tui.SampleSchedule(now)
			m := tui.NewPreview(a, st, s.w, s.h)
			m.PreviewLastRuns(last)
			if sh.name != "agents-schedule" {
				id := "ag_4d8n1w"
				if sh.name == "runs" {
					m.PreviewRuns(id, runs, info, nil)
				} else {
					m.PreviewRuns(id, runs, info, view)
				}
			}
			m.PreviewSettleKeepToast()
			if err := write(filepath.Join(out, fmt.Sprintf("%s-%dx%d.ansi", sh.name, s.w, s.h)), m.View()); err != nil {
				return err
			}
		}
		// the alert screens: the list with marks, Settings › Alerts, the agent's page and its rules
		for _, sh := range []struct {
			name string
			keys []string
			scr  string
		}{{"agents-alerts", nil, ""}, {"settings-alerts", nil, "settings-alerts"}, {"agent-alerts-detail", nil, "detail"}, {"agent-alerts", []string{"a"}, "detail"}} {
			st, last, _, _, _ := tui.SampleSchedule(now)
			marks, hooks, stat, next := tui.SampleAlerts(time.Now(), st)
			m := tui.NewPreview(a, st, s.w, s.h)
			m.PreviewLastRuns(last)
			m.PreviewAlerts(marks, hooks, stat, next)
			switch sh.scr {
			case "detail":
				m.PreviewDetail("ag_4d8n1w", nil)
			case "":
			default:
				m.PreviewScreen(sh.scr)
			}
			for _, k := range sh.keys {
				m.PreviewKey(k)
			}
			m.PreviewSettleKeepToast()
			if err := write(filepath.Join(out, fmt.Sprintf("%s-%dx%d.ansi", sh.name, s.w, s.h)), m.View()); err != nil {
				return err
			}
		}
		// the list on its own (the AI panel closed): every column, as in the approved mockup
		if s.w == 160 {
			st, last, _, _, _ := tui.SampleSchedule(now)
			marks, hooks, stat, next := tui.SampleAlerts(time.Now(), st)
			m := tui.NewPreview(nil, st, 120, 30)
			m.PreviewLastRuns(last)
			m.PreviewAlerts(marks, hooks, stat, next)
			m.PreviewSettleKeepToast()
			if err := write(filepath.Join(out, "agents-alerts-list-120x30.ansi"), m.View()); err != nil {
				return err
			}
		}
		// the narrower layout has no side panel: the list gets the Schedule and Last run columns
		if s.w == 120 {
			st, last, _, _, _ := tui.SampleSchedule(now)
			m := tui.NewPreview(a, st, 100, 30)
			m.PreviewLastRuns(last)
			m.PreviewSettleKeepToast()
			if err := write(filepath.Join(out, "agents-schedule-100x30.ansi"), m.View()); err != nil {
				return err
			}
		}
		// the empty agents screen
		m := tui.NewPreview(a, tui.SampleState(time.Now()), s.w, s.h)
		m.PreviewEmpty()
		if err := write(filepath.Join(out, fmt.Sprintf("agents-empty-%dx%d.ansi", s.w, s.h)), m.View()); err != nil {
			return err
		}
		// the first-run wizard
		w := tui.NewSetupPreview(app.SetupInfo{Dir: "/home/prateek/projects/acme"}, s.w, s.h)
		if err := write(filepath.Join(out, fmt.Sprintf("wizard-welcome-%dx%d.ansi", s.w, s.h)), w.View()); err != nil {
			return err
		}
	}
	return nil
}

// recorder writes one frame per 33ms of virtual clock.
type recorder struct {
	dir string
	n   int
	m   *tui.Model
}

func newRecorder(out, name string, m *tui.Model) (*recorder, error) {
	dir := filepath.Join(out, "anim-"+name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &recorder{dir: dir, m: m}, nil
}

func (r *recorder) frame() error {
	r.n++
	return write(filepath.Join(r.dir, fmt.Sprintf("%04d.ansi", r.n)), r.m.View())
}

// until records frames while more() holds (at most max), then one last frame.
func (r *recorder) until(more func() bool, max int) error {
	for i := 0; i < max; i++ {
		if err := r.frame(); err != nil {
			return err
		}
		if !more() {
			return nil
		}
		r.m.PreviewAdvance(33 * time.Millisecond)
	}
	return nil
}

func writeFrames(out string, fresh func(size) *tui.Model) error {
	big := sizes[0]
	moving := func(m *tui.Model) func() bool { return m.PreviewMoving }
	type anim struct {
		name string
		run  func(r *recorder) error
		prep func(m *tui.Model)
	}
	anims := []anim{
		{"startup", func(r *recorder) error { return r.until(moving(r.m), 60) }, func(m *tui.Model) { m.PreviewStartup() }},
		{"tab-switch", func(r *recorder) error { r.m.PreviewKey("R"); return r.until(moving(r.m), 60) }, nil},
		{"cursor-move", func(r *recorder) error { r.m.PreviewKey("down"); return r.until(moving(r.m), 60) }, nil},
		{"form-open", func(r *recorder) error { r.m.PreviewKey("n"); return r.until(moving(r.m), 60) }, nil},
		{"form-close", func(r *recorder) error {
			r.m.PreviewKey("n")
			r.m.PreviewSettle()
			r.m.PreviewKey("esc")
			return r.until(moving(r.m), 60)
		}, nil},
		{"form-close", func(r *recorder) error {
			r.m.PreviewKey("n")
			r.m.PreviewSettle()
			r.m.PreviewKey("esc")
			return r.until(moving(r.m), 60)
		}, nil},
		{"toast", func(r *recorder) error {
			r.m.PreviewFlash(true, "Started reviewer.")
			return r.until(r.m.PreviewToastShown, 200)
		}, nil},
		{"running-dot", func(r *recorder) error {
			for i := 0; i < 91; i++ { // 3 seconds
				if err := r.frame(); err != nil {
					return err
				}
				r.m.PreviewAdvance(33 * time.Millisecond)
			}
			return nil
		}, nil},
	}
	for _, an := range anims {
		m := fresh(big)
		if an.prep != nil {
			an.prep(m)
		}
		r, err := newRecorder(out, an.name, m)
		if err != nil {
			return err
		}
		if err := an.run(r); err != nil {
			return err
		}
	}
	return nil
}

// writeAWSSample writes an AWS config with a few kinds of profile and points
// the AWS shared-file variables at it, so the connect screen has something to
// show and never reads the real ~/.aws.
func writeAWSSample(tmp string) error {
	cfg := `[profile prod-admin]
sso_session = acme
sso_account_id = 111111111111
sso_role_name = Admin

[profile billing]
sso_session = acme
sso_account_id = 555555555555
sso_role_name = Billing

[profile ci-deployer]
role_arn = arn:aws:iam::666666666666:role/Deployer
source_profile = default

[profile legacy]
credential_process = /usr/local/bin/get-creds legacy

[profile personal]
aws_access_key_id = AKIAEXAMPLE
`
	creds := "[personal]\naws_access_key_id = AKIAEXAMPLE\naws_secret_access_key = x\n"
	cf, kf := filepath.Join(tmp, "aws-config"), filepath.Join(tmp, "aws-credentials")
	if err := os.WriteFile(cf, []byte(cfg), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(kf, []byte(creds), 0o600); err != nil {
		return err
	}
	os.Setenv("AWS_CONFIG_FILE", cf)
	os.Setenv("AWS_SHARED_CREDENTIALS_FILE", kf)
	return nil
}
