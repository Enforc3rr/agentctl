package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Doctor statuses. info and skip never affect the exit code.
const (
	DocOK   = "ok"
	DocWarn = "warn"
	DocFail = "fail"
	DocInfo = "info"
	DocSkip = "skip"
)

// CheckResult is one line of `agentctl doctor`.
type CheckResult struct {
	Check   string `json:"check"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// RunDoctor runs every check (identity, workspace, modules, runtimes, listener)
// and returns one result per line. version is shown in the last line.
func RunDoctor(ctx context.Context, version string) []CheckResult {
	var res []CheckResult
	res = append(res, checkIdentity()...)
	a, st := openForDoctor(ctx, &res)
	if a != nil {
		a.Version = version
	}
	if a != nil && st != nil {
		res = append(res, checkState(a, st)...)
		res = append(res, checkModules(ctx, a, st)...)
		res = append(res, checkRuntimes(ctx, st)...)
		res = append(res, CheckListener(a, time.Now())...)
		res = append(res, checkContainerReach(ctx, a, st)...)
		res = append(res, checkManagedTools(a, st)...)
	}
	res = append(res, CheckResult{Check: "version", Status: DocInfo, Message: fmt.Sprintf("agentctl %s, state format %d", version, model.StateVersion)})
	return res
}

// ---------- network listener ----------

// CheckListener reports the opt-in TLS listener: its address, the server
// certificate's names and expiry, and the CA fingerprint remote clients pin.
// CheckListener reports the opt-in TLS listener.
func CheckListener(a *App, now time.Time) []CheckResult {
	cfg := a.WS.LiveControl()
	var out []CheckResult
	if a.WS.IgnoredControl() {
		out = append(out, CheckResult{Check: "listener", Status: DocWarn, Message: "agentctl.yaml has a `control` section, which is ignored (opening a port is per machine)", Hint: "remove it and use `agentctl config set control.listen ADDR`"})
	}
	if cfg.Listen == "" {
		return append(out, CheckResult{Check: "listener", Status: DocInfo, Message: "no network listener (docker and remote agents cannot clock in or chat)", Hint: "optional: agentctl config set control.listen :7443 (see docs/remote-agents.md)"})
	}
	if err := control.CheckListenAddr(cfg.Listen); err != nil {
		return append(out, CheckResult{Check: "listener", Status: DocFail, Message: "control.listen: " + err.Error(), Hint: "agentctl config set control.listen :7443"})
	}
	if control.Unspecified(cfg.Listen) {
		out = append(out, CheckResult{Check: "listener", Status: DocWarn, Message: cfg.Listen + " listens on every network interface", Hint: "firewall the port to the docker bridge and the machines that need it, or bind one address (docs/remote-agents.md)"})
	}
	if cfg.TLSCert != "" {
		_, caPEM, err := control.StaticCertificate(cfg.TLSCert, cfg.TLSKey, cfg.TLSCA)
		if err != nil {
			return append(out, CheckResult{Check: "listener", Status: DocFail, Message: "bring-your-own certificate: " + err.Error(), Hint: "set control.tls_cert, control.tls_key and control.tls_ca (the CA that signed it)"})
		}
		cas, _ := control.ParseCerts(caPEM)
		leaf, _ := control.ParseCerts(mustRead(cfg.TLSCert))
		st, msg := DocOK, "expires "+leaf[0].NotAfter.Format("2006-01-02")
		if now.After(leaf[0].NotAfter.Add(-control.RenewBefore)) {
			st, msg = DocWarn, msg+" (agentctl does not renew your certificate)"
		}
		return append(out, CheckResult{Check: "listener", Status: DocOK, Message: fmt.Sprintf("%s, your certificate, CA sha256:%s", cfg.Listen, control.Fingerprint(cas[0]))},
			CheckResult{Check: "listener cert", Status: st, Message: msg + "; names: " + strings.Join(append(append([]string{}, leaf[0].DNSNames...), ipStrings(leaf[0].IPAddresses)...), ", ")})
	}
	cs := a.CertStore()
	cs.Now = func() time.Time { return now }
	info, err := cs.Info()
	if err != nil {
		return append(out, CheckResult{Check: "listener", Status: DocInfo, Message: "listening on " + cfg.Listen + " when serve runs; the certificate is created on first start of `agentctl serve`"})
	}
	msg := fmt.Sprintf("%s, CA sha256:%s", cfg.Listen, info.Fingerprint)
	out = append(out, CheckResult{Check: "listener", Status: DocOK, Message: msg})
	switch {
	case info.Server == nil:
		out = append(out, CheckResult{Check: "listener cert", Status: DocInfo, Message: "not created yet; `agentctl serve` creates it"})
	case now.After(info.Server.NotAfter):
		out = append(out, CheckResult{Check: "listener cert", Status: DocWarn, Message: "expired " + info.Server.NotAfter.Format("2006-01-02") + "; names: " + strings.Join(info.SANs, ", "), Hint: "restart `agentctl serve`: it renews the certificate"})
	case info.NeedsRenewal:
		out = append(out, CheckResult{Check: "listener cert", Status: DocWarn, Message: "expires " + info.Server.NotAfter.Format("2006-01-02") + " (inside the 30-day renewal window); names: " + strings.Join(info.SANs, ", "), Hint: "a running `agentctl serve` renews it on the next connection; start serve if it is not running"})
	default:
		out = append(out, CheckResult{Check: "listener cert", Status: DocOK, Message: "expires " + info.Server.NotAfter.Format("2006-01-02") + "; names: " + strings.Join(info.SANs, ", ")})
	}
	if info.Server != nil && info.SANsOutOfDate {
		out = append(out, CheckResult{Check: "listener cert", Status: DocInfo, Message: "names differ from control.tls_hosts; serve regenerates the certificate when it starts (wanted: " + strings.Join(info.WantSANs, ", ") + ")"})
	}
	if left := info.CA.NotAfter.Sub(now); left < control.CAWarnBefore {
		out = append(out, CheckResult{Check: "listener ca", Status: DocWarn, Message: "the CA expires " + info.CA.NotAfter.Format("2006-01-02"), Hint: "replace .agentctl/tls and re-pin the new CA on every remote machine"})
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

func checkIdentity() []CheckResult {
	var out []CheckResult
	if strings.TrimSpace(os.Getenv("AGENTCTL_IDENTITY")) == "" {
		p, err := workspace.IdentityPath()
		if err != nil {
			return []CheckResult{{Check: "identity", Status: DocFail, Message: err.Error()}}
		}
		fi, err := os.Stat(p)
		if err != nil {
			return []CheckResult{{Check: "identity", Status: DocFail, Message: "no identity file at " + p, Hint: "run `agentctl keygen`, or set AGENTCTL_IDENTITY_FILE or AGENTCTL_IDENTITY"}}
		}
		if goruntime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			out = append(out, CheckResult{Check: "identity", Status: DocWarn, Message: fmt.Sprintf("%s is readable by others (mode %04o)", p, fi.Mode().Perm()), Hint: "chmod 600 " + p})
		}
	}
	id, err := workspace.LoadIdentity()
	if err != nil {
		return append(out, CheckResult{Check: "identity", Status: DocFail, Message: err.Error(), Hint: "restore your identity file, or run `agentctl keygen` for a new one and ask a teammate to `agentctl team add` it"})
	}
	src := "AGENTCTL_IDENTITY"
	if strings.TrimSpace(os.Getenv("AGENTCTL_IDENTITY")) == "" {
		src, _ = workspace.IdentityPath()
	}
	if len(out) == 0 {
		out = append(out, CheckResult{Check: "identity", Status: DocOK, Message: fmt.Sprintf("%s (key %s)", src, id.Recipient())})
	}
	return out
}

// ---------- workspace ----------

// openForDoctor opens the workspace and loads the state, appending a result
// on failure. It returns nils when later checks cannot run.
func openForDoctor(ctx context.Context, res *[]CheckResult) (*App, *model.State) {
	for _, r := range *res {
		if r.Check == "identity" && r.Status == DocFail {
			return nil, nil
		}
	}
	a, err := Open(ctx)
	if err != nil {
		hint := ""
		if strings.Contains(err.Error(), "no agentctl workspace") {
			hint = "run from your workspace folder, set AGENTCTL_WORKSPACE, or run `agentctl init`"
		}
		*res = append(*res, CheckResult{Check: "workspace", Status: DocFail, Message: err.Error(), Hint: hint})
		return nil, nil
	}
	var warns []string
	a.WS.OnWarn = func(m string) { warns = append(warns, m) }
	st, err := a.Load()
	if err != nil {
		hint := "check the error above; if your key is not a recipient, ask a teammate to run `agentctl team add`"
		*res = append(*res, CheckResult{Check: "workspace", Status: DocFail, Message: err.Error(), Hint: hint})
		return a, nil
	}
	for _, m := range warns {
		*res = append(*res, CheckResult{Check: "integrity", Status: DocWarn, Message: m, Hint: "review the git history of the state and config files"})
	}
	return a, st
}

func checkState(a *App, st *model.State) []CheckResult {
	ws := a.WS
	out := []CheckResult{{Check: "workspace", Status: DocOK, Message: fmt.Sprintf("%s (%s): %d agent(s), %d role(s), %d binding(s)", ws.Config.Name, ws.Dir, len(st.Agents), len(st.Roles), len(st.Bindings))}}
	pk := ws.PublicKey()
	member := false
	for _, r := range ws.Config.Recipients {
		member = member || r.Key == pk
	}
	if !member {
		out = append(out, CheckResult{Check: "recipient", Status: DocWarn, Message: "your key is not in the recipients of agentctl.yaml, so the next save would lock you out", Hint: "ask a teammate to run `agentctl team add NAME " + pk + "`"})
	}
	if repo, ok := gitRoot(ws.Dir); ok && !ignoresLocalDir(ws.Dir, repo) {
		out = append(out, CheckResult{Check: "gitignore", Status: DocWarn, Message: workspace.LocalDir + "/ is not in .gitignore (it holds per-machine data and credentials)", Hint: "echo '" + workspace.LocalDir + "/' >> " + filepath.Join(ws.Dir, ".gitignore")})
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
		out = append(out, CheckResult{Check: "bindings", Status: DocWarn, Message: fmt.Sprintf("%d expired binding(s) still hold cloud access", expired), Hint: "agentctl expire"})
	}
	if incomplete > 0 {
		out = append(out, CheckResult{Check: "bindings", Status: DocWarn, Message: fmt.Sprintf("%d incomplete binding(s): an apply failed partway", incomplete), Hint: "agentctl bind AGENT ROLE again (see `agentctl sync --check`)"})
	}
	if len(st.Orphans) > 0 {
		out = append(out, CheckResult{Check: "orphans", Status: DocWarn, Message: fmt.Sprintf("%d orphaned cloud resource(s) kept after unbind", len(st.Orphans)), Hint: "agentctl orphan list"})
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
// plugin, concurrently, each bounded by ProbeTimeout.
func checkModules(ctx context.Context, a *App, st *model.State) []CheckResult {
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
	results := make([]CheckResult, len(jobs))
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
		results = append(results, CheckResult{Check: "modules", Status: DocSkip, Message: "not configured: " + strings.Join(skipped, ", ")})
	}
	return results
}

func probeModule(ctx context.Context, a *App, st *model.State, name string, m module.Module) CheckResult {
	c := a.CheckModule(ctx, st, name, m)
	return CheckResult{Check: "module " + name, Status: c.Status, Message: c.Message, Hint: c.Hint}
}

// ---------- runtimes ----------

func checkRuntimes(ctx context.Context, st *model.State) []CheckResult {
	var out []CheckResult
	dockerAgents := 0
	for _, ag := range st.Agents {
		switch ag.Runtime.Type {
		case "docker":
			dockerAgents++
		case "local":
			if msg := missingCommand(ag); msg != "" {
				out = append(out, CheckResult{Check: "runtime " + ag.Name, Status: DocWarn, Message: msg, Hint: "install it, put it on PATH, or fix the agent's command"})
			}
		}
	}
	if dockerAgents == 0 {
		return append(out, CheckResult{Check: "runtime docker", Status: DocInfo, Message: "no agent uses the docker runtime"})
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

func checkDocker(ctx context.Context, n int) CheckResult {
	r := CheckResult{Check: "runtime docker"}
	if _, err := exec.LookPath("docker"); err != nil {
		r.Status, r.Message, r.Hint = DocFail, fmt.Sprintf("%d agent(s) use docker but the docker CLI is not on PATH", n), "install Docker, or switch the agents to the local runtime"
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}").Output()
	if err != nil {
		r.Status, r.Message, r.Hint = DocFail, "docker daemon is not reachable", "start Docker (or check DOCKER_HOST)"
		return r
	}
	r.Status, r.Message = DocOK, "docker daemon "+strings.TrimSpace(string(out))
	return r
}

// ---------- doctor ----------

func checkManagedTools(a *App, st *model.State) []CheckResult {
	var out []CheckResult
	n, nDocker := 0, 0
	for _, ag := range st.Agents {
		if ag.Managed != nil {
			n++
			if ag.Runtime.Type == "docker" {
				nDocker++
			}
		}
	}
	if nDocker > 0 {
		r := CheckResult{Check: "managed docker", Status: DocOK}
		src := a.BinaryInfo()
		switch {
		case control.ListenPort(a.WS.LiveControl().Listen) == 0:
			r.Status, r.Message, r.Hint = DocFail, fmt.Sprintf("%d managed agent(s) use docker but control.listen is not set", nDocker), "agentctl config set control.listen :7443"
		case src == "":
			r.Status, r.Message, r.Hint = DocFail, "this is a development build on a non-Linux host: no Linux agentctl for the containers", "pass --agentctl-binary PATH or set runtime.agentctl_binary"
		default:
			r.Message = fmt.Sprintf("%d managed agent(s); agentctl in the container: %s", nDocker, src)
		}
		out = append(out, r)
	}
	if stale := a.StaleSecrets(st); len(stale) > 0 {
		out = append(out, CheckResult{Check: "managed secrets", Status: DocWarn, Message: fmt.Sprintf("leftover provider-key folder(s) for %s (a crash or reboot skipped the cleanup)", strings.Join(stale, ", ")), Hint: "run `agentctl agent stop NAME` or `agentctl agent start NAME`; either removes it"})
	}
	for _, bin := range []string{"claude", "codex"} {
		if p, err := exec.LookPath(bin); err == nil {
			out = append(out, CheckResult{Check: "managed " + bin, Status: DocOK, Message: p})
		} else {
			out = append(out, CheckResult{Check: "managed " + bin, Status: DocInfo, Message: bin + " is not on PATH (needed for " + bin + " managed agents)"})
		}
	}
	var set, unset []string
	for _, p := range model.Providers {
		if _, ok := st.Secrets[model.ProviderSecret(p)]; ok {
			set = append(set, p)
		} else {
			unset = append(unset, p)
		}
	}
	msg := fmt.Sprintf("keys set: %s; not set: %s (%d managed agent(s))", orNone(set), orNone(unset), n)
	return append(out, CheckResult{Check: "provider keys", Status: DocInfo, Message: msg})
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// checkContainerReach runs the container reach check for the first docker
// agent (its image). It is skipped without a listener, without a docker agent
// or without Docker.
func checkContainerReach(ctx context.Context, a *App, st *model.State) []CheckResult {
	image := ""
	for _, ag := range st.Agents {
		if ag.Runtime.Type == "docker" && ag.Managed != nil && ag.Runtime.Image != "" {
			image = ag.Runtime.Image
			break
		}
	}
	if image == "" || control.ListenPort(a.WS.LiveControl().Listen) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r := a.CheckReach(ctx, image, true)
	switch r.State {
	case ReachOK:
		return []CheckResult{{Check: "container reach", Status: DocOK, Message: "a container reaches agentctl serve on " + r.Listen}}
	case ReachBlocked:
		hint := r.Problem
		if r.Fix != nil && len(r.Fix.Command) > 0 {
			hint = "run: " + strings.Join(r.Fix.Command, " ") + "   (" + r.Problem + ")"
		}
		return []CheckResult{{Check: "container reach", Status: DocWarn, Message: "containers cannot reach agentctl serve on " + r.Listen + ": agents there cannot chat or report in (scheduled runs still work)", Hint: hint}}
	case ReachNoServe:
		return []CheckResult{{Check: "container reach", Status: DocWarn, Message: r.Problem, Hint: "start `agentctl serve`"}}
	case ReachProblem:
		return []CheckResult{{Check: "container reach", Status: DocWarn, Message: "containers cannot reach agentctl serve on " + r.Listen + ": agents there cannot chat or report in (scheduled runs still work)", Hint: r.Problem}}
	}
	return nil
}
