package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Doctor statuses. info and skip never affect the exit code.
const (
	docOK   = "ok"
	docWarn = "warn"
	docFail = "fail"
	docInfo = "info"
	docSkip = "skip"
)

// probeTimeout bounds every network or process probe.
const probeTimeout = 10 * time.Second

// checkResult is one line of `agentctl doctor`.
type checkResult struct {
	Check   string `json:"check"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check your identity, workspace, modules and runtimes",
		Long: `Prints one line per check: ok, warn or fail, with a hint on how to fix each
warn or fail. Module checks make one cheap authenticated read per module that
is configured or used by a role (AWS: STS GetCallerIdentity; GCP: read the
project's IAM policy; GitHub: GET /app; Kubernetes: a SelfSubjectAccessReview),
10 seconds at most, all at once. Untrusted
workspace plugins are reported, never run. Secrets are never printed.

Exit code: 0 if nothing failed (warnings are fine), 1 if any check failed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			res := runDoctor(ctx)
			w := cmd.OutOrStdout()
			if g.json {
				if err := printJSON(w, res); err != nil {
					return err
				}
			} else {
				printDoctor(w, res)
			}
			for _, r := range res {
				if r.Status == docFail {
					return &ExitError{Code: 1}
				}
			}
			return nil
		},
	}
}

func printDoctor(w io.Writer, res []checkResult) {
	dim := os.Getenv("NO_COLOR") == "" && isTTY()
	for _, r := range res {
		line := fmt.Sprintf("%-5s %-18s %s", r.Status, r.Check, r.Message)
		if dim && (r.Status == docSkip || r.Status == docInfo) {
			line = "\x1b[2m" + line + "\x1b[0m"
		}
		fmt.Fprintln(w, line)
		if r.Hint != "" {
			fmt.Fprintf(w, "%-5s %-18s fix: %s\n", "", "", r.Hint)
		}
	}
}

func runDoctor(ctx context.Context) []checkResult {
	var res []checkResult
	res = append(res, checkIdentity()...)
	a, st := openForDoctor(ctx, &res)
	if a != nil && st != nil {
		res = append(res, checkState(a, st)...)
		res = append(res, checkModules(ctx, a, st)...)
		res = append(res, checkRuntimes(ctx, st)...)
		res = append(res, checkListener(a, time.Now())...)
		res = append(res, checkManagedTools(a, st)...)
	}
	res = append(res, checkResult{Check: "version", Status: docInfo, Message: fmt.Sprintf("agentctl %s, state format %d", Version, model.StateVersion)})
	return res
}

// ---------- network listener ----------

// checkListener reports the opt-in TLS listener: its address, the server
// certificate's names and expiry, and the CA fingerprint remote clients pin.
func checkListener(a *app.App, now time.Time) []checkResult {
	cfg := a.WS.LiveControl()
	var out []checkResult
	if a.WS.IgnoredControl() {
		out = append(out, checkResult{Check: "listener", Status: docWarn, Message: "agentctl.yaml has a `control` section, which is ignored (opening a port is per machine)", Hint: "remove it and use `agentctl config set control.listen ADDR`"})
	}
	if cfg.Listen == "" {
		return append(out, checkResult{Check: "listener", Status: docInfo, Message: "no network listener (docker and remote agents cannot clock in or chat)", Hint: "optional: agentctl config set control.listen :7443 (see docs/remote-agents.md)"})
	}
	if err := control.CheckListenAddr(cfg.Listen); err != nil {
		return append(out, checkResult{Check: "listener", Status: docFail, Message: "control.listen: " + err.Error(), Hint: "agentctl config set control.listen :7443"})
	}
	if control.Unspecified(cfg.Listen) {
		out = append(out, checkResult{Check: "listener", Status: docWarn, Message: cfg.Listen + " listens on every network interface", Hint: "firewall the port to the docker bridge and the machines that need it, or bind one address (docs/remote-agents.md)"})
	}
	if cfg.TLSCert != "" {
		_, caPEM, err := control.StaticCertificate(cfg.TLSCert, cfg.TLSKey, cfg.TLSCA)
		if err != nil {
			return append(out, checkResult{Check: "listener", Status: docFail, Message: "bring-your-own certificate: " + err.Error(), Hint: "set control.tls_cert, control.tls_key and control.tls_ca (the CA that signed it)"})
		}
		cas, _ := control.ParseCerts(caPEM)
		leaf, _ := control.ParseCerts(mustRead(cfg.TLSCert))
		st, msg := docOK, "expires "+leaf[0].NotAfter.Format("2006-01-02")
		if now.After(leaf[0].NotAfter.Add(-control.RenewBefore)) {
			st, msg = docWarn, msg+" (agentctl does not renew your certificate)"
		}
		return append(out, checkResult{Check: "listener", Status: docOK, Message: fmt.Sprintf("%s, your certificate, CA sha256:%s", cfg.Listen, control.Fingerprint(cas[0]))},
			checkResult{Check: "listener cert", Status: st, Message: msg + "; names: " + strings.Join(append(append([]string{}, leaf[0].DNSNames...), ipStrings(leaf[0].IPAddresses)...), ", ")})
	}
	cs := a.CertStore()
	cs.Now = func() time.Time { return now }
	info, err := cs.Info()
	if err != nil {
		return append(out, checkResult{Check: "listener", Status: docInfo, Message: "listening on " + cfg.Listen + " when serve runs; the certificate is created on first start of `agentctl serve`"})
	}
	msg := fmt.Sprintf("%s, CA sha256:%s", cfg.Listen, info.Fingerprint)
	out = append(out, checkResult{Check: "listener", Status: docOK, Message: msg})
	switch {
	case info.Server == nil:
		out = append(out, checkResult{Check: "listener cert", Status: docInfo, Message: "not created yet; `agentctl serve` creates it"})
	case now.After(info.Server.NotAfter):
		out = append(out, checkResult{Check: "listener cert", Status: docWarn, Message: "expired " + info.Server.NotAfter.Format("2006-01-02") + "; names: " + strings.Join(info.SANs, ", "), Hint: "restart `agentctl serve`: it renews the certificate"})
	case info.NeedsRenewal:
		out = append(out, checkResult{Check: "listener cert", Status: docWarn, Message: "expires " + info.Server.NotAfter.Format("2006-01-02") + " (inside the 30-day renewal window); names: " + strings.Join(info.SANs, ", "), Hint: "a running `agentctl serve` renews it on the next connection; start serve if it is not running"})
	default:
		out = append(out, checkResult{Check: "listener cert", Status: docOK, Message: "expires " + info.Server.NotAfter.Format("2006-01-02") + "; names: " + strings.Join(info.SANs, ", ")})
	}
	if info.Server != nil && info.SANsOutOfDate {
		out = append(out, checkResult{Check: "listener cert", Status: docInfo, Message: "names differ from control.tls_hosts; serve regenerates the certificate when it starts (wanted: " + strings.Join(info.WantSANs, ", ") + ")"})
	}
	if left := info.CA.NotAfter.Sub(now); left < control.CAWarnBefore {
		out = append(out, checkResult{Check: "listener ca", Status: docWarn, Message: "the CA expires " + info.CA.NotAfter.Format("2006-01-02"), Hint: "replace .agentctl/tls and re-pin the new CA on every remote machine"})
	}
	return out
}

func mustRead(p string) []byte { b, _ := os.ReadFile(p); return b }

func ipStrings(ips []net.IP) []string {
	var out []string
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out
}

// ---------- identity ----------

func checkIdentity() []checkResult {
	var out []checkResult
	if strings.TrimSpace(os.Getenv("AGENTCTL_IDENTITY")) == "" {
		p, err := workspace.IdentityPath()
		if err != nil {
			return []checkResult{{Check: "identity", Status: docFail, Message: err.Error()}}
		}
		fi, err := os.Stat(p)
		if err != nil {
			return []checkResult{{Check: "identity", Status: docFail, Message: "no identity file at " + p, Hint: "run `agentctl keygen`, or set AGENTCTL_IDENTITY_FILE or AGENTCTL_IDENTITY"}}
		}
		if goruntime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			out = append(out, checkResult{Check: "identity", Status: docWarn, Message: fmt.Sprintf("%s is readable by others (mode %04o)", p, fi.Mode().Perm()), Hint: "chmod 600 " + p})
		}
	}
	id, err := workspace.LoadIdentity()
	if err != nil {
		return append(out, checkResult{Check: "identity", Status: docFail, Message: err.Error(), Hint: "restore your identity file, or run `agentctl keygen` for a new one and ask a teammate to `agentctl team add` it"})
	}
	src := "AGENTCTL_IDENTITY"
	if strings.TrimSpace(os.Getenv("AGENTCTL_IDENTITY")) == "" {
		src, _ = workspace.IdentityPath()
	}
	if len(out) == 0 {
		out = append(out, checkResult{Check: "identity", Status: docOK, Message: fmt.Sprintf("%s (key %s)", src, id.Recipient())})
	}
	return out
}

// ---------- workspace ----------

// openForDoctor opens the workspace and loads the state, appending a result
// on failure. It returns nils when later checks cannot run.
func openForDoctor(ctx context.Context, res *[]checkResult) (*app.App, *model.State) {
	for _, r := range *res {
		if r.Check == "identity" && r.Status == docFail {
			return nil, nil
		}
	}
	a, err := app.Open(ctx)
	if err != nil {
		hint := ""
		if strings.Contains(err.Error(), "no agentctl workspace") {
			hint = "run from your workspace folder, set AGENTCTL_WORKSPACE, or run `agentctl init`"
		}
		*res = append(*res, checkResult{Check: "workspace", Status: docFail, Message: err.Error(), Hint: hint})
		return nil, nil
	}
	var warns []string
	a.WS.OnWarn = func(m string) { warns = append(warns, m) }
	st, err := a.Load()
	if err != nil {
		hint := "check the error above; if your key is not a recipient, ask a teammate to run `agentctl team add`"
		*res = append(*res, checkResult{Check: "workspace", Status: docFail, Message: err.Error(), Hint: hint})
		return a, nil
	}
	for _, m := range warns {
		*res = append(*res, checkResult{Check: "integrity", Status: docWarn, Message: m, Hint: "review the git history of the state and config files"})
	}
	return a, st
}

func checkState(a *app.App, st *model.State) []checkResult {
	ws := a.WS
	out := []checkResult{{Check: "workspace", Status: docOK, Message: fmt.Sprintf("%s (%s): %d agent(s), %d role(s), %d binding(s)", ws.Config.Name, ws.Dir, len(st.Agents), len(st.Roles), len(st.Bindings))}}
	pk := ws.PublicKey()
	member := false
	for _, r := range ws.Config.Recipients {
		member = member || r.Key == pk
	}
	if !member {
		out = append(out, checkResult{Check: "recipient", Status: docWarn, Message: "your key is not in the recipients of agentctl.yaml, so the next save would lock you out", Hint: "ask a teammate to run `agentctl team add NAME " + pk + "`"})
	}
	if repo, ok := gitRoot(ws.Dir); ok && !ignoresLocalDir(ws.Dir, repo) {
		out = append(out, checkResult{Check: "gitignore", Status: docWarn, Message: workspace.LocalDir + "/ is not in .gitignore (it holds per-machine data and credentials)", Hint: "echo '" + workspace.LocalDir + "/' >> " + filepath.Join(ws.Dir, ".gitignore")})
	}
	now := time.Now()
	var expired, incomplete int
	for _, b := range st.Bindings {
		if b.Expired(now) {
			expired++
		}
		if b.Incomplete {
			incomplete++
		}
	}
	if expired > 0 {
		out = append(out, checkResult{Check: "bindings", Status: docWarn, Message: fmt.Sprintf("%d expired binding(s) still hold cloud access", expired), Hint: "agentctl expire"})
	}
	if incomplete > 0 {
		out = append(out, checkResult{Check: "bindings", Status: docWarn, Message: fmt.Sprintf("%d incomplete binding(s): an apply failed partway", incomplete), Hint: "agentctl bind AGENT ROLE again (see `agentctl sync --check`)"})
	}
	if len(st.Orphans) > 0 {
		out = append(out, checkResult{Check: "orphans", Status: docWarn, Message: fmt.Sprintf("%d orphaned cloud resource(s) kept after unbind", len(st.Orphans)), Hint: "agentctl orphan list"})
	}
	return out
}

// gitRoot finds the folder holding .git at or above dir.
func gitRoot(dir string) (string, bool) {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// ignoresLocalDir looks for a .gitignore line naming .agentctl in the
// workspace folder or the repo root.
func ignoresLocalDir(wsDir, repo string) bool {
	for _, d := range []string{wsDir, repo} {
		data, err := os.ReadFile(filepath.Join(d, ".gitignore"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			switch strings.TrimSpace(line) {
			case workspace.LocalDir, workspace.LocalDir + "/", "/" + workspace.LocalDir, "/" + workspace.LocalDir + "/", workspace.LocalDir + "/*", "**/" + workspace.LocalDir, "**/" + workspace.LocalDir + "/":
				return true
			}
		}
	}
	return false
}

// ---------- modules ----------

// checkModules probes every configured or used built-in module and every discovered
// plugin, concurrently, each bounded by probeTimeout.
func checkModules(ctx context.Context, a *app.App, st *model.State) []checkResult {
	type job struct {
		name string
		m    module.Module
	}
	var jobs []job
	var skipped []string
	// A module counts as in use when it has a config block or a role uses it
	// (it may run on defaults, e.g. AWS from the environment).
	used := map[string]bool{}
	for _, r := range st.Roles {
		used[r.Module] = true
	}
	for _, m := range module.Builtins() {
		name := m.Info().Name
		if _, ok := a.WS.Config.Modules[name]; ok || used[name] {
			jobs = append(jobs, job{name, m})
		} else {
			skipped = append(skipped, name)
		}
	}
	for _, m := range a.Plugins() {
		jobs = append(jobs, job{m.(interface{ Name() string }).Name(), m})
	}
	results := make([]checkResult, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = probeModule(ctx, a, st, j.name, j.m)
		}()
	}
	wg.Wait()
	if len(skipped) > 0 {
		sort.Strings(skipped)
		results = append(results, checkResult{Check: "modules", Status: docSkip, Message: "not configured: " + strings.Join(skipped, ", ")})
	}
	return results
}

func probeModule(ctx context.Context, a *app.App, st *model.State, name string, m module.Module) checkResult {
	r := checkResult{Check: "module " + name}
	if app.IsUntrusted(m) {
		r.Status, r.Message, r.Hint = docWarn, "untrusted plugin, not run", "agentctl module trust "+name
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	env := a.Env(name, st)
	env.Ctx = ctx
	// AsChecker runs a plugin's info, so it goes inside the timeout too.
	detail, err := withTimeout(ctx, func() (string, error) {
		if c, ok := module.AsChecker(m); ok {
			return c.Check(env)
		}
		info := m.Info()
		if strings.Contains(info.Description, "info failed:") {
			return "", fmt.Errorf("plugin did not answer `info`: %s", info.Description)
		}
		return "loads (plugin declares no `check`: only loading is checked)", nil
	})
	if err != nil {
		r.Status, r.Message = docFail, err.Error()
		r.Hint = "check modules." + name + " in agentctl.yaml and your credentials (docs: agentctl module info " + name + ")"
		return r
	}
	r.Status, r.Message = docOK, detail
	return r
}

// withTimeout runs f and gives up when ctx ends, even if f ignores ctx.
func withTimeout(ctx context.Context, f func() (string, error)) (string, error) {
	type out struct {
		s   string
		err error
	}
	ch := make(chan out, 1)
	go func() {
		s, err := f()
		ch <- out{s, err}
	}()
	select {
	case o := <-ch:
		return o.s, o.err
	case <-ctx.Done():
		return "", fmt.Errorf("timed out after %s", probeTimeout)
	}
}

// ---------- runtimes ----------

func checkRuntimes(ctx context.Context, st *model.State) []checkResult {
	var out []checkResult
	dockerAgents := 0
	for _, ag := range st.Agents {
		switch ag.Runtime.Type {
		case "docker":
			dockerAgents++
		case "local":
			if msg := missingCommand(ag); msg != "" {
				out = append(out, checkResult{Check: "runtime " + ag.Name, Status: docWarn, Message: msg, Hint: "install it, put it on PATH, or fix the agent's command"})
			}
		}
	}
	if dockerAgents == 0 {
		return append(out, checkResult{Check: "runtime docker", Status: docInfo, Message: "no agent uses the docker runtime"})
	}
	return append(out, checkDocker(ctx, dockerAgents))
}

// missingCommand returns a message when a local agent's command binary is not found.
func missingCommand(ag *model.Agent) string {
	if len(ag.Runtime.Command) == 0 {
		return ""
	}
	cmd := ag.Runtime.Command[0]
	if filepath.IsAbs(cmd) {
		if _, err := os.Stat(cmd); err != nil {
			return fmt.Sprintf("command %s does not exist", cmd)
		}
		return ""
	}
	if strings.ContainsRune(cmd, filepath.Separator) && ag.Runtime.Workdir != "" {
		cmd = filepath.Join(ag.Runtime.Workdir, cmd)
	}
	if _, err := exec.LookPath(cmd); err != nil {
		return fmt.Sprintf("command %s not found on PATH", ag.Runtime.Command[0])
	}
	return ""
}

func checkDocker(ctx context.Context, n int) checkResult {
	r := checkResult{Check: "runtime docker"}
	if _, err := exec.LookPath("docker"); err != nil {
		r.Status, r.Message, r.Hint = docFail, fmt.Sprintf("%d agent(s) use docker but the docker CLI is not on PATH", n), "install Docker, or switch the agents to the local runtime"
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}").Output()
	if err != nil {
		r.Status, r.Message, r.Hint = docFail, "docker daemon is not reachable", "start Docker (or check DOCKER_HOST)"
		return r
	}
	r.Status, r.Message = docOK, "docker daemon "+strings.TrimSpace(string(out))
	return r
}
